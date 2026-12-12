package main

import (
	"context"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/retrywait"

	"github.com/distribution/reference"
)

type takingIn struct {
	settings settings
	queue    recordQueue
	retry    *retrywait.Growing
}

func newTakingIn(s settings) *takingIn {
	return &takingIn{
		settings: s,
		queue:    newRecordQueue(s.cacheFolder),
		retry:    retrywait.NewGrowing(firstRetryWait, longestRetryWait),
	}
}

func (t *takingIn) takeWaiting(ctx context.Context) (wroteWantedList bool) {
	entries, err := t.queue.entries()
	if err == nil && len(entries) == 0 {
		t.retry.Reset()
		return false
	}
	if t.retry.HoldsBack(time.Now()) {
		return false
	}
	if err == nil {
		err = withChangedCache(ctx, t.settings, func(cache *imageCache) error {
			entries, err := t.queue.entries()
			if err != nil || len(entries) == 0 {
				return err
			}
			taken, wroteList, err := t.takeIn(ctx, cache, entries)
			wroteWantedList = wroteList
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := cache.applyTheRules(false); err != nil {
				return err
			}
			return t.queue.settle(taken...)
		})
	}
	if err != nil {
		t.tryAgainLater(ctx, err)
		return wroteWantedList
	}
	t.retry.Reset()
	return wroteWantedList
}

func (t *takingIn) tryAgainLater(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	t.retry.Grow(time.Now())
	log.Error("could not take the records that wait, so they are tried again later",
		"tried_again_in", t.retry.Wait(), "error", err)
}

func (t *takingIn) takeIn(
	ctx context.Context, cache *imageCache, entries []string,
) (taken []string, wroteWantedList bool, err error) {
	if len(entries) == 0 {
		return nil, false, nil
	}
	runner, err := cache.readRunnerImages()
	if err != nil {
		return nil, false, err
	}
	known := knownImages(runner, cache.Images)
	wanted := readWantedImages(t.settings.cacheFolder)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, false, nil
		}
		records := t.queue.read(entry)
		lastUses := lastUsesPerDocker(records, known)
		countUses(cache, lastUses)
		wanted.addFromEntry(entry, findWantedImages(cache, records, lastUses, runner))
		taken = append(taken, entry)
	}
	if ctx.Err() != nil {
		return nil, false, nil
	}
	wanted.dropNoLongerWanted(cache, time.Now())
	if err := wanted.write(); err != nil {
		return nil, false, err
	}
	return taken, true, nil
}

func lastUsesPerDocker(
	records map[string]imagecache.Records, known imagecache.KnownImages,
) map[string]imagecache.LastUses {
	lastUses := map[string]imagecache.LastUses{}
	for docker, dockerRecords := range records {
		lastUses[docker] = dockerRecords.LastUses(known)
	}
	return lastUses
}

func countUses(cache *imageCache, lastUses map[string]imagecache.LastUses) {
	for index, image := range cache.Images {
		for _, dockerLastUses := range lastUses {
			lastUse := dockerLastUses.Of(image.Digest, image.Layers)
			if lastUse.After(cache.Images[index].LastUsed) {
				cache.Images[index].LastUsed = lastUse
				log.Info("counted a use of a cached image", "image", image.Name, "used_at", lastUse)
			}
		}
	}
}

type latestPull struct {
	pull    imagecache.RecordedImage
	dockers []string
}

func latestPullPerName(records map[string]imagecache.Records) []latestPull {
	perDocker := map[string]map[string]imagecache.RecordedImage{}
	for _, docker := range []string{imagecache.RunnerDocker, imagecache.JobDocker} {
		perDocker[docker] = map[string]imagecache.RecordedImage{}
		for _, pull := range records[docker].Pulled {
			name := pull.Name.String()
			if earlier, found := perDocker[docker][name]; !found || pull.Time.After(earlier.Time) {
				perDocker[docker][name] = pull
			}
		}
	}
	latest := map[string]*latestPull{}
	var names []string
	for _, docker := range []string{imagecache.RunnerDocker, imagecache.JobDocker} {
		for name, pull := range perDocker[docker] {
			chosen := latest[name]
			switch {
			case chosen == nil:
				latest[name] = &latestPull{pull: pull, dockers: []string{docker}}
				names = append(names, name)
			case pull.Digest == chosen.pull.Digest:
				chosen.dockers = append(chosen.dockers, docker)
				chosen.pull.Time = latestTime(chosen.pull.Time, pull.Time)
			case pull.Time.After(chosen.pull.Time):
				*chosen = latestPull{pull: pull, dockers: []string{docker}}
			}
		}
	}
	slices.Sort(names)
	pulls := make([]latestPull, 0, len(names))
	for _, name := range names {
		pulls = append(pulls, *latest[name])
	}
	return pulls
}

func findWantedImages(
	cache *imageCache, records map[string]imagecache.Records, lastUses map[string]imagecache.LastUses,
	runner imagecache.RunnerImages,
) []wantedImage {
	var wanted []wantedImage
	now := time.Now()
	for _, latest := range latestPullPerName(records) {
		pull, name := latest.pull, latest.pull.Name.String()
		reference := imagecache.Reference{Name: name, Digest: pull.Digest}
		dockers := dockersToCacheFor(runner, pull.Name, pull.Digest, latest.dockers)
		if len(dockers) == 0 {
			continue
		}
		if cache.holds(reference) {
			cache.giveToDockers(reference, dockers, pull.Time)
			continue
		}
		if cached, found := cache.named(name); found && !pull.Time.After(cached.PulledAt) {
			continue
		}
		var lastUse time.Time
		for _, docker := range dockers {
			lastUse = latestTime(lastUse, lastUses[docker].Of(pull.Digest, pull.Layers))
		}
		if !cache.settings.limits.unusedTooLong(lastUse, now) {
			wanted = append(wanted, wantedImage{
				Name: name, Digest: pull.Digest, Layers: pull.Layers, Dockers: dockers, PulledAt: pull.Time,
				LastUse: lastUse, named: pull.Name,
			})
		}
	}
	return wanted
}

func dockersToCacheFor(
	runner imagecache.RunnerImages, named reference.Named, digest string, dockers []string,
) []string {
	if !runner.Contain(named, digest) {
		return dockers
	}
	return slices.DeleteFunc(slices.Clone(dockers), func(docker string) bool { return docker == imagecache.RunnerDocker })
}

func (c *imageCache) holds(reference imagecache.Reference) bool {
	return c.indexOf(reference) >= 0
}

func (c *imageCache) giveToDockers(
	reference imagecache.Reference, dockers []string, pulledAt time.Time,
) (changed bool) {
	image := &c.Images[c.indexOf(reference)]
	for _, docker := range dockers {
		if !image.IsFor(docker) {
			image.Dockers = append(image.Dockers, docker)
			changed = true
			log.Info("started to give a cached image to another Docker as well", "image", image.Name, "docker", docker)
		}
	}
	changed = changed || pulledAt.After(image.PulledAt)
	image.PulledAt = latestTime(image.PulledAt, pulledAt)
	return changed
}
