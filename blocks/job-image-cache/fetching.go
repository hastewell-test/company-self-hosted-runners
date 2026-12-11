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
	"company-self-hosted-runners/blocks/go-library/registry"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

const lockWaitWhenStopped = 5 * time.Second

var downloadLimits = registry.DownloadLimits{
	GracePeriod:           5 * time.Minute,
	MinimumBytesPerSecond: 256 << 10,
	StallLimit:            time.Minute,
}

type fetching struct {
	settings   settings
	client     *registry.Client
	lastSource string
}

func newFetching(s settings) *fetching {
	return &fetching{settings: s, client: registry.NewClient(s.localNetwork, &downloadLimits)}
}

func (f *fetching) keepFetching(ctx context.Context, wake <-chan struct{}) {
	for {
		f.client.StartPass()
		for f.fetchNext(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

func (f *fetching) fetchNext(ctx context.Context) bool {
	wanted, found := f.startNext(ctx)
	if !found {
		return false
	}
	err := f.fetch(ctx, wanted)
	stopped := ctx.Err() != nil
	f.finish(ctx, wanted, err, stopped)
	return !stopped
}

func (f *fetching) isSkipped(wanted wantedImage) bool {
	return f.client.Skips(wanted.named)
}

func (f *fetching) startNext(ctx context.Context) (next wantedImage, found bool) {
	err := withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		wanted := readWantedImages(f.settings.cacheFolder)
		listChanged, cacheChanged := wanted.dropNoLongerWanted(cache, time.Now())
		if listChanged {
			if err := wanted.write(); err != nil {
				return err
			}
		}
		if cacheChanged {
			if err := cache.keepWithinLimits(); err != nil {
				return err
			}
		}
		var index int
		var turn string
		if index, turn, found = wanted.next(f.lastSource, f.isSkipped); found {
			f.lastSource = turn
			next = wanted.Images[index]
			return noteImageInProgress(f.settings.cacheFolder, next.reference())
		}
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			log.Error("could not choose the next wanted image", "error", err)
		}
		return wantedImage{}, false
	}
	return next, found
}

func (f *fetching) fetch(ctx context.Context, wanted wantedImage) error {
	named := wanted.named
	var sameContent imagecache.Image
	var hasSameContent bool
	err := withCacheToRead(ctx, f.settings, func(cache *imageCache) {
		sameContent, hasSameContent = cache.withDigest(wanted.Digest)
	})
	if err != nil {
		return err
	}
	var image imagecache.Image
	var described *registry.Image
	served, err := f.client.ServesUnderName(ctx, named, wanted.Digest)
	if err != nil {
		return err
	}
	if hasSameContent {
		image = underAnotherName(sameContent, wanted)
	} else {
		found, err := f.client.Describe(ctx, named, served)
		if err != nil {
			return err
		}
		described, image = &found, cachedImageOf(found, wanted)
	}
	missing, err := f.reserve(ctx, image)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		if described == nil {
			return errors.New("a part of the cached image with the same content was removed meanwhile")
		}
		if err := f.download(ctx, *described, missing); err != nil {
			emptyFolder(incomingFolder(f.settings.cacheFolder))
			return err
		}
	}
	return f.commit(ctx, image)
}

func cachedImageOf(described registry.Image, wanted wantedImage) imagecache.Image {
	image := imagecache.Image{
		Name:      wanted.Name,
		Digest:    described.Root.Digest,
		MediaType: string(described.Root.MediaType),
		Size:      int64(len(described.Root.Data)),
		Layers:    described.DiffIDs,
		PulledAt:  wanted.PulledAt,
		LastUsed:  wanted.LastUse,
		Dockers:   wanted.Dockers,
	}
	for _, document := range described.Documents() {
		image.Blobs = appendBlob(image.Blobs, imagecache.Blob{Digest: document.Digest, Size: int64(len(document.Data))})
	}
	for _, layer := range described.Layers {
		image.Blobs = appendBlob(image.Blobs, imagecache.Blob{Digest: layer.Digest.String(), Size: layer.Size})
	}
	return image
}

