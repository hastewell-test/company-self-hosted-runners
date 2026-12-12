package imagecache

import (
	"maps"
	"slices"
	"time"

	"github.com/distribution/reference"
)

type KnownImages struct {
	IsRunnerImage func(name reference.Named, digest string) bool
	CachedLayers  func(digest string) (layers []string, isCached bool)
}

type LastUses struct {
	directUses latestUsePerDigest
	builtOn    layerChains
}

func (r Records) LastUses(known KnownImages) LastUses {
	latestCreations := r.latestCreations()
	return LastUses{
		directUses: r.directUses(latestCreations),
		builtOn:    r.layerChainsOfBuiltImages(latestCreations, known),
	}
}

func (u LastUses) Of(digest string, layers []string) time.Time {
	lastUse := u.directUses[digest]
	if len(layers) == 0 {
		return lastUse
	}
	if builtOnUse := u.builtOn.latestUseBuiltOn(layers, digest); builtOnUse.After(lastUse) {
		return builtOnUse
	}
	return lastUse
}

func (r Records) namedImages() []RecordedImage {
	return slices.Concat(r.Made, r.Pulled)
}

func (r Records) latestCreations() latestUsePerDigest {
	creations := latestUsePerDigest{}
	for _, creation := range r.Creations {
		creations.keepLatest(creation.Digest, creation.Time)
	}
	return creations
}

func (r Records) directUses(latestCreations latestUsePerDigest) latestUsePerDigest {
	uses := maps.Clone(latestCreations)
	for _, pull := range r.Pulled {
		uses.keepLatest(pull.Digest, pull.Time)
	}
	return uses
}

func (r Records) layerChainsOfBuiltImages(latestCreations latestUsePerDigest, known KnownImages) layerChains {
	named := r.namedImages()
	isRunnerImage := runnerImageTest(named, known)
	firstLayers := firstRecordedLayers(named)
	chains := newLayerChains()
	for digest, at := range latestCreations {
		if isRunnerImage(digest) {
			continue
		}
		layers, recorded := firstLayers[digest]
		if !recorded {
			layers = layersIfCached(digest, known)
		}
		chains.addBuiltImage(layers, digestUse{digest: digest, at: at})
	}
	for _, image := range named {
		if isRunnerImage(image.Digest) {
			continue
		}
		if _, isCached := known.CachedLayers(image.Digest); !isCached {
			chains.addBuiltImage(image.Layers, digestUse{digest: image.Digest, at: image.Time})
		}
	}
	return chains
}

func runnerImageTest(named []RecordedImage, known KnownImages) func(digest string) bool {
	namedAsRunnerImage := map[string]bool{}
	for _, image := range named {
		if image.Name != nil && known.IsRunnerImage(image.Name, image.Digest) {
			namedAsRunnerImage[image.Digest] = true
		}
	}
	return func(digest string) bool {
		return namedAsRunnerImage[digest] || known.IsRunnerImage(nil, digest)
	}
}

func firstRecordedLayers(named []RecordedImage) map[string][]string {
	first := map[string][]string{}
	for _, image := range named {
		if _, found := first[image.Digest]; !found && len(image.Layers) > 0 {
			first[image.Digest] = image.Layers
		}
	}
	return first
}

func layersIfCached(digest string, known KnownImages) []string {
	if layers, isCached := known.CachedLayers(digest); isCached {
		return layers
	}
	return nil
}

type latestUsePerDigest map[string]time.Time

func (u latestUsePerDigest) keepLatest(digest string, at time.Time) {
	if at.After(u[digest]) {
		u[digest] = at
	}
}

type layerChains struct {
	extensions  map[chainExtension]int
	builtOnUses []latestTwoUses
}

type chainExtension struct {
	chain int
	layer string
}

const emptyChain = 0

func newLayerChains() layerChains {
	return layerChains{extensions: map[chainExtension]int{}, builtOnUses: []latestTwoUses{{}}}
}

func (c *layerChains) addBuiltImage(layers []string, use digestUse) {
	chain := emptyChain
	for _, layer := range layers[:max(len(layers)-1, 0)] {
		chain = c.extendedOrAdded(chain, layer)
		c.builtOnUses[chain].add(use)
	}
}

func (c *layerChains) extendedOrAdded(chain int, layer string) int {
	extension := chainExtension{chain: chain, layer: layer}
	if extended, found := c.extensions[extension]; found {
		return extended
	}
	c.builtOnUses = append(c.builtOnUses, latestTwoUses{})
	c.extensions[extension] = len(c.builtOnUses) - 1
	return len(c.builtOnUses) - 1
}

func (c layerChains) latestUseBuiltOn(layers []string, digest string) time.Time {
	chain := emptyChain
	for _, layer := range layers {
		extended, found := c.extensions[chainExtension{chain: chain, layer: layer}]
		if !found {
			return time.Time{}
		}
		chain = extended
	}
	return c.builtOnUses[chain].ofOtherDigestThan(digest)
}

type latestTwoUses struct {
	latest, latestOfOtherDigest digestUse
}

type digestUse struct {
	digest string
	at     time.Time
}

func (l *latestTwoUses) add(use digestUse) {
	switch {
	case use.digest == l.latest.digest:
		if use.at.After(l.latest.at) {
			l.latest.at = use.at
		}
	case use.at.After(l.latest.at):
		l.latestOfOtherDigest, l.latest = l.latest, use
	case use.at.After(l.latestOfOtherDigest.at):
		l.latestOfOtherDigest = use
	}
}

func (l latestTwoUses) ofOtherDigestThan(digest string) time.Time {
	if l.latest.digest != digest {
		return l.latest.at
	}
	return l.latestOfOtherDigest.at
}
