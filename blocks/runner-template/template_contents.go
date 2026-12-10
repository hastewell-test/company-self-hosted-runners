package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

type templateContents struct {
	RunnerImageDigests     string
	RunnerDockerImages     []imagecache.Reference
	JobDockerDataInStorage string
	JobDockerImages        []imagecache.Reference
}

func templateContentsFile(s settings) string {
	return filepath.Join(s.stateFolder, "template-contents.json")
}

func readTemplateContents(s settings) (templateContents, bool) {
	var contents templateContents
	data, err := os.ReadFile(templateContentsFile(s))
	if err != nil {
		return templateContents{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&contents); err != nil {
		return templateContents{}, false
	}
	for _, reference := range slices.Concat(contents.RunnerDockerImages, contents.JobDockerImages) {
		if reference.Name == "" || reference.Digest == "" {
			return templateContents{}, false
		}
	}
	return contents, true
}

func (c templateContents) equals(other templateContents) bool {
	return c.RunnerImageDigests == other.RunnerImageDigests &&
		slices.Equal(c.RunnerDockerImages, other.RunnerDockerImages) &&
		c.JobDockerDataInStorage == other.JobDockerDataInStorage &&
		slices.Equal(c.JobDockerImages, other.JobDockerImages)
}

func wantedFromCache(
	cache *imagecache.Cache, copiesShareData bool,
) (inRunnerDocker, inJobDocker []imagecache.Reference) {
	if copiesShareData {
		for _, image := range cache.Images {
			if image.IsFor(imagecache.RunnerDocker) {
				inRunnerDocker = append(inRunnerDocker, image.Reference())
			}
			if image.IsFor(imagecache.JobDocker) {
				inJobDocker = append(inJobDocker, image.Reference())
			}
		}
	}
	imagecache.SortReferences(inRunnerDocker)
	imagecache.SortReferences(inJobDocker)
	return inRunnerDocker, inJobDocker
}
