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
	"company-self-hosted-runners/blocks/go-library/retrywait"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

const lockWaitWhenStopped = 5 * time.Second

var downloadLimits = registry.DownloadLimits{
	GracePeriod:           5 * time.Minute,
	MinimumBytesPerSecond: 256 << 10,
	StallLimit:            time.Minute,
}

type fetching struct {
	settings      settings
	client        *registry.Client
	lastSource    string
	registryWaits map[string]*retrywait.Growing
	cacheChange   *retrywait.Growing
}

func newFetching(s settings) *fetching {
	return &fetching{
		settings:      s,
		client:        registry.NewClient(s.localNetwork, &downloadLimits),
		registryWaits: map[string]*retrywait.Growing{},
		cacheChange:   retrywait.NewGrowing(firstRetryWait, longestRetryWait),
	}
}

func (f *fetching) keepFetching(ctx context.Context, wake <-chan struct{}) {
	for ctx.Err() == nil {
		if !f.cacheChange.HoldsBack(time.Now()) {
			f.fetchWhatIsDue(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-f.untilNextDue():
		}
	}
}

func (f *fetching) untilNextDue() <-chan time.Time {
	var dueAt time.Time
	for _, wait := range f.registryWaits {
		if dueAt.IsZero() || wait.DueAt().Before(dueAt) {
			dueAt = wait.DueAt()
		}
	}
	if f.cacheChange.FollowsFailure() {
		dueAt = f.cacheChange.DueAt()
	}
	if dueAt.IsZero() {
		return nil
	}
	return time.After(time.Until(dueAt))
}

func (f *fetching) fetchWhatIsDue(ctx context.Context) {
	for ctx.Err() == nil {
		wanted, found, err := f.startNext(ctx)
		switch {
		case err != nil:
			f.holdBack(ctx, err, "could not choose the next wanted image")
			return
		case !found:
			f.cacheChange.Reset()
			return
		case !f.fetchAndFinish(ctx, wanted):
			return
		}
	}
}

func (f *fetching) holdBack(ctx context.Context, err error, failure string, attributes ...any) {
	if ctx.Err() != nil {
		return
	}
	f.cacheChange.Grow(time.Now())
	log.Error(failure+", so fetching the wanted images is tried again later",
		append(attributes, "tried_again_in", f.cacheChange.Wait(), "error", err)...)
}

func (f *fetching) registryHoldsBack(named reference.Named, now time.Time) bool {
	wait, found := f.registryWaits[reference.Domain(named)]
	return found && wait.HoldsBack(now)
}

func (f *fetching) startNext(ctx context.Context) (next wantedImage, found bool, err error) {
	err = withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		wanted := readWantedImages(f.settings.cacheFolder)
		listChanged, cacheChanged := wanted.dropNoLongerWanted(cache, time.Now())
		if listChanged {
			if err := wanted.write(); err != nil {
				return err
			}
		}
		if cacheChanged {
			if err := cache.applyTheRules(false); err != nil {
				return err
			}
		}
		f.forgetRegistriesWithoutWantedImages(wanted.Images)
		now := time.Now()
		isHeldBack := func(image wantedImage) bool { return f.registryHoldsBack(image.named, now) }
		var index int
		var turn string
		if index, turn, found = wanted.next(f.lastSource, isHeldBack); found {
			f.lastSource = turn
			next = wanted.Images[index]
			return noteImageInProgress(f.settings.cacheFolder, next.reference())
		}
		return nil
	})
	return next, found && err == nil, err
}

func (f *fetching) forgetRegistriesWithoutWantedImages(images []wantedImage) {
	for domain := range f.registryWaits {
		if !slices.ContainsFunc(images, func(image wantedImage) bool { return reference.Domain(image.named) == domain }) {
			delete(f.registryWaits, domain)
		}
	}
}

func (f *fetching) fetchAndFinish(ctx context.Context, wanted wantedImage) (goOn bool) {
	fetchErr := f.fetch(ctx, wanted)
	outcome := outcomeOf(fetchErr, ctx.Err() != nil)
	err := f.finish(ctx, wanted, outcome, fetchErr)
	if outcome == fetchStopped {
		if err != nil {
			log.Error("could not note the end of caching an image", "image", wanted.Name, "error", err)
		}
		return false
	}
	if outcome == registryProblem {
		f.holdBackRegistry(wanted, fetchErr)
	} else {
		delete(f.registryWaits, reference.Domain(wanted.named))
	}
	switch {
	case outcome == cacheFailed:
		f.holdBack(ctx, errors.Join(fetchErr, err), "could not cache a pulled image",
			"image", wanted.Name, "digest", wanted.Digest)
		return false
	case err != nil:
		f.holdBack(ctx, err, "could not note the end of caching an image", "image", wanted.Name)
		return false
	}
	return true
}

func (f *fetching) holdBackRegistry(wanted wantedImage, err error) {
	domain := reference.Domain(wanted.named)
	wait, found := f.registryWaits[domain]
	if !found {
		wait = retrywait.NewGrowing(firstRetryWait, longestRetryWait)
		f.registryWaits[domain] = wait
	}
	wait.Grow(time.Now())
	log.Info("could not cache a pulled image yet, because of a problem with its registry, "+
		"so the image stays wanted and the registry is asked again later",
		"image", wanted.Name, "digest", wanted.Digest, "registry", domain,
		"tried_again_in", wait.Wait(), "error", err)
}

