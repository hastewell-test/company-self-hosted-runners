package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

const (
	offersFolderName      = "offers-to-persisted-runners"
	currentOfferLink      = "current"
	offerIDFile           = "offer-id"
	offerBuiltAtFile      = "built-at"
	replaceableFolder     = "replaceable"
	unfinishedOfferSuffix = ".new"
)

type offers struct {
	folder                  string
	slotFoldersParentFolder string
	runnerDockerRecords     recordFiles
}

func newOffers(s settings) offers {
	return offers{
		folder:                  filepath.Join(s.cacheFolder, offersFolderName),
		slotFoldersParentFolder: s.slotFoldersParentFolder,
		runnerDockerRecords:     s.records.runnerDocker,
	}
}

func (o offers) currentID() string {
	id, err := os.Readlink(filepath.Join(o.folder, currentOfferLink))
	if err != nil {
		return ""
	}
	return id
}

func (o offers) offersExactly(images []imagecache.Image) bool {
	id := o.currentID()
	if id == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(o.folder, id, imagecache.ImageLayoutsListFile))
	if err != nil {
		return false
	}
	offered := map[imagecache.Reference]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if fields := strings.Fields(line); len(fields) == 3 {
			offered[imagecache.Reference{Name: fields[1], Digest: fields[0]}] = true
		}
	}
	if len(offered) != len(images) {
		return false
	}
	for _, image := range images {
		if !offered[image.Reference()] {
			return false
		}
	}
	return true
}

func (o offers) offerFolders() []string {
	entries, err := os.ReadDir(o.folder)
	if err != nil {
		return nil
	}
	var folders []string
	for _, entry := range entries {
		if entry.Name() != currentOfferLink && entry.IsDir() {
			folders = append(folders, entry.Name())
		}
	}
	return folders
}

func (o offers) blobsLinkedByEveryOffer() map[string]int64 {
	return o.blobsLinkedBy(func(string) bool { return true })
}

func (o offers) blobsLinkedBy(isCounted func(offer string) bool) map[string]int64 {
	linked := map[string]int64{}
	for _, offer := range o.offerFolders() {
		if !isCounted(offer) {
			continue
		}
		blobs, _ := filepath.Glob(filepath.Join(o.folder, offer, "layouts", "*", "blobs", "sha256", "*"))
		for _, blob := range blobs {
			if info, err := os.Lstat(blob); err == nil {
				linked["sha256:"+filepath.Base(blob)] = info.Size()
			}
		}
	}
	return linked
}

func (o offers) rebuild(cache *imageCache) error {
	if err := os.MkdirAll(o.folder, 0o755); err != nil {
		return err
	}
	builtAt := time.Now()
	id := strconv.FormatInt(builtAt.UnixNano(), 10)
	building := filepath.Join(o.folder, id+unfinishedOfferSuffix)
	if err := os.RemoveAll(building); err != nil {
		return err
	}
	offered := cache.offeredImages()
	if err := o.build(cache, building, id, builtAt, offered); err != nil {
		os.RemoveAll(building)
		return err
	}
	if err := durablefile.Rename(building, filepath.Join(o.folder, id)); err != nil {
		os.RemoveAll(building)
		return err
	}
	if err := o.makeCurrent(id); err != nil {
		os.RemoveAll(filepath.Join(o.folder, id))
		return err
	}
	o.removeAllButCurrent()
	log.Info("offered the cached images to the persisted runners", "offer", id, "images", len(offered))
	return nil
}

func (o offers) build(cache *imageCache, folder, id string, builtAt time.Time, offered []imagecache.Image) error {
	if err := cache.WriteImageLayouts(folder, offered); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(folder, offerIDFile), []byte(id+"\n"), 0o644); err != nil {
		return err
	}
	builtAtLine := strconv.FormatInt(builtAt.Unix(), 10) + "\n"
	if err := os.WriteFile(filepath.Join(folder, offerBuiltAtFile), []byte(builtAtLine), 0o644); err != nil {
		return err
	}
	if err := o.writeReplaceable(filepath.Join(folder, replaceableFolder), offered); err != nil {
		return err
	}
	return syncEverythingIn(folder)
}

func (o offers) writeReplaceable(folder string, offered []imagecache.Image) error {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	if o.slotFoldersParentFolder == "" {
		return nil
	}
	slots, err := runnerfolder.Slots(o.slotFoldersParentFolder)
	if err != nil {
		return fmt.Errorf("could not list the slots: %w", err)
	}
	for _, slot := range slots {
		lines := o.replaceableIn(filepath.Join(o.slotFoldersParentFolder, slot), offered)
		if lines == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(folder, slot), []byte(lines), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (o offers) replaceableIn(slotFolder string, offered []imagecache.Image) string {
	records := readRecordsBeneath(slotFolder, o.runnerDockerRecords)
	given := readGivenImages(slotFolder, imagecache.RunnerDocker)
	var lines strings.Builder
	for _, image := range offered {
		for _, digest := range imagecache.ReplaceableDigests(image, given, records) {
			fmt.Fprintf(&lines, "%s %s\n", digest, image.Name)
		}
	}
	return lines.String()
}

func readGivenImages(runnerFolder, docker string) []imagecache.GivenImage {
	relative := filepath.Join(runnerfolder.ImagesGivenByTheImageCacheFolderName, imagecache.GivenImagesFile(docker))
	file, err := openBeneath(runnerFolder, relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var data []byte
	if err == nil {
		data, err = readAtMost(file, imagecache.LargestRecord)
		file.Close()
	}
	if err != nil {
		log.Warn("could not read the list of given images", "runner_folder", runnerFolder, "list", relative, "error", err)
		return nil
	}
	given, badLines := imagecache.ParseGivenImages(data, time.Now().UTC())
	if badLines > 0 {
		log.Warn("skipped lines that are not well-formed", "runner_folder", runnerFolder, "list", relative, "lines", badLines)
	}
	return given
}

func (o offers) makeCurrent(id string) error {
	link := filepath.Join(o.folder, currentOfferLink)
	if err := os.Remove(link + ".new"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(id, link+".new"); err != nil {
		return err
	}
	return durablefile.Rename(link+".new", link)
}

func (o offers) removeAllButCurrent() {
	current := o.currentID()
	entries, _ := os.ReadDir(o.folder)
	for _, entry := range entries {
		if entry.Name() == currentOfferLink || entry.Name() == current {
			continue
		}
		if err := os.RemoveAll(filepath.Join(o.folder, entry.Name())); err != nil {
			log.Error("could not remove an earlier offer, so it stays until the next offer", "offer", entry.Name(), "error", err)
		}
	}
}

func syncEverythingIn(folder string) error {
	return filepath.WalkDir(folder, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return durablefile.SyncFile(path)
	})
}