func appendBlob(blobs []imagecache.Blob, blob imagecache.Blob) []imagecache.Blob {
	if slices.ContainsFunc(blobs, func(known imagecache.Blob) bool { return known.Digest == blob.Digest }) {
		return blobs
	}
	return append(blobs, blob)
}

func underAnotherName(sameContent imagecache.Image, wanted wantedImage) imagecache.Image {
	image := sameContent
	image.Name = wanted.Name
	image.PulledAt = wanted.PulledAt
	image.LastUsed = wanted.LastUse
	image.Dockers = slices.Clone(wanted.Dockers)
	image.Blobs = slices.Clone(sameContent.Blobs)
	return image
}

func (f *fetching) reserve(ctx context.Context, image imagecache.Image) (missing []imagecache.Blob, err error) {
	err = withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		if err := cache.decide(image, time.Now()); err != nil {
			return err
		}
		for _, blob := range image.Blobs {
			if _, err := os.Stat(cache.BlobFile(blob.Digest)); err != nil {
				missing = append(missing, blob)
			}
		}
		return nil
	})
	return missing, err
}

func (f *fetching) download(ctx context.Context, described registry.Image, missing []imagecache.Blob) error {
	incoming := incomingFolder(f.settings.cacheFolder)
	if err := emptyFolder(incoming); err != nil {
		return err
	}
	isMissing := map[string]bool{}
	for _, blob := range missing {
		isMissing[blob.Digest] = true
	}
	for _, document := range described.Documents() {
		if isMissing[document.Digest] {
			if err := durablefile.Write(incomingFile(incoming, document.Digest), document.Data); err != nil {
				return err
			}
		}
	}
	var missingLayers []v1.Descriptor
	for _, layer := range described.Layers {
		if isMissing[layer.Digest.String()] {
			missingLayers = append(missingLayers, layer)
		}
	}
	err := f.client.DownloadLayers(ctx, described.Name, missingLayers, func(layer v1.Descriptor) string {
		return incomingFile(incoming, layer.Digest.String())
	})
	if err != nil {
		return err
	}
	return durablefile.SyncFolder(incoming)
}

func incomingFile(incoming, digest string) string {
	return filepath.Join(incoming, filepath.Base(digest[len("sha256:"):]))
}

func (f *fetching) commit(ctx context.Context, image imagecache.Image) error {
	return withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		defer emptyFolder(incomingFolder(f.settings.cacheFolder))
		if err := cache.decide(image, time.Now()); err != nil {
			return err
		}
		if err := cache.moveInDownloaded(image); err != nil {
			return err
		}
		cache.addImage(image)
		return cache.keepWithinLimits()
	})
}

func (f *fetching) finish(ctx context.Context, wanted wantedImage, fetchErr error, stopped bool) {
	if stopped {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), lockWaitWhenStopped)
		defer cancel()
	}
	err := withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		list := readWantedImages(f.settings.cacheFolder)
		index := list.indexOf(wanted.reference())
		switch {
		case index < 0:
		case stopped && list.Images[index].TimesStopped+1 < attemptsPerWantedImage:
			list.Images[index].TimesStopped++
			log.Info("stopped caching an image, so it is tried once more", "image", wanted.Name)
		case stopped:
			list.Images = slices.Delete(list.Images, index, index+1)
			log.Info(
				"did not cache a pulled image, because the cache was stopped while caching it twice", "image", wanted.Name,
			)
		default:
			list.Images = slices.Delete(list.Images, index, index+1)
			if fetchErr != nil {
				log.Info(
					"did not cache a pulled image",
					"image", wanted.Name, "digest", wanted.Digest, "reason", fetchErr.Error(),
				)
			}
		}
		if index >= 0 {
			if err := list.write(); err != nil {
				return err
			}
		}
		return forgetImageInProgress(f.settings.cacheFolder)
	})
	if err != nil {
		log.Error("could not note the end of caching an image", "image", wanted.Name, "error", err)
	}
}

func emptyFolder(folder string) error {
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	return os.MkdirAll(folder, 0o755)
}
