package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/retrywait"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

const (
	roundInterval    = 5 * time.Second
	firstRetryWait   = time.Minute
	longestRetryWait = 24 * time.Hour
)

type endedRunners struct {
	folder        string
	records       imagecache.RecordsInStorage
	queue         recordQueue
	maxWaiting    int
	takesRecords  bool
	listing       *retrywait.Growing
	clearingWaits map[string]*retrywait.Growing
	queueTidying  *retrywait.Growing
}

func newEndedRunners(s settings, takesRecords bool) *endedRunners {
	return &endedRunners{
		folder:        s.endedRunnerFoldersParentFolder,
		records:       s.records,
		queue:         newRecordQueue(s.cacheFolder),
		maxWaiting:    s.maxWaitingEndedRunners,
		takesRecords:  takesRecords,
		listing:       retrywait.NewGrowing(firstRetryWait, longestRetryWait),
		clearingWaits: map[string]*retrywait.Growing{},
		queueTidying:  retrywait.NewGrowing(firstRetryWait, longestRetryWait),
	}
}

func takeFromEndedRunners(ctx context.Context, s settings, _ *health.Problems) error {
	if err := os.MkdirAll(s.endedRunnerFoldersParentFolder, 0o755); err != nil {
		return fmt.Errorf("could not make the folder of ended runners: %w", err)
	}
	keepingInOrder := newKeepingTheCacheInOrder(s)
	if !copyonwrite.CopiesShareData(s.endedRunnerFoldersParentFolder) {
		log.Info(
			"removes the folders of ended runners without caching their images, " +
				"because the storage makes full copies, so no runner would get them from the cache",
		)
		ended := newEndedRunners(s, false)
		inRoundsUntilStopped(ctx, func() {
			ended.clearArrived(ctx)
			keepingInOrder.bringInOrder(ctx)
		})
		return nil
	}
	if err := withChangedCache(ctx, s, (*imageCache).recoverAfterStop); err != nil {
		return err
	}
	ended := newEndedRunners(s, true)
	taking := newTakingIn(s)
	wakeFetching, fetchingDone := startFetching(ctx, s)
	inRoundsUntilStopped(ctx, func() {
		ended.clearArrived(ctx)
		if taking.takeWaiting(ctx) {
			wakeFetching()
		}
		keepingInOrder.bringInOrder(ctx)
	})
	<-fetchingDone
	return nil
}

func inRoundsUntilStopped(ctx context.Context, round func()) {
	for ctx.Err() == nil {
		round()
		select {
		case <-ctx.Done():
		case <-time.After(roundInterval):
		}
	}
}

func startFetching(ctx context.Context, s settings) (wake func(), done <-chan struct{}) {
	woken := make(chan struct{}, 1)
	fetchingDone := make(chan struct{})
	go func() {
		defer close(fetchingDone)
		newFetching(s).keepFetching(ctx, woken)
	}()
	wake = func() {
		select {
		case woken <- struct{}{}:
		default:
		}
	}
	return wake, fetchingDone
}

func (e *endedRunners) clearArrived(ctx context.Context) {
	if e.listing.HoldsBack(time.Now()) {
		return
	}
	arrived, err := e.arrivedInEndedFolder()
	if err != nil {
		if ctx.Err() == nil {
			e.listing.Grow(time.Now())
			log.Error("could not list the folders of ended runners, so they are listed again later",
				"tried_again_in", e.listing.Wait(), "error", err)
		}
		return
	}
	e.listing.Reset()
	names := make([]string, 0, len(arrived))
	for _, entry := range arrived {
		names = append(names, entry.Name())
	}
	for name := range e.clearingWaits {
		if !slices.Contains(names, name) {
			delete(e.clearingWaits, name)
		}
	}
	for _, entry := range arrived {
		if ctx.Err() != nil {
			return
		}
		if wait := e.clearingWaits[entry.Name()]; wait != nil && wait.HoldsBack(time.Now()) {
			continue
		}
		if err := e.clearEntry(ctx, entry); err != nil {
			e.tryAgainLater(ctx, entry.Name(), err)
			continue
		}
		delete(e.clearingWaits, entry.Name())
	}
	if e.takesRecords && ctx.Err() == nil {
		e.tidyQueue(ctx, names)
	}
}

