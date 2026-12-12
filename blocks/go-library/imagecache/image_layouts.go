package imagecache

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"company-self-hosted-runners/blocks/go-library/imagelayout"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	ImageLayoutsListFile = "images"
	ImageLayoutsFolder   = "layouts"
)

type LaidOutImage struct {
	Image  Image
	Layout string
}

func (c *Cache) WriteImageLayouts(folder string, images []Image) ([]LaidOutImage, error) {
	var laidOut []LaidOutImage
	for number, image := range images {
		layout := strconv.Itoa(number + 1)
		if err := c.writeImageLayout(filepath.Join(folder, ImageLayoutsFolder, layout), image); err != nil {
			return nil, fmt.Errorf("could not lay out the cached image %s: %w", image.Name, err)
		}
		laidOut = append(laidOut, LaidOutImage{Image: image, Layout: layout})
	}
	return laidOut, os.MkdirAll(folder, 0o755)
}

func WriteImageLayoutList(folder string, laidOut []LaidOutImage) error {
	var list strings.Builder
	for _, image := range laidOut {
		fmt.Fprintf(&list, "%s %s %s\n", image.Image.Digest, image.Image.Name, image.Layout)
	}
	return os.WriteFile(filepath.Join(folder, ImageLayoutsListFile), []byte(list.String()), 0o644)
}

func (c *Cache) writeImageLayout(layout string, image Image) error {
	if err := os.MkdirAll(imagelayout.BlobsFolder(layout), 0o755); err != nil {
		return err
	}
	for _, blob := range image.Blobs {
		if err := os.Link(c.BlobFile(blob.Digest), imagelayout.BlobFile(layout, blob.Digest)); err != nil {
			return err
		}
	}
	return imagelayout.WriteIndex(layout, []ocispec.Descriptor{
		imagelayout.Entry(image.Name, image.Digest, image.MediaType, image.Size),
	})
}
