package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	"golang.org/x/sys/unix"
)

type imageCache struct {
	*imagecache.Cache
}

func (c *imageCache) readBlob(digest string) ([]byte, error) {
	if !imagecache.IsDigest(digest) {
		return nil, fmt.Errorf("%q is not a digest", digest)
	}
	return readLimited(c.BlobFile(digest), largestManifest)
}

func (c *imageCache) hasDigest(digest string) bool {
	return slices.ContainsFunc(c.Images, func(image imagecache.Image) bool { return image.Digest == digest })
}

func (c *imageCache) named(name string) (imagecache.Image, bool) {
	for _, image := range c.Images {
		if image.Name == name {
			return image, true
		}
	}
	return imagecache.Image{}, false
}

func (c *imageCache) addBlobs(from dockerStorage, blobs []string) error {
	for _, digest := range blobs {
		destination := c.BlobFile(digest)
		if _, err := os.Stat(destination); err == nil {
			continue
		}
		if err := c.copyBlob(from, digest, destination+".new"); err != nil {
			os.Remove(destination + ".new")
			return err
		}
		if err := os.Rename(destination+".new", destination); err != nil {
			return err
		}
	}
	return nil
}

func (c *imageCache) copyBlob(from dockerStorage, digest, destination string) error {
	source, err := from.openBlob(digest)
	if err != nil {
		return err
	}
	defer source.Close()
	copied, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer copied.Close()
	if unix.IoctlFileClone(int(copied.Fd()), int(source.Fd())) != nil {
		if _, err := io.Copy(copied, source); err != nil {
			return fmt.Errorf("could not copy %s: %w", digest, err)
		}
	}
	if !fileMatchesDigest(destination, digest) {
		return fmt.Errorf("the copy of %s does not match its checksum", digest)
	}
	return nil
}

func (c *imageCache) removeOld(maxUnused time.Duration, maxBytes int64) {
	now := time.Now()
	kept := c.Images[:0]
	for _, image := range c.Images {
		if now.Sub(image.LastUsed) > maxUnused {
			log.Info(
				"removed a cached image, because no job used it for longer than the setting UNUSED_DAYS allows",
				"image", image.Name, "last_used", image.LastUsed,
			)
			continue
		}
		kept = append(kept, image)
	}
	c.Images = kept

	slices.SortStableFunc(c.Images, func(a, b imagecache.Image) int { return b.LastUsed.Compare(a.LastUsed) })
	for len(c.Images) > 0 && c.size() > maxBytes {
		removed := c.Images[len(c.Images)-1]
		c.Images = c.Images[:len(c.Images)-1]
		log.Info(
			"removed the least recently used cached image to keep the cache within the setting MAX_SIZE",
			"image", removed.Name, "last_used", removed.LastUsed,
		)
	}
}

func (c *imageCache) keepWithinLimits(s settings) error {
	c.removeOld(time.Duration(s.unusedDays)*24*time.Hour, s.maxBytes)
	if err := c.WriteImageList(); err != nil {
		return err
	}
	if err := c.removeUnreferencedBlobs(); err != nil {
		log.Error("could not remove the files that no image uses any more", "error", err)
	}
	return nil
}

func (c *imageCache) size() int64 {
	var total int64
	for digest := range c.usedBlobs() {
		if info, err := os.Stat(c.BlobFile(digest)); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (c *imageCache) usedBlobs() map[string]bool {
	used := map[string]bool{}
	for _, image := range c.Images {
		for _, digest := range image.Blobs {
			used[digest] = true
		}
	}
	return used
}

func (c *imageCache) removeUnreferencedBlobs() error {
	used := c.usedBlobs()
	files, err := os.ReadDir(c.BlobsFolder())
	if err != nil {
		return err
	}
	for _, file := range files {
		if !used["sha256:"+file.Name()] {
			if err := os.Remove(filepath.Join(c.BlobsFolder(), file.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
