package main

import (
	"os"
	"path/filepath"

	"company-self-hosted-runners/blocks/go-library/setting"
)

type runnerSources struct {
	persisted *runnerSource
	ephemeral *runnerSource
}

type runnerSource struct {
	kind                      string
	places                    int
	composeFile               string
	runnerFoldersParentFolder string
	keepsRunnerFolder         bool
}

func readRunnerSources() (runnerSources, error) {
	persisted, err := readRunnerSource("persisted", "PERSISTED_RUNNER_", "PERSISTED_RUNNERS_COUNT", true)
	if err != nil {
		return runnerSources{}, err
	}
	ephemeral, err := readRunnerSource("ephemeral", "EPHEMERAL_RUNNER_", "EPHEMERAL_RUNNERS_MAX_COUNT", false)
	if err != nil {
		return runnerSources{}, err
	}
	return runnerSources{persisted: persisted, ephemeral: ephemeral}, nil
}

func (s runnerSources) of(r *runner) *runnerSource {
	if r.isOnSlot() {
		return s.persisted
	}
	return s.ephemeral
}

func readRunnerSource(kind, settingsPrefix, countSetting string, keepsRunnerFolder bool) (*runnerSource, error) {
	places, err := setting.WholeNumber(countSetting)
	if err != nil {
		return nil, err
	}
	locations, err := setting.Required(settingsPrefix+"COMPOSE_FILE", settingsPrefix+"FOLDERS_PARENT_FOLDER")
	if err != nil {
		return nil, err
	}
	return &runnerSource{
		kind:                      kind,
		places:                    places,
		composeFile:               locations[settingsPrefix+"COMPOSE_FILE"],
		runnerFoldersParentFolder: locations[settingsPrefix+"FOLDERS_PARENT_FOLDER"],
		keepsRunnerFolder:         keepsRunnerFolder,
	}, nil
}

func (s *runnerSource) runnerFolder(runnerFolderName string) string {
	return filepath.Join(s.runnerFoldersParentFolder, runnerFolderName)
}

func (s *runnerSource) hasKeptRunnerFolder(runnerFolderName string) bool {
	if !s.keepsRunnerFolder {
		return false
	}
	_, err := os.Stat(s.runnerFolder(runnerFolderName))
	return err == nil
}
