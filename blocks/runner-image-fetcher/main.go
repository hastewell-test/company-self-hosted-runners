package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/programcommand"
	"company-self-hosted-runners/blocks/go-library/registry"
	"company-self-hosted-runners/blocks/go-library/retrywait"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

const (
	checkInterval  = time.Hour
	firstRetryWait = time.Minute
	keepingCurrent = "keeping the runner images current"
)

type settings struct {
	runnerImageReferences []string
	savedImagesFolder     string
	savedImageDigestsFile string
	localNetwork          []netip.Prefix
}

func main() {
	programcommand.RunTheOneNamedByTheArgument(log, "stopped with an error", map[string]programcommand.Command{
		"fetch":         programcommand.RunOnce(readSettings, fetch),
		"keep-fetching": programcommand.KeepRunning(readSettings, keepFetching),
	})
}

func readSettings(ctx context.Context) (settings, error) {
	required, err := setting.Required(
		"RUNNER_IMAGES_PROJECT_FILE",
		"SAVED_IMAGES_FOLDER",
		"SAVED_IMAGE_DIGESTS_FILE",
		"LOCAL_NETWORK_ADDRESS_RANGES_FILE",
	)
	if err != nil {
		return settings{}, err
	}
	s := settings{
		savedImagesFolder:     required["SAVED_IMAGES_FOLDER"],
		savedImageDigestsFile: required["SAVED_IMAGE_DIGESTS_FILE"],
	}
	if s.localNetwork, err = registry.ReadLocalNetwork(required["LOCAL_NETWORK_ADDRESS_RANGES_FILE"]); err != nil {
		return settings{}, err
	}
	if s.runnerImageReferences, err = readRunnerImageReferences(ctx, required["RUNNER_IMAGES_PROJECT_FILE"]); err != nil {
		return settings{}, err
	}
	return s, nil
}

func fetch(ctx context.Context, s settings) error {
	if err := fetchOnce(ctx, s); err != nil {
		return fmt.Errorf("could not save the runner images, so keeping them current tries again: %w", err)
	}
	return nil
}

func fetchOnce(ctx context.Context, s settings) error {
	saved := readSavedCopy(s.savedImagesFolder, s.savedImageDigestsFile)
	check := newRegistryCheck(registry.NewClient(s.localNetwork, nil))
	images, savedVersionsStay, err := chooseRunnerImages(ctx, check, s.runnerImageReferences, saved)
	if err != nil {
		return err
	}
	if savedVersionsStay != nil {
		log.Info("could not ask the registry for the newest runner images, so their saved versions stay "+
			"until keeping them current asks again", "error", savedVersionsStay)
	}
	if saved.holdsExactly(ctx, images) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return save(ctx, check, saved, images)
}

func keepFetching(ctx context.Context, s settings, problems *health.Problems) error {
	client := registry.NewClient(s.localNetwork, nil)
	retry := retrywait.NewGrowing(firstRetryWait, checkInterval)
	var failingSince time.Time
	for {
		err := saveNewerRunnerImages(ctx, s, newRegistryCheck(client))
		if ctx.Err() != nil {
			return nil
		}
		failingSince = noteCheck(problems, retry, failingSince, err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(waitBeforeNextCheck(retry)):
		}
	}
}

func noteCheck(problems *health.Problems, retry *retrywait.Growing, failingSince time.Time, err error) time.Time {
	if err == nil {
		retry.Reset()
		problems.Clear(keepingCurrent)
		return time.Time{}
	}
	now := time.Now()
	if failingSince.IsZero() {
		failingSince = now
	}
	retry.Grow(now)
	problems.Report(keepingCurrent, err, failingSince)
	log.Error("could not keep the runner images current, so it is tried again",
		"error", err, "tried_again_in", retry.Wait())
	return failingSince
}

func waitBeforeNextCheck(retry *retrywait.Growing) time.Duration {
	if retry.FollowsFailure() {
		return retry.Wait()
	}
	return checkInterval
}

func saveNewerRunnerImages(ctx context.Context, s settings, check *registryCheck) error {
	saved := readSavedCopy(s.savedImagesFolder, s.savedImageDigestsFile)
	images, savedVersionsStay, err := chooseRunnerImages(ctx, check, s.runnerImageReferences, saved)
	if err != nil {
		return err
	}
	if !saved.namesExactly(images) && ctx.Err() == nil {
		if err := save(ctx, check, saved, images); err != nil {
			return err
		}
	}
	return savedVersionsStay
}

func save(ctx context.Context, check *registryCheck, saved savedCopy, images []runnerImage) error {
	if err := writeSavedCopy(ctx, check, saved, images); err != nil {
		return err
	}
	log.Info("saved the runner images", "images", strings.Split(strings.TrimSuffix(digestsText(images), "\n"), "\n"))
	return nil
}
