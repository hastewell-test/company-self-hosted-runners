package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

type imageCache struct {
	*imagecache.Cache
	settings           settings
	offers             offers
	offerBuiltFromList bool
}

func newImageCache(cache *imagecache.Cache, s settings) *imageCache {
	c := &imageCache{Cache: cache, settings: s, offers: newOffers(s)}
	c.offerBuiltFromList = c.offers.offersExactly(c.offeredImages())
	return c
}

type limits struct {
	maxUnused time.Duration
	maxBytes  int64
}

func withChangedCache(ctx context.Context, s settings, change func(*imageCache) error) error {
	cache, err := imagecache.OpenToChange(ctx, s.cacheFolder, log)
	if err != nil {
		return err
	}
	defer cache.Close()
	return change(newImageCache(cache, s))
}

func withCacheToRead(ctx context.Context, s settings, read func(*imageCache)) error {
	cache, err := imagecache.OpenToRead(ctx, s.cacheFolder, log)
	if err != nil {
		return err
	}
	defer cache.Close()
	read(newImageCache(cache, s))
	return nil
}

func incomingFolder(cacheFolder string) string {
	return filepath.Join(cacheFolder, "incoming")
}

func (c *imageCache) indexOf(reference imagecache.Reference) int {
	return slices.IndexFunc(c.Images, func(image imagecache.Image) bool { return image.Reference() == reference })
}

func (c *imageCache) named(name string) (imagecache.Image, bool) {
	for _, image := range c.Images {
		if image.Name == name {
			return image, true
		}
	}
	return imagecache.Image{}, false
}

func (c *imageCache) withDigest(digest string) (imagecache.Image, bool) {
	for _, image := range c.Images {
		if image.Digest == digest {
			return image, true
		}
	}
	return imagecache.Image{}, false
}

func (c *imageCache) knownImages(runner imagecache.RunnerImages) imagecache.KnownImages {
	layersPerDigest := c.layersPerDigest()
	return imagecache.KnownImages{
		IsRunnerImage: runner.Contain,
		CachedLayers: func(digest string) ([]string, bool) {
			layers, found := layersPerDigest[digest]
			return layers, found
		},
	}
}

func (c *imageCache) layersPerDigest() map[string][]string {
	layers := map[string][]string{}
	for _, image := range c.Images {
		if _, found := layers[image.Digest]; !found {
			layers[image.Digest] = image.Layers
		}
	}
	return layers
}

func keptWithinLimits(
	images []imagecache.Image, l limits, now time.Time, alwaysCounted map[string]int64,
) (kept, dropped []imagecache.Image) {
	for _, image := range images {
		if now.Sub(image.LastUsed) > l.maxUnused {
			dropped = append(dropped, image)
		} else {
			kept = append(kept, image)
		}
	}
	slices.SortStableFunc(kept, func(a, b imagecache.Image) int { return b.LastUsed.Compare(a.LastUsed) })
	for len(kept) > 0 && !fitsWithin(kept, alwaysCounted, l.maxBytes) {
		dropped = append(dropped, kept[len(kept)-1])
		kept = kept[:len(kept)-1]
	}
	return kept, dropped
}

func fitsWithin(images []imagecache.Image, alwaysCounted map[string]int64, maxBytes int64) bool {
	counted := map[string]bool{}
	var total int64
	add := func(digest string, size int64) bool {
		if counted[digest] {
			return true
		}
		counted[digest] = true
		if size < 0 || size > maxBytes-total {
			return false
		}
		total += size
		return true
	}
	for digest, size := range alwaysCounted {
		if !add(digest, size) {
			return false
		}
	}
	for _, image := range images {
		for _, blob := range image.Blobs {
			if !add(blob.Digest, blob.Size) {
				return false
			}
		}
	}
	return true
}

