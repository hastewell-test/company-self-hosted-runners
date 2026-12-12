package main

import (
	"context"
	"path/filepath"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

func update(ctx context.Context, s settings) error {
	if err := withChangedCache(ctx, s, (*imageCache).recoverAfterStop); err != nil {
		return err
	}
	queueSlotRecords(s)
	newTakingIn(s, (*imageCache).keepWithinLimitsBeforeNewOffer).takeWaiting(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return withChangedCache(ctx, s, func(cache *imageCache) error {
		if err := cache.stopCachingRunnerImagesForTheRunnerDocker(); err != nil {
			return err
		}
		cache.offerAndRemoveUnusedBlobs(true)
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
		if err := queue.add(slotEntryKind, slot, slotFolder, s.records); err != nil {
			log.Error("could not take the records of the slot", "slot", slot, "error", err)
		}
	}
}
