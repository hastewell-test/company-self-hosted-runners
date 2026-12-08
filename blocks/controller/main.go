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
	shortestWaitBeforeRetrying  = 5 * time.Second
	longestWaitBeforeRetrying   = 2 * time.Minute
	endedProjectsCheckInterval  = 5 * time.Second
	startedNoRunnersMessage     = "started no runners, because the setting MAX_RUNNERS is 0"
	takingJobs                  = "taking jobs from GitHub"
	lookingAfterRunners         = "removing the ended runners and starting the wanted ones"
	removingWaitingRunners      = "removing the runners that wait without a job"
	removingUnusedRegistrations = "removing the registrations that no runner uses"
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
	maxRunners, err := setting.WholeNumber("MAX_RUNNERS")
	if err != nil {
		return err
	}
	keepStorage, err := setting.YesOrNo("KEEP_RUNNER_STORAGE")
	if err != nil {
		return err
	}
	locations, err := setting.Required(
		"RUNNER_COMPOSE_FILE",
		"RUNNER_STORAGE_PARENT_FOLDER",
		"ENDED_RUNNER_STORAGE_FOLDER",
		"STATE_FOLDER",
	)
	if err != nil {
		return err
	}
	projects := runnerProjects{
		composeFile:         locations["RUNNER_COMPOSE_FILE"],
		storageParentFolder: locations["RUNNER_STORAGE_PARENT_FOLDER"],
		endedStorageFolder:  locations["ENDED_RUNNER_STORAGE_FOLDER"],
		keepStorage:         keepStorage,
		maxRunners:          maxRunners,
	}
	recorded := registrations{folder: filepath.Join(locations["STATE_FOLDER"], "registrations")}
	if err := recorded.prepareFolder(); err != nil {
		return err
	}
	record := scaleSetRecord{file: filepath.Join(locations["STATE_FOLDER"], "registered-scale-set.json")}
	controller := &scaleSetController{runners: newRunners(projects, recorded), record: record}
	if maxRunners == 0 {
		return stopServing(ctx, controller)
	}
	startedAnew := runnersStartedAnewRecord{file: filepath.Join(locations["STATE_FOLDER"], "runners-started-anew.json")}
	controller.runners.startedAnewAt, err = noteWhenRunnersStartedAnew(ctx, controller.runners, startedAnew)
	if err != nil {
		return err
	}
	return serve(ctx, maxRunners, controller)
}

func serve(ctx context.Context, maxRunners int, controller *scaleSetController) error {
	settings, err := setting.Required("URL", "SCALE_SET_NAME", "LABELS", "RUNNER_GROUP", "APP_CLIENT_ID", "APP_PRIVATE_KEY")
	if err != nil {
		return err
	}
	readyRunners, err := setting.WholeNumber("READY_RUNNERS")
	if err != nil {
		return err
	}
	addDefaultLabels, err := setting.YesOrNo("ADD_DEFAULT_RUNNER_LABELS")
	if err != nil {
		return err
	}
	labels, err := scaleSetLabels(settings["LABELS"], addDefaultLabels)
	if err != nil {
		return err
	}
	template, maker, err := readStorageTemplateSettings()
	if err != nil {
		return err
	}
	app, err := githubapp.FromSettings(log)
	if err != nil {
		return err
	}
	wanted := scaleSetSettings{
		URL:         settings["URL"],
		Name:        settings["SCALE_SET_NAME"],
		RunnerGroup: settings["RUNNER_GROUP"],
		Labels:      labels,
	}
	runnerNames, err := newRunnerNamer(wanted.Name)
	if err != nil {
		return err
	}
	if _, err := githubapp.PlaceAPIPath(wanted.URL); err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("could not read the controller's host name: %w", err)
	}

	controller.maxRunners = maxRunners
	controller.readyRunners = readyRunners
	controller.runnerNames = runnerNames
	controller.storageTemplate = template
	if maker != nil {
		go template.learnOutcomeOf(ctx, *maker)
	}
	go controller.lookAfterRunnersEvery(ctx, endedProjectsCheckInterval)
	if controller.waitForTemplateIfEveryRunnerNeedsNewStorage(ctx) {
		takeJobs := func() error { return controller.takeJobsUntilDisconnected(ctx, app, wanted, host) }
		takeJobsAndReconnect(ctx, takeJobs)
	}
	controller.endRunnersAfterTheirJobs(context.WithoutCancel(ctx))
	return nil
}

func takeJobsAndReconnect(ctx context.Context, takeJobsUntilDisconnected func() error) {
	wait := shortestWaitBeforeRetrying
	for {
		connectedAt := time.Now()
		err := takeJobsUntilDisconnected()
		if ctx.Err() != nil {
			return
		}
		if time.Since(connectedAt) > longestWaitBeforeRetrying {
			wait = shortestWaitBeforeRetrying
		}
		problems.Report(takingJobs, err)
		log.Error(
			"could not take jobs from GitHub, so the controller tries again after a wait",
			"error", err, "wait", wait.String(),
		)
		if !waitUnlessStopped(ctx, wait) {
			return
		}
		wait = min(2*wait, longestWaitBeforeRetrying)
	}
}

func stopServing(ctx context.Context, controller *scaleSetController) error {
	controller.endRunnersAfterTheirJobs(context.WithoutCancel(ctx))
	if ctx.Err() != nil {
		return nil
	}
	registered, found, err := controller.record.read()
	if err == nil && found {
		return removeRegisteredScaleSet(ctx, controller.record, registered)
	}
	log.Info(startedNoRunnersMessage)
	return err
}

func waitUnlessStopped(ctx context.Context, duration time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(duration):
		return true
	}
}