type fetchOutcome int

const (
	imageCached fetchOutcome = iota
	answeredAboutTheImage
	registryProblem
	cacheFailed
	fetchStopped
)

func outcomeOf(fetchErr error, stopped bool) fetchOutcome {
	switch {
	case stopped:
		return fetchStopped
	case fetchErr == nil:
		return imageCached
	case registry.IsRegistryProblem(fetchErr):
		return registryProblem
	case errors.As(fetchErr, new(cacheFailure)):
		return cacheFailed
	}
	return answeredAboutTheImage
}

type imageRefusal struct {
	reason string
}

func (r imageRefusal) Error() string {
	return r.reason
}

type cacheFailure struct {
	err error
}

func (c cacheFailure) Error() string {
	return c.err.Error()
}

func (c cacheFailure) Unwrap() error {
	return c.err
}

func asCacheFailure(err error) error {
	if err == nil || errors.As(err, new(imageRefusal)) {
		return err
	}
	return cacheFailure{err}
}

func (f *fetching) fetch(ctx context.Context, wanted wantedImage) error {
	named := wanted.named
	served, err := f.client.ServesUnderName(ctx, named, wanted.Digest)
	if err != nil {
		return err
	}
	var sameContent imagecache.Image
	var hasSameContent bool
	err = withCacheToRead(ctx, f.settings, func(cache *imageCache) {
		sameContent, hasSameContent = cache.withDigest(wanted.Digest)
	})
	if err != nil {
		return cacheFailure{err}
	}
	var image imagecache.Image
	var described *registry.Image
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
			return imageRefusal{"a part of the cached image with the same content was removed meanwhile"}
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
		Name:       wanted.Name,
		Digest:     described.Root.Digest,
		MediaType:  string(described.Root.MediaType),
		Size:       int64(len(described.Root.Data)),
		Layers:     described.DiffIDs,
		PulledAt:   wanted.PulledAt,
		LastUsed:   wanted.LastUse,
		Dockers:    wanted.Dockers,
		ParsedName: wanted.named,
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
	image.ParsedName = wanted.named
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
		used, err := cache.usedBlobs()
		if err != nil {
			return err
		}
		for _, blob := range image.Blobs {
			if _, err := os.Stat(cache.BlobFile(blob.Digest)); err != nil || !used[blob.Digest] {
				missing = append(missing, blob)
			}
		}
		return nil
	})
	return missing, asCacheFailure(err)
}

func (f *fetching) download(ctx context.Context, described registry.Image, missing []imagecache.Blob) error {
	incoming := incomingFolder(f.settings.cacheFolder)
	if err := emptyFolder(incoming); err != nil {
		return cacheFailure{err}
	}
	isMissing := map[string]bool{}
	for _, blob := range missing {
		isMissing[blob.Digest] = true
	}
	for _, document := range described.Documents() {
		if isMissing[document.Digest] {
			if err := durablefile.Write(incomingFile(incoming, document.Digest), document.Data); err != nil {
				return cacheFailure{err}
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
	if errors.Is(err, registry.ErrSavingDownload) {
		return cacheFailure{err}
	}
	if err != nil {
		return err
	}
	if err := durablefile.SyncFolder(incoming); err != nil {
		return cacheFailure{err}
	}
	return nil
}

func incomingFile(incoming, digest string) string {
	return filepath.Join(incoming, filepath.Base(digest[len("sha256:"):]))
}

func (f *fetching) commit(ctx context.Context, image imagecache.Image) error {
	return asCacheFailure(withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		defer emptyFolder(incomingFolder(f.settings.cacheFolder))
		if err := cache.decide(image, time.Now()); err != nil {
			return err
		}
		if err := cache.moveInDownloaded(image); err != nil {
			return err
		}
		cache.addImage(image)
		return cache.applyTheRules(false)
	}))
}

func (f *fetching) finish(ctx context.Context, wanted wantedImage, outcome fetchOutcome, fetchErr error) error {
	if outcome == fetchStopped {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), lockWaitWhenStopped)
		defer cancel()
	}
	return withChangedCache(ctx, f.settings, func(cache *imageCache) error {
		list := readWantedImages(f.settings.cacheFolder)
		index := list.indexOf(wanted.reference())
		listChanged := index >= 0
		switch {
		case index < 0 || outcome == cacheFailed:
			listChanged = false
		case outcome == registryProblem:
			list.Images[index].RegistryProblemAt = time.Now()
		case outcome == fetchStopped && list.Images[index].TimesStopped+1 < attemptsPerWantedImage:
			list.Images[index].TimesStopped++
			log.Info("stopped caching an image, so it is tried once more", "image", wanted.Name)
		case outcome == fetchStopped:
			list.Images = slices.Delete(list.Images, index, index+1)
			log.Info(
				"did not cache a pulled image, because the cache was stopped while caching it twice", "image", wanted.Name,
			)
		default:
			list.Images = slices.Delete(list.Images, index, index+1)
			if outcome == answeredAboutTheImage {
				log.Info(
					"did not cache a pulled image",
					"image", wanted.Name, "digest", wanted.Digest, "reason", fetchErr.Error(),
				)
			}
		}
		if listChanged {
			if err := list.write(); err != nil {
				return err
			}
		}
		return forgetImageInProgress(f.settings.cacheFolder)
	})
}

func emptyFolder(folder string) error {
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	return os.MkdirAll(folder, 0o755)
}
