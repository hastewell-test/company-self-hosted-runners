package main

import (
	"context"
	"errors"

	"company-self-hosted-runners/blocks/go-library/imagecache"

	"github.com/distribution/reference"
)

type takingBack struct {
	docker         slotDocker
	given          *givenImages
	namesTakenBack map[string]bool
}

func givenImagesWhoseNamesAreNotOffered(given []imagecache.GivenImage, offer *currentOffer, docker string) []imagecache.GivenImage {
	offeredNames := map[string]bool{}
	for _, image := range offer.ImagesFor(docker) {
		offeredNames[image.Name] = true
	}
	var notOffered []imagecache.GivenImage
	for _, image := range given {
		if !offeredNames[image.Name.String()] {
			notOffered = append(notOffered, image)
		}
	}
	return notOffered
}

func takeBackThoseNotOffered(ctx context.Context, docker slotDocker, offer *currentOffer, given *givenImages) error {
	images := givenImagesWhoseNamesAreNotOffered(given.images, offer, docker.name)
	taking := takingBack{docker: docker, given: given, namesTakenBack: map[string]bool{}}
	for _, image := range images {
		taking.namesTakenBack[image.Name.String()] = true
	}
	for _, image := range images {
		if err := taking.takeBack(ctx, image); err != nil {
			return err
		}
	}
	return nil
}

func (t takingBack) takeBack(ctx context.Context, image imagecache.GivenImage) error {
	named, err := t.docker.imageNamedBy(ctx, image.Name.String())
	if err != nil {
		return err
	}
	if !named.held || named.digest != image.Digest {
		return t.given.drop(image)
	}
	var othersOffered, othersNotTheCaches []string
	for _, other := range namesRemovedWith(image.Name, named.names) {
		if t.namesTakenBack[other] {
			continue
		}
		if t.given.holdsName(other) {
			othersOffered = append(othersOffered, other)
		} else {
			othersNotTheCaches = append(othersNotTheCaches, other)
		}
	}
	if len(othersNotTheCaches) > 0 {
		log.Info("an image the image cache no longer offers stays for other names of its repository, "+
			"which are not the cache's", "docker", t.docker.name, "image", image.Name.String(),
			"other_names", othersNotTheCaches)
		return t.given.drop(image)
	}
	if len(othersOffered) > 0 {
		log.Info("an image the image cache no longer offers stays while names the cache still offers "+
			"would be removed with it", "docker", t.docker.name, "image", image.Name.String(),
			"other_names", othersOffered)
		return nil
	}
	err = t.docker.removeImage(ctx, image.Name.String())
	if errors.Is(err, errDockerRefusedRemoval) {
		log.Warn("could not take back an image the image cache no longer offers, so it is tried again later",
			"docker", t.docker.name, "image", image.Name.String(), "error", err)
		return nil
	}
	if err != nil {
		return err
	}
	return t.given.drop(image)
}

func namesRemovedWith(name reference.Named, names []string) []string {
	_, removingByDigest := name.(reference.Digested)
	var sameRepository []string
	anotherTag := false
	for _, text := range names {
		other, err := reference.ParseNormalizedNamed(text)
		if err != nil {
			sameRepository = append(sameRepository, text)
			continue
		}
		if other.Name() != name.Name() || other.String() == name.String() {
			continue
		}
		sameRepository = append(sameRepository, other.String())
		if _, tagged := other.(reference.Tagged); tagged {
			anotherTag = true
		}
	}
	if !removingByDigest && anotherTag {
		return nil
	}
	return sameRepository
}
