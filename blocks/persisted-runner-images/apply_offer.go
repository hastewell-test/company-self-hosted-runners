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
	"company-self-hosted-runners/blocks/go-library/setting"
)

type currentOffer struct {
	folder string
	imagecache.Offer
}

func applyOffer(ctx context.Context, s settings) error {
	offer := readCurrentOffer(s)
	runner := slotDocker{
		name: imagecache.RunnerDocker, run: asRootless,
		pulledRecord: s.runnerDockerPulledImagesRecord, madeRecord: s.runnerDockerMadeImagesRecord,
	}
	var runnerImages *imagecache.RunnerImages
	if offer != nil {
		runnerImages = readRunnerImages(s)
	}
	given, err := readGivenImages(s.givenImagesFolder, imagecache.RunnerDocker)
	if err != nil {
		return err
	}
	if err := applyOfferPart(ctx, s, runner, offer, given, runnerImages); err != nil {
		return err
	}
	jobDocker := openJobDockerSession(ctx, s)
	defer jobDocker.close(ctx)
	return applyOfferPartToJobDocker(ctx, s, jobDocker, offer)
}

func readRunnerImages(s settings) *imagecache.RunnerImages {
	runner, err := imagecache.ReadRunnerImages(s.runnerImagesFolder)
	if err != nil {
		log.Warn("could not read the runner images, so no image is taken back from the runner Docker", "error", err)
		return nil
	}
	return &runner
}

func readCurrentOffer(s settings) *currentOffer {
	id, err := os.Readlink(filepath.Join(s.offersFolder, imagecache.CurrentOfferLink))
	if err != nil {
		return nil
	}
	folder := filepath.Join(s.offersFolder, id)
	offer, err := imagecache.ReadOffer(folder)
	if err != nil {
		return nil
	}
	return &currentOffer{folder: folder, Offer: offer}
}

func partIsNew(s settings, offer *currentOffer, docker string) bool {
	return offer != nil && offer.Parts[docker] != offerPartApplied(s, docker)
}

func applyOfferPartToJobDocker(
	ctx context.Context, s settings, jobDocker *jobDockerSession, offer *currentOffer,
) error {
	if !partIsNew(s, offer, imagecache.JobDocker) {
		return nil
	}
	dataAtItsDefinition, err := setting.YesOrNo("JOB_DOCKER_DATA_VOLUME_AT_ITS_DEFINITION")
	if err != nil {
		return err
	}
	given, err := readGivenImages(s.givenImagesFolder, imagecache.JobDocker)
	if err != nil {
		return err
	}
	if len(offer.ImagesFor(imagecache.JobDocker)) == 0 &&
		len(givenImagesWhoseNamesAreNotOffered(given.images, offer, imagecache.JobDocker)) == 0 {
		return noteOfferPartApplied(s, imagecache.JobDocker, offer.Parts[imagecache.JobDocker])
	}
	if !dataAtItsDefinition {
		log.Warn("the job Docker's data volume is not at its definition, so the job Docker gets the offer at a later start",
			"offer", offer.ID)
		return nil
	}
	docker, err := jobDocker.docker(ctx)
	if errors.Is(err, errJobDockerDataIsInUse) {
		log.Info("another sandbox holds the job Docker's data, so the job Docker gets the offer at the next start",
			"offer", offer.ID)
		return nil
	}
	if errors.Is(err, errLeftoverJobDocker) {
		return nil
	}
	if err != nil {
		return err
	}
	return applyOfferPart(ctx, s, docker, offer, given, &imagecache.RunnerImages{})
}

func applyOfferPart(
	ctx context.Context, s settings, docker slotDocker, offer *currentOffer, given *givenImages,
	runner *imagecache.RunnerImages,
) error {
	if err := given.dropThoseWhoseNamesMoved(ctx, docker); err != nil {
		return err
	}
	if offer == nil {
		return nil
	}
	isNew := partIsNew(s, offer, docker.name)
	if len(given.images) == 0 && !isNew {
		return nil
	}
	var records *imagecache.Records
	if read, err := docker.readRecords(ctx); err == nil {
		records = &read
	} else {
		log.Warn("could not read the records of the slot, so no image is taken back and no name is moved to "+
			"an offered image", "docker", docker.name, "offer", offer.ID, "error", err)
	}
	tookBack := records != nil && runner != nil
	if tookBack {
		if err := given.dropThoseNoLongerTheCaches(*records, *runner); err != nil {
			return err
		}
		if err := takeBackThoseNotOffered(ctx, docker, offer, given); err != nil {
			return err
		}
	}
	if isNew {
		gaveEvery := giveOfferPart(ctx, docker, offer, given, records)
		if gaveEvery && tookBack && offerIsStillCurrent(offer) {
			if err := noteOfferPartApplied(s, docker.name, offer.Parts[docker.name]); err != nil {
				return err
			}
		}
	}
	return given.dropThoseWhoseNamesMoved(ctx, docker)
}