func (c *imageCache) keepWithinLimits() error {
	c.dropBeyondLimits(c.offerBuiltFromList)
	if err := c.WriteImageList(); err != nil {
		return err
	}
	c.offerAndRemoveUnusedBlobs(false)
	if c.offerBuiltFromList || !c.dropBeyondLimits(c.offerBuiltFromList) {
		return nil
	}
	if err := c.WriteImageList(); err != nil {
		return err
	}
	if err := c.removeUnusedBlobs(); err != nil {
		log.Error("could not remove the files that no cached or offered image uses", "error", err)
	}
	return nil
}

func (c *imageCache) keepWithinLimitsBeforeNewOffer() error {
	c.dropBeyondLimits(true)
	return c.WriteImageList()
}

func (c *imageCache) dropBeyondLimits(leaveOutCurrentOffer bool) (droppedAny bool) {
	kept, dropped := keptWithinLimits(
		c.Images, c.settings.limits, time.Now(), c.blobsOfferedBeside(leaveOutCurrentOffer),
	)
	for _, image := range dropped {
		reason := "no job used it for longer than the setting UNUSED_DAYS allows"
		if time.Since(image.LastUsed) <= c.settings.limits.maxUnused {
			reason = "it was the least recently used one beyond the setting MAX_SIZE"
		}
		log.Info("removed a cached image", "image", image.Name, "last_used", image.LastUsed, "reason", reason)
	}
	c.Images = kept
	return len(dropped) > 0
}

func (c *imageCache) stopCachingRunnerImagesForTheRunnerDocker() error {
	runner, err := imagecache.ReadRunnerImages(c.settings.runnerImagesFolder)
	if err != nil {
		log.Error("could not check whether a cached image became a runner image, so all stay cached", "error", err)
		return nil
	}
	if err := c.stopCachingForTheRunnerDocker(runner); err != nil {
		return err
	}
	return stopWantingForTheRunnerDocker(readWantedImages(c.Folder), runner)
}

func (c *imageCache) stopCachingForTheRunnerDocker(runner imagecache.RunnerImages) error {
	changed := false
	var kept []imagecache.Image
	for _, image := range c.Images {
		named, err := imagecache.ParseImageName(image.Name)
		if err != nil {
			kept = append(kept, image)
			continue
		}
		dockers := dockersToCacheFor(runner, named, image.Digest, image.Dockers)
		changed = changed || len(dockers) != len(image.Dockers)
		if image.Dockers = dockers; len(dockers) > 0 {
			kept = append(kept, image)
		} else {
			log.Info("removed a cached image", "image", image.Name, "reason", "it is a runner image, which every runner gets")
		}
	}
	if !changed {
		return nil
	}
	c.Images = kept
	return c.WriteImageList()
}

func stopWantingForTheRunnerDocker(wanted *wantedImages, runner imagecache.RunnerImages) error {
	changed := false
	var stillWanted []wantedImage
	for _, image := range wanted.Images {
		dockers := dockersToCacheFor(runner, image.named, image.Digest, image.Dockers)
		changed = changed || len(dockers) != len(image.Dockers)
		if image.Dockers = dockers; len(dockers) > 0 {
			stillWanted = append(stillWanted, image)
		}
	}
	if !changed {
		return nil
	}
	wanted.Images = stillWanted
	return wanted.write()
}

func (c *imageCache) blobsOfferedBeside(leaveOutCurrentOffer bool) map[string]int64 {
	current := c.offers.currentID()
	return c.offers.blobsLinkedBy(func(offer string) bool { return offer != current || !leaveOutCurrentOffer })
}

func (c *imageCache) offerAndRemoveUnusedBlobs(alwaysRebuildOffer bool) {
	if alwaysRebuildOffer || !c.offers.offersExactly(c.offeredImages()) {
		if err := c.offers.rebuild(c); err != nil {
			log.Error("could not offer the cached images to the persisted runners", "error", err)
		}
	}
	c.offerBuiltFromList = c.offers.offersExactly(c.offeredImages())
	if err := c.removeUnusedBlobs(); err != nil {
		log.Error("could not remove the files that no cached or offered image uses", "error", err)
	}
}

