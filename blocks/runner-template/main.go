package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

const (
	inputsCheckInterval = 5 * time.Second
	firstRetryWait      = time.Minute
	longestRetryWait    = 24 * time.Hour
)

type settings struct {
	jobImageCacheFolder           string
	runnerImagesFolder            string
	runnerImageDigestsFile        string
	template                      string
	stateFolder                   string
	loaderComposeFile             string
	loaderInnerDockerServicesFile string
	jobDockerDataVolume           string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, settings) error{
		"refresh":        refreshRetryingMissingImages,
		"keep-refreshed": keepRefreshed,
	}
	if len(os.Args) != 2 || commands[os.Args[1]] == nil {
		log.Error("stopped, because the command is neither refresh nor keep-refreshed", "arguments", os.Args[1:])
		os.Exit(1)
	}
	s, err := readSettings()
	if err != nil {
		log.Error("stopped, because a setting is wrong", "error", err)
		os.Exit(1)
	}
	if err := commands[os.Args[1]](ctx, s); err != nil {
		log.Error("stopped with an error, so the runner folder template stays as it was", "error", err)
		os.Exit(1)
	}
}

func readSettings() (settings, error) {
	required, err := setting.Required(
		"JOB_IMAGE_CACHE_FOLDER",
		"RUNNER_IMAGES_FOLDER",
		"RUNNER_IMAGE_DIGESTS_FILE",
		"RUNNER_FOLDER_TEMPLATE",
		"STATE_FOLDER",
		"TEMPLATE_IMAGE_LOADER_COMPOSE_FILE",
		"TEMPLATE_IMAGE_LOADER_INNER_DOCKER_SERVICES_FILE",
		"JOB_DOCKER_DATA_VOLUME_IN_STORAGE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		jobImageCacheFolder:           required["JOB_IMAGE_CACHE_FOLDER"],
		runnerImagesFolder:            required["RUNNER_IMAGES_FOLDER"],
		runnerImageDigestsFile:        required["RUNNER_IMAGE_DIGESTS_FILE"],
		template:                      required["RUNNER_FOLDER_TEMPLATE"],
		stateFolder:                   required["STATE_FOLDER"],
		loaderComposeFile:             required["TEMPLATE_IMAGE_LOADER_COMPOSE_FILE"],
		loaderInnerDockerServicesFile: required["TEMPLATE_IMAGE_LOADER_INNER_DOCKER_SERVICES_FILE"],
		jobDockerDataVolume:           required["JOB_DOCKER_DATA_VOLUME_IN_STORAGE"],
	}
	if !filepath.IsLocal(s.jobDockerDataVolume) {
		return s, fmt.Errorf(
			"the setting JOB_DOCKER_DATA_VOLUME_IN_STORAGE is not a path inside a storage: %q", s.jobDockerDataVolume,
		)
	}
	return s, nil
}

func refreshRetryingMissingImages(ctx context.Context, s settings) error {
	_, err := refresh(ctx, s, true)
	return err
}

func keepRefreshed(ctx context.Context, s settings) error {
	var refreshedFrom inputVersions
	refreshed := false
	var retry retryAfterIncompleteRefresh
	for {
		current := readInputVersions(s)
		inputsChanged := !refreshed || current != refreshedFrom
		if inputsChanged || retry.isDue() {
			outcome, err := refresh(ctx, s, !inputsChanged)
			if ctx.Err() != nil {
				return nil
			}
			waitsAnew := retry.note(outcome, err)
			switch {
			case err != nil:
				log.Error(
					"could not refresh the runner folder template, so it stays as it was until the cached images "+
						"or the runner images change, or until it is tried again",
					"error", err, "tried_again_in", retry.wait,
				)
			case waitsAnew:
				log.Info(
					"the runner folder template lacks cached images that could not be loaded, so they are tried again",
					"tried_again_in", retry.wait,
				)
			}
			refreshedFrom, refreshed = current, true
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(inputsCheckInterval):
		}
	}
}

type retryAfterIncompleteRefresh struct {
	wait  time.Duration
	dueAt time.Time
}

func (r *retryAfterIncompleteRefresh) note(outcome refreshOutcome, err error) (waitsAnew bool) {
	switch {
	case outcome.holdsAllWanted && err == nil:
		*r = retryAfterIncompleteRefresh{}
		return false
	case outcome.triedLoading || err != nil || r.wait == 0:
		r.wait = min(max(2*r.wait, firstRetryWait), longestRetryWait)
		r.dueAt = time.Now().Add(r.wait)
		return true
	}
	return false
}

func (r *retryAfterIncompleteRefresh) isDue() bool {
	return r.wait > 0 && !time.Now().Before(r.dueAt)
}

type inputVersions struct {
	imageList          fileVersion
	runnerImageDigests fileVersion
}

type fileVersion struct {
	found    bool
	device   uint64
	inode    uint64
	modified int64
	size     int64
}

func readInputVersions(s settings) inputVersions {
	return inputVersions{
		imageList:          readFileVersion(imagecache.ImageListFile(s.jobImageCacheFolder)),
		runnerImageDigests: readFileVersion(s.runnerImageDigestsFile),
	}
}

func readFileVersion(file string) fileVersion {
	info, err := os.Stat(file)
	if err != nil {
		return fileVersion{}
	}
	ids := info.Sys().(*syscall.Stat_t)
	return fileVersion{
		found:    true,
		device:   uint64(ids.Dev),
		inode:    ids.Ino,
		modified: info.ModTime().UnixNano(),
		size:     info.Size(),
	}
}
