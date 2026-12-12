package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"

	"github.com/distribution/reference"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	loadFinishedMarkInJobDockerDataVolume = "images-loaded"
	imagesLoadedFolderInStorage           = "images-loaded-into-the-template"
	largestLoaderReport                   = 4 << 20
)

type refreshOutcome struct {
	holdsAllWanted bool
	triedLoading   bool
}

func refresh(ctx context.Context, s settings, retryMissing bool) (outcome refreshOutcome, err error) {
	if err := durablefile.MakeFolder(s.stateFolder); err != nil {
		return outcome, fmt.Errorf("could not make the state folder: %w", err)
	}
	stateLock, err := folderlock.Open(ctx, s.stateFolder, syscall.LOCK_EX)
	if err != nil {
		return outcome, fmt.Errorf("could not lock the state folder: %w", err)
	}
	defer stateLock.Close()

	loaded, loadedKnown := readTemplateContents(s)
	runnerImageDigests, err := os.ReadFile(s.runnerImageDigestsFile)
	if err != nil {
		return outcome, fmt.Errorf("could not read which runner images are saved: %w", err)
	}
	_, err = os.Stat(s.template)
	templateExists := err == nil
	startsEmpty := !templateExists || !loadedKnown || loaded.JobDockerDataVolumeInStorage != s.jobDockerDataVolume
	if startsEmpty {
		loaded = templateContents{}
	}

	imagesToLoadFolder := filepath.Join(s.stateFolder, "loading")
	defer os.RemoveAll(imagesToLoadFolder)
	wanted, changed, err := readWantedAndPrepareLoading(
		ctx, s, imagesToLoadFolder, loaded, string(runnerImageDigests), templateExists, retryMissing,
	)
	if err != nil || !changed {
		return refreshOutcome{holdsAllWanted: err == nil && loaded.holdsAllWanted()}, err
	}
	outcome.triedLoading = true

	nextTemplate := s.template + ".next"
	if err := makeNextTemplate(ctx, s.template, nextTemplate, startsEmpty); err != nil {
		return outcome, err
	}
	made, err := loadImagesInto(ctx, s, nextTemplate, imagesToLoadFolder, loaded, wanted)
	if err == nil {
		err = writeImagesGivenByTheImageCache(nextTemplate, made)
	}
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplate, nil)
		return outcome, err
	}
	if templateExists && made.isMadeFromSameInputsAs(loaded) && !made.improvesOn(loaded) {
		log.Info("the retry loaded no missing cached image, so the runner folder template stays as it was")
		return outcome, copyonwrite.Remove(ctx, nextTemplate, nil)
	}
	if err := putTemplateInPlace(ctx, s.template, nextTemplate, templateExists); err != nil {
		return outcome, err
	}
	log.Info(
		"made the runner folder template",
		"template", s.template,
		"cached_images_in_runner_docker", len(made.RunnerDockerImagesHeld),
		"cached_images_in_job_docker", len(made.JobDockerImagesHeld),
	)
	outcome.holdsAllWanted = made.holdsAllWanted()
	return outcome, jsonfile.Write(templateContentsFile(s), made)
}

