package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/slotstorage"
)

const (
	unfinishedStorageSuffix = ".new"
	tidyingStoragesProblem  = "tidying the runner storages"
)

func makeRunnerStorage(ctx context.Context, storage, storageTemplate, project string) error {
	unfinished := storage + unfinishedStorageSuffix
	if err := os.MkdirAll(filepath.Dir(storage), 0o755); err != nil {
		return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
	}
	if err := copyonwrite.Remove(ctx, unfinished); err != nil {
		return fmt.Errorf("could not remove an unfinished storage of the project %s: %w", project, err)
	}
	if err := fillStorage(ctx, unfinished, storageTemplate, project); err != nil {
		return err
	}
	if err := os.Rename(unfinished, storage); err != nil {
		return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
	}
	return nil
}

func fillStorage(ctx context.Context, storage, storageTemplate, project string) error {
	template, err := lockStorageTemplate(storageTemplate)
	if err != nil {
		return fmt.Errorf("could not lock the storage template for the project %s: %w", project, err)
	}
	if template == nil {
		if storageTemplate != "" {
			log.Warn("makes the runner storage empty, because the storage template does not exist", "project", project)
		}
		if err := os.Mkdir(storage, 0o755); err != nil {
			return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
		}
		return nil
	}
	defer template.Close()
	if err := copyonwrite.Copy(ctx, storageTemplate, storage); err != nil {
		return fmt.Errorf("could not copy the storage template for the project %s: %w", project, err)
	}
	return nil
}

func lockStorageTemplate(storageTemplate string) (*os.File, error) {
	if storageTemplate == "" {
		return nil, nil
	}
	template, err := folderlock.Open(storageTemplate, syscall.LOCK_SH)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return template, err
}

func (c *controller) tidyStorage(ctx context.Context) {
	inUse := map[string]bool{}
	for _, r := range c.runners {
		if r.occupiesPlace() {
			inUse[r.storageName()] = true
		}
	}
	for project := range c.strayProjects {
		inUse[project] = true
		if number, isSlot := slotOfProject(project); isSlot {
			inUse[slotstorage.Name(number)] = true
		}
	}
	seen := map[string]bool{}
	everySourceListed := true
	finishing := context.WithoutCancel(ctx)
	for _, source := range []*runnerSource{c.sources.persisted, c.sources.ephemeral} {
		folders, err := os.ReadDir(source.storageParentFolder)
		if err != nil {
			if !os.IsNotExist(err) {
				log.Error("could not list the runner storages", "kind", source.kind, "error", err)
				c.health.note(tidyingStoragesProblem, err)
				everySourceListed = false
			}
			continue
		}
		for _, folder := range folders {
			seen[folder.Name()] = true
			storageName := strings.TrimSuffix(folder.Name(), unfinishedStorageSuffix)
			if inUse[storageName] {
				continue
			}
			number, isSlot := slotstorage.SlotOf(storageName)
			switch {
			case !source.keepsStorage || (isSlot && strings.HasSuffix(folder.Name(), unfinishedStorageSuffix)):
				c.tidyInWorker(folder.Name(), func() error { return removeStorage(finishing, source, folder.Name()) })
			case isSlot && number > source.places:
				if c.storageTidying[folder.Name()] == nil {
					log.Info("hands the storage of a slot above the runner count to the job image cache", "slot", number)
				}
				endedStorageFolder := c.endedStorageFolder
				c.tidyInWorker(folder.Name(), func() error {
					return handStorageToImageCache(finishing, source, folder.Name(), endedStorageFolder)
				})
			}
		}
	}
	for folder, tidying := range c.storageTidying {
		if everySourceListed && !seen[folder] && !tidying.inFlight {
			delete(c.storageTidying, folder)
		}
	}
}

func (c *controller) tidyInWorker(folder string, tidy func() error) {
	tidying := c.storageTidying[folder]
	if tidying == nil {
		tidying = &step{}
		c.storageTidying[folder] = tidying
	}
	c.health.note(tidyingStoragesProblem, tidying.failure)
	if !tidying.mayStart() {
		return
	}
	tidying.begin()
	c.inWorker(func() event { return storageTidied{folder: folder, err: tidy()} })
}

type storageTidied struct {
	folder string
	err    error
}

func (e storageTidied) apply(c *controller) {
	tidying := c.storageTidying[e.folder]
	if tidying == nil {
		return
	}
	if e.err != nil {
		tidying.failed(e.err)
		return
	}
	delete(c.storageTidying, e.folder)
}

func (c *controller) storageIsBeingTidied(storageName string) bool {
	return c.storageTidying[storageName] != nil || c.storageTidying[storageName+unfinishedStorageSuffix] != nil
}

func handStorageToImageCache(ctx context.Context, source *runnerSource, storageName, endedStorageFolder string) error {
	ended := filepath.Join(endedStorageFolder, fmt.Sprintf("%020d-%s", time.Now().UnixNano(), storageName))
	err := os.MkdirAll(endedStorageFolder, 0o755)
	if err == nil {
		err = os.Rename(source.storageFolder(storageName), ended)
	}
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	log.Error("could not hand the storage to the job image cache, so it is removed", "storage", storageName, "error", err)
	return removeStorage(ctx, source, storageName)
}

func removeStorage(ctx context.Context, source *runnerSource, storageName string) error {
	if err := copyonwrite.Remove(ctx, source.storageFolder(storageName)); err != nil {
		log.Error(
			"could not remove a runner storage, so the controller tries again later",
			"storage", storageName, "error", err,
		)
		return fmt.Errorf("could not remove the runner storage %s: %w", storageName, err)
	}
	return nil
}
