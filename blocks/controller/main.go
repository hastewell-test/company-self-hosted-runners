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

	"github.com/actions/scaleset"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

var problems = health.NewProblems(log)

var systemInfo = scaleset.SystemInfo{System: "controller", Version: "1"}

const (
	shortestWaitBeforeReconnecting = 5 * time.Second
	longestWaitBeforeReconnecting  = 2 * time.Minute
	endedProjectsCheckInterval     = 5 * time.Second
	startedNoRunnersMessage        = "started no runners, because the setting MAX_RUNNERS is 0"
	takingJobs                     = "taking jobs from GitHub"
	lookingAfterRunners            = "removing the ended runners and starting the wanted ones"
	removingWaitingRunners         = "removing the runners that wait without a job"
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
	maxRunners, err := strconv.Atoi(setting.Text("MAX_RUNNERS"))
	if err != nil || maxRunners < 0 {
		return fmt.Errorf("the setting MAX_RUNNERS is not a whole number of 0 or more: %q", setting.Text("MAX_RUNNERS"))
	}
	locations, err := setting.Required(
		"RUNNER_COMPOSE_FILE",
		"RUNNER_STORAGE_PARENT_FOLDER",
		"ENDED_RUNNER_STORAGE_FOLDER",
		"SCALE_SET_RECORD_FILE",
	)
	if err != nil {
		return err
	}
	projects := runnerProjects{
		composeFile:         locations["RUNNER_COMPOSE_FILE"],
		storageParentFolder: locations["RUNNER_STORAGE_PARENT_FOLDER"],
		endedStorageFolder:  locations["ENDED_RUNNER_STORAGE_FOLDER"],
	}
	record := scaleSetRecord{file: locations["SCALE_SET_RECORD_FILE"]}
	if maxRunners == 0 {
		return stopServing(ctx, projects, record)
	}
	return serve(ctx, maxRunners, projects, record)
}

func serve(ctx context.Context, maxRunners int, projects runnerProjects, record scaleSetRecord) error {
	settings, err := setting.Required("URL", "SCALE_SET_NAME", "LABELS", "RUNNER_GROUP", "APP_CLIENT_ID", "APP_PRIVATE_KEY")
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
		Labels:      settings["LABELS"],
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

	controller := &scaleSetController{
		maxRunners:      maxRunners,
		projects:        projects,
		storageTemplate: setting.Text("RUNNER_STORAGE_TEMPLATE"),
		runnerNames:     runnerNames,
		runnerRemoval:   newRunnerRemoval(),
	}
	go controller.removeEndedProjectsEvery(ctx, endedProjectsCheckInterval)
	takeJobs := func() error { return controller.takeJobsUntilDisconnected(ctx, app, record, wanted, host) }
	takeJobsAndReconnect(ctx, takeJobs)
	controller.stopRunnersAfterTheirJobs(context.WithoutCancel(ctx))
	return nil
}

func takeJobsAndReconnect(ctx context.Context, takeJobsUntilDisconnected func() error) {
	wait := shortestWaitBeforeReconnecting
	for {
		connectedAt := time.Now()
		err := takeJobsUntilDisconnected()
		if ctx.Err() != nil {
			return
		}
		if time.Since(connectedAt) > longestWaitBeforeReconnecting {
			wait = shortestWaitBeforeReconnecting
		}
		problems.Report(takingJobs, err)
		log.Error(
			"could not take jobs from GitHub, so the controller tries again after a wait",
			"error", err, "wait", wait.String(),
		)
		if !waitUnlessStopped(ctx, wait) {
			return
		}
		wait = min(2*wait, longestWaitBeforeReconnecting)
	}
}

func stopServing(ctx context.Context, projects runnerProjects, record scaleSetRecord) error {
	stopped, err := waitForRunnersToEnd(ctx, projects, record)
	if stopped || ctx.Err() != nil {
		stopRunnersAfterTheirJobs(context.WithoutCancel(ctx), projects)
		return nil
	}
	if err != nil {
		return err
	}
	registered, found, err := record.read()
	if err == nil && found {
		return removeRegisteredScaleSet(ctx, record, registered)
	}
	log.Info(startedNoRunnersMessage)
	return err
}

func waitForRunnersToEnd(
	ctx context.Context, projects runnerProjects, record scaleSetRecord,
) (stopped bool, err error) {
	runnerRemoval := newRunnerRemoval()
	var registry *scaleset.Client
	var registeredID int
	loggedMissingRegistry := false
	for {
		runningRunners, err := projects.removeEnded(ctx)
		if err != nil {
			return false, err
		}
		if len(runningRunners) == 0 {
			return false, nil
		}
		if staying := runnerRemoval.staying(runningRunners); len(staying) > 0 {
			if registry == nil {
				registry, registeredID, err = clientOfRegisteredScaleSet(ctx, record)
			}
			if registry != nil {
				problems.Clear(removingWaitingRunners)
				runnerRemoval.removeIdle(ctx, registry, registeredID, staying, 0)
			} else if !loggedMissingRegistry {
				loggedMissingRegistry = true
				problems.Report(removingWaitingRunners, err)
				log.Error(
					"could not remove the runners that wait without a job, so the controller waits for them",
					"error", err,
				)
			}
		}
		if !waitUnlessStopped(ctx, endedProjectsCheckInterval) {
			return true, nil
		}
	}
}

func stopRunnersAfterTheirJobs(ctx context.Context, projects runnerProjects) {
	if err := projects.stopRunning(ctx); err != nil {
		log.Error("could not stop the runners, so they are left running", "error", err)
	}
}

func waitUnlessStopped(ctx context.Context, duration time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(duration):
		return true
	}
}
