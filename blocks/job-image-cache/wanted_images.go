package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"github.com/distribution/reference"
)

const (
	attemptsPerWantedImage   = 2
	mostWantedImagesPerEntry = 256
	mostWantedImages         = 1024
)

type wantedImage struct {
	Name              string
	Digest            string
	Layers            []string
	Dockers           []string
	PulledAt          time.Time
	LastUse           time.Time
	Sources           []string
	TimesStopped      int
	RegistryProblemAt time.Time
	named             reference.Named
}

func (w wantedImage) reference() imagecache.Reference {
	return imagecache.Reference{Name: w.Name, Digest: w.Digest}
}

type wantedImages struct {
	file   string
	Images []wantedImage
}

func readWantedImages(cacheFolder string) *wantedImages {
	wanted := &wantedImages{file: filepath.Join(cacheFolder, "wanted-images.json")}
	data, err := os.ReadFile(wanted.file)
	if os.IsNotExist(err) {
		return wanted
	}
	if err == nil {
		err = json.Unmarshal(data, &wanted.Images)
	}
	if err != nil {
		log.Error("could not read the list of wanted images, so no image counts as wanted", "error", err)
		wanted.Images = nil
	}
	var wellFormed []wantedImage
	for _, image := range wanted.Images {
		named, problem := image.wellFormedName()
		if problem != "" {
			log.Error("no longer wants an image whose list entry is not well-formed", "image", image.Name,
				"digest", image.Digest, "dockers", image.Dockers, "reason", problem)
			continue
		}
		image.named = named
		wellFormed = append(wellFormed, image)
	}
	wanted.Images = wellFormed
	return wanted
}

func (w wantedImage) wellFormedName() (named reference.Named, problem string) {
	if !imagecache.AreDockers(w.Dockers) {
		return nil, "its Dockers are not one or more of the known Dockers, each once"
	}
	named, err := w.reference().WellFormedName()
	if err != nil {
		return nil, err.Error()
	}
	return named, ""
}

func (w *wantedImages) write() error {
	return jsonfile.WriteList(w.file, w.Images)
}

func (w *wantedImages) addFromEntry(entry string, images []wantedImage) {
	sortNewestLastUseFirst(images)
	if len(images) > mostWantedImagesPerEntry {
		log.Info(
			"does not want the pulled images of the entry with the oldest last uses, "+
				"because one entry asks for at most a fixed number of images",
			"entry", entry, "images_not_wanted", len(images)-mostWantedImagesPerEntry, "most", mostWantedImagesPerEntry,
		)
		images = images[:mostWantedImagesPerEntry]
	}
	for _, image := range images {
		image.Sources = []string{entryKindAndSource(entry)}
		w.add(image)
	}
	if len(w.Images) > mostWantedImages {
		sortNewestLastUseFirst(w.Images)
		log.Info(
			"no longer wants the wanted images with the oldest last uses, "+
				"because the cache wants at most a fixed number of images at a time",
			"entry", entry, "images_not_wanted", len(w.Images)-mostWantedImages, "most", mostWantedImages,
		)
		w.Images = w.Images[:mostWantedImages]
	}
}

func sortNewestLastUseFirst(images []wantedImage) {
	slices.SortStableFunc(images, func(a, b wantedImage) int { return b.LastUse.Compare(a.LastUse) })
}

func (w *wantedImages) add(image wantedImage) {
	index := w.indexOf(image.reference())
	if index < 0 {
		w.Images = append(w.Images, image)
		log.Info("wants to cache a pulled image", "image", image.Name, "digest", image.Digest)
		return
	}
	known := &w.Images[index]
	if len(known.Layers) == 0 {
		known.Layers = image.Layers
	}
	known.LastUse = latestTime(known.LastUse, image.LastUse)
	known.PulledAt = latestTime(known.PulledAt, image.PulledAt)
	known.Dockers = union(known.Dockers, image.Dockers)
	known.Sources = union(known.Sources, image.Sources)
}

