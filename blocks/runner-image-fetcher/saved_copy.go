package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
	"company-self-hosted-runners/blocks/go-library/registry"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type savedCopy struct {
	folder      string
	digestsFile string
	digestsText string
	digests     map[string]string
	entries     []ocispec.Descriptor
}

func readSavedCopy(folder, digestsFile string) savedCopy {
	saved := savedCopy{folder: folder, digestsFile: digestsFile, digests: map[string]string{}}
	if data, err := os.ReadFile(digestsFile); err == nil {
		saved.digestsText = string(data)
		lines := bufio.NewScanner(bytes.NewReader(data))
		for lines.Scan() {
			if fields := strings.Fields(lines.Text()); len(fields) == 2 {
				saved.digests[fields[0]] = fields[1]
			}
		}
	}
	if index, err := imagelayout.ReadIndex(folder); err == nil {
		saved.entries = index.Manifests
	}
	return saved
}

func (s savedCopy) namesExactly(images []runnerImage) bool {
	return s.digestsText == digestsText(images)
}

func (s savedCopy) holdsExactly(ctx context.Context, images []runnerImage) bool {
	if !s.namesExactly(images) {
		return false
	}
	for _, image := range images {
		index := slices.IndexFunc(s.entries, func(entry ocispec.Descriptor) bool {
			return entry.Digest.String() == image.digest && entry.Annotations[imagelayout.NameAnnotation] == image.named.String()
		})
		if index < 0 {
			return false
		}
		if _, err := savedParts(ctx, s.folder, rootOf(s.entries[index])); err != nil {
			log.Info("the saved copy of a runner image is damaged or incomplete, so the runner images are saved again",
				"image", image.reference, "error", err)
			return false
		}
	}
	return true
}

func (s savedCopy) rootWithDigest(imageDigest string) (v1.Descriptor, bool) {
	for _, entry := range s.entries {
		if entry.Digest.String() == imageDigest {
			return rootOf(entry), true
		}
	}
	return v1.Descriptor{}, false
}

func rootOf(entry ocispec.Descriptor) v1.Descriptor {
	hash, _ := v1.NewHash(entry.Digest.String())
	return v1.Descriptor{MediaType: types.MediaType(entry.MediaType), Size: entry.Size, Digest: hash}
}

func savedParts(ctx context.Context, layout string, root v1.Descriptor) ([]v1.Descriptor, error) {
	parts := []v1.Descriptor{root}
	manifest := root
	manifestData, err := savedDescription(layout, root)
	if err != nil {
		return nil, err
	}
	if slices.Contains(imagelayout.IndexMediaTypes, root.MediaType) {
		if manifest, err = imagelayout.ManifestForThisPlatform(manifestData); err != nil {
			return nil, err
		}
		if manifestData, err = savedDescription(layout, manifest); err != nil {
			return nil, err
		}
		parts = append(parts, manifest)
	}
	parsed, err := v1.ParseManifest(bytes.NewReader(manifestData))
	if err != nil {
		return nil, fmt.Errorf("could not read the saved manifest %s: %w", manifest.Digest, err)
	}
	if _, err := savedDescription(layout, parsed.Config); err != nil {
		return nil, err
	}
	parts = append(parts, parsed.Config)
	for _, layer := range parsed.Layers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := checkSavedPart(layout, layer); err != nil {
			return nil, err
		}
		parts = append(parts, layer)
	}
	return parts, nil
}

func savedDescription(layout string, part v1.Descriptor) ([]byte, error) {
	if part.Size < 0 || part.Size > imagelayout.LargestDescription {
		return nil, fmt.Errorf("the saved description %s is larger than descriptions taken", part.Digest)
	}
	if err := checkSavedSize(layout, part); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(imagelayout.BlobFile(layout, part.Digest.String()))
	if err != nil {
		return nil, err
	}
	if digest.FromBytes(data).String() != part.Digest.String() {
		return nil, fmt.Errorf("the saved description %s does not match its digest", part.Digest)
	}
	return data, nil
}

func checkSavedSize(layout string, part v1.Descriptor) error {
	info, err := os.Stat(imagelayout.BlobFile(layout, part.Digest.String()))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != part.Size {
		return fmt.Errorf("the saved part %s is not a file of its size", part.Digest)
	}
	return nil
}

func writeSavedCopy(ctx context.Context, check *registryCheck, saved savedCopy, images []runnerImage) error {
	next := saved.folder + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	err := writeNextCopy(ctx, check, saved, images, next)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		removeUnusedCopy(next)
		return err
	}
	return putInPlace(saved, next, images)
}

func keepReplacedCopyAsPrevious(saved savedCopy, replaced string) {
	if _, err := os.Lstat(replaced); err != nil {
		return
	}
	previous := saved.folder + ".previous"
	removeUnusedCopy(previous)
	if err := os.Rename(replaced, previous); err != nil {
		log.Error("could not keep the replaced copy of the runner images for those still reading it, "+
			"so it stays until the next save removes it", "folder", replaced, "error", err)
	}
}

func removeUnusedCopy(folder string) {
	if err := os.RemoveAll(folder); err != nil {
		log.Error("could not remove a copy of the runner images that is no longer used, so the next save removes it",
			"folder", folder, "error", err)
	}
}

