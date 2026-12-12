package imagecache

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"github.com/distribution/reference"
)

const (
	RunnerDocker = "runner"
	JobDocker    = "job"
)

var Dockers = []string{RunnerDocker, JobDocker}

type Blob struct {
	Digest string
	Size   int64
}

type Image struct {
	Name       string
	Digest     string
	MediaType  string
	Size       int64
	Layers     []string
	Blobs      []Blob
	PulledAt   time.Time
	LastUsed   time.Time
	Dockers    []string
	ParsedName reference.Named `json:"-"`
}

func (i Image) IsFor(docker string) bool {
	return slices.Contains(i.Dockers, docker)
}

func (i Image) HasBlob(digest string) bool {
	return slices.ContainsFunc(i.Blobs, func(blob Blob) bool { return blob.Digest == digest })
}

type Reference struct {
	Name   string
	Digest string
}

func (i Image) Reference() Reference {
	return Reference{Name: i.Name, Digest: i.Digest}
}

func CompareReferences(a, b Reference) int {
	return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Digest, b.Digest))
}

func SortReferences(references []Reference) {
	slices.SortFunc(references, CompareReferences)
}

type Cache struct {
	Folder string
	Images []Image
	lock   *os.File
	log    *slog.Logger
}

func OpenToChange(ctx context.Context, folder string, log *slog.Logger) (*Cache, error) {
	cache := &Cache{Folder: folder, log: log}
	if err := durablefile.MakeFolder(cache.BlobsFolder()); err != nil {
		return nil, fmt.Errorf("could not make the cache folder: %w", err)
	}
	return cache, cache.lockAndRead(ctx, syscall.LOCK_EX)
}

func OpenToRead(ctx context.Context, folder string, log *slog.Logger) (*Cache, error) {
	cache := &Cache{Folder: folder, log: log}
	if _, err := os.Stat(folder); os.IsNotExist(err) {
		return cache, nil
	}
	return cache, cache.lockAndRead(ctx, syscall.LOCK_SH)
}

func (c *Cache) lockAndRead(ctx context.Context, how int) error {
	lock, err := folderlock.Open(ctx, c.Folder, how)
	if err != nil {
		return fmt.Errorf("could not lock the cache: %w", err)
	}
	c.lock = lock
	if err := c.readImageList(); err != nil {
		c.Close()
		return err
	}
	return nil
}

func (c *Cache) Close() {
	if c.lock != nil {
		c.lock.Close()
		c.lock = nil
	}
}

func ImageListFile(folder string) string {
	return filepath.Join(folder, "cached-images.json")
}

func BlobsFolder(folder string) string {
	return filepath.Join(folder, "blobs", "sha256")
}

func (c *Cache) BlobsFolder() string {
	return BlobsFolder(c.Folder)
}

func (c *Cache) BlobFile(digest string) string {
	return filepath.Join(c.BlobsFolder(), strings.TrimPrefix(digest, "sha256:"))
}

func (c *Cache) readImageList() error {
	data, err := os.ReadFile(ImageListFile(c.Folder))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not read the list of cached images: %w", err)
	}
	if err := json.Unmarshal(data, &c.Images); err != nil {
		c.log.Error("could not read the list of cached images, so the cache counts as empty", "error", err)
		c.Images = nil
	}
	var cached []Image
	for _, image := range c.Images {
		named, problem := c.wellFormedNameOfListEntry(image)
		if problem != "" {
			c.log.Error("a cached image counts as not cached", "image", image.Name, "reason", problem)
			continue
		}
		image.ParsedName = named
		cached = append(cached, image)
	}
	c.Images = cached
	return nil
}

func (c *Cache) wellFormedNameOfListEntry(image Image) (named reference.Named, problem string) {
	named, err := image.Reference().WellFormedName()
	if err != nil {
		return nil, err.Error()
	}
	return named, c.problemWithFilesOf(image)
}

func (c *Cache) problemWithFilesOf(image Image) string {
	if !image.HasBlob(image.Digest) || !AreDockers(image.Dockers) {
		return "its list entry is not well-formed"
	}
	for _, blob := range image.Blobs {
		if !imagelayout.IsDigest(blob.Digest) {
			return "its list entry is not well-formed"
		}
		info, err := os.Stat(c.BlobFile(blob.Digest))
		if err != nil {
			return "a file of it is missing"
		}
		if info.Size() != blob.Size {
			return "a file of it has another size than recorded"
		}
	}
	return ""
}

func (c *Cache) WriteImageList() error {
	return jsonfile.WriteList(ImageListFile(c.Folder), c.Images)
}
