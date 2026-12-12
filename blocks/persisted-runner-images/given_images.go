package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

type givenImages struct {
	docker   string
	listFile string
	images   []imagecache.GivenImage
}

func readGivenImages(folder string, docker string) (*givenImages, error) {
	listFile := filepath.Join(folder, imagecache.GivenImagesFile(docker))
	given := &givenImages{docker: docker, listFile: listFile}
	data, err := os.ReadFile(listFile)
	if errors.Is(err, os.ErrNotExist) {
		return given, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the list of images given by the image cache to the %s Docker: %w",
			docker, err)
	}
	var badLines int
	given.images, badLines = imagecache.ParseGivenImages(data, time.Now().UTC())
	if badLines > 0 {
		log.Warn("dropped lines of the list of images given by the image cache that are not well-formed",
			"docker", docker, "list", listFile, "lines", badLines)
	}
	return given, nil
}

func (g *givenImages) write(images []imagecache.GivenImage) error {
	var lines strings.Builder
	for _, image := range images {
		lines.WriteString(image.Line())
	}
	if err := durablefile.Write(g.listFile, []byte(lines.String())); err != nil {
		return fmt.Errorf(
			"could not write the list of images given by the image cache to the %s Docker, so it stays as it is: %w",
			g.docker, err)
	}
	g.images = images
	return nil
}

func (g *givenImages) dropThoseWhoseNamesMoved(ctx context.Context, docker slotDocker) error {
	var stillNamed []imagecache.GivenImage
	for _, image := range g.images {
		named, err := docker.imageNamedBy(ctx, image.Name.String())
		if err != nil {
			return fmt.Errorf("%w, so the images given by the image cache stay as they are", err)
		}
		if named.digest == image.Digest {
			stillNamed = append(stillNamed, image)
		}
	}
	return g.write(stillNamed)
}

func (g *givenImages) add(image imagecache.GivenImage) error {
	return g.write(append(slices.Clone(g.images), image))
}

func (g *givenImages) drop(image imagecache.GivenImage) error {
	return g.write(slices.DeleteFunc(slices.Clone(g.images), func(given imagecache.GivenImage) bool {
		return given.Digest == image.Digest && given.Name.String() == image.Name.String()
	}))
}

func (g *givenImages) dropThoseNoLongerTheCaches(records imagecache.Records, runner imagecache.RunnerImages) error {
	var stillTheCaches []imagecache.GivenImage
	for _, image := range g.images {
		if image.StillBelongsToTheCache(records) && !runner.Contain(image.Name, image.Digest) {
			stillTheCaches = append(stillTheCaches, image)
		}
	}
	if len(stillTheCaches) == len(g.images) {
		return nil
	}
	return g.write(stillTheCaches)
}

func (g *givenImages) holdsName(name string) bool {
	return slices.ContainsFunc(g.images, func(given imagecache.GivenImage) bool {
		return given.Name.String() == name
	})
}
