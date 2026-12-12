package main

import (
	"context"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/fileversion"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/retrywait"
)

type keepingTheCacheInOrder struct {
	settings settings
	noted    bool
	state    cacheState
	retry    *retrywait.Growing
	failedOn cacheProblems
}

type cacheState struct {
	versions        cacheVersions
	holdsImages     bool
	earliestLastUse time.Time
	problems        cacheProblems
	unreadable      error
}

type cacheVersions struct {
	imageList                     fileversion.Version
	blobsFolder                   fileversion.Version
	offersFolder                  fileversion.Version
	owedOfferWithEveryPartNewFile fileversion.Version
}

type cacheProblems struct {
	imagesUnusedTooLong           bool
	offerIsNotTheList             bool
	offerWithEveryPartNewOwed     bool
	beyondMaxSizeBesideEveryOffer bool
	leftoverOfferEntries          bool
	unusedBlobFiles               bool
	offersOrBlobsUnreadable       bool
}

func newKeepingTheCacheInOrder(s settings) *keepingTheCacheInOrder {
	return &keepingTheCacheInOrder{settings: s, retry: retrywait.NewGrowing(firstRetryWait, longestRetryWait)}
}

func (k *keepingTheCacheInOrder) bringInOrder(ctx context.Context) {
	now := time.Now()
	if ctx.Err() != nil || (!k.noted && k.retry.HoldsBack(now)) {
		return
	}
	if !k.noted || k.retry.IsDue(now) || readCacheVersions(k.settings) != k.state.versions {
		if err := withCacheToRead(ctx, k.settings, k.note); err != nil {
			k.noted = false
			k.tryAgainLater(ctx, err)
			return
		}
	}
	if k.state.problemsAt(k.settings.limits, now) == (cacheProblems{}) {
		k.retry.Reset()
		return
	}
	if !k.worthActingAt(now) {
		return
	}
	acted := false
	err := withChangedCache(ctx, k.settings, func(cache *imageCache) error {
		k.note(cache)
		if !k.worthActingAt(time.Now()) {
			return nil
		}
		acted = true
		if err := cache.applyTheRules(false); err != nil {
			k.noted = false
			return err
		}
		k.note(cache)
		return nil
	})
	if err == nil && k.state.problemsAt(k.settings.limits, time.Now()) == (cacheProblems{}) {
		k.retry.Reset()
		return
	}
	if err == nil && !acted {
		return
	}
	if err == nil && k.noted {
		err = k.state.unreadable
	}
	k.tryAgainLater(ctx, err)
}

func (k *keepingTheCacheInOrder) worthActingAt(now time.Time) bool {
	problems := k.state.problemsAt(k.settings.limits, now)
	return problems != (cacheProblems{}) && !(k.retry.HoldsBack(now) && problems.onlyAmong(k.failedOn))
}

func (k *keepingTheCacheInOrder) note(cache *imageCache) {
	everyOffer, unreadable := cache.blobsOfferedBeside(false)
	var leftoverOfferEntries, unusedBlobFiles []string
	if unreadable == nil {
		leftoverOfferEntries, unreadable = cache.offers.leftovers()
	}
	if unreadable == nil {
		unusedBlobFiles, unreadable = cache.unusedBlobFilesBeside(everyOffer)
	}
	k.state = cacheState{
		versions:    readCacheVersions(k.settings),
		holdsImages: len(cache.Images) > 0,
		problems: cacheProblems{
			offerIsNotTheList:             !cache.offers.offersExactly(cache.offeredImages()),
			offerWithEveryPartNewOwed:     cache.offers.owesOfferWithEveryPartNew(),
			beyondMaxSizeBesideEveryOffer: unreadable == nil && !fitsWithin(cache.Images, everyOffer, cache.settings.limits.maxBytes),
			leftoverOfferEntries:          len(leftoverOfferEntries) > 0,
			unusedBlobFiles:               len(unusedBlobFiles) > 0,
			offersOrBlobsUnreadable:       unreadable != nil,
		},
		unreadable: unreadable,
	}
	if k.state.holdsImages {
		k.state.earliestLastUse = slices.MinFunc(cache.Images, func(a, b imagecache.Image) int {
			return a.LastUsed.Compare(b.LastUsed)
		}).LastUsed
	}
	k.noted = true
}

func (k *keepingTheCacheInOrder) tryAgainLater(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	now := time.Now()
	k.retry.Grow(now)
	details := []any{"tried_again_in", k.retry.Wait()}
	if err != nil {
		details = append(details, "error", err)
	}
	k.failedOn = cacheProblems{}
	if k.noted {
		k.failedOn = k.state.problemsAt(k.settings.limits, now)
		details = append(details,
			"images_unused_too_long", k.failedOn.imagesUnusedTooLong,
			"offer_is_not_the_list", k.failedOn.offerIsNotTheList,
			"offer_with_every_part_new_owed", k.failedOn.offerWithEveryPartNewOwed,
			"beyond_max_size_beside_every_offer", k.failedOn.beyondMaxSizeBesideEveryOffer,
			"leftover_offer_entries", k.failedOn.leftoverOfferEntries,
			"unused_blob_files", k.failedOn.unusedBlobFiles,
			"offers_or_blobs_unreadable", k.failedOn.offersOrBlobsUnreadable,
		)
	}
	log.Error("could not bring the image cache in order, so it is tried again later", details...)
}

func readCacheVersions(s settings) cacheVersions {
	offers := newOffers(s)
	return cacheVersions{
		imageList:                     fileversion.Read(imagecache.ImageListFile(s.cacheFolder)),
		blobsFolder:                   fileversion.Read(imagecache.BlobsFolder(s.cacheFolder)),
		offersFolder:                  fileversion.Read(offers.folder),
		owedOfferWithEveryPartNewFile: fileversion.Read(offers.owedOfferWithEveryPartNewFile),
	}
}

func (s cacheState) problemsAt(l limits, now time.Time) cacheProblems {
	problems := s.problems
	problems.imagesUnusedTooLong = s.holdsImages && l.unusedTooLong(s.earliestLastUse, now)
	return problems
}

func (p cacheProblems) onlyAmong(known cacheProblems) bool {
	return (!p.imagesUnusedTooLong || known.imagesUnusedTooLong) &&
		(!p.offerIsNotTheList || known.offerIsNotTheList) &&
		(!p.offerWithEveryPartNewOwed || known.offerWithEveryPartNewOwed) &&
		(!p.beyondMaxSizeBesideEveryOffer || known.beyondMaxSizeBesideEveryOffer) &&
		(!p.leftoverOfferEntries || known.leftoverOfferEntries) &&
		(!p.unusedBlobFiles || known.unusedBlobFiles) &&
		(!p.offersOrBlobsUnreadable || known.offersOrBlobsUnreadable)
}
