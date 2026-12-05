package imagecache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/command"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

type ociIndex struct {
	SchemaVersion int              `json:"schemaVersion"`
	MediaType     string           `json:"mediaType"`
	Manifests     []map[string]any `json:"manifests"`
}

func (c *Cache) PrepareLoading(imagesToLoadFolder, runnerImagesFolder string, loaded, wanted []Reference) error {
	os.RemoveAll(imagesToLoadFolder)
	savedFolder := filepath.Join(imagesToLoadFolder, "saved")
	blobsFolder := filepath.Join(savedFolder, "blobs", "sha256")
	if err := os.MkdirAll(blobsFolder, 0o755); err != nil {
		return err
	}
	index := ociIndex{SchemaVersion: 2, MediaType: "application/vnd.oci.image.index.v1+json"}
	if runnerImagesFolder != "" {
		if err := addRunnerImages(&index, runnerImagesFolder, blobsFolder); err != nil {
			return err
		}
	}
	for _, image := range c.Images {
		if !slices.Contains(wanted, image.Reference()) || slices.Contains(loaded, image.Reference()) {
			continue
		}
		if err := c.addCachedImage(&index, image, blobsFolder); err != nil {
			return err
		}
	}
	if err := jsonfile.Write(filepath.Join(savedFolder, "index.json"), index); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(savedFolder, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644)
}

func addRunnerImages(index *ociIndex, runnerImagesFolder, blobsFolder string) error {
	data, err := os.ReadFile(filepath.Join(runnerImagesFolder, "index.json"))
	if err == nil {
		err = json.Unmarshal(data, index)
	}
	if err != nil {
		return fmt.Errorf("could not read the saved runner images: %w", err)
	}
	runnerImageBlobs, err := os.ReadDir(filepath.Join(runnerImagesFolder, "blobs", "sha256"))
	if err != nil {
		return fmt.Errorf("could not read the saved runner images: %w", err)
	}
	for _, blob := range runnerImageBlobs {
		if err := linkOrCopy(
			filepath.Join(runnerImagesFolder, "blobs", "sha256", blob.Name()),
			filepath.Join(blobsFolder, blob.Name()),
		); err != nil {
			return fmt.Errorf("could not prepare the runner images for loading: %w", err)
		}
	}
	return nil
}

func (c *Cache) addCachedImage(index *ociIndex, image Image, blobsFolder string) error {
	for _, digest := range image.Blobs {
		if err := linkOrCopy(
			c.BlobFile(digest), filepath.Join(blobsFolder, strings.TrimPrefix(digest, "sha256:")),
		); err != nil {
			return fmt.Errorf("could not prepare the cached images for loading: %w", err)
		}
	}
	annotations := map[string]string{"io.containerd.image.name": image.Name}
	if _, _, tag, _ := SplitImageName(image.Name); tag != "" {
		annotations["org.opencontainers.image.ref.name"] = tag
	}
	index.Manifests = append(index.Manifests, map[string]any{
		"mediaType":   image.MediaType,
		"digest":      image.Digest,
		"size":        image.ManifestSize,
		"annotations": annotations,
	})
	return nil
}

func linkOrCopy(source, destination string) error {
	err := os.Link(source, destination)
	if err == nil || os.IsExist(err) {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := command.RunQuietly(context.Background(), "cp", "--reflink=auto", source, destination+".new"); err != nil {
		return fmt.Errorf("could not copy %s: %w", source, err)
	}
	return os.Rename(destination+".new", destination)
}
