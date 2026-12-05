package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"
)

func isRunnerImage(runner imagecache.RunnerImages, image storedImage) bool {
	return runner.Digests[image.digest] || runner.Names[image.name]
}

func (c *imageCache) ingestFromStorage(ctx context.Context, s settings) error {
	runner, err := imagecache.ReadRunnerImages(s.runnerImagesFolder)
	if err != nil {
		return err
	}
	maxUnused := time.Duration(s.unusedDays) * 24 * time.Hour
	registryClient := newRegistryClient(s.localNetwork)
	if err := c.ingestImages(
		ctx, registryClient, runner, maxUnused,
		imagecache.RunnerDocker, s.storageToTakeFrom, s.layout.dockerData, s.layout.containerCreations,
	); err != nil {
		return err
	}
	jobDockerData, err := openBeneath(s.storageToTakeFrom, s.layout.jobDockerData, true)
	if err != nil {
		return nil
	}
	jobDockerData.Close()
	return c.ingestImages(
		ctx, registryClient, runner, maxUnused,
		imagecache.JobDocker, s.storageToTakeFrom, s.layout.jobDockerData, s.layout.jobContainerCreations,
	)
}

func (c *imageCache) ingestImages(
	ctx context.Context, registryClient *http.Client, runner imagecache.RunnerImages, maxUnused time.Duration,
	docker, root, dockerData, containerCreations string,
) error {
	takenFrom, err := readDockerStorage(root, dockerData, containerCreations)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	uses := newImageUses(c, runner, takenFrom)
	c.countUses(uses)
	for _, image := range takenFrom.images {
		if err := c.takeImage(ctx, registryClient, image, docker, takenFrom, uses, maxUnused, now); err != nil {
			return err
		}
	}
	return nil
}

type imageUses struct {
	cache                  *imageCache
	runner                 imagecache.RunnerImages
	takenFrom              dockerStorage
	lastContainerCreations map[string]time.Time
	layerLists             map[string][][]string
}

func newImageUses(cache *imageCache, runner imagecache.RunnerImages, takenFrom dockerStorage) imageUses {
	uses := imageUses{
		cache:                  cache,
		runner:                 runner,
		takenFrom:              takenFrom,
		lastContainerCreations: takenFrom.lastContainerCreations(),
		layerLists:             map[string][][]string{},
	}
	for _, image := range takenFrom.images {
		uses.layerLists[image.digest] = layerLists(takenFrom, image.digest)
	}
	return uses
}

func (u imageUses) lastUse(digest string, lists [][]string, lastUse time.Time) time.Time {
	usedAt := []time.Time{u.lastContainerCreations[digest]}
	for _, image := range u.takenFrom.images {
		if image.digest == digest || isRunnerImage(u.runner, image) || !isBuiltOn(u.layerLists[image.digest], lists) {
			continue
		}
		usedAt = append(usedAt, u.lastContainerCreations[image.digest])
		if !u.cache.hasDigest(image.digest) {
			usedAt = append(usedAt, image.namedAt())
		}
	}
	for _, at := range usedAt {
		if at.After(lastUse) {
			lastUse = at
		}
	}
	return lastUse
}

func (c *imageCache) countUses(uses imageUses) {
	for index, cached := range c.Images {
		lastUse := uses.lastUse(cached.Digest, layerLists(c, cached.Digest), time.Time{})
		if lastUse.After(cached.LastUsed) {
			c.Images[index].LastUsed = lastUse.UTC()
			log.Info("counted a use of a cached image", "image", cached.Name, "used_at", c.Images[index].LastUsed)
		}
	}
}

func (c *imageCache) takeImage(
	ctx context.Context, registryClient *http.Client,
	image storedImage, docker string, takenFrom dockerStorage, uses imageUses,
	maxUnused time.Duration, now time.Time,
) error {
	if strings.HasPrefix(image.name, "moby-dangling") || isRunnerImage(uses.runner, image) {
		return nil
	}
	if c.giveCachedImageTo(image, docker) {
		return nil
	}
	if named, found := c.named(image.name); found && !image.namedAt().After(named.CachedAt) {
		return nil
	}
	lastUse := uses.lastUse(image.digest, uses.layerLists[image.digest], image.namedAt())
	if now.Sub(lastUse) > maxUnused {
		return nil
	}
	registry, repository, tag, ok := imagecache.SplitImageName(image.name)
	if !ok || !pulledFrom(image, registry, repository) {
		return nil
	}
	checked, err := checkImage(takenFrom, image.digest)
	if err != nil {
		log.Info("did not cache a pulled image", "image", image.name, "reason", err.Error())
		return nil
	}
	err = servedWithoutSigningIn(ctx, registryClient, registry, repository, tag, image.digest, checked.mediaType)
	if err != nil {
		log.Info("did not cache a pulled image", "image", image.name, "reason", err.Error())
		return nil
	}
	if err := c.addBlobs(takenFrom, checked.blobs); err != nil {
		return err
	}
	dockers := c.dockersOfName(image.name, docker)
	c.Images = slices.DeleteFunc(c.Images, func(cached imagecache.Image) bool { return cached.Name == image.name })
	c.Images = append(c.Images, imagecache.Image{
		Name:         image.name,
		Digest:       image.digest,
		MediaType:    checked.mediaType,
		ManifestSize: checked.size,
		Blobs:        checked.blobs,
		CachedAt:     now,
		LastUsed:     lastUse.UTC(),
		Dockers:      dockers,
	})
	log.Info("cached a pulled image", "image", image.name, "digest", image.digest, "docker", docker)
	return nil
}

func (c *imageCache) giveCachedImageTo(image storedImage, docker string) (isCached bool) {
	index := slices.IndexFunc(c.Images, func(cached imagecache.Image) bool {
		return cached.Name == image.name && cached.Digest == image.digest
	})
	if index < 0 {
		return false
	}
	if !c.Images[index].IsFor(docker) {
		c.Images[index].Dockers = append(c.Images[index].Dockers, docker)
		log.Info("started to give a cached image to the other Docker as well", "image", image.name, "docker", docker)
	}
	return true
}

func (c *imageCache) dockersOfName(name, docker string) []string {
	dockers := []string{docker}
	for _, cached := range c.Images {
		if cached.Name == name {
			for _, other := range []string{imagecache.RunnerDocker, imagecache.JobDocker} {
				if cached.IsFor(other) && !slices.Contains(dockers, other) {
					dockers = append(dockers, other)
				}
			}
		}
	}
	return dockers
}

func pulledFrom(image storedImage, registry, repository string) bool {
	return slices.Contains(strings.Split(image.labels["containerd.io/distribution.source."+registry], ","), repository)
}