func readWantedAndPrepareLoading(
	ctx context.Context, s settings, imagesToLoadFolder string, loaded templateContents, runnerImageDigests string,
	templateExists, retryMissing bool,
) (wanted templateContents, changed bool, err error) {
	copiesShareData := copyonwrite.CopiesShareData(filepath.Dir(s.template))
	cache, err := imagecache.OpenToRead(ctx, s.jobImageCacheFolder, log)
	if err != nil {
		return wanted, false, err
	}
	defer cache.Close()
	wanted = templateContents{RunnerImageDigests: runnerImageDigests, JobDockerDataVolumeInStorage: s.jobDockerDataVolume}
	wanted.RunnerDockerImagesWanted, wanted.JobDockerImagesWanted = wantedFromCache(cache, copiesShareData)
	if templateExists && loaded.isMadeFromSameInputsAs(wanted) && (loaded.holdsAllWanted() || !retryMissing) {
		return wanted, false, nil
	}
	if err := os.RemoveAll(imagesToLoadFolder); err != nil {
		return wanted, false, err
	}
	if err := linkRunnerImages(s.runnerImagesFolder, filepath.Join(imagesToLoadFolder, "saved")); err != nil {
		return wanted, false, err
	}
	runner, err := imagecache.ReadRunnerImages(s.runnerImagesFolder)
	if err != nil {
		return wanted, false, err
	}
	err = prepareCachedImages(
		cache, filepath.Join(imagesToLoadFolder, "for-runner-docker"),
		loaded.RunnerDockerImagesHeld, wanted.RunnerDockerImagesWanted,
		imagesToRemoveFromRunnerDocker(loaded, wanted, runner),
	)
	if err == nil {
		err = prepareCachedImages(
			cache, filepath.Join(imagesToLoadFolder, "for-job-docker"),
			loaded.JobDockerImagesHeld, wanted.JobDockerImagesWanted,
			noLongerWanted(loaded.JobDockerImagesHeld, wanted.JobDockerImagesWanted),
		)
	}
	return wanted, err == nil, err
}

func linkRunnerImages(runnerImagesFolder, savedFolder string) error {
	blobsFolder := imagelayout.BlobsFolder(savedFolder)
	if err := os.MkdirAll(blobsFolder, 0o755); err != nil {
		return err
	}
	for _, file := range []string{ocispec.ImageIndexFile, ocispec.ImageLayoutFile} {
		data, err := os.ReadFile(filepath.Join(runnerImagesFolder, file))
		if err == nil {
			err = os.WriteFile(filepath.Join(savedFolder, file), data, 0o644)
		}
		if err != nil {
			return fmt.Errorf("could not prepare the saved runner images for loading: %w", err)
		}
	}
	runnerImageBlobsFolder := imagelayout.BlobsFolder(runnerImagesFolder)
	blobs, err := os.ReadDir(runnerImageBlobsFolder)
	if err != nil {
		return fmt.Errorf("could not read the saved runner images: %w", err)
	}
	for _, blob := range blobs {
		linked := filepath.Join(blobsFolder, blob.Name())
		if err := os.Link(filepath.Join(runnerImageBlobsFolder, blob.Name()), linked); err != nil {
			return fmt.Errorf("could not prepare the saved runner images for loading: %w", err)
		}
	}
	return nil
}

func prepareCachedImages(
	cache *imagecache.Cache, folder string, held, wanted, toRemove []imagecache.Reference,
) error {
	var toLoad []imagecache.Image
	for _, image := range cache.Images {
		if slices.Contains(wanted, image.Reference()) && !slices.Contains(held, image.Reference()) {
			toLoad = append(toLoad, image)
		}
	}
	slices.SortFunc(toLoad, func(a, b imagecache.Image) int {
		return imagecache.CompareReferences(a.Reference(), b.Reference())
	})
	laidOut, err := cache.WriteImageLayouts(folder, toLoad)
	if err != nil {
		return err
	}
	if err := imagecache.WriteImageLayoutList(folder, laidOut); err != nil {
		return err
	}
	return writeImagesToRemove(folder, toRemove)
}

func noLongerWanted(held, wanted []imagecache.Reference) []imagecache.Reference {
	return slices.DeleteFunc(slices.Clone(held), func(reference imagecache.Reference) bool {
		return slices.Contains(wanted, reference)
	})
}

func imagesToRemoveFromRunnerDocker(
	loaded, wanted templateContents, runner imagecache.RunnerImages,
) []imagecache.Reference {
	toRemove := slices.Concat(
		noLongerWanted(loaded.RunnerDockerImagesHeld, wanted.RunnerDockerImagesWanted),
		earlierRunnerImages(loaded.RunnerImageDigests),
	)
	return slices.DeleteFunc(toRemove, func(reference imagecache.Reference) bool {
		named, err := imagecache.ParseImageName(reference.Name)
		return err == nil && runner.Contain(named, reference.Digest)
	})
}

func earlierRunnerImages(earlierDigests string) []imagecache.Reference {
	var earlier []imagecache.Reference
	for _, line := range strings.Split(earlierDigests, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if named, err := reference.ParseDockerRef(fields[0]); err == nil {
			earlier = append(earlier, imagecache.Reference{Name: named.String(), Digest: fields[1]})
		}
	}
	return earlier
}

