package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

type givenImages struct {
	listFile string
	images   []imagecache.GivenImage
}

func readGivenImages(listFile string) (*givenImages, error) {
	given := &givenImages{listFile: listFile}
	data, err := os.ReadFile(listFile)
	if errors.Is(err, os.ErrNotExist) {
		return given, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the list of images given by the image cache: %w", err)
	}
	var badLines int
	given.images, badLines = imagecache.ParseGivenImages(data, time.Now().UTC())
	if badLines > 0 {
		log.Warn("dropped lines of the list of images given by the image cache that are not well-formed",
			"list", listFile, "lines", badLines)
	}
	return given, nil
}

func (g *givenImages) write(images []imagecache.GivenImage) error {
	var lines strings.Builder
	for _, image := range images {
		lines.WriteString(image.Line())
	}
	if err := durablefile.Write(g.listFile, []byte(lines.String())); err != nil {
		return fmt.Errorf("could not write the list of images given by the image cache, so it stays as it is: %w", err)
	}
	g.images = images
	return nil
}

func (g *givenImages) dropThoseWhoseNamesMoved(ctx context.Context) error {
	var stillNamed []imagecache.GivenImage
	for _, image := range g.images {
		named, err := imageNamedBy(ctx, image.Name.String())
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

func (g *givenImages) remove(image imagecache.GivenImage) error {
	return g.write(slices.DeleteFunc(slices.Clone(g.images), func(given imagecache.GivenImage) bool {
		return given.Digest == image.Digest && given.Name.String() == image.Name.String()
	}))
}
