package imagecache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type RunnerImages struct {
	Digests map[string]bool
	Names   map[string]bool
}

func ReadRunnerImages(folder string) (RunnerImages, error) {
	images := RunnerImages{Digests: map[string]bool{}, Names: map[string]bool{}}
	var index struct {
		Manifests []struct {
			Digest      string            `json:"digest"`
			Annotations map[string]string `json:"annotations"`
		} `json:"manifests"`
	}
	data, err := os.ReadFile(filepath.Join(folder, "index.json"))
	if err != nil {
		return images, fmt.Errorf("could not read the saved runner images: %w", err)
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return images, fmt.Errorf("could not read the saved runner images: %w", err)
	}
	for _, manifest := range index.Manifests {
		images.Digests[manifest.Digest] = true
		if name := manifest.Annotations["io.containerd.image.name"]; name != "" {
			images.Names[name] = true
		}
	}
	return images, nil
}