func writeImagesToRemove(folder string, toRemove []imagecache.Reference) error {
	var imagesToRemove strings.Builder
	for _, reference := range toRemove {
		fmt.Fprintf(&imagesToRemove, "%s %s\n", reference.Digest, reference.Name)
	}
	return os.WriteFile(filepath.Join(folder, "images-to-remove"), []byte(imagesToRemove.String()), 0o644)
}

func makeNextTemplate(ctx context.Context, template, nextTemplate string, startsEmpty bool) error {
	if err := copyonwrite.Remove(ctx, nextTemplate, nil); err != nil {
		return err
	}
	var err error
	if startsEmpty {
		err = copyonwrite.MakeEmpty(ctx, nextTemplate)
	} else {
		err = copyonwrite.Copy(ctx, template, nextTemplate, nil)
	}
	if err == nil {
		err = runnerfolder.MakeFoldersInside(nextTemplate)
	}
	if err != nil {
		return fmt.Errorf("could not make the next runner folder template: %w", err)
	}
	return nil
}

func loadImagesInto(
	ctx context.Context, s settings, nextTemplate, imagesToLoadFolder string, before, wanted templateContents,
) (made templateContents, err error) {
	storage := runnerfolder.Storage(nextTemplate)
	storageRoot, err := os.OpenRoot(storage)
	if err != nil {
		return made, fmt.Errorf("could not open the storage of the next runner folder template: %w", err)
	}
	defer storageRoot.Close()
	if err := storageRoot.RemoveAll(imagesLoadedFolderInStorage); err != nil {
		return made, err
	}
	if err := runLoader(ctx, s.loaderComposeFile, storage, imagesToLoadFolder); err != nil {
		return made, err
	}
	made = wanted
	made.RunnerDockerImagesHeld = heldAfterLoading(
		before.RunnerDockerImagesHeld, wanted.RunnerDockerImagesWanted,
		readImagesLoaded(storageRoot, imagecache.RunnerDocker),
	)
	marker := filepath.Join(s.jobDockerDataVolume, loadFinishedMarkInJobDockerDataVolume)
	if markerErr := storageRoot.Remove(marker); markerErr != nil {
		log.Error("could not load the images for a job's Docker, so it starts without them", "error", markerErr)
		err = emptyFolder(storageRoot, s.jobDockerDataVolume)
	} else {
		made.JobDockerImagesHeld = heldAfterLoading(
			before.JobDockerImagesHeld, wanted.JobDockerImagesWanted,
			readImagesLoaded(storageRoot, imagecache.JobDocker),
		)
	}
	if removeErr := storageRoot.RemoveAll(imagesLoadedFolderInStorage); err == nil {
		err = removeErr
	}
	return made, err
}

func readImagesLoaded(storageRoot *os.Root, docker string) []imagecache.Reference {
	data, err := readReport(storageRoot, filepath.Join(imagesLoadedFolderInStorage, imagecache.GivenImagesFile(docker)))
	if err != nil {
		log.Error("could not read which images the template image loader loaded, so none counts as loaded",
			"docker", docker, "error", err)
		return nil
	}
	var loaded []imagecache.Reference
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			loaded = append(loaded, imagecache.Reference{Digest: fields[0], Name: fields[1]})
		}
	}
	return loaded
}

func readReport(storageRoot *os.Root, file string) ([]byte, error) {
	opened, err := storageRoot.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", file)
	}
	data, err := io.ReadAll(io.LimitReader(opened, largestLoaderReport+1))
	if err == nil && len(data) > largestLoaderReport {
		err = fmt.Errorf("%s is larger than %d bytes", file, largestLoaderReport)
	}
	return data, err
}

func heldAfterLoading(heldBefore, wanted, loadedNow []imagecache.Reference) []imagecache.Reference {
	var held []imagecache.Reference
	for _, reference := range wanted {
		if slices.Contains(heldBefore, reference) || slices.Contains(loadedNow, reference) {
			held = append(held, reference)
		}
	}
	return held
}

