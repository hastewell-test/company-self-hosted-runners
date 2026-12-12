package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
)

const endedRunnersCheckInterval = 5 * time.Second

type endedRunners struct {
	folder     string
	records    recordsInStorage
	queue      recordQueue
	maxWaiting int
}

func takeFromEndedRunners(ctx context.Context, s settings) error {
	if s.endedRunnerFoldersParentFolder == "" {
		return fmt.Errorf("the setting ENDED_RUNNER_FOLDERS_PARENT_FOLDER is missing")
	}
	if s.maxWaitingEndedRunners < 0 {
		return fmt.Errorf("the setting MAX_WAITING_ENDED_RUNNERS is missing")
	}
	if err := os.MkdirAll(s.endedRunnerFoldersParentFolder, 0o755); err != nil {
		return fmt.Errorf("could not make the folder of ended runners: %w", err)
	}
	ended := &endedRunners{
		folder:     s.endedRunnerFoldersParentFolder,
		records:    s.records,
		queue:      newRecordQueue(s.cacheFolder),
		maxWaiting: s.maxWaitingEndedRunners,
	}
	if !copyonwrite.CopiesShareData(s.endedRunnerFoldersParentFolder) {
		log.Info(
			"removes the folders of ended runners without caching their images, " +
				"because the storage makes full copies, so no runner would get them from the cache",
		)
		ended.removeAllUntilStopped(ctx)
		return nil
	}
	err := withChangedCache(ctx, s, func(cache *imageCache) error {
		if err := cache.recoverAfterStop(); err != nil {
			return err
		}
		cache.offerAndRemoveUnusedBlobs(false)
		return nil
	})
	if err != nil {
		return err
	}
	ended.takeAndFetchUntilStopped(ctx, s)
	return nil
}

func (e *endedRunners) takeAndFetchUntilStopped(ctx context.Context, s settings) {
	taking := newTakingIn(s, (*imageCache).keepWithinLimits)
	wake := make(chan struct{}, 1)
	fetchingDone := make(chan struct{})
	go func() {
		defer close(fetchingDone)
		newFetching(s).keepFetching(ctx, wake)
	}()
	for {
		e.queueArrived(ctx)
		e.removeBeyondLimit()
		if taking.takeWaiting(ctx) {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			<-fetchingDone
			return
		case <-time.After(endedRunnersCheckInterval):
		}
	}
}

func (e *endedRunners) removeAllUntilStopped(ctx context.Context) {
	for {
		for _, runnerFolder := range e.runnerFolders() {
			e.removeRunnerFolder(ctx, runnerFolder)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(endedRunnersCheckInterval):
		}
	}
}

func (e *endedRunners) runnerFolders() []string {
	entries, err := os.ReadDir(e.folder)
	if err != nil {
		log.Error("could not list the folders of ended runners", "error", err)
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

func (e *endedRunners) queueArrived(ctx context.Context) {
	for _, runnerFolder := range e.runnerFolders() {
		if ctx.Err() != nil {
			return
		}
		err := e.queue.add(endedRunnerEntryKind, runnerFolder, filepath.Join(e.folder, runnerFolder), e.records)
		if err != nil {
			log.Error(
				"could not take the records of an ended runner, so its images are not cached",
				"runner_folder", runnerFolder, "error", err,
			)
		}
		e.removeRunnerFolder(ctx, runnerFolder)
	}
}

func (e *endedRunners) removeRunnerFolder(ctx context.Context, runnerFolder string) {
	if err := copyonwrite.Remove(ctx, filepath.Join(e.folder, runnerFolder), nil); err != nil {
		log.Error("could not remove the folder of an ended runner", "runner_folder", runnerFolder, "error", err)
	}
}

func (e *endedRunners) removeBeyondLimit() {
	var waiting []string
	for _, entry := range e.queue.entries() {
		if entryKind(entry) == endedRunnerEntryKind {
			waiting = append(waiting, entry)
		}
	}
	for index := len(waiting) - 1; index >= e.maxWaiting; index-- {
		e.queue.remove(waiting[index])
		log.Info(
			"removed the records of an ended runner without caching its images, "+
				"because more ended runners wait than the setting MAX_WAITING_ENDED_RUNNERS allows",
			"entry", waiting[index],
		)
	}
}
