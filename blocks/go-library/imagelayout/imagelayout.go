package imagelayout

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/containerd/platforms"
	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	NameAnnotation      = "io.containerd.image.name"
	LargestDescription  = 4 << 20
	MostLayersOfAnImage = 512
)

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var (
	IndexMediaTypes    = []types.MediaType{types.OCIImageIndex, types.DockerManifestList}
	ManifestMediaTypes = []types.MediaType{types.OCIManifestSchema1, types.DockerManifestSchema2}
	ConfigMediaTypes   = []types.MediaType{types.OCIConfigJSON, types.DockerConfigJSON}
	LayerMediaTypes    = []types.MediaType{
		types.OCILayer, types.OCIUncompressedLayer, types.OCILayerZStd, types.DockerLayer,
	}
)

func IsDigest(text string) bool {
	return digestPattern.MatchString(text)
}

func Entry(name, imageDigest, mediaType string, size int64) ocispec.Descriptor {
	annotations := map[string]string{NameAnnotation: name}
	if tag := tagOf(name); tag != "" {
		annotations[ocispec.AnnotationRefName] = tag
	}
	return ocispec.Descriptor{
		MediaType:   mediaType,
		Digest:      digest.Digest(imageDigest),
		Size:        size,
		Annotations: annotations,
	}
}

func tagOf(name string) string {
	named, err := reference.ParseNormalizedNamed(name)
	if err != nil {
		return ""
	}
	if tagged, ok := named.(reference.Tagged); ok {
		return tagged.Tag()
	}
	return ""
}

func BlobsFolder(layout string) string {
	return filepath.Join(layout, ocispec.ImageBlobsDir, string(digest.SHA256))
}

func BlobFile(layout, blobDigest string) string {
	return filepath.Join(BlobsFolder(layout), strings.TrimPrefix(blobDigest, "sha256:"))
}

func WriteIndex(layout string, entries []ocispec.Descriptor) error {
	if err := writeJSON(filepath.Join(layout, ocispec.ImageIndexFile), ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: entries,
	}); err != nil {
		return err
	}
	return writeJSON(
		filepath.Join(layout, ocispec.ImageLayoutFile), ocispec.ImageLayout{Version: ocispec.ImageLayoutVersion},
	)
}

func ReadIndex(layout string) (ocispec.Index, error) {
	var index ocispec.Index
	data, err := os.ReadFile(filepath.Join(layout, ocispec.ImageIndexFile))
	if err == nil {
		err = json.Unmarshal(data, &index)
	}
	return index, err
}

func writeJSON(file string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o644)
}

func ManifestForThisPlatform(indexData []byte) (v1.Descriptor, error) {
	index, err := v1.ParseIndexManifest(bytes.NewReader(indexData))
	if err != nil {
		return v1.Descriptor{}, fmt.Errorf("could not read the image's index: %w", err)
	}
	thisPlatform := platforms.Only(platforms.DefaultSpec())
	var matching []v1.Descriptor
	for _, manifest := range index.Manifests {
		if manifest.Platform != nil && thisPlatform.Match(ociPlatform(*manifest.Platform)) &&
			slices.Contains(ManifestMediaTypes, manifest.MediaType) {
			matching = append(matching, manifest)
		}
	}
	if len(matching) == 0 {
		return v1.Descriptor{}, errors.New("the image has no version for this machine's platform")
	}
	slices.SortStableFunc(matching, func(a, b v1.Descriptor) int {
		switch {
		case thisPlatform.Less(ociPlatform(*a.Platform), ociPlatform(*b.Platform)):
			return -1
		case thisPlatform.Less(ociPlatform(*b.Platform), ociPlatform(*a.Platform)):
			return 1
		}
		return 0
	})
	return matching[0], nil
}

func ociPlatform(platform v1.Platform) ocispec.Platform {
	return ocispec.Platform{
		Architecture: platform.Architecture,
		OS:           platform.OS,
		OSVersion:    platform.OSVersion,
		OSFeatures:   platform.OSFeatures,
		Variant:      platform.Variant,
	}
}