func (c *imageCache) offeredImages() []imagecache.Image {
	var offered []imagecache.Image
	for _, image := range c.Images {
		if image.IsFor(imagecache.RunnerDocker) {
			offered = append(offered, image)
		}
	}
	slices.SortFunc(offered, func(a, b imagecache.Image) int {
		return imagecache.CompareReferences(a.Reference(), b.Reference())
	})
	return offered
}

func (c *imageCache) usedBlobs() map[string]bool {
	used := map[string]bool{}
	for _, image := range c.Images {
		for _, blob := range image.Blobs {
			used[blob.Digest] = true
		}
	}
	for digest := range c.offers.blobsLinkedByEveryOffer() {
		used[digest] = true
	}
	return used
}

func (c *imageCache) removeUnusedBlobs() error {
	used := c.usedBlobs()
	files, err := os.ReadDir(c.BlobsFolder())
	if err != nil {
		return err
	}
	var failures []error
	for _, file := range files {
		if !used["sha256:"+file.Name()] {
			failures = append(failures, os.RemoveAll(filepath.Join(c.BlobsFolder(), file.Name())))
		}
	}
	return errors.Join(failures...)
}

func (c *imageCache) moveInDownloaded(image imagecache.Image) error {
	incoming := incomingFolder(c.Folder)
	for _, blob := range image.Blobs {
		destination := c.BlobFile(blob.Digest)
		if _, err := os.Stat(destination); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(incoming, filepath.Base(destination)), destination); err != nil {
			return errors.New("a part of the image is neither downloaded nor held by the cache any more")
		}
	}
	return durablefile.SyncFolder(c.BlobsFolder())
}

func (c *imageCache) decide(image imagecache.Image, now time.Time) error {
	l := c.settings.limits
	for _, blob := range image.Blobs {
		if blob.Size < 0 || blob.Size > l.maxBytes {
			return errors.New("the image declares a part larger than the setting MAX_SIZE allows")
		}
		if info, err := os.Stat(c.BlobFile(blob.Digest)); err == nil && info.Size() != blob.Size {
			return errors.New("the image declares another size for a part the cache holds")
		}
	}
	if cached, found := c.named(image.Name); found && cached.Digest != image.Digest &&
		!cached.PulledAt.Before(image.PulledAt) {
		return errors.New("the cache holds a newer pull of its name")
	}
	if now.Sub(image.LastUsed) > l.maxUnused {
		return errors.New("no job used it for longer than the setting UNUSED_DAYS allows")
	}
	candidates := slices.DeleteFunc(slices.Clone(c.Images), func(cached imagecache.Image) bool {
		return cached.Name == image.Name
	})
	kept, _ := keptWithinLimits(append(candidates, image), l, now, c.blobsOfferedBeside(c.offerBuiltFromList))
	if slices.ContainsFunc(kept, func(kept imagecache.Image) bool { return kept.Reference() == image.Reference() }) {
		return nil
	}
	if !fitsWithin([]imagecache.Image{image}, nil, l.maxBytes) {
		return errors.New("the image is larger than the setting MAX_SIZE allows")
	}
	return errors.New("it would be the least recently used image beyond the setting MAX_SIZE")
}

func (c *imageCache) addImage(image imagecache.Image) {
	for _, cached := range c.Images {
		if cached.Name == image.Name {
			image.Dockers = union(image.Dockers, cached.Dockers)
		}
	}
	c.Images = slices.DeleteFunc(c.Images, func(cached imagecache.Image) bool { return cached.Name == image.Name })
	c.Images = append(c.Images, image)
	log.Info("cached a pulled image", "image", image.Name, "digest", image.Digest, "dockers", image.Dockers)
}

func (c *imageCache) recoverAfterStop() error {
	if err := emptyFolder(incomingFolder(c.Folder)); err != nil {
		return err
	}
	newRecordQueue(c.Folder).removeLeftovers()
	if err := readWantedImages(c.Folder).dropImageLeftInProgress(c.Folder); err != nil {
		return err
	}
	c.offers.removeAllButCurrent()
	return c.WriteImageList()
}
