package main

import (
	"cmp"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

type imageCache struct {
	*imagecache.Cache
	settings         settings
	offers           offers
	readRunnerImages func() (imagecache.RunnerImages, error)
}

func newImageCache(cache *imagecache.Cache, s settings) *imageCache {
	return &imageCache{
		Cache: cache, settings: s, offers: newOffers(s),
		readRunnerImages: sync.OnceValues(func() (imagecache.RunnerImages, error) {
			return imagecache.ReadRunnerImages(s.runnerImagesFolder)
		}),
	}
}

type limits struct {
	maxUnused time.Duration
	maxBytes  int64
}

func (l limits) unusedTooLong(lastUse, now time.Time) bool {
	return now.Sub(lastUse) > l.maxUnused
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

func knownImages(runner imagecache.RunnerImages, held []imagecache.Image) imagecache.KnownImages {
	known := imagecache.KnownImages{IsRunnerImage: runner.Contain}
	for _, image := range held {
		known.Held = append(known.Held, imagecache.HeldImage{
			Name: image.ParsedName, Digest: image.Digest, Layers: image.Layers, LastUsed: image.LastUsed,
		})
	}
	return known
}

func (c *imageCache) withLastUsesOfImagesBuiltOn(images []imagecache.Image) ([]imagecache.Image, error) {
	runner, err := c.readRunnerImages()
	if err != nil {
		return images, err
	}
	lastUses := knownImages(runner, images).LastUsesFromHeldImages()
	taken := slices.Clone(images)
	for index, image := range taken {
		taken[index].LastUsed = latestTime(image.LastUsed, lastUses.Of(image.Digest, image.Layers))
	}
	return taken, nil
}

func (c *imageCache) takeLastUsesOfImagesBuiltOnCachedImages() {
	taken, err := c.withLastUsesOfImagesBuiltOn(c.Images)
	if err != nil {
		log.Error("could not read the runner images, so this time no cached image takes the last use of "+
			"the cached images built on it", "error", err)
		return
	}
	for index, image := range taken {
		if image.LastUsed.After(c.Images[index].LastUsed) {
			log.Info("a cached image took the last use of a cached image built on it", "image", image.Name,
				"last_used", image.LastUsed)
		}
	}
	c.Images = taken
}

func mostRecentlyUsedFirstAndBasesBeforeImagesBuiltOnThem(a, b imagecache.Image) int {
	if order := b.LastUsed.Compare(a.LastUsed); order != 0 {
		return order
	}
	return cmp.Compare(len(a.Layers), len(b.Layers))
}

func keptWithinLimits(
	images []imagecache.Image, l limits, now time.Time, alwaysCounted map[string]int64,
) (kept, dropped []imagecache.Image) {
	for _, image := range images {
		if l.unusedTooLong(image.LastUsed, now) {
			dropped = append(dropped, image)
		} else {
			kept = append(kept, image)
		}
	}
	slices.SortStableFunc(kept, mostRecentlyUsedFirstAndBasesBeforeImagesBuiltOnThem)
	fitting := len(kept)
	for fitting > 0 && !fitsWithin(kept[:fitting], alwaysCounted, l.maxBytes) {
		fitting--
	}
	held := blobsHeldBy(kept[:fitting], alwaysCounted)
	for index := len(kept) - 1; index >= fitting; index-- {
		if !holdsEveryBlobOf(held, kept[index]) {
			dropped = append(dropped, kept[index])
			kept = slices.Delete(kept, index, index+1)
		}
	}
	return kept, dropped
}

func blobsHeldBy(images []imagecache.Image, alwaysCounted map[string]int64) map[string]bool {
	held := map[string]bool{}
	for digest := range alwaysCounted {
		held[digest] = true
	}
	for _, image := range images {
		for _, blob := range image.Blobs {
			held[blob.Digest] = true
		}
	}
	return held
}

func holdsEveryBlobOf(held map[string]bool, image imagecache.Image) bool {
	for _, blob := range image.Blobs {
		if !held[blob.Digest] {
			return false
		}
	}
	return true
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

func (c *imageCache) applyTheRules(everyPartNew bool) error {
	if everyPartNew {
		if err := c.offers.noteOfferWithEveryPartNewOwed(); err != nil {
			return err
		}
	}
	c.takeLastUsesOfImagesBuiltOnCachedImages()
	beforeLimits, now := c.Images, time.Now()
	offersThatStay, err := c.blobsOfOffersThatStay()
	if err != nil {
		return c.dropImagesUnusedTooLongOnly(now, err)
	}
	var dropped []imagecache.Image
	c.Images, dropped = keptWithinLimits(beforeLimits, c.settings.limits, now, offersThatStay)
	if err := c.WriteImageList(); err != nil {
		return err
	}
	if !c.offerAndRemoveUnusedBlobs(everyPartNew) {
		everyOffer, err := c.blobsOfferedBeside(false)
		if err != nil {
			c.logDropped(dropped, now)
			return err
		}
		kept, droppedCountingEveryOffer := keptWithinLimits(beforeLimits, c.settings.limits, now, everyOffer)
		c.Images = kept
		if err := c.WriteImageList(); err != nil {
			c.logDropped(dropped, now)
			return err
		}
		dropped = droppedCountingEveryOffer
		if err := c.removeUnusedBlobs(); err != nil {
			log.Error("could not remove the files that no cached or offered image uses", "error", err)
		}
	}
	c.logDropped(dropped, now)
	return nil
}

func (c *imageCache) dropImagesUnusedTooLongOnly(now time.Time, offersUnreadable error) error {
	log.Error(
		"could not read the offers, so only the cached images unused too long are removed "+
			"and MAX_SIZE and the offer wait until the offers can be read",
		"error", offersUnreadable,
	)
	unusedOnly := limits{maxUnused: c.settings.limits.maxUnused, maxBytes: math.MaxInt64}
	var dropped []imagecache.Image
	c.Images, dropped = keptWithinLimits(c.Images, unusedOnly, now, nil)
	if err := c.WriteImageList(); err != nil {
		return err
	}
	c.logDropped(dropped, now)
	return nil
}

func (c *imageCache) blobsOfOffersThatStay() (map[string]int64, error) {
	if err := c.offers.removeAllButCurrent(); err != nil {
		return nil, err
	}
	return c.blobsOfferedBeside(true)
}

func (c *imageCache) logDropped(dropped []imagecache.Image, now time.Time) {
	for _, image := range dropped {
		reason := "no job used it for longer than the setting UNUSED_DAYS allows"
		if !c.settings.limits.unusedTooLong(image.LastUsed, now) {
			reason = "keeping it would go beyond the setting MAX_SIZE beside more recently used images and the offers that stay"
		}
		log.Info("removed a cached image", "image", image.Name, "last_used", image.LastUsed, "reason", reason)
	}
}

func (c *imageCache) stopCachingForTheRunnerDocker(runner imagecache.RunnerImages) {
	var kept []imagecache.Image
	for _, image := range c.Images {
		if image.Dockers = dockersToCacheFor(runner, image.ParsedName, image.Digest, image.Dockers); len(image.Dockers) > 0 {
			kept = append(kept, image)
		} else {
			log.Info("removed a cached image", "image", image.Name, "reason", "it is a runner image, which every runner gets")
		}
	}
	c.Images = kept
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

func (c *imageCache) blobsOfferedBeside(leaveOutCurrentOffer bool) (map[string]int64, error) {
	return c.offers.blobsLinkedBy(func(offer, current string) bool { return offer != current || !leaveOutCurrentOffer })
}

func (c *imageCache) offerAndRemoveUnusedBlobs(everyPartNew bool) (offerBuiltFromList bool) {
	everyPartNew = everyPartNew || c.offers.owesOfferWithEveryPartNew()
	if everyPartNew || !c.offers.offersExactly(c.offeredImages()) {
		if err := c.offers.rebuild(c, everyPartNew); err != nil {
			log.Error("could not offer the cached images to the persisted runners", "error", err)
		}
	}
	offerBuiltFromList = c.offers.offersExactly(c.offeredImages())
	if err := c.removeUnusedBlobs(); err != nil {
		log.Error("could not remove the files that no cached or offered image uses", "error", err)
	}
	return offerBuiltFromList
}

func (c *imageCache) offeredImages() []imagecache.Image {
	offered := slices.Clone(c.Images)
	slices.SortFunc(offered, func(a, b imagecache.Image) int {
		return imagecache.CompareReferences(a.Reference(), b.Reference())
	})
	return offered
}

func (c *imageCache) usedBlobs() (map[string]bool, error) {
	offered, err := c.blobsOfferedBeside(false)
	if err != nil {
		return nil, err
	}
	return c.usedBlobsBeside(offered), nil
}

func (c *imageCache) usedBlobsBeside(offered map[string]int64) map[string]bool {
	used := map[string]bool{}
	for _, image := range c.Images {
		for _, blob := range image.Blobs {
			used[blob.Digest] = true
		}
	}
	for digest := range offered {
		used[digest] = true
	}
	return used
}

func (c *imageCache) unusedBlobFiles() ([]string, error) {
	offered, err := c.blobsOfferedBeside(false)
	if err != nil {
		return nil, err
	}
	return c.unusedBlobFilesBeside(offered)
}

func (c *imageCache) unusedBlobFilesBeside(offered map[string]int64) ([]string, error) {
	used := c.usedBlobsBeside(offered)
	files, err := os.ReadDir(c.BlobsFolder())
	if err != nil {
		return nil, err
	}
	var unused []string
	for _, file := range files {
		if !used["sha256:"+file.Name()] {
			unused = append(unused, filepath.Join(c.BlobsFolder(), file.Name()))
		}
	}
	return unused, nil
}

func (c *imageCache) removeUnusedBlobs() error {
	unused, err := c.unusedBlobFiles()
	if err != nil {
		return err
	}
	var failures []error
	for _, file := range unused {
		failures = append(failures, os.RemoveAll(file))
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
		downloaded := filepath.Join(incoming, filepath.Base(destination))
		if err := os.Rename(downloaded, destination); err != nil {
			if _, statErr := os.Lstat(downloaded); errors.Is(statErr, os.ErrNotExist) {
				return imageRefusal{"a part of the image is neither downloaded nor held by the cache any more"}
			}
			return err
		}
	}
	return durablefile.SyncFolder(c.BlobsFolder())
}

func (c *imageCache) decide(image imagecache.Image, now time.Time) error {
	l := c.settings.limits
	for _, blob := range image.Blobs {
		if blob.Size < 0 || blob.Size > l.maxBytes {
			return imageRefusal{"the image declares a part larger than the setting MAX_SIZE allows"}
		}
		if info, err := os.Stat(c.BlobFile(blob.Digest)); err == nil && info.Size() != blob.Size {
			return imageRefusal{"the image declares another size for a part the cache holds"}
		}
	}
	if cached, found := c.named(image.Name); found && cached.Digest != image.Digest &&
		!cached.PulledAt.Before(image.PulledAt) {
		return imageRefusal{"the cache holds a newer pull of its name"}
	}
	candidates := slices.DeleteFunc(slices.Clone(c.Images), func(cached imagecache.Image) bool {
		return cached.Name == image.Name
	})
	candidates, _ = c.withLastUsesOfImagesBuiltOn(append(candidates, image))
	if l.unusedTooLong(lastUsedOf(candidates, image.Reference()), now) {
		return imageRefusal{"no job used it for longer than the setting UNUSED_DAYS allows"}
	}
	offersThatStay, err := c.blobsOfOffersThatStay()
	if err != nil {
		return err
	}
	kept, _ := keptWithinLimits(candidates, l, now, offersThatStay)
	if slices.ContainsFunc(kept, func(kept imagecache.Image) bool { return kept.Reference() == image.Reference() }) {
		return nil
	}
	if !fitsWithin([]imagecache.Image{image}, nil, l.maxBytes) {
		return imageRefusal{"the image is larger than the setting MAX_SIZE allows"}
	}
	return imageRefusal{
		"it would go beyond the setting MAX_SIZE beside more recently used images and the offers that stay",
	}
}

func lastUsedOf(images []imagecache.Image, reference imagecache.Reference) time.Time {
	index := slices.IndexFunc(images, func(image imagecache.Image) bool { return image.Reference() == reference })
	return images[index].LastUsed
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
	return c.WriteImageList()
}
