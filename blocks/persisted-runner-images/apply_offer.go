package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
)

func applyOffer(ctx context.Context, s settings) error {
	given, err := readGivenImages(s.givenImagesListFile)
	if err != nil {
		return err
	}
	if err := given.dropThoseWhoseNamesMoved(ctx); err != nil {
		return err
	}
	if err := giveOfferedImages(ctx, s, given); err != nil {
		return err
	}
	return given.dropThoseWhoseNamesMoved(ctx)
}

func giveOfferedImages(ctx context.Context, s settings, given *givenImages) error {
	offerFolder, offer, notApplied := currentOfferIfNotApplied(s)
	if !notApplied {
		return nil
	}
	records, err := readSlotRecords(ctx, s)
	recordsRead := err == nil
	if !recordsRead {
		log.Warn("could not read the records of the slot, so no name is moved to an offered image",
			"offer", offer.ID, "error", err)
	}
	for _, image := range offer.Images {
		replaceable := []string{}
		if recordsRead {
			replaceable = imagecache.ReplaceableDigests(image, given.images, records)
		}
		if gaveErr := giveIfLackingOrReplaceable(ctx, offerFolder, offer, image, given, replaceable); gaveErr != nil {
			log.Error("could not give every offered image, so the offer is applied again at the next start",
				"offer", offer.ID, "error", gaveErr)
			return nil
		}
	}
	if stillCurrent, readErr := imagecache.ReadOffer(offerFolder); readErr != nil || stillCurrent.ID != offer.ID {
		return nil
	}
	return noteOfferApplied(s.offerLoadedFile, offer.ID)
}

func currentOfferIfNotApplied(s settings) (folder string, offer imagecache.Offer, notApplied bool) {
	id, err := os.Readlink(filepath.Join(s.offersFolder, imagecache.CurrentOfferLink))
	if err != nil {
		return "", offer, false
	}
	folder = filepath.Join(s.offersFolder, id)
	offer, err = imagecache.ReadOffer(folder)
	if err != nil || offer.ID == offerApplied(s.offerLoadedFile) {
		return folder, offer, false
	}
	return folder, offer, true
}

func giveIfLackingOrReplaceable(
	ctx context.Context, offerFolder string, offer imagecache.Offer, image imagecache.OfferedImage,
	given *givenImages, replaceable []string,
) error {
	named, err := imageNamedBy(ctx, image.Name)
	if err != nil {
		return err
	}
	lacking := !named.held
	replacing := named.digest != "" && named.digest != image.Digest && slices.Contains(replaceable, named.digest)
	if lacking || replacing {
		giveImage(ctx, offerFolder, offer, image, given)
	}
	return nil
}

func giveImage(
	ctx context.Context, offerFolder string, offer imagecache.Offer, image imagecache.OfferedImage, given *givenImages,
) {
	name, err := imagecache.ParseImageName(image.Name)
	if err != nil {
		log.Error("could not read the name of an offered image, so it is not given", "image", image.Name, "error", err)
		return
	}
	entry := imagecache.GivenImage{Time: time.Now().UTC(), Digest: image.Digest, Name: name}
	if err := given.add(entry); err != nil {
		log.Error("could not give an offered image", "image", image.Name, "error", err)
		return
	}
	if err := loadLayout(ctx, imagecache.LayoutOfOfferedImage(offerFolder, image)); err != nil {
		removeErr := given.remove(entry)
		log.Error("could not load an image of the offer", "image", image.Name, "digest", image.Digest,
			"offer", offer.ID, "error", errors.Join(err, removeErr))
	}
}

func offerApplied(file string) string {
	data, _ := os.ReadFile(file)
	return strings.TrimRight(string(data), "\n")
}

func noteOfferApplied(file, id string) error {
	if err := durablefile.Write(file, []byte(id+"\n")); err != nil {
		return fmt.Errorf("could not note the offer %s as applied: %w", id, err)
	}
	return nil
}
