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

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/setting"

	"github.com/actions/scaleset"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

var problems = health.NewProblems(log)

var systemInfo = scaleset.SystemInfo{System: "controller", Version: "1"}

const (
	shortestWaitBeforeRetrying = 5 * time.Second
	longestWaitBeforeRetrying  = 2 * time.Minute
	lookAfterEverythingEvery   = 5 * time.Second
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
	sources, err := readRunnerSources()
	if err != nil {
		return err
	}
	locations, err := setting.Required("ENDED_RUNNER_FOLDERS_PARENT_FOLDER", "STATE_FOLDER")
	if err != nil {
		return err
	}
	targets, err := readTargets(sources)
	if err != nil {
		return err
	}
	template, maker, err := readRunnerFolderTemplateSettings()
	if err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("could not read the controller's host name: %w", err)
	}
	app, appUnusable := githubapp.FromSettings(log)
	if appUnusable != nil && anyTargetWanted(targets) {
		return appUnusable
	}
	stateFolder := locations["STATE_FOLDER"]
	c, err := newController(ctx, controllerParts{
		targets:         targets,
		sources:         sources,
		registrations:   registrationRecords{folder: filepath.Join(stateFolder, "registrations")},
		scaleSetRecords: scaleSetRecords{folder: filepath.Join(stateFolder, "scale-sets")},
		startedAnew: runnersStartedAnewRecord{
			file: filepath.Join(stateFolder, "runners-started-anew.json"),
		},
		endedRunnerFoldersParentFolder: locations["ENDED_RUNNER_FOLDERS_PARENT_FOLDER"],
		runnerFolderTemplate:           template,
		app:                            app,
		appUnusable:                    appUnusable,
		host:                           host,
	})
	if err != nil {
		return err
	}
	if maker != nil && anyTargetWanted(targets) {
		c.learnRunnerFolderTemplateOutcome(ctx, *maker)
	}
	c.lookAfterEverythingUntilDone(ctx)
	return nil
}
