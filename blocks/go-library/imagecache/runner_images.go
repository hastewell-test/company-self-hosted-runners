package imagecache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/distribution/reference"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type RunnerImages struct {
	Digests map[string]bool
	Names   map[string]bool
}

func ReadRunnerImages(folder string) (RunnerImages, error) {
	images := RunnerImages{Digests: map[string]bool{}, Names: map[string]bool{}}
	var index ocispec.Index
	data, err := os.ReadFile(filepath.Join(folder, ocispec.ImageIndexFile))
	if err != nil {
		return images, fmt.Errorf("could not read the saved runner images: %w", err)
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return images, fmt.Errorf("could not read the saved runner images: %w", err)
	}
	for _, manifest := range index.Manifests {
		images.Digests[manifest.Digest.String()] = true
		if name := manifest.Annotations[imageNameAnnotation]; name != "" {
			images.Names[name] = true
		}
	}
	return images, nil
}

func (r RunnerImages) Contain(name reference.Named, digest string) bool {
	return r.Digests[digest] || (name != nil && r.Names[name.String()])
}
