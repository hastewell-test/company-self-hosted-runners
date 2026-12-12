package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"company-self-hosted-runners/blocks/go-library/fileversion"
	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/programcommand"
	"company-self-hosted-runners/blocks/go-library/retrywait"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

const (
	inputsCheckInterval = 5 * time.Second
	firstRetryWait      = time.Minute
	longestRetryWait    = 24 * time.Hour
)

type settings struct {
	jobImageCacheFolder    string
	runnerImagesFolder     string
	runnerImageDigestsFile string
	template               string
	stateFolder            string
	loaderComposeFile      string
	jobDockerDataVolume    string
}

func main() {
	programcommand.RunTheOneNamedByTheArgument(
		log, "stopped with an error, so the runner folder template stays as it was",
		map[string]programcommand.Command{
			"refresh":        programcommand.RunOnce(readSettings, refreshRetryingMissingImages),
			"keep-refreshed": programcommand.KeepRunning(readSettings, keepRefreshed),
		},
	)
}

func readSettings(context.Context) (settings, error) {
	required, err := setting.Required(
		"JOB_IMAGE_CACHE_FOLDER",
		"RUNNER_IMAGES_FOLDER",
		"RUNNER_IMAGE_DIGESTS_FILE",
		"RUNNER_FOLDER_TEMPLATE",
		"STATE_FOLDER",
		"TEMPLATE_IMAGE_LOADER_COMPOSE_FILE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		jobImageCacheFolder:    required["JOB_IMAGE_CACHE_FOLDER"],
		runnerImagesFolder:     required["RUNNER_IMAGES_FOLDER"],
		runnerImageDigestsFile: required["RUNNER_IMAGE_DIGESTS_FILE"],
		template:               required["RUNNER_FOLDER_TEMPLATE"],
		stateFolder:            required["STATE_FOLDER"],
		loaderComposeFile:      required["TEMPLATE_IMAGE_LOADER_COMPOSE_FILE"],
	}
	s.jobDockerDataVolume, err = setting.PathInsideStorage("JOB_DOCKER_DATA_VOLUME_IN_STORAGE")
	return s, err
}

func refreshRetryingMissingImages(ctx context.Context, s settings) error {
	_, err := refresh(ctx, s, true)
	return err
}

func keepRefreshed(ctx context.Context, s settings, _ *health.Problems) error {
	var refreshedFrom inputVersions
	refreshed := false
	retry := retrywait.NewGrowing(firstRetryWait, longestRetryWait)
	for {
		current := readInputVersions(s)
		inputsChanged := !refreshed || current != refreshedFrom
		if inputsChanged || retry.IsDue(time.Now()) {
			outcome, err := refresh(ctx, s, !inputsChanged)
			if ctx.Err() != nil {
				return nil
			}
			waitsAnew := noteRefresh(retry, outcome, err)
			switch {
			case err != nil:
				log.Error(
					"could not refresh the runner folder template, so it stays as it was until the cached images "+
						"or the runner images change, or until it is tried again",
					"error", err, "tried_again_in", retry.Wait(),
				)
			case waitsAnew:
				log.Info(
					"the runner folder template lacks cached images that could not be loaded, so they are tried again",
					"tried_again_in", retry.Wait(),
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

func noteRefresh(retry *retrywait.Growing, outcome refreshOutcome, err error) (waitsAnew bool) {
	switch {
	case outcome.holdsAllWanted && err == nil:
		retry.Reset()
		return false
	case outcome.triedLoading || err != nil || !retry.FollowsFailure():
		retry.Grow(time.Now())
		return true
	}
	return false
}

type inputVersions struct {
	imageList          fileversion.Version
	runnerImageDigests fileversion.Version
}

func readInputVersions(s settings) inputVersions {
	return inputVersions{
		imageList:          fileversion.Read(imagecache.ImageListFile(s.jobImageCacheFolder)),
		runnerImageDigests: fileversion.Read(s.runnerImageDigestsFile),
	}
}
