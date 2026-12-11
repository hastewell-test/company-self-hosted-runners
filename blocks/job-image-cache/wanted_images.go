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
	Name         string
	Digest       string
	Dockers      []string
	PulledAt     time.Time
	LastUse      time.Time
	Sources      []string
	TimesStopped int
	named        reference.Named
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
	var parsed []wantedImage
	for _, image := range wanted.Images {
		if image.parseName() == nil {
			parsed = append(parsed, image)
		}
	}
	wanted.Images = parsed
	return wanted
}

func (w *wantedImage) parseName() error {
	named, err := imagecache.ParseImageName(w.Name)
	if err != nil {
		log.Error("no longer wants an image whose name is not well-formed", "image", w.Name, "error", err)
		return err
	}
	w.named = named
	return nil
}

func (w *wantedImages) write() error {
	return jsonfile.Write(w.file, w.Images)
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
		image.Sources = []string{entrySource(entry)}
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
	known.LastUse = latestTime(known.LastUse, image.LastUse)
	known.PulledAt = latestTime(known.PulledAt, image.PulledAt)
	known.Dockers = union(known.Dockers, image.Dockers)
	known.Sources = union(known.Sources, image.Sources)
}

func (w *wantedImages) dropNoLongerWanted(cache *imageCache, now time.Time) (listChanged, cacheChanged bool) {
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
	listChanged = len(kept) != len(w.Images)
	w.Images = kept
	return listChanged, cacheChanged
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
	case now.Sub(wanted.LastUse) > cache.settings.limits.maxUnused:
		return "no job used it for longer than the setting UNUSED_DAYS allows"
	}
	return ""
}

func (w *wantedImages) next(
	lastSource string, isSkipped func(wantedImage) bool,
) (index int, turn string, found bool) {
	var sources []string
	for _, wanted := range w.Images {
		if !isSkipped(wanted) {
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
		if isSkipped(wanted) || !slices.Contains(wanted.Sources, turn) {
			continue
		}
		if index < 0 || wanted.LastUse.After(w.Images[index].LastUse) {
			index = candidate
		}
	}
	return index, turn, true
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
	if err := os.Remove(imageInProgressFile(cacheFolder)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return durablefile.SyncFolder(cacheFolder)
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
