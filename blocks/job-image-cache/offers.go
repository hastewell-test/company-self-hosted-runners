package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
)

const (
	offersFolderName                  = "offers-to-persisted-runners"
	unfinishedOfferSuffix             = ".new"
	owedOfferWithEveryPartNewFileName = "owed-offer-with-every-part-new"
)

type offers struct {
	folder                        string
	owedOfferWithEveryPartNewFile string
}

func newOffers(s settings) offers {
	return offers{
		folder:                        filepath.Join(s.cacheFolder, offersFolderName),
		owedOfferWithEveryPartNewFile: filepath.Join(s.cacheFolder, owedOfferWithEveryPartNewFileName),
	}
}

func (o offers) currentID() (string, error) {
	id, err := os.Readlink(filepath.Join(o.folder, imagecache.CurrentOfferLink))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return id, err
}

func (o offers) current() (imagecache.Offer, bool) {
	id, err := o.currentID()
	if err != nil || id == "" {
		return imagecache.Offer{}, false
	}
	offer, err := imagecache.ReadOffer(filepath.Join(o.folder, id))
	return offer, err == nil
}

func (o offers) offersExactly(images []imagecache.Image) bool {
	offer, found := o.current()
	if !found || len(offer.Images) != len(images) {
		return false
	}
	offered := map[imagecache.Reference][]string{}
	for _, image := range offer.Images {
		offered[image.Reference()] = image.Dockers
	}
	for _, image := range images {
		dockers, found := offered[image.Reference()]
		if !found || !slices.Equal(dockers, imagecache.DockersInOrder(image.Dockers)) {
			return false
		}
	}
	return true
}

func (o offers) parts(id string, images []imagecache.Image, everyPartNew bool) map[string]string {
	current, found := o.current()
	parts := map[string]string{}
	for _, docker := range imagecache.Dockers {
		parts[docker] = id
		if !everyPartNew && found && slices.Equal(referencesFor(docker, current.Images), referencesFor(docker, images)) {
			parts[docker] = current.Parts[docker]
		}
	}
	return parts
}

type offeredOrCached interface {
	IsFor(docker string) bool
	Reference() imagecache.Reference
}

func referencesFor[Image offeredOrCached](docker string, images []Image) []imagecache.Reference {
	var references []imagecache.Reference
	for _, image := range images {
		if image.IsFor(docker) {
			references = append(references, image.Reference())
		}
	}
	imagecache.SortReferences(references)
	return references
}

func (o offers) entries() (current string, others []os.DirEntry, err error) {
	if current, err = o.currentID(); err != nil {
		return "", nil, err
	}
	entries, err := os.ReadDir(o.folder)
	if errors.Is(err, fs.ErrNotExist) {
		return current, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.Name() != imagecache.CurrentOfferLink {
			others = append(others, entry)
		}
	}
	return current, others, nil
}

func (o offers) leftovers() ([]string, error) {
	current, entries, err := o.entries()
	var leftovers []string
	for _, entry := range entries {
		if entry.Name() != current {
			leftovers = append(leftovers, entry.Name())
		}
	}
	return leftovers, err
}

func (o offers) blobsLinkedBy(isCounted func(offer, current string) bool) (map[string]int64, error) {
	current, entries, err := o.entries()
	if err != nil {
		return nil, err
	}
	linked := map[string]int64{}
	for _, entry := range entries {
		offer := entry.Name()
		if !entry.IsDir() || !isCounted(offer, current) {
			continue
		}
		if err := addBlobsLinkedByOffer(linked, filepath.Join(o.folder, offer)); err != nil {
			return nil, err
		}
	}
	return linked, nil
}

func addBlobsLinkedByOffer(linked map[string]int64, offerFolder string) error {
	layouts, err := readFolderIfThere(filepath.Join(offerFolder, imagecache.ImageLayoutsFolder))
	if err != nil {
		return err
	}
	for _, layout := range layouts {
		blobsFolder := imagelayout.BlobsFolder(filepath.Join(offerFolder, imagecache.ImageLayoutsFolder, layout.Name()))
		blobs, err := readFolderIfThere(blobsFolder)
		if err != nil {
			return err
		}
		for _, blob := range blobs {
			info, err := blob.Info()
			if err != nil {
				return err
			}
			linked["sha256:"+blob.Name()] = info.Size()
		}
	}
	return nil
}

func readFolderIfThere(folder string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func (o offers) rebuild(cache *imageCache, everyPartNew bool) error {
	if err := durablefile.MakeFolder(o.folder); err != nil {
		return err
	}
	id := strconv.FormatInt(time.Now().UnixNano(), 10)
	building := filepath.Join(o.folder, id+unfinishedOfferSuffix)
	if err := os.RemoveAll(building); err != nil {
		return err
	}
	offered := cache.offeredImages()
	if err := o.build(cache, building, id, o.parts(id, offered, everyPartNew), offered); err != nil {
		os.RemoveAll(building)
		return err
	}
	if err := durablefile.Rename(building, filepath.Join(o.folder, id)); err != nil {
		os.RemoveAll(building)
		return err
	}
	if err := o.makeCurrent(id); err != nil {
		os.RemoveAll(filepath.Join(o.folder, id))
		return err
	}
	if everyPartNew {
		if err := durablefile.Remove(o.owedOfferWithEveryPartNewFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Error(
				"could not note that the offer with every part new was made, so it is made again later",
				"error", err,
			)
		}
	}
	if err := o.removeAllButCurrent(); err != nil {
		log.Error("could not read the offers, so the earlier offers are removed later", "error", err)
	}
	log.Info("offered the cached images to the persisted runners", "offer", id, "images", len(offered))
	return nil
}

func (o offers) noteOfferWithEveryPartNewOwed() error {
	return durablefile.Write(o.owedOfferWithEveryPartNewFile, nil)
}

func (o offers) owesOfferWithEveryPartNew() bool {
	_, err := os.Lstat(o.owedOfferWithEveryPartNewFile)
	return err == nil
}

func (o offers) build(
	cache *imageCache, folder, id string, parts map[string]string, offered []imagecache.Image,
) error {
	laidOut, err := cache.WriteImageLayouts(folder, offered)
	if err != nil {
		return err
	}
	if err := imagecache.WriteOffer(folder, imagecache.OfferOf(id, parts, laidOut)); err != nil {
		return err
	}
	return durablefile.SyncEverythingIn(folder)
}

func (o offers) makeCurrent(id string) error {
	link := filepath.Join(o.folder, imagecache.CurrentOfferLink)
	if err := os.Remove(link + ".new"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(id, link+".new"); err != nil {
		return err
	}
	return durablefile.Rename(link+".new", link)
}

func (o offers) removeAllButCurrent() error {
	leftovers, err := o.leftovers()
	if err != nil {
		return err
	}
	for _, leftover := range leftovers {
		if err := os.RemoveAll(filepath.Join(o.folder, leftover)); err != nil {
			log.Error(
				"could not remove an earlier offer, so it counts beside the cached images until it is removed",
				"offer", leftover, "error", err,
			)
		}
	}
	return nil
}
