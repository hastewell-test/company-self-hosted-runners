package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

func (c *imageCache) prepareLoadingInto(storage string, layout storageLayout) error {
	present, err := readDockerStorage(storage, layout.runnerDocker)
	if err != nil {
		return err
	}
	var lacking []imagecache.Reference
	for _, image := range c.Images {
		if image.IsFor(imagecache.RunnerDocker) && !present.has(image.Name, image.Digest) {
			lacking = append(lacking, image.Reference())
		}
	}
	imagesToLoadFolder := filepath.Join(storage, layout.imagesToLoad)
	if err := os.RemoveAll(imagesToLoadFolder); err != nil {
		return err
	}
	if len(lacking) == 0 {
		log.Info("found every cached image in the storage", "storage", storage)
		return nil
	}
	owner, err := os.Lstat(filepath.Join(storage, layout.runnerDocker.data))
	if err != nil || !owner.IsDir() {
		return fmt.Errorf("the storage holds no Docker data: %s", storage)
	}
	ownerIDs := owner.Sys().(*syscall.Stat_t)
	imagecache.SortReferences(lacking)
	if err := c.PrepareLoading(imagesToLoadFolder, "", nil, lacking); err != nil {
		os.RemoveAll(imagesToLoadFolder)
		return err
	}
	err = filepath.WalkDir(imagesToLoadFolder, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		return os.Lchown(path, int(ownerIDs.Uid), int(ownerIDs.Gid))
	})
	if err != nil {
		os.RemoveAll(imagesToLoadFolder)
		return err
	}
	log.Info(
		"prepared the cached images the storage lacks, for its Docker to load when it starts",
		"storage", storage, "images", len(lacking),
	)
	return nil
}
