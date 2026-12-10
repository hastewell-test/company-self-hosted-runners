package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/command"
	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"golang.org/x/sys/unix"
)

const loadFinishedMarkInJobDockerData = "images-loaded"

func refresh(ctx context.Context, s settings) error {
	if err := os.MkdirAll(s.stateFolder, 0o755); err != nil {
		return fmt.Errorf("could not make the state folder: %w", err)
	}
	stateLock, err := folderlock.Open(s.stateFolder, syscall.LOCK_EX)
	if err != nil {
		return fmt.Errorf("could not lock the state folder: %w", err)
	}
	defer stateLock.Close()

	loaded, loadedKnown := readTemplateContents(s)
	runnerImageDigests, err := os.ReadFile(s.runnerImageDigestsFile)
	if err != nil {
		return fmt.Errorf("could not read which runner images are saved: %w", err)
	}
	_, err = os.Stat(s.templateStorage)
	templateExists := err == nil
	startsEmpty := !templateExists || !loadedKnown || loaded.JobDockerDataInStorage != s.jobDockerData
	if startsEmpty {
		loaded = templateContents{}
	}

	imagesToLoadFolder := filepath.Join(s.stateFolder, "loading")
	defer os.RemoveAll(imagesToLoadFolder)
	wanted, changed, err := readWantedAndPrepareLoading(
		s, imagesToLoadFolder, loaded, string(runnerImageDigests), templateExists,
	)
	if err != nil || !changed {
		return err
	}
	if err := saveProjectImages(
		ctx, s.loaderInnerDockerServicesFile, s.runnerImagesFolder,
		filepath.Join(imagesToLoadFolder, "project-only", "saved"),
	); err != nil {
		return err
	}

	nextTemplateStorage := s.templateStorage + ".next"
	if err := makeNextTemplateStorage(ctx, s.templateStorage, nextTemplateStorage, startsEmpty); err != nil {
		return err
	}
	jobDockerLoaded, err := loadImagesInto(ctx, s, nextTemplateStorage, imagesToLoadFolder)
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplateStorage)
		return err
	}
	if !jobDockerLoaded {
		wanted.JobDockerImages = nil
	}
	if err := putTemplateInPlace(ctx, s.templateStorage, nextTemplateStorage, templateExists); err != nil {
		return err
	}
	log.Info(
		"made the template storage",
		"storage", s.templateStorage,
		"cached_images_for_runner_docker", len(wanted.RunnerDockerImages),
		"cached_images_for_job_docker", len(wanted.JobDockerImages),
	)
	return jsonfile.Write(templateContentsFile(s), wanted)
}

func readWantedAndPrepareLoading(
	s settings, imagesToLoadFolder string, loaded templateContents, runnerImageDigests string, templateExists bool,
) (wanted templateContents, changed bool, err error) {
	copiesShareData := copyonwrite.CopiesShareData(filepath.Dir(s.templateStorage))
	cache, err := imagecache.OpenToRead(s.jobImageCacheFolder, log)
	if err != nil {
		return wanted, false, err
	}
	defer cache.Close()
	wanted = templateContents{RunnerImageDigests: runnerImageDigests, JobDockerDataInStorage: s.jobDockerData}
	wanted.RunnerDockerImages, wanted.JobDockerImages = wantedFromCache(cache, copiesShareData)
	if templateExists && loaded.equals(wanted) {
		return wanted, false, nil
	}
	return wanted, true, prepareCachedImages(cache, s, imagesToLoadFolder, loaded, wanted)
}

func prepareCachedImages(
	cache *imagecache.Cache, s settings, imagesToLoadFolder string, loaded, wanted templateContents,
) error {
	jobDockerFolder := filepath.Join(imagesToLoadFolder, "for-job-docker")
	err := cache.PrepareLoading(
		imagesToLoadFolder, s.runnerImagesFolder, loaded.RunnerDockerImages, wanted.RunnerDockerImages,
	)
	if err == nil {
		err = writeImagesToRemove(imagesToLoadFolder, loaded.RunnerDockerImages, wanted.RunnerDockerImages)
	}
	if err == nil {
		err = cache.PrepareLoading(jobDockerFolder, "", loaded.JobDockerImages, wanted.JobDockerImages)
	}
	if err == nil {
		err = writeImagesToRemove(jobDockerFolder, loaded.JobDockerImages, wanted.JobDockerImages)
	}
	return err
}

func writeImagesToRemove(imagesToLoadFolder string, loaded, wanted []imagecache.Reference) error {
	var imagesToRemove strings.Builder
	for _, reference := range loaded {
		if !slices.Contains(wanted, reference) {
			fmt.Fprintf(&imagesToRemove, "%s %s\n", reference.Name, reference.Digest)
		}
	}
	return os.WriteFile(filepath.Join(imagesToLoadFolder, "images-to-remove"), []byte(imagesToRemove.String()), 0o644)
}

