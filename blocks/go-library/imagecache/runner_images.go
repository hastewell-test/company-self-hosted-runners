package imagecache

import (
	"fmt"

	"company-self-hosted-runners/blocks/go-library/imagelayout"

	"github.com/distribution/reference"
)

type RunnerImages struct {
	Digests map[string]bool
	Names   map[string]bool
}

func ReadRunnerImages(folder string) (RunnerImages, error) {
	images := RunnerImages{Digests: map[string]bool{}, Names: map[string]bool{}}
	index, err := imagelayout.ReadIndex(folder)
	if err != nil {
		return images, fmt.Errorf("could not read the saved runner images: %w", err)
	}
	for _, manifest := range index.Manifests {
		images.Digests[manifest.Digest.String()] = true
		if name := manifest.Annotations[imagelayout.NameAnnotation]; name != "" {
			images.Names[name] = true
		}
	}
	return images, nil
}

func (r RunnerImages) Contain(name reference.Named, digest string) bool {
	return r.Digests[digest] || (name != nil && r.Names[name.String()])
}