func (e *endedRunners) arrivedInEndedFolder() ([]os.DirEntry, error) {
	entries, err := os.ReadDir(e.folder)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(entry os.DirEntry) bool {
		return runnerfolder.IsUnfinishedHandOver(entry.Name())
	}), nil
}

func (e *endedRunners) clearEntry(ctx context.Context, arrived os.DirEntry) error {
	name := arrived.Name()
	entry, kind, source, isHandOver := handOverEntry(name)
	isHandOver = isHandOver && arrived.IsDir()
	var queueErr error
	if e.takesRecords && isHandOver {
		var err error
		if queueErr, err = e.queueRecords(entry, kind, source, name); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := copyonwrite.Remove(ctx, filepath.Join(e.folder, name), nil); err != nil {
		return errors.Join(queueErr, err)
	}
	switch {
	case queueErr != nil && kind == slotEntryKind:
		log.Error(
			"could not take the records of a slot, "+
				"so its uses reach the cache with its next job end or at the next host start",
			"slot", source, "error", queueErr,
		)
	case queueErr != nil:
		log.Error(
			"could not take the records of an ended runner, so its images are not cached",
			"runner_folder", name, "error", queueErr,
		)
	case !isHandOver:
		log.Warn("removed an entry of the folder of ended runners that is not a hand-over, without taking records",
			"runner_folder", name)
	}
	return nil
}

func (e *endedRunners) queueRecords(entry, kind, source, runnerFolder string) (queueErr, err error) {
	queue, err := e.queue.state()
	if err != nil || queue.knowsHandOver(entry) {
		return nil, err
	}
	switch {
	case kind == slotEntryKind && queue.holdsNewerOfSlot(entry):
		log.Info("left out records of a slot that newer records of the slot replace",
			"slot", source, "runner_folder", runnerFolder)
		return nil, nil
	case kind == endedRunnerEntryKind && queue.countWaitingEndedRunners() >= e.maxWaiting:
		return e.dropBeyondLimit(entry), nil
	}
	return e.queue.add(entry, filepath.Join(e.folder, runnerFolder), e.records), nil
}

func (e *endedRunners) dropBeyondLimit(entry string) error {
	if err := e.queue.settle(entry); err != nil {
		return err
	}
	log.Info(
		"removed the records of an ended runner without caching its images, "+
			"because more ended runners wait than the setting MAX_WAITING_ENDED_RUNNERS allows",
		"entry", entry,
	)
	return nil
}

func (e *endedRunners) tryAgainLater(ctx context.Context, name string, err error) {
	if ctx.Err() != nil {
		return
	}
	wait := e.clearingWaits[name]
	if wait == nil {
		wait = retrywait.NewGrowing(firstRetryWait, longestRetryWait)
		e.clearingWaits[name] = wait
	}
	wait.Grow(time.Now())
	log.Error("could not clear an entry of the folder of ended runners, so it is tried again later",
		"runner_folder", name, "tried_again_in", wait.Wait(), "error", err)
}

func (e *endedRunners) tidyQueue(ctx context.Context, arrived []string) {
	if e.queueTidying.HoldsBack(time.Now()) {
		return
	}
	err := errors.Join(e.queue.forgetSettledHandOversNotIn(arrived), e.dropExcessBeyondLimit())
	if err == nil {
		e.queueTidying.Reset()
		return
	}
	if ctx.Err() != nil {
		return
	}
	e.queueTidying.Grow(time.Now())
	log.Error("could not tidy the records that wait, so they are tidied again later",
		"tried_again_in", e.queueTidying.Wait(), "error", err)
}

func (e *endedRunners) dropExcessBeyondLimit() error {
	entries, err := e.queue.entries()
	if err != nil {
		return err
	}
	var waiting []string
	for _, entry := range entries {
		if entryKind(entry) == endedRunnerEntryKind {
			waiting = append(waiting, entry)
		}
	}
	var failed []error
	for index := len(waiting) - 1; index >= e.maxWaiting; index-- {
		failed = append(failed, e.dropBeyondLimit(waiting[index]))
	}
	return errors.Join(failed...)
}
