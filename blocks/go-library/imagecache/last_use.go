package imagecache

import (
	"slices"
	"time"

	"github.com/distribution/reference"
)

type KnownImages struct {
	IsRunnerImage func(name reference.Named, digest string) bool
	CachedLayers  func(digest string) (layers []string, isCached bool)
}

func (r Records) LastUse(digest string, layers []string, known KnownImages) time.Time {
	var lastUse time.Time
	use := func(at time.Time) {
		if at.After(lastUse) {
			lastUse = at
		}
	}
	for _, pull := range r.Pulled {
		if pull.Digest == digest {
			use(pull.Time)
		}
	}
	for _, creation := range r.Creations {
		if creation.Digest == digest {
			use(creation.Time)
		}
	}
	if len(layers) == 0 {
		return lastUse
	}
	named := r.namedImages()
	isOther := func(otherDigest string) bool {
		return otherDigest != digest && !r.isRunnerImage(otherDigest, named, known)
	}
	for _, creation := range r.Creations {
		if built, found := layersOf(creation.Digest, named, known); found && isOther(creation.Digest) &&
			isBuiltOn(built, layers) {
			use(creation.Time)
		}
	}
	for _, image := range named {
		if _, isCached := known.CachedLayers(image.Digest); !isCached && isOther(image.Digest) &&
			isBuiltOn(image.Layers, layers) {
			use(image.Time)
		}
	}
	return lastUse
}

func (r Records) namedImages() []RecordedImage {
	return slices.Concat(r.Made, r.Pulled)
}

func (r Records) isRunnerImage(digest string, named []RecordedImage, known KnownImages) bool {
	return known.IsRunnerImage(nil, digest) || slices.ContainsFunc(named, func(image RecordedImage) bool {
		return image.Digest == digest && image.Name != nil && known.IsRunnerImage(image.Name, digest)
	})
}

func layersOf(digest string, named []RecordedImage, known KnownImages) ([]string, bool) {
	for _, image := range named {
		if image.Digest == digest && len(image.Layers) > 0 {
			return image.Layers, true
		}
	}
	layers, isCached := known.CachedLayers(digest)
	return layers, isCached && len(layers) > 0
}

func isBuiltOn(builtLayers, baseLayers []string) bool {
	return len(baseLayers) > 0 && len(builtLayers) > len(baseLayers) &&
		slices.Equal(builtLayers[:len(baseLayers)], baseLayers)
}
