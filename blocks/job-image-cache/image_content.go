package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

const largestManifest = 4 << 20

type blobSource interface {
	readBlob(digest string) ([]byte, error)
	blobMatches(digest string) bool
}

func (c *imageCache) blobMatches(digest string) bool {
	return imagecache.IsDigest(digest) && fileMatchesDigest(c.BlobFile(digest), digest)
}

type ociContent struct {
	MediaType string `json:"mediaType"`
	Manifests []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
	} `json:"manifests"`
	Config struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Layers []struct {
		Digest string `json:"digest"`
	} `json:"layers"`
}

const deepestImageIndex = 3

type checkedImage struct {
	mediaType string
	size      int64
	blobs     []string
}

func readCheckedContent(source blobSource, digest string) (ociContent, int64, error) {
	var content ociContent
	data, err := source.readBlob(digest)
	if err != nil {
		return content, 0, err
	}
	if !matchesDigest(data, digest) {
		return content, 0, fmt.Errorf("the file of %s does not match its checksum", digest)
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return content, 0, fmt.Errorf("could not read %s: %w", digest, err)
	}
	if content.MediaType == "" {
		content.MediaType = "application/vnd.oci.image.manifest.v1+json"
		if len(content.Manifests) > 0 {
			content.MediaType = "application/vnd.oci.image.index.v1+json"
		}
	}
	return content, int64(len(data)), nil
}

func checkImage(source blobSource, digest string) (checkedImage, error) {
	content, size, err := readCheckedContent(source, digest)
	if err != nil {
		return checkedImage{}, err
	}
	blobs, err := checkedBlobs(source, digest, content, map[string]bool{}, 0)
	if err != nil {
		return checkedImage{}, err
	}
	return checkedImage{mediaType: content.MediaType, size: size, blobs: blobs}, nil
}

func checkedBlobs(
	source blobSource, digest string, content ociContent, visited map[string]bool, depth int,
) ([]string, error) {
	visited[digest] = true
	if len(content.Manifests) > 0 {
		return checkedBlobsOfIndex(source, digest, content, visited, depth)
	}
	return checkedBlobsOfManifest(source, digest, content, visited)
}

func checkedBlobsOfIndex(
	source blobSource, digest string, content ociContent, visited map[string]bool, depth int,
) ([]string, error) {
	if depth >= deepestImageIndex {
		return nil, fmt.Errorf("the image %s nests its indexes too deeply", digest)
	}
	blobs := []string{digest}
	complete := 0
	for _, manifest := range content.Manifests {
		if visited[manifest.Digest] {
			continue
		}
		manifestContent, _, err := readCheckedContent(source, manifest.Digest)
		if err != nil {
			continue
		}
		visitedWithManifest := maps.Clone(visited)
		manifestBlobs, err := checkedBlobs(source, manifest.Digest, manifestContent, visitedWithManifest, depth+1)
		if err != nil {
			continue
		}
		maps.Copy(visited, visitedWithManifest)
		blobs = append(blobs, manifestBlobs...)
		complete++
	}
	if complete == 0 {
		return nil, fmt.Errorf("no image of %s is complete", digest)
	}
	return blobs, nil
}

func checkedBlobsOfManifest(
	source blobSource, digest string, content ociContent, visited map[string]bool,
) ([]string, error) {
	blobs := []string{digest}
	for _, part := range append([]string{content.Config.Digest}, layerDigests(content)...) {
		if visited[part] {
			continue
		}
		if !source.blobMatches(part) {
			return nil, fmt.Errorf("a part of %s is missing or does not match its checksum", digest)
		}
		visited[part] = true
		blobs = append(blobs, part)
	}
	return blobs, nil
}

func layerDigests(content ociContent) []string {
	var digests []string
	for _, layer := range content.Layers {
		digests = append(digests, layer.Digest)
	}
	return digests
}

func layerLists(source blobSource, digest string) [][]string {
	return layerListsWithin(source, digest, map[string]bool{}, 0)
}

func layerListsWithin(source blobSource, digest string, visited map[string]bool, depth int) [][]string {
	if visited[digest] || depth > deepestImageIndex {
		return nil
	}
	visited[digest] = true
	content, _, err := readCheckedContent(source, digest)
	if err != nil {
		return nil
	}
	if len(content.Manifests) > 0 {
		var lists [][]string
		for _, manifest := range content.Manifests {
			lists = append(lists, layerListsWithin(source, manifest.Digest, visited, depth+1)...)
		}
		return lists
	}
	if layers := layerDigests(content); len(layers) > 0 {
		return [][]string{layers}
	}
	return nil
}

func isBuiltOn(builtLists, baseLists [][]string) bool {
	for _, built := range builtLists {
		for _, base := range baseLists {
			if len(base) > 0 && len(built) > len(base) && slices.Equal(built[:len(base)], base) {
				return true
			}
		}
	}
	return false
}

func matchesDigest(data []byte, digest string) bool {
	sum := sha256.Sum256(data)
	return "sha256:"+hex.EncodeToString(sum[:]) == digest
}

func fileMatchesDigest(file, digest string) bool {
	opened, err := os.Open(file)
	if err != nil {
		return false
	}
	defer opened.Close()
	return readerMatchesDigest(opened, digest)
}

func readerMatchesDigest(reader io.Reader, digest string) bool {
	hash := sha256.New()
	if _, err := io.Copy(hash, reader); err != nil {
		return false
	}
	return "sha256:"+hex.EncodeToString(hash.Sum(nil)) == digest
}
