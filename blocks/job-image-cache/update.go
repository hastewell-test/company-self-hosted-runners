package main

import (
	"context"
	"path/filepath"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

func update(ctx context.Context, s settings) error {
	if err := withChangedCache(ctx, s, (*imageCache).recoverAfterStop); err != nil {
		return err
	}
	queueSlotRecords(s)
	taking := newTakingIn(s)
	return withChangedCache(ctx, s, func(cache *imageCache) error {
		runner, err := cache.readRunnerImages()
		if err != nil {
			log.Error(
				"could not read the runner images, so the cache takes no waiting records "+
					"and checks no cached image for having become a runner image",
				"error", err,
			)
			return cache.applyTheRules(true)
		}
		var taken []string
		entries, err := taking.queue.entries()
		if err == nil {
			taken, _, err = taking.takeIn(ctx, cache, entries)
		}
		if err != nil {
			log.Error("could not take the records that wait, so they are taken at a later round", "error", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cache.stopCachingForTheRunnerDocker(runner)
		if err := stopWantingForTheRunnerDocker(readWantedImages(s.cacheFolder), runner); err != nil {
			return err
		}
		if err := cache.applyTheRules(true); err != nil {
			return err
		}
		if err := taking.queue.settle(taken...); err != nil {
			log.Error("could not note the records that were taken, so they are taken again later", "error", err)
		}
		return nil
	})
}

func queueSlotRecords(s settings) {
	if s.slotFoldersParentFolder == "" {
		return
	}
	slots, err := runnerfolder.Slots(s.slotFoldersParentFolder)
	if err != nil {
		log.Error("could not list the slots, so the cache takes no records from them", "error", err)
		return
	}
	queue := newRecordQueue(s.cacheFolder)
	for _, slot := range slots {
		slotFolder := filepath.Join(s.slotFoldersParentFolder, slot)
		if !copyonwrite.CopiesShareDataTestedIn(slotFolder, s.cacheFolder) {
			log.Info(
				"took no records from the slot, because its storage makes full copies, "+
					"so no runner would get the images from the cache",
				"slot", slot,
			)
			continue
		}
		if err := queue.add(entryName(time.Now(), slotEntryKind, slot), slotFolder, s.records); err != nil {
			log.Error("could not take the records of the slot", "slot", slot, "error", err)
		}
	}
}