func writeImagesGivenByTheImageCache(template string, made templateContents) error {
	now := time.Now().UTC()
	for docker, references := range map[string][]imagecache.Reference{
		imagecache.RunnerDocker: made.RunnerDockerImagesHeld,
		imagecache.JobDocker:    made.JobDockerImagesHeld,
	} {
		file := filepath.Join(runnerfolder.ImagesGivenByTheImageCache(template), imagecache.GivenImagesFile(docker))
		givenBefore := timesGivenIn(file, now)
		var lines strings.Builder
		for _, reference := range references {
			given, found := givenBefore[reference]
			if !found {
				given = now
			}
			lines.WriteString(imagecache.GivenImageLine(given, reference.Digest, reference.Name))
		}
		if err := durablefile.Write(file, []byte(lines.String())); err != nil {
			return fmt.Errorf("could not write which cached images the template's Dockers were given: %w", err)
		}
	}
	return nil
}

func timesGivenIn(file string, readAt time.Time) map[imagecache.Reference]time.Time {
	times := map[imagecache.Reference]time.Time{}
	data, err := os.ReadFile(file)
	if err != nil {
		return times
	}
	given, _ := imagecache.ParseGivenImages(data, readAt)
	for _, image := range given {
		times[imagecache.Reference{Name: image.Name.String(), Digest: image.Digest}] = image.Time
	}
	return times
}

func putTemplateInPlace(ctx context.Context, template, nextTemplate string, templateExists bool) error {
	if err := durablefile.SyncFileSystemOf(nextTemplate); err != nil {
		copyonwrite.Remove(ctx, nextTemplate, nil)
		return fmt.Errorf("could not make the next runner folder template durable: %w", err)
	}
	if !templateExists {
		if err := durablefile.PutFolderInPlace(nextTemplate, template); err != nil {
			copyonwrite.Remove(ctx, nextTemplate, nil)
			return fmt.Errorf("could not put the runner folder template in place: %w", err)
		}
		return nil
	}
	currentTemplateLock, err := folderlock.Open(ctx, template, syscall.LOCK_EX)
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplate, nil)
		return fmt.Errorf("could not lock the runner folder template: %w", err)
	}
	err = durablefile.PutFolderInPlace(nextTemplate, template)
	currentTemplateLock.Close()
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplate, nil)
		return fmt.Errorf("could not put the next runner folder template in place: %w", err)
	}
	if err := copyonwrite.Remove(ctx, nextTemplate, nil); err != nil {
		log.Error("could not remove the earlier runner folder template, so it stays until the next refresh", "error", err)
	}
	return nil
}

func runLoader(ctx context.Context, composeFile, storage, imagesFolder string) error {
	compose := func(ctx context.Context, arguments ...string) *exec.Cmd {
		command := exec.CommandContext(
			ctx, "docker", append([]string{"compose", "--file", composeFile}, arguments...)...,
		)
		command.Env = append(
			os.Environ(),
			"STORAGE_FOLDER="+storage,
			"IMAGES_FOLDER="+imagesFolder,
			"IMAGES_LOADED_FOLDER_IN_STORAGE="+imagesLoadedFolderInStorage,
		)
		return command
	}
	defer compose(context.WithoutCancel(ctx), "down", "--volumes").Run()
	up := compose(ctx, "up", "--abort-on-container-failure", "--quiet-pull")
	up.Stdout, up.Stderr = os.Stdout, os.Stderr
	if err := up.Run(); err != nil {
		return fmt.Errorf("could not load the images into the next runner folder template: %w", err)
	}
	return nil
}

func emptyFolder(storageRoot *os.Root, folder string) error {
	opened, err := storageRoot.Open(folder)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not empty %s: %w", folder, err)
	}
	entries, err := opened.ReadDir(-1)
	opened.Close()
	if err != nil {
		return fmt.Errorf("could not empty %s: %w", folder, err)
	}
	for _, entry := range entries {
		if err := storageRoot.RemoveAll(filepath.Join(folder, entry.Name())); err != nil {
			return fmt.Errorf("could not empty %s: %w", folder, err)
		}
	}
	return nil
}
