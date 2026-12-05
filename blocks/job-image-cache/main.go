package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

const longestUnusedDays = int(math.MaxInt64 / (24 * time.Hour))

type settings struct {
	cacheFolder            string
	storageToTakeFrom      string
	storageToGiveTo        string
	runnerImagesFolder     string
	layout                 storageLayout
	unusedDays             int
	maxBytes               int64
	endedRunnersFolder     string
	maxWaitingEndedRunners int
	localNetwork           []netip.Prefix
}

type storageLayout struct {
	runnerDocker dockerLayout
	jobDocker    dockerLayout
	imagesToLoad string
}

type dockerLayout struct {
	data               string
	containerCreations string
	imagePulls         string
}

func (l storageLayout) dockers() []dockerLayout {
	return []dockerLayout{l.runnerDocker, l.jobDocker}
}

func (l storageLayout) records() []string {
	var records []string
	for _, docker := range l.dockers() {
		records = append(records, docker.containerCreations, docker.imagePulls)
	}
	return records
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, settings) error{
		"update":                  withLockedCache(update),
		"take-from-ended-runners": takeFromEndedRunners,
	}
	if len(os.Args) != 2 || commands[os.Args[1]] == nil {
		log.Error(
			"stopped, because the command is neither update nor take-from-ended-runners",
			"arguments", os.Args[1:],
		)
		os.Exit(1)
	}
	s, err := readSettings()
	if err != nil {
		log.Error("stopped, because a setting is wrong", "error", err)
		os.Exit(1)
	}
	if err := commands[os.Args[1]](ctx, s); err != nil {
		log.Error("stopped with an error, so the cache stays as it was before the error", "error", err)
		os.Exit(1)
	}
}

func readSettings() (settings, error) {
	required, err := setting.Required(
		"CACHE_FOLDER",
		"RUNNER_IMAGES_FOLDER",
		"LOCAL_NETWORK_ADDRESS_RANGES_FILE",
		"UNUSED_DAYS",
		"MAX_SIZE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		cacheFolder:        required["CACHE_FOLDER"],
		storageToTakeFrom:  setting.Text("DOCKER_STORAGE_TO_TAKE_FROM"),
		storageToGiveTo:    setting.Text("DOCKER_STORAGE_TO_GIVE_TO"),
		runnerImagesFolder: required["RUNNER_IMAGES_FOLDER"],
	}
	for name, field := range map[string]*string{
		"DOCKER_DATA_IN_STORAGE":                    &s.layout.runnerDocker.data,
		"CONTAINER_CREATIONS_IN_STORAGE":            &s.layout.runnerDocker.containerCreations,
		"IMAGE_PULLS_IN_STORAGE":                    &s.layout.runnerDocker.imagePulls,
		"IMAGES_TO_LOAD_IN_STORAGE":                 &s.layout.imagesToLoad,
		"JOB_DOCKER_DATA_IN_STORAGE":                &s.layout.jobDocker.data,
		"JOB_DOCKER_CONTAINER_CREATIONS_IN_STORAGE": &s.layout.jobDocker.containerCreations,
		"JOB_DOCKER_IMAGE_PULLS_IN_STORAGE":         &s.layout.jobDocker.imagePulls,
	} {
		if *field = setting.Text(name); *field == "" || !filepath.IsLocal(*field) {
			return s, fmt.Errorf("the setting %s is not a path inside a storage: %q", name, *field)
		}
	}

	unusedDays, err := strconv.Atoi(required["UNUSED_DAYS"])
	if err != nil || unusedDays < 1 || unusedDays > longestUnusedDays {
		return s, fmt.Errorf(
			"the setting UNUSED_DAYS is not a whole number from 1 to %d: %q",
			longestUnusedDays, required["UNUSED_DAYS"],
		)
	}
	s.unusedDays = unusedDays
	maxBytes, err := parseSize(required["MAX_SIZE"])
	if err != nil {
		return s, err
	}
	s.maxBytes = maxBytes

	s.endedRunnersFolder = setting.Text("ENDED_RUNNER_STORAGE_FOLDER")
	s.maxWaitingEndedRunners = -1
	if text := setting.Text("MAX_WAITING_ENDED_RUNNERS"); text != "" {
		maxWaitingEndedRunners, err := strconv.Atoi(text)
		if err != nil || maxWaitingEndedRunners < 0 {
			return s, fmt.Errorf("the setting MAX_WAITING_ENDED_RUNNERS is not a whole number of 0 or more: %q", text)
		}
		s.maxWaitingEndedRunners = maxWaitingEndedRunners
	}
	s.localNetwork, err = readAddressRanges(required["LOCAL_NETWORK_ADDRESS_RANGES_FILE"])
	return s, err
}

func parseSize(text string) (int64, error) {
	match := regexp.MustCompile(`^([0-9]{1,15})([KMGT]?)$`).FindStringSubmatch(strings.ToUpper(text))
	if match == nil {
		return 0, fmt.Errorf("the setting MAX_SIZE is not a size such as 20G: %q", text)
	}
	number, _ := strconv.ParseInt(match[1], 10, 64)
	if match[2] == "" {
		return number, nil
	}
	unit := 10 * (strings.Index("KMGT", match[2]) + 1)
	if number > math.MaxInt64>>unit {
		return 0, fmt.Errorf("the setting MAX_SIZE is too large: %q", text)
	}
	return number << unit, nil
}

func withLockedCache(
	command func(context.Context, *imageCache, settings) error,
) func(context.Context, settings) error {
	return func(ctx context.Context, s settings) error {
		return runWithLockedCache(ctx, s, command)
	}
}

func runWithLockedCache(
	ctx context.Context, s settings, command func(context.Context, *imageCache, settings) error,
) error {
	cache, err := imagecache.OpenToChange(s.cacheFolder, log)
	if err != nil {
		return err
	}
	defer cache.Close()
	return command(ctx, &imageCache{cache}, s)
}

func update(ctx context.Context, cache *imageCache, s settings) error {
	if s.storageToTakeFrom != "" {
		cache.takeFromStorage(ctx, s)
	}
	if err := cache.keepWithinLimits(s); err != nil {
		return err
	}
	if s.storageToGiveTo != "" {
		cache.giveToStorage(s)
	}
	return nil
}

func (c *imageCache) takeFromStorage(ctx context.Context, s settings) {
	if !copyonwrite.CopiesShareData(s.storageToTakeFrom) {
		log.Info(
			"took no images from the storage, because it makes full copies, so no runner would get them from the cache",
			"storage", s.storageToTakeFrom,
		)
	} else if err := c.ingestFromStorage(ctx, s); err != nil {
		log.Error("could not take the pulled images from the storage", "storage", s.storageToTakeFrom, "error", err)
		return
	}
	for _, docker := range s.layout.dockers() {
		record := docker.containerCreations
		if err := removeBeneath(s.storageToTakeFrom, record); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Error(
				"could not remove the record of container creations that was taken",
				"record", record, "error", err,
			)
		}
	}
}

func (c *imageCache) giveToStorage(s settings) {
	if !copyonwrite.CopiesShareData(s.storageToGiveTo) {
		log.Info("gave the storage no cached images, because it makes full copies", "storage", s.storageToGiveTo)
	} else if err := c.prepareLoadingInto(s.storageToGiveTo, s.layout); err != nil {
		log.Error("could not give the cached images to the storage", "storage", s.storageToGiveTo, "error", err)
	}
}
