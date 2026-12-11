package imagecache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	ImageLayoutsListFile = "images"
	imageLayoutsFolder   = "layouts"
	imageNameAnnotation  = "io.containerd.image.name"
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
	blobsFolder := filepath.Join(layout, ocispec.ImageBlobsDir, string(digest.SHA256))
	if err := os.MkdirAll(blobsFolder, 0o755); err != nil {
		return err
	}
	for _, blob := range image.Blobs {
		linked := filepath.Join(blobsFolder, strings.TrimPrefix(blob.Digest, "sha256:"))
		if err := os.Link(c.BlobFile(blob.Digest), linked); err != nil {
			return err
		}
	}
	annotations := map[string]string{imageNameAnnotation: image.Name}
	if tag := TagOf(image.Name); tag != "" {
		annotations[ocispec.AnnotationRefName] = tag
	}
	if err := writeJSON(filepath.Join(layout, ocispec.ImageIndexFile), ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{{
			MediaType:   image.MediaType,
			Digest:      digest.Digest(image.Digest),
			Size:        image.Size,
			Annotations: annotations,
		}},
	}); err != nil {
		return err
	}
	return writeJSON(
		filepath.Join(layout, ocispec.ImageLayoutFile), ocispec.ImageLayout{Version: ocispec.ImageLayoutVersion},
	)
}

func writeJSON(file string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o644)
}
