package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/programcommand"
	"company-self-hosted-runners/blocks/go-library/setting"

	"github.com/actions/scaleset"
)

var log = slog.New(slog.NewTextHandler(os.Stdout, nil))

var systemInfo = scaleset.SystemInfo{System: "controller", Version: "1"}

const (
	shortestWaitBeforeRetrying = 5 * time.Second
	longestWaitBeforeRetrying  = 2 * time.Minute
	lookAfterEverythingEvery   = 5 * time.Second
)

func main() {
	programcommand.KeepRunning(readSettings, run).Run(log, "stopped with an error")
}

func run(ctx context.Context, s settings, problems *health.Problems) error {
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("could not read the controller's host name: %w", err)
	}
	removeUnfinishedHandOvers(s.endedRunnerFoldersParentFolder)
	c, err := newController(controllerParts{settings: s, host: host, problems: problems})
	if err != nil {
		return err
	}
	return c.lookAfterEverythingUntilDone(ctx)
}

type settings struct {
	sources                        runnerSources
	targets                        []*target
	endedRunnerFoldersParentFolder string
	stateFolder                    string
	runnerFolderTemplate           runnerFolderTemplate
	templateMaker                  *templateMaker
	recordsInStorage               imagecache.RecordsInStorage
	runnerClaimsInStorage          string
	app                            githubapp.App
	appUnusable                    error
}

func readSettings(context.Context) (settings, error) {
	var s settings
	var err error
	if s.sources, err = readRunnerSources(); err != nil {
		return settings{}, err
	}
	locations, err := setting.Required("ENDED_RUNNER_FOLDERS_PARENT_FOLDER", "STATE_FOLDER")
	if err != nil {
		return settings{}, err
	}
	s.endedRunnerFoldersParentFolder = locations["ENDED_RUNNER_FOLDERS_PARENT_FOLDER"]
	s.stateFolder = locations["STATE_FOLDER"]
	if s.targets, err = readTargets(s.sources); err != nil {
		return settings{}, err
	}
	if s.runnerFolderTemplate, s.templateMaker, err = readRunnerFolderTemplateSettings(); err != nil {
		return settings{}, err
	}
	if s.recordsInStorage, err = imagecache.RecordsInStorageFromSettings(); err != nil {
		return settings{}, err
	}
	if s.runnerClaimsInStorage, err = setting.PathInsideStorage("RUNNER_CLAIMS_IN_STORAGE"); err != nil {
		return settings{}, err
	}
	s.app, s.appUnusable = githubapp.FromSettings(log)
	if s.appUnusable != nil && anyTargetWanted(s.targets) {
		return settings{}, s.appUnusable
	}
	return s, nil
}
