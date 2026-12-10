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

const inputsCheckInterval = 5 * time.Second

type settings struct {
	jobImageCacheFolder           string
	runnerImagesFolder            string
	runnerImageDigestsFile        string
	templateStorage               string
	stateFolder                   string
	loaderComposeFile             string
	loaderInnerDockerServicesFile string
	jobDockerData                 string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := map[string]func(context.Context, settings) error{
		"refresh":        refresh,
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
		log.Error("stopped with an error, so the template storage stays as it was", "error", err)
		os.Exit(1)
	}
}

func readSettings() (settings, error) {
	required, err := setting.Required(
		"JOB_IMAGE_CACHE_FOLDER",
		"RUNNER_IMAGES_FOLDER",
		"RUNNER_IMAGE_DIGESTS_FILE",
		"TEMPLATE_DOCKER_STORAGE",
		"STATE_FOLDER",
		"TEMPLATE_IMAGE_LOADER_COMPOSE_FILE",
		"TEMPLATE_IMAGE_LOADER_INNER_DOCKER_SERVICES_FILE",
		"JOB_DOCKER_DATA_IN_STORAGE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		jobImageCacheFolder:           required["JOB_IMAGE_CACHE_FOLDER"],
		runnerImagesFolder:            required["RUNNER_IMAGES_FOLDER"],
		runnerImageDigestsFile:        required["RUNNER_IMAGE_DIGESTS_FILE"],
		templateStorage:               required["TEMPLATE_DOCKER_STORAGE"],
		stateFolder:                   required["STATE_FOLDER"],
		loaderComposeFile:             required["TEMPLATE_IMAGE_LOADER_COMPOSE_FILE"],
		loaderInnerDockerServicesFile: required["TEMPLATE_IMAGE_LOADER_INNER_DOCKER_SERVICES_FILE"],
		jobDockerData:                 required["JOB_DOCKER_DATA_IN_STORAGE"],
	}
	if !filepath.IsLocal(s.jobDockerData) {
		return s, fmt.Errorf("the setting JOB_DOCKER_DATA_IN_STORAGE is not a path inside a storage: %q", s.jobDockerData)
	}
	return s, nil
}

func keepRefreshed(ctx context.Context, s settings) error {
	var refreshedFrom inputVersions
	refreshed := false
	for {
		if current := readInputVersions(s); !refreshed || current != refreshedFrom {
			if err := refresh(ctx, s); err != nil && ctx.Err() == nil {
				log.Error(
					"could not refresh the template storage, so it stays as it was until the cached images "+
						"or the runner images change",
					"error", err,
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
