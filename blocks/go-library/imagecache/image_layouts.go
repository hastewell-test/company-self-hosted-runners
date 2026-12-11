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
	imageLayoutsFolder   = "layouts"
)

func (c *Cache) WriteImageLayouts(folder string, images []Image) error {
	var list strings.Builder
	for number, image := range images {
		layoutName := strconv.Itoa(number + 1)
		if err := c.writeImageLayout(filepath.Join(folder, imageLayoutsFolder, layoutName), image); err != nil {
			return fmt.Errorf("could not lay out the cached image %s: %w", image.Name, err)
		}
		fmt.Fprintf(&list, "%s %s %s\n", image.Digest, image.Name, layoutName)
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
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
