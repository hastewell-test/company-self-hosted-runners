package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
)

const (
	endedRunnersCheckInterval = 5 * time.Second
	trimmedSuffix             = ".trimmed"
)

type endedRunners struct {
	folder     string
	layout     storageLayout
	maxWaiting int
	mutex      sync.Mutex
	inBatch    map[string]bool
}

func takeFromEndedRunners(ctx context.Context, s settings) error {
	if s.endedRunnersFolder == "" {
		return fmt.Errorf("the setting ENDED_RUNNER_STORAGE_FOLDER is missing")
	}
	if s.maxWaitingEndedRunners < 0 {
		return fmt.Errorf("the setting MAX_WAITING_ENDED_RUNNERS is missing")
	}
	if err := os.MkdirAll(s.endedRunnersFolder, 0o755); err != nil {
		return fmt.Errorf("could not make the folder of ended runners: %w", err)
	}
	ended := &endedRunners{folder: s.endedRunnersFolder, layout: s.layout, maxWaiting: s.maxWaitingEndedRunners}
	if !copyonwrite.CopiesShareData(s.endedRunnersFolder) {
		log.Info(
			"removes the storages of ended runners without caching their images, " +
				"because the storage makes full copies, so no runner would get them from the cache",
		)
		ended.removeAllUntilStopped(ctx)
		return nil
	}
	var batchDone chan struct{}
	for {
		ended.removeBeyondLimit(ctx)
		ended.trimArrived(ctx)
		if batchDone == nil {
			if batch := ended.startBatch(); len(batch) > 0 {
				batchDone = make(chan struct{})
				go func() {
					defer close(batchDone)
					ended.cache(ctx, s, batch)
				}()
			}
		}
		select {
		case <-ctx.Done():
			if batchDone != nil {
				<-batchDone
			}
			return nil
		case <-batchDone:
			batchDone = nil
		case <-time.After(endedRunnersCheckInterval):
		}
	}
}

func (e *endedRunners) removeAllUntilStopped(ctx context.Context) {
	for {
		for _, storage := range e.storages() {
			e.remove(ctx, storage)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(endedRunnersCheckInterval):
		}
	}
}

func (e *endedRunners) storages() []string {
	entries, err := os.ReadDir(e.folder)
	if err != nil {
		log.Error("could not list the storages of ended runners", "error", err)
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names
}

func (e *endedRunners) removeBeyondLimit(ctx context.Context) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	waiting := slices.DeleteFunc(e.storages(), func(storage string) bool { return e.inBatch[storage] })
	for index := len(waiting) - 1; index >= e.maxWaiting; index-- {
		if err := copyonwrite.Remove(ctx, filepath.Join(e.folder, waiting[index])); err != nil {
			log.Error("could not remove the storage of an ended runner", "storage", waiting[index], "error", err)
			continue
		}
		log.Info(
			"removed the storage of an ended runner without caching its images, "+
				"because more ended runners wait than the setting MAX_WAITING_ENDED_RUNNERS allows",
			"storage", waiting[index],
		)
	}
}

func (e *endedRunners) trimArrived(ctx context.Context) {
	for _, storage := range e.storages() {
		if strings.HasSuffix(storage, trimmedSuffix) {
			continue
		}
		folder := filepath.Join(e.folder, storage)
		if err := trimToCacheInputs(ctx, folder, e.layout); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Error(
				"could not trim the storage of an ended runner, so it is removed",
				"storage", storage, "error", err,
			)
			e.remove(ctx, storage)
			continue
		}
		if err := os.Rename(folder, folder+trimmedSuffix); err != nil {
			log.Error("could not mark the storage of an ended runner as trimmed", "storage", storage, "error", err)
		}
	}
}

func (e *endedRunners) startBatch() []string {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	var batch []string
	for _, storage := range e.storages() {
		if strings.HasSuffix(storage, trimmedSuffix) {
			batch = append(batch, storage)
		}
	}
	e.inBatch = map[string]bool{}
	for _, storage := range batch {
		e.inBatch[storage] = true
	}
	return batch
}

func (e *endedRunners) cache(ctx context.Context, s settings, batch []string) {
	err := runWithLockedCache(ctx, s, func(ctx context.Context, cache *imageCache, s settings) error {
		for _, storage := range batch {
			fromStorage := s
			fromStorage.storageToTakeFrom = filepath.Join(e.folder, storage)
			if err := cache.ingestFromStorage(ctx, fromStorage); err != nil {
				log.Error(
					"could not take the pulled images from the storage of an ended runner",
					"storage", storage, "error", err,
				)
			}
		}
		return cache.keepWithinLimits(s)
	})
	if err != nil {
		log.Error("could not cache the images of ended runners", "error", err)
	}
	if ctx.Err() == nil {
		for _, storage := range batch {
			e.remove(ctx, storage)
		}
	}
	e.mutex.Lock()
	e.inBatch = nil
	e.mutex.Unlock()
}

func (e *endedRunners) remove(ctx context.Context, storage string) {
	e.mutex.Lock()
	defer e.mutex.Unlock()
	if err := copyonwrite.Remove(ctx, filepath.Join(e.folder, storage)); err != nil {
		log.Error("could not remove the storage of an ended runner", "storage", storage, "error", err)
	}
}

func trimToCacheInputs(ctx context.Context, root string, layout storageLayout) error {
	var kept [][]string
	for _, docker := range layout.dockers() {
		kept = append(kept,
			pathParts(filepath.Join(docker.data, contentFolderInDockerData)),
			pathParts(filepath.Join(docker.data, metadataFileInDockerData)),
			pathParts(filepath.Join(docker.data, containersFolderInDockerData, "*", "config.v2.json")),
		)
	}
	for _, record := range layout.records() {
		kept = append(kept, pathParts(record))
	}
	return trimFolder(ctx, root, nil, kept)
}

func trimFolder(ctx context.Context, folder string, relative []string, kept [][]string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		entryParts := append(slices.Clone(relative), entry.Name())
		path := filepath.Join(folder, entry.Name())
		switch {
		case slices.ContainsFunc(kept, func(pattern []string) bool { return matchesParts(pattern, entryParts) }):
		case entry.Type().IsDir() &&
			slices.ContainsFunc(kept, func(pattern []string) bool { return isAncestorOf(entryParts, pattern) }):
			if err := trimFolder(ctx, path, entryParts, kept); err != nil {
				return err
			}
		case entry.Type().IsDir():
			if err := copyonwrite.Remove(ctx, path); err != nil {
				return err
			}
		default:
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}

func pathParts(relative string) []string {
	return strings.Split(filepath.Clean(relative), string(filepath.Separator))
}

func matchesParts(pattern, parts []string) bool {
	return len(pattern) == len(parts) && isAncestorOf(parts, pattern)
}

func isAncestorOf(parts, pattern []string) bool {
	if len(parts) > len(pattern) {
		return false
	}
	for index, part := range parts {
		if matched, err := filepath.Match(pattern[index], part); err != nil || !matched {
			return false
		}
	}
	return true
}