func (w *wantedImages) dropNoLongerWanted(cache *imageCache, now time.Time) (listChanged, cacheChanged bool) {
	lastUseRose := w.takeLastUsesOfCachedImagesBuiltOn(cache)
	cachedByName := map[string]imagecache.Image{}
	for _, image := range cache.Images {
		cachedByName[image.Name] = image
	}
	var kept []wantedImage
	for _, wanted := range w.Images {
		reason := whyNoLongerWanted(cache, cachedByName, wanted, now)
		if reason == "" {
			kept = append(kept, wanted)
			continue
		}
		if cached, found := cachedByName[wanted.Name]; found && cached.Digest == wanted.Digest {
			cacheChanged = cache.giveToDockers(wanted.reference(), wanted.Dockers, wanted.PulledAt) || cacheChanged
		}
		log.Info("no longer wants to cache an image", "image", wanted.Name, "digest", wanted.Digest, "reason", reason)
	}
	listChanged = lastUseRose || len(kept) != len(w.Images)
	w.Images = kept
	return listChanged, cacheChanged
}

func (w *wantedImages) takeLastUsesOfCachedImagesBuiltOn(cache *imageCache) (lastUseRose bool) {
	runner, err := cache.readRunnerImages()
	if err != nil {
		log.Error("could not read the runner images, so this time no wanted image takes the last use of "+
			"the cached images built on it", "error", err)
		return false
	}
	lastUses := knownImages(runner, cache.Images).LastUsesFromHeldImages()
	for index, image := range w.Images {
		if lastUse := lastUses.Of(image.Digest, image.Layers); lastUse.After(image.LastUse) {
			w.Images[index].LastUse = lastUse
			lastUseRose = true
		}
	}
	return lastUseRose
}

func whyNoLongerWanted(
	cache *imageCache, cachedByName map[string]imagecache.Image, wanted wantedImage, now time.Time,
) string {
	cached, found := cachedByName[wanted.Name]
	switch {
	case found && cached.Digest == wanted.Digest:
		return "the cache holds it"
	case found && !cached.PulledAt.Before(wanted.PulledAt):
		return "the cache holds a newer pull of its name"
	case cache.settings.limits.unusedTooLong(wanted.LastUse, now):
		return "no job used it for longer than the setting UNUSED_DAYS allows"
	}
	return ""
}

func (w *wantedImages) next(
	lastSource string, isHeldBack func(wantedImage) bool,
) (index int, turn string, found bool) {
	var sources []string
	for _, wanted := range w.Images {
		if !isHeldBack(wanted) {
			sources = union(sources, wanted.Sources)
		}
	}
	if len(sources) == 0 {
		return 0, "", false
	}
	slices.Sort(sources)
	turn = sources[0]
	for _, source := range sources {
		if source > lastSource {
			turn = source
			break
		}
	}
	index = -1
	for candidate, wanted := range w.Images {
		if isHeldBack(wanted) || !slices.Contains(wanted.Sources, turn) {
			continue
		}
		if index < 0 || goesBefore(wanted, w.Images[index]) {
			index = candidate
		}
	}
	return index, turn, true
}

func goesBefore(a, b wantedImage) bool {
	if !a.RegistryProblemAt.Equal(b.RegistryProblemAt) {
		return a.RegistryProblemAt.Before(b.RegistryProblemAt)
	}
	return a.LastUse.After(b.LastUse)
}

func (w *wantedImages) indexOf(reference imagecache.Reference) int {
	return slices.IndexFunc(w.Images, func(wanted wantedImage) bool { return wanted.reference() == reference })
}

func (w *wantedImages) remove(reference imagecache.Reference) bool {
	index := w.indexOf(reference)
	if index >= 0 {
		w.Images = slices.Delete(w.Images, index, index+1)
	}
	return index >= 0
}

func imageInProgressFile(cacheFolder string) string {
	return filepath.Join(cacheFolder, "wanted-image-in-progress.json")
}

func noteImageInProgress(cacheFolder string, reference imagecache.Reference) error {
	return jsonfile.Write(imageInProgressFile(cacheFolder), reference)
}

func forgetImageInProgress(cacheFolder string) error {
	return durablefile.Remove(imageInProgressFile(cacheFolder))
}

func (w *wantedImages) dropImageLeftInProgress(cacheFolder string) error {
	data, err := os.ReadFile(imageInProgressFile(cacheFolder))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var inProgress imagecache.Reference
	if err == nil {
		err = json.Unmarshal(data, &inProgress)
	}
	if err != nil {
		log.Error("could not read which wanted image was in progress, so none counts as left in progress", "error", err)
	} else if w.remove(inProgress) {
		log.Info(
			"no longer wants to cache an image, because the cache stopped without finishing it",
			"image", inProgress.Name, "digest", inProgress.Digest,
		)
		if err := w.write(); err != nil {
			return err
		}
	}
	return forgetImageInProgress(cacheFolder)
}

func latestTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func union(values, more []string) []string {
	for _, value := range more {
		if !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	return values
}
