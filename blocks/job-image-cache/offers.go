package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

const (
	offersFolderName      = "offers-to-persisted-runners"
	unfinishedOfferSuffix = ".new"
)

type offers struct {
	folder string
}

func newOffers(s settings) offers {
	return offers{folder: filepath.Join(s.cacheFolder, offersFolderName)}
}

func (o offers) currentID() string {
	id, err := os.Readlink(filepath.Join(o.folder, imagecache.CurrentOfferLink))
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
	offer, err := imagecache.ReadOffer(filepath.Join(o.folder, id))
	if err != nil {
		return false
	}
	offered := map[imagecache.Reference]bool{}
	for _, image := range offer.Images {
		offered[image.Reference()] = true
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
		if entry.Name() != imagecache.CurrentOfferLink && entry.IsDir() {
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
	if err := durablefile.MakeFolder(o.folder); err != nil {
		return err
	}
	id := strconv.FormatInt(time.Now().UnixNano(), 10)
	building := filepath.Join(o.folder, id+unfinishedOfferSuffix)
	if err := os.RemoveAll(building); err != nil {
		return err
	}
	offered := cache.offeredImages()
	if err := o.build(cache, building, id, offered); err != nil {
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

func (o offers) build(cache *imageCache, folder, id string, offered []imagecache.Image) error {
	laidOut, err := cache.WriteImageLayouts(folder, offered)
	if err != nil {
		return err
	}
	if err := imagecache.WriteOffer(folder, imagecache.OfferOf(id, laidOut)); err != nil {
		return err
	}
	return durablefile.SyncEverythingIn(folder)
}

func (o offers) makeCurrent(id string) error {
	link := filepath.Join(o.folder, imagecache.CurrentOfferLink)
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
		if entry.Name() == imagecache.CurrentOfferLink || entry.Name() == current {
			continue
		}
		if err := os.RemoveAll(filepath.Join(o.folder, entry.Name())); err != nil {
			log.Error("could not remove an earlier offer, so it stays until the next offer", "offer", entry.Name(), "error", err)
		}
	}
}