func offerIsStillCurrent(offer *currentOffer) bool {
	stillCurrent, err := imagecache.ReadOffer(offer.folder)
	return err == nil && stillCurrent.ID == offer.ID
}

func giveOfferPart(
	ctx context.Context, docker slotDocker, offer *currentOffer, given *givenImages, records *imagecache.Records,
) (gaveEvery bool) {
	var replacedDigests []string
	for _, image := range offer.ImagesFor(docker.name) {
		replaceable := []string{}
		if records != nil {
			replaceable = imagecache.ReplaceableDigests(image, given.images, *records)
		}
		replaced, err := giveIfLackingOrReplaceable(ctx, docker, offer, image, given, replaceable)
		if err != nil {
			log.Error("could not give every offered image, so the offer is applied again at the next start",
				"docker", docker.name, "offer", offer.ID, "error", err)
			return false
		}
		if replaced != "" {
			replacedDigests = append(replacedDigests, replaced)
		}
	}
	for _, digest := range replacedDigests {
		removeImageLeftWithoutName(ctx, docker, digest)
	}
	return true
}

func giveIfLackingOrReplaceable(
	ctx context.Context, docker slotDocker, offer *currentOffer, image imagecache.OfferedImage,
	given *givenImages, replaceable []string,
) (replacedDigest string, err error) {
	named, err := docker.imageNamedBy(ctx, image.Name)
	if err != nil {
		return "", err
	}
	lacking := !named.held
	replacing := named.digest != "" && named.digest != image.Digest && slices.Contains(replaceable, named.digest)
	if (lacking || replacing) && giveImage(ctx, docker, offer, image, given) && replacing {
		return named.digest, nil
	}
	return "", nil
}

func removeImageLeftWithoutName(ctx context.Context, docker slotDocker, digest string) {
	replaced, err := docker.imageNamedBy(ctx, digest)
	if err == nil && (!replaced.held || replaced.digest != digest || len(replaced.names) > 0) {
		return
	}
	if err == nil {
		err = docker.removeImage(ctx, digest)
	}
	if err != nil {
		log.Warn("could not remove the image that an offered image replaced and that has no name left",
			"docker", docker.name, "digest", digest, "error", err)
	}
}

func giveImage(
	ctx context.Context, docker slotDocker, offer *currentOffer, image imagecache.OfferedImage, given *givenImages,
) (loaded bool) {
	entry := imagecache.GivenImage{Time: time.Now().UTC(), Digest: image.Digest, Name: image.ParsedName}
	if err := given.add(entry); err != nil {
		log.Error("could not give an offered image", "docker", docker.name, "image", image.Name, "error", err)
		return false
	}
	if err := docker.loadLayout(ctx, imagecache.LayoutOfOfferedImage(offer.folder, image)); err != nil {
		dropErr := given.drop(entry)
		log.Error("could not load an image of the offer", "docker", docker.name, "image", image.Name,
			"digest", image.Digest, "offer", offer.ID, "error", errors.Join(err, dropErr))
		return false
	}
	return true
}

func offerPartAppliedFile(s settings, docker string) string {
	return filepath.Join(s.givenImagesFolder, imagecache.OfferPartAppliedFile(docker))
}

func offerPartApplied(s settings, docker string) string {
	data, _ := os.ReadFile(offerPartAppliedFile(s, docker))
	return strings.TrimRight(string(data), "\n")
}

func noteOfferPartApplied(s settings, docker, part string) error {
	if err := durablefile.Write(offerPartAppliedFile(s, docker), []byte(part+"\n")); err != nil {
		return fmt.Errorf("could not note the offer's part %s as applied to the %s Docker: %w", part, docker, err)
	}
	return nil
}