func writeNextCopy(
	ctx context.Context, check *registryCheck, saved savedCopy, images []runnerImage, next string,
) error {
	if err := os.MkdirAll(imagelayout.BlobsFolder(next), 0o755); err != nil {
		return err
	}
	var entries []ocispec.Descriptor
	for _, image := range images {
		root, err := addImage(ctx, check, saved, next, image)
		if err != nil {
			return fmt.Errorf("could not save the runner image %s: %w", image.reference, err)
		}
		entry := imagelayout.Entry(image.named.String(), root.Digest.String(), string(root.MediaType), root.Size)
		if !slices.ContainsFunc(entries, func(added ocispec.Descriptor) bool {
			return added.Digest == entry.Digest && added.Annotations[imagelayout.NameAnnotation] == image.named.String()
		}) {
			entries = append(entries, entry)
		}
	}
	if err := imagelayout.WriteIndex(next, entries); err != nil {
		return err
	}
	if err := durablefile.SyncEverythingIn(next); err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := savedParts(ctx, next, rootOf(entry)); err != nil {
			return fmt.Errorf("the new copy of the runner images is incomplete: %w", err)
		}
	}
	return nil
}

func addImage(
	ctx context.Context, check *registryCheck, saved savedCopy, next string, image runnerImage,
) (v1.Descriptor, error) {
	if root, isSaved := saved.rootWithDigest(image.digest); isSaved {
		err := linkSavedImage(ctx, saved.folder, next, root)
		if err == nil {
			return root, nil
		}
		log.Info("could not take a runner image from its saved copy, so it is downloaded again",
			"image", image.reference, "error", err)
	}
	root, err := rootToDownload(ctx, check, image)
	if err != nil {
		return root, err
	}
	described, err := check.describe(ctx, image.named, root)
	if err != nil {
		return root, err
	}
	for _, description := range described.Documents() {
		if err := writeNewPart(next, description); err != nil {
			return root, err
		}
	}
	var missingLayers []v1.Descriptor
	for _, layer := range described.Layers {
		if linkCheckedPart(saved.folder, next, layer) != nil {
			missingLayers = append(missingLayers, layer)
		}
	}
	return root, check.downloadLayers(ctx, image.named, missingLayers, func(layer v1.Descriptor) string {
		return imagelayout.BlobFile(next, layer.Digest.String())
	})
}

func writeNewPart(next string, description registry.Document) error {
	file := imagelayout.BlobFile(next, description.Digest)
	if _, err := os.Lstat(file); err == nil {
		return nil
	}
	return os.WriteFile(file, description.Data, 0o644)
}

func rootToDownload(ctx context.Context, check *registryCheck, image runnerImage) (v1.Descriptor, error) {
	if image.found != nil {
		return *image.found, nil
	}
	parsedDigest, err := digest.Parse(image.digest)
	if err != nil {
		return v1.Descriptor{}, err
	}
	byDigest, err := reference.WithDigest(reference.TrimNamed(image.named), parsedDigest)
	if err != nil {
		return v1.Descriptor{}, err
	}
	return check.find(ctx, byDigest)
}

func linkSavedImage(ctx context.Context, savedFolder, next string, root v1.Descriptor) error {
	parts, err := savedParts(ctx, savedFolder, root)
	if err != nil {
		return err
	}
	for _, part := range parts {
		if err := linkPart(savedFolder, next, part); err != nil {
			return err
		}
	}
	return nil
}

func linkCheckedPart(savedFolder, next string, part v1.Descriptor) error {
	if err := checkSavedPart(savedFolder, part); err != nil {
		return err
	}
	return linkPart(savedFolder, next, part)
}

func linkPart(savedFolder, next string, part v1.Descriptor) error {
	linked := imagelayout.BlobFile(next, part.Digest.String())
	if _, err := os.Lstat(linked); err == nil {
		return nil
	}
	return os.Link(imagelayout.BlobFile(savedFolder, part.Digest.String()), linked)
}

func checkSavedPart(layout string, part v1.Descriptor) error {
	if err := checkSavedSize(layout, part); err != nil {
		return err
	}
	expected, err := digest.Parse(part.Digest.String())
	if err != nil {
		return err
	}
	opened, err := os.Open(imagelayout.BlobFile(layout, part.Digest.String()))
	if err != nil {
		return err
	}
	defer opened.Close()
	verifier := expected.Verifier()
	if _, err := io.Copy(verifier, opened); err != nil {
		return err
	}
	if !verifier.Verified() {
		return fmt.Errorf("the saved part %s does not match its digest", part.Digest)
	}
	return nil
}

func putInPlace(saved savedCopy, next string, images []runnerImage) error {
	if err := durablefile.Remove(saved.digestsFile); err != nil {
		removeUnusedCopy(next)
		return err
	}
	if err := durablefile.PutFolderInPlace(next, saved.folder); err != nil {
		removeUnusedCopy(next)
		if saved.digestsText != "" {
			if restoreErr := durablefile.Write(saved.digestsFile, []byte(saved.digestsText)); restoreErr != nil {
				log.Error("could not write back which runner images are saved", "error", restoreErr)
			}
		}
		return fmt.Errorf("could not put the new copy of the runner images in place: %w", err)
	}
	keepReplacedCopyAsPrevious(saved, next)
	return durablefile.Write(saved.digestsFile, []byte(digestsText(images)))
}
