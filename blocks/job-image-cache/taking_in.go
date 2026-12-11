package main

import (
	"context"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	"github.com/distribution/reference"
)

type takingIn struct {
	settings settings
	queue    recordQueue
}

func newTakingIn(s settings) *takingIn {
	return &takingIn{settings: s, queue: newRecordQueue(s.cacheFolder)}
}

func (t *takingIn) takeWaiting(ctx context.Context) (tookAny bool) {
	entries := t.queue.entries()
	if len(entries) == 0 {
		return false
	}
	runner, err := imagecache.ReadRunnerImages(t.settings.runnerImagesFolder)
	if err != nil {
		log.Error("could not take the waiting records", "error", err)
		return false
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return tookAny
		}
		t.takeIn(ctx, entry, runner)
		tookAny = true
	}
	return tookAny
}

func (t *takingIn) takeIn(ctx context.Context, entry string, runner imagecache.RunnerImages) {
	records := t.queue.read(entry)
	err := withChangedCache(ctx, t.settings, func(cache *imageCache) error {
		known := cache.knownImages(runner)
		countUses(cache, records, known)
		wanted := readWantedImages(t.settings.cacheFolder)
		wanted.addFromEntry(entry, findWantedImages(cache, records, known, runner))
		wanted.dropNoLongerWanted(cache, time.Now())
		if err := wanted.write(); err != nil {
			return err
		}
		return cache.keepWithinLimits()
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Error("could not take the records that wait", "entry", entry, "error", err)
	}
	t.queue.remove(entry)
}

func countUses(cache *imageCache, records map[string]imagecache.Records, known imagecache.KnownImages) {
	for index, image := range cache.Images {
		for _, dockerRecords := range records {
			lastUse := dockerRecords.LastUse(image.Digest, image.Layers, known)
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
	cache *imageCache, records map[string]imagecache.Records, known imagecache.KnownImages,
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
			lastUse = latestTime(lastUse, records[docker].LastUse(pull.Digest, pull.Layers, known))
		}
		if now.Sub(lastUse) <= cache.settings.limits.maxUnused {
			wanted = append(wanted, wantedImage{
				Name: name, Digest: pull.Digest, Dockers: dockers, PulledAt: pull.Time, LastUse: lastUse,
				named: pull.Name,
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
