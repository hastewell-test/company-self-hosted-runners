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
	RunnerImageDigests           string
	JobDockerDataVolumeInStorage string
	RunnerDockerImagesWanted     []imagecache.Reference
	JobDockerImagesWanted        []imagecache.Reference
	RunnerDockerImagesHeld       []imagecache.Reference
	JobDockerImagesHeld          []imagecache.Reference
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
	for _, reference := range slices.Concat(
		contents.RunnerDockerImagesWanted, contents.JobDockerImagesWanted,
		contents.RunnerDockerImagesHeld, contents.JobDockerImagesHeld,
	) {
		if reference.Name == "" || reference.Digest == "" {
			return templateContents{}, false
		}
	}
	return contents, true
}

func (c templateContents) isMadeFromSameInputsAs(other templateContents) bool {
	return c.RunnerImageDigests == other.RunnerImageDigests &&
		c.JobDockerDataVolumeInStorage == other.JobDockerDataVolumeInStorage &&
		slices.Equal(c.RunnerDockerImagesWanted, other.RunnerDockerImagesWanted) &&
		slices.Equal(c.JobDockerImagesWanted, other.JobDockerImagesWanted)
}

func (c templateContents) holdsAllWanted() bool {
	return slices.Equal(c.RunnerDockerImagesHeld, c.RunnerDockerImagesWanted) &&
		slices.Equal(c.JobDockerImagesHeld, c.JobDockerImagesWanted)
}

func (c templateContents) improvesOn(other templateContents) bool {
	return holdsAllOf(c.RunnerDockerImagesHeld, other.RunnerDockerImagesHeld) &&
		holdsAllOf(c.JobDockerImagesHeld, other.JobDockerImagesHeld) &&
		(!holdsAllOf(other.RunnerDockerImagesHeld, c.RunnerDockerImagesHeld) ||
			!holdsAllOf(other.JobDockerImagesHeld, c.JobDockerImagesHeld))
}

func holdsAllOf(held, others []imagecache.Reference) bool {
	return !slices.ContainsFunc(others, func(reference imagecache.Reference) bool {
		return !slices.Contains(held, reference)
	})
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