func makeNextTemplateStorage(ctx context.Context, templateStorage, nextTemplateStorage string, startsEmpty bool) error {
	if err := copyonwrite.Remove(ctx, nextTemplateStorage); err != nil {
		return err
	}
	var err error
	if startsEmpty {
		err = copyonwrite.MakeEmpty(ctx, nextTemplateStorage)
	} else {
		err = copyonwrite.Copy(ctx, templateStorage, nextTemplateStorage)
	}
	if err != nil {
		return fmt.Errorf("could not make the next template storage: %w", err)
	}
	return nil
}

func loadImagesInto(
	ctx context.Context, s settings, nextTemplateStorage, imagesToLoadFolder string,
) (jobDockerLoaded bool, err error) {
	if err := runLoader(ctx, s.loaderComposeFile, nextTemplateStorage, imagesToLoadFolder); err != nil {
		return false, err
	}
	jobDockerData := filepath.Join(nextTemplateStorage, s.jobDockerData)
	if err := os.Remove(filepath.Join(jobDockerData, loadFinishedMarkInJobDockerData)); err != nil {
		log.Error("could not load the images for a job's Docker, so it starts without them", "error", err)
		return false, emptyFolder(jobDockerData)
	}
	return true, nil
}

func putTemplateInPlace(ctx context.Context, templateStorage, nextTemplateStorage string, templateExists bool) error {
	if !templateExists {
		if err := os.Rename(nextTemplateStorage, templateStorage); err != nil {
			return fmt.Errorf("could not put the template storage in place: %w", err)
		}
		return nil
	}
	currentTemplateLock, err := folderlock.Open(templateStorage, syscall.LOCK_EX)
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplateStorage)
		return fmt.Errorf("could not lock the template storage: %w", err)
	}
	err = unix.Renameat2(unix.AT_FDCWD, nextTemplateStorage, unix.AT_FDCWD, templateStorage, unix.RENAME_EXCHANGE)
	currentTemplateLock.Close()
	if err != nil {
		copyonwrite.Remove(ctx, nextTemplateStorage)
		return fmt.Errorf("could not put the next template storage in place: %w", err)
	}
	if err := copyonwrite.Remove(ctx, nextTemplateStorage); err != nil {
		log.Error("could not remove the earlier template storage, so it stays until the next refresh", "error", err)
	}
	return nil
}

func saveProjectImages(ctx context.Context, innerDockerServicesFile, runnerImagesFolder, savedFolder string) error {
	output, err := exec.CommandContext(
		ctx, "docker", "compose", "--file", innerDockerServicesFile, "config", "--images",
	).Output()
	if err != nil {
		return fmt.Errorf("could not read which images the template image loader's project runs: %w", err)
	}
	runner, err := imagecache.ReadRunnerImages(runnerImagesFolder)
	if err != nil {
		return err
	}
	images := slices.DeleteFunc(
		slices.Compact(slices.Sorted(slices.Values(strings.Fields(string(output))))),
		func(image string) bool { return runner.Names[image] },
	)
	if err := os.MkdirAll(savedFolder, 0o755); err != nil {
		return err
	}
	save := `set -o pipefail; docker save "$@" | tar --directory "$0" --extract`
	if err := command.RunQuietly(ctx, "sh", append([]string{"-c", save, savedFolder}, images...)...); err != nil {
		return fmt.Errorf("could not save the images of the template image loader's project: %w", err)
	}
	return nil
}

func runLoader(ctx context.Context, composeFile, storage, imagesFolder string) error {
	compose := func(ctx context.Context, arguments ...string) ([]byte, error) {
		command := exec.CommandContext(
			ctx, "docker", append([]string{"compose", "--file", composeFile}, arguments...)...,
		)
		command.Env = append(os.Environ(), "STORAGE_FOLDER="+storage, "IMAGES_FOLDER="+imagesFolder)
		return command.CombinedOutput()
	}
	defer compose(context.WithoutCancel(ctx), "down", "--volumes")
	if output, err := compose(ctx, "up", "--abort-on-container-failure", "--quiet-pull"); err != nil {
		os.Stdout.Write(output)
		return fmt.Errorf("could not load the images into the next template storage: %w", err)
	}
	return nil
}

func emptyFolder(folder string) error {
	entries, err := os.ReadDir(folder)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not empty %s: %w", folder, err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(folder, entry.Name())); err != nil {
			return fmt.Errorf("could not empty %s: %w", folder, err)
		}
	}
	return nil
}
