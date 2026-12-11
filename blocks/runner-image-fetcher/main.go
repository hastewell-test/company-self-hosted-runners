package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/registry"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

const (
	pullAlways  = "always"
	pullMissing = "missing"
)

type settings struct {
	runnerImagesProjectFile string
	pullPolicy              string
	savedImagesFolder       string
	savedImageDigestsFile   string
	localNetwork            []netip.Prefix
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := readSettings()
	if err != nil {
		log.Error("stopped, because a setting is wrong", "error", err)
		os.Exit(1)
	}
	if err := saveRunnerImages(ctx, s); err != nil {
		log.Error(
			"could not save the runner images, so the next start tries again",
			"error", err,
		)
		os.Exit(1)
	}
}

func readSettings() (settings, error) {
	required, err := setting.Required(
		"RUNNER_IMAGES_PROJECT_FILE",
		"IMAGE_PULL_POLICY",
		"SAVED_IMAGES_FOLDER",
		"SAVED_IMAGE_DIGESTS_FILE",
		"LOCAL_NETWORK_ADDRESS_RANGES_FILE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		runnerImagesProjectFile: required["RUNNER_IMAGES_PROJECT_FILE"],
		pullPolicy:              required["IMAGE_PULL_POLICY"],
		savedImagesFolder:       required["SAVED_IMAGES_FOLDER"],
		savedImageDigestsFile:   required["SAVED_IMAGE_DIGESTS_FILE"],
	}
	if s.pullPolicy != pullAlways && s.pullPolicy != pullMissing {
		return s, fmt.Errorf("the setting IMAGE_PULL_POLICY is neither always nor missing: %q", s.pullPolicy)
	}
	s.localNetwork, err = registry.ReadLocalNetwork(required["LOCAL_NETWORK_ADDRESS_RANGES_FILE"])
	return s, err
}

func saveRunnerImages(ctx context.Context, s settings) error {
	references, err := readRunnerImageReferences(ctx, s.runnerImagesProjectFile)
	if err != nil {
		return err
	}
	saved := readSavedCopy(s.savedImagesFolder, s.savedImageDigestsFile)
	client := registry.NewClient(s.localNetwork, nil)
	images, err := chooseRunnerImages(ctx, s.pullPolicy, client, references, saved)
	if err != nil {
		return err
	}
	if saved.holdsExactly(ctx, images) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := writeSavedCopy(ctx, client, saved, images); err != nil {
		return err
	}
	log.Info("saved the runner images", "images", strings.Split(strings.TrimSuffix(digestsText(images), "\n"), "\n"))
	return nil
}
