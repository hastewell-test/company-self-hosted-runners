package main

import (
	"context"
	"log/slog"
	"os"

	"company-self-hosted-runners/blocks/go-library/programcommand"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

type settings struct {
	offersFolder                            string
	givenImagesFolder                       string
	runnerDockerPulledImagesRecord          string
	runnerDockerMadeImagesRecord            string
	runnerImagesFolder                      string
	sandboxBlockFolder                      string
	jobDockerDataVolume                     string
	jobDockerPulledImagesRecordInDataVolume string
	jobDockerMadeImagesRecordInDataVolume   string
}

func main() {
	programcommand.RunTheOneNamedByTheArgument(log, "stopped with an error", map[string]programcommand.Command{
		"check-settings": programcommand.RunOnce(readSettings, func(context.Context, settings) error { return nil }),
		"apply-offer":    programcommand.RunOnce(readSettings, applyOffer),
	})
}

func readSettings(context.Context) (settings, error) {
	required, err := setting.Required(
		"OFFERS_OF_THE_IMAGE_CACHE_FOLDER",
		"IMAGES_GIVEN_BY_THE_IMAGE_CACHE_FOLDER",
		"PULLED_IMAGES_RECORD_FILE",
		"MADE_IMAGES_RECORD_FILE",
		"RUNNER_IMAGES_FOLDER",
		"SANDBOX_BLOCK_FOLDER",
		"JOB_DOCKER_DATA_VOLUME",
		"JOB_DOCKER_PULLED_IMAGES_RECORD_IN_DATA_VOLUME",
		"JOB_DOCKER_MADE_IMAGES_RECORD_IN_DATA_VOLUME",
	)
	if err != nil {
		return settings{}, err
	}
	return settings{
		offersFolder:                            required["OFFERS_OF_THE_IMAGE_CACHE_FOLDER"],
		givenImagesFolder:                       required["IMAGES_GIVEN_BY_THE_IMAGE_CACHE_FOLDER"],
		runnerDockerPulledImagesRecord:          required["PULLED_IMAGES_RECORD_FILE"],
		runnerDockerMadeImagesRecord:            required["MADE_IMAGES_RECORD_FILE"],
		runnerImagesFolder:                      required["RUNNER_IMAGES_FOLDER"],
		sandboxBlockFolder:                      required["SANDBOX_BLOCK_FOLDER"],
		jobDockerDataVolume:                     required["JOB_DOCKER_DATA_VOLUME"],
		jobDockerPulledImagesRecordInDataVolume: required["JOB_DOCKER_PULLED_IMAGES_RECORD_IN_DATA_VOLUME"],
		jobDockerMadeImagesRecordInDataVolume:   required["JOB_DOCKER_MADE_IMAGES_RECORD_IN_DATA_VOLUME"],
	}, nil
}
