package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/slotstorage"
)

type runnerProjects struct {
	composeFile         string
	storageParentFolder string
	endedStorageFolder  string
	keepStorage         bool
	maxRunners          int
}

type composeProject struct {
	Name   string
	Status string
}

func (p composeProject) isAlive() bool {
	return strings.Contains(p.Status, "running") ||
		strings.Contains(p.Status, "restarting") ||
		strings.Contains(p.Status, "paused")
}

func (r runnerProjects) storageFolder(storageName string) string {
	return filepath.Join(r.storageParentFolder, storageName)
}

func (r runnerProjects) hasKeptStorage(storageName string) bool {
	if !r.keepStorage {
		return false
	}
	_, err := os.Stat(r.storageFolder(storageName))
	return err == nil
}

func (r runnerProjects) start(ctx context.Context, project string, variables ...string) error {
	return startProject(ctx, project, r.composeFile, variables...)
}

func listComposeProjects(ctx context.Context) ([]composeProject, error) {
	listing, err := exec.CommandContext(ctx, "docker", "compose", "ls", "--all", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("could not list the Compose projects: %w", err)
	}
	var projects []composeProject
	if err := json.Unmarshal(listing, &projects); err != nil {
		return nil, fmt.Errorf("could not read the list of Compose projects: %w", err)
	}
	return projects, nil
}

func (r runnerProjects) removeEnded(ctx context.Context, registered registration) (removed bool) {
	if err := removeProject(ctx, registered.Project); err != nil {
		log.Error(
			"could not remove a runner project that has ended, so the controller tries again later",
			"project", registered.Project, "error", err,
		)
		return false
	}
	log.Info("removed a runner project that has ended", "project", registered.Project)
	if !r.keepStorage {
		r.handStorageToImageCache(ctx, registered.storageName())
	}
	return true
}

func (r runnerProjects) handStorageToImageCache(ctx context.Context, storageName string) {
	ended := filepath.Join(r.endedStorageFolder, fmt.Sprintf("%020d-%s", time.Now().UnixNano(), storageName))
	err := os.MkdirAll(r.endedStorageFolder, 0o755)
	if err == nil {
		err = os.Rename(r.storageFolder(storageName), ended)
	}
	if err == nil || os.IsNotExist(err) {
		return
	}
	log.Error("could not hand the storage to the job image cache, so it is removed", "storage", storageName, "error", err)
	r.removeStorage(ctx, storageName)
}

func (r runnerProjects) tidyStorage(ctx context.Context, storageInUse map[string]bool) error {
	folders, err := os.ReadDir(r.storageParentFolder)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not list the storage folders of the runner projects: %w", err)
	}
	for _, folder := range folders {
		if storageInUse[folder.Name()] {
			continue
		}
		slot, isSlot := slotstorage.SlotOf(strings.TrimSuffix(folder.Name(), unfinishedStorageSuffix))
		switch {
		case !r.keepStorage || (isSlot && strings.HasSuffix(folder.Name(), unfinishedStorageSuffix)):
			r.removeStorage(ctx, folder.Name())
		case isSlot && slot > r.maxRunners:
			log.Info("hands the storage of a slot above the runner count to the job image cache", "slot", slot)
			r.handStorageToImageCache(ctx, folder.Name())
		}
	}
	return nil
}

func (r runnerProjects) removeStorage(ctx context.Context, storageName string) {
	if err := copyonwrite.Remove(ctx, r.storageFolder(storageName)); err != nil {
		log.Error(
			"could not remove a runner storage, so the controller tries again later",
			"storage", storageName, "error", err,
		)
	}
}

func startProject(ctx context.Context, project, composeFile string, variables ...string) error {
	up := exec.CommandContext(
		ctx, "docker", "compose", "--project-name", project, "--file", composeFile, "up", "--detach", "--quiet-pull",
	)
	up.Env = append(environmentWithoutPrivateKey(), variables...)
	up.Stdout, up.Stderr = os.Stdout, os.Stderr
	if err := up.Run(); err != nil {
		return fmt.Errorf("could not start the project %s: %w", project, err)
	}
	return nil
}

func removeProject(ctx context.Context, project string) error {
	down := exec.CommandContext(ctx, "docker", "compose", "--project-name", project, "down", "--volumes")
	down.Stdout, down.Stderr = os.Stdout, os.Stderr
	if err := down.Run(); err != nil {
		return fmt.Errorf("could not remove the project %s: %w", project, err)
	}
	return nil
}

func environmentWithoutPrivateKey() []string {
	var environment []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "APP_PRIVATE_KEY=") {
			environment = append(environment, variable)
		}
	}
	return environment
}
