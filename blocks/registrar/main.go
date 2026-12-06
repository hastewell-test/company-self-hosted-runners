package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/setting"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

var problems = health.NewProblems(log)

const (
	runnerProgramFolder            = "/home/runner"
	originalRunnerProgramFilesList = "/var/lib/registrar/original-runner-program-files"
	roundInterval                  = 5 * time.Second
	waitBeforeRetry                = time.Minute
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		log.Error("stopped with an error", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	runnerCount, err := strconv.Atoi(setting.Text("RUNNER_COUNT"))
	if err != nil || runnerCount < 0 {
		return fmt.Errorf("the setting RUNNER_COUNT is not a whole number of 0 or more: %q", setting.Text("RUNNER_COUNT"))
	}
	folders, err := setting.Required("RUNNERS_FOLDER", "REGISTRATIONS_FOLDER")
	if err != nil {
		return err
	}
	r := &registrar{
		runnersFolder: folders["RUNNERS_FOLDER"],
		registrations: registrationRecords{folder: folders["REGISTRATIONS_FOLDER"]},
		retryAfter:    map[string]time.Time{},
	}
	if runnerCount > 0 {
		if err := r.prepareRegistering(runnerCount); err != nil {
			return err
		}
	}
	if r.program, err = newRunnerProgram(runnerProgramFolder, originalRunnerProgramFilesList); err != nil {
		return err
	}
	if err := r.registrations.prepareFolder(); err != nil {
		return err
	}
	if err := r.program.reset(); err != nil {
		return err
	}
	for {
		roundStart := time.Now()
		somethingToCleanUpStays := r.lookAfterRunners(ctx)
		r.forgetProblemsSolvedSince(roundStart)
		if runnerCount == 0 && !somethingToCleanUpStays {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(roundInterval):
		}
	}
}

func (r *registrar) prepareRegistering(runnerCount int) error {
	settings, err := setting.Required("URL", "NAME_PREFIX", "LABELS", "RUNNER_GROUP", "APP_CLIENT_ID", "APP_PRIVATE_KEY")
	if err != nil {
		return err
	}
	if _, err := githubapp.PlaceAPIPath(settings["URL"]); err != nil {
		return err
	}
	if r.app, err = githubapp.FromSettings(log); err != nil {
		return err
	}
	r.wanted = registrationSettings{
		URL:         settings["URL"],
		Labels:      settings["LABELS"],
		RunnerGroup: settings["RUNNER_GROUP"],
	}
	r.runnerNames = map[string]bool{}
	for number := 1; number <= runnerCount; number++ {
		r.runnerNames[fmt.Sprintf("%s-%d", settings["NAME_PREFIX"], number)] = true
	}
	return nil
}
