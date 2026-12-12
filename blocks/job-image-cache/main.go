package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/registry"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

type settings struct {
	cacheFolder                    string
	runnerImagesFolder             string
	slotFoldersParentFolder        string
	records                        recordsInStorage
	limits                         limits
	endedRunnerFoldersParentFolder string
	maxWaitingEndedRunners         int
	localNetwork                   []netip.Prefix
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, settings) error{
		"update":                  update,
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
		cacheFolder:             required["CACHE_FOLDER"],
		runnerImagesFolder:      required["RUNNER_IMAGES_FOLDER"],
		slotFoldersParentFolder: setting.Text("SLOT_FOLDERS_PARENT_FOLDER"),
	}
	for name, field := range map[string]*string{
		"CONTAINER_CREATIONS_IN_STORAGE":            &s.records.runnerDocker.containerCreations,
		"PULLED_IMAGES_IN_STORAGE":                  &s.records.runnerDocker.pulledImages,
		"MADE_IMAGES_IN_STORAGE":                    &s.records.runnerDocker.madeImages,
		"JOB_DOCKER_CONTAINER_CREATIONS_IN_STORAGE": &s.records.jobDocker.containerCreations,
		"JOB_DOCKER_PULLED_IMAGES_IN_STORAGE":       &s.records.jobDocker.pulledImages,
		"JOB_DOCKER_MADE_IMAGES_IN_STORAGE":         &s.records.jobDocker.madeImages,
	} {
		if *field = setting.Text(name); *field == "" || !filepath.IsLocal(*field) {
			return s, fmt.Errorf("the setting %s is not a path inside a storage: %q", name, *field)
		}
	}

	if s.limits.maxUnused, err = setting.Days("UNUSED_DAYS"); err != nil {
		return s, err
	}
	if s.limits.maxBytes, err = setting.Size("MAX_SIZE"); err != nil {
		return s, err
	}

	s.endedRunnerFoldersParentFolder = setting.Text("ENDED_RUNNER_FOLDERS_PARENT_FOLDER")
	s.maxWaitingEndedRunners = -1
	if text := setting.Text("MAX_WAITING_ENDED_RUNNERS"); text != "" {
		maxWaitingEndedRunners, err := strconv.Atoi(text)
		if err != nil || maxWaitingEndedRunners < 0 {
			return s, fmt.Errorf("the setting MAX_WAITING_ENDED_RUNNERS is not a whole number of 0 or more: %q", text)
		}
		s.maxWaitingEndedRunners = maxWaitingEndedRunners
	}
	s.localNetwork, err = registry.ReadLocalNetwork(required["LOCAL_NETWORK_ADDRESS_RANGES_FILE"])
	return s, err
}
