package main

import (
	"context"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	"github.com/distribution/reference"
)

type takingIn struct {
	settings     settings
	queue        recordQueue
	finishChange func(*imageCache) error
}

func newTakingIn(s settings, finishChange func(*imageCache) error) *takingIn {
	return &takingIn{settings: s, queue: newRecordQueue(s.cacheFolder), finishChange: finishChange}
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
		if err := t.takeIn(ctx, entry, runner); err != nil {
			if ctx.Err() == nil {
				log.Error(
					"could not take the records that wait, so they wait for the next round",
					"entry", entry, "error", err,
				)
			}
			return tookAny
		}
		tookAny = true
	}
	return tookAny
}

func (t *takingIn) takeIn(ctx context.Context, entry string, runner imagecache.RunnerImages) error {
	records := t.queue.read(entry)
	err := withChangedCache(ctx, t.settings, func(cache *imageCache) error {
		lastUses := lastUsesPerDocker(records, cache.knownImages(runner))
		countUses(cache, lastUses)
		wanted := readWantedImages(t.settings.cacheFolder)
		wanted.addFromEntry(entry, findWantedImages(cache, records, lastUses, runner))
		wanted.dropNoLongerWanted(cache, time.Now())
		if err := wanted.write(); err != nil {
			return err
		}
		return t.finishChange(cache)
	})
	if err != nil {
		return err
	}
	t.queue.remove(entry)
	return nil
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
