package imagecache

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

const (
	RunnerDocker = "runner"
	JobDocker    = "job"
)

type Image struct {
	Name         string
	Digest       string
	MediaType    string
	ManifestSize int64
	Blobs        []string
	CachedAt     time.Time
	LastUsed     time.Time
	Dockers      []string
}

func (i Image) IsFor(docker string) bool {
	return slices.Contains(i.Dockers, docker)
}

type Reference struct {
	Name   string
	Digest string
}

func (i Image) Reference() Reference {
	return Reference{Name: i.Name, Digest: i.Digest}
}

func SortReferences(references []Reference) {
	slices.SortFunc(references, func(a, b Reference) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Digest, b.Digest))
	})
}

type Cache struct {
	Folder string
	Images []Image
	lock   *os.File
	log    *slog.Logger
}

func OpenToChange(folder string, log *slog.Logger) (*Cache, error) {
	cache := &Cache{Folder: folder, log: log}
	if err := os.MkdirAll(cache.BlobsFolder(), 0o755); err != nil {
		return nil, fmt.Errorf("could not make the cache folder: %w", err)
	}
	return cache, cache.lockAndRead(syscall.LOCK_EX)
}

func OpenToRead(folder string, log *slog.Logger) (*Cache, error) {
	cache := &Cache{Folder: folder, log: log}
	if _, err := os.Stat(folder); os.IsNotExist(err) {
		return cache, nil
	}
	return cache, cache.lockAndRead(syscall.LOCK_SH)
}

func (c *Cache) lockAndRead(how int) error {
	lock, err := folderlock.Open(c.Folder, how)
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

func (c *Cache) BlobsFolder() string {
	return filepath.Join(c.Folder, "blobs", "sha256")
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
	c.Images = slices.DeleteFunc(c.Images, func(image Image) bool {
		for _, digest := range image.Blobs {
			if _, err := os.Stat(c.BlobFile(digest)); err != nil || !IsDigest(digest) {
				c.log.Error("a file of a cached image is missing, so the image counts as not cached", "image", image.Name)
				return true
			}
		}
		return false
	})
	return nil
}

func (c *Cache) WriteImageList() error {
	return jsonfile.Write(ImageListFile(c.Folder), c.Images)
}
