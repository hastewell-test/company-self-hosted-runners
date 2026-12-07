package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
)

type runnerProjects struct {
	composeFile         string
	storageParentFolder string
	endedStorageFolder  string
}

type composeProject struct {
	Name        string
	Status      string
	ConfigFiles string
}

func (p composeProject) isAlive() bool {
	return strings.Contains(p.Status, "running") ||
		strings.Contains(p.Status, "restarting") ||
		strings.Contains(p.Status, "paused")
}

func (r runnerProjects) owns(project composeProject) bool {
	return project.ConfigFiles == r.composeFile
}

func (r runnerProjects) storageFolder(project string) string {
	return filepath.Join(r.storageParentFolder, project)
}

func (r runnerProjects) start(ctx context.Context, project string, variables ...string) error {
	return startProject(ctx, project, r.composeFile, variables...)
}

func (r runnerProjects) removeEnded(ctx context.Context) (runningRunners []string, err error) {
	projects, err := listComposeProjects(ctx)
	if err != nil {
		return nil, err
	}
	storageInUse := map[string]bool{}
	for _, project := range projects {
		if !r.owns(project) {
			continue
		}
		storageInUse[project.Name] = true
		if !r.removeIfEnded(ctx, project) {
			runningRunners = append(runningRunners, project.Name)
		}
	}
	if err := r.removeUnusedStorage(ctx, storageInUse); err != nil {
		return nil, err
	}
	return runningRunners, nil
}

func (r runnerProjects) stopRunning(ctx context.Context) error {
	projects, err := listComposeProjects(ctx)
	if err != nil {
		return err
	}
	var running []string
	for _, project := range projects {
		if r.owns(project) && project.isAlive() {
			running = append(running, project.Name)
		}
	}
	if len(running) > 0 {
		log.Info("stops the runners, each one once its running job ends", "runners", len(running))
	}
	var stopping sync.WaitGroup
	for _, project := range running {
		stopping.Go(func() {
			if err := stopProject(ctx, project); err != nil {
				log.Error("could not stop a runner project, so it is left running", "project", project, "error", err)
			}
		})
	}
	stopping.Wait()
	return nil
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

func (r runnerProjects) removeIfEnded(ctx context.Context, project composeProject) (removed bool) {
	if project.isAlive() {
		return false
	}
	if err := removeProject(ctx, project.Name); err != nil {
		log.Error(
			"could not remove a runner project that has ended, so it still counts as a runner",
			"project", project.Name, "error", err,
		)
		return false
	}
	log.Info("removed a runner project that has ended", "project", project.Name)
	r.handStorageToImageCache(ctx, project.Name)
	return true
}

func (r runnerProjects) handStorageToImageCache(ctx context.Context, project string) {
	ended := filepath.Join(r.endedStorageFolder, fmt.Sprintf("%020d-%s", time.Now().UnixNano(), project))
	err := os.MkdirAll(r.endedStorageFolder, 0o755)
	if err == nil {
		err = os.Rename(r.storageFolder(project), ended)
	}
	if err == nil || os.IsNotExist(err) {
		return
	}
	log.Error("could not hand the storage to the job image cache, so it is removed", "project", project, "error", err)
	r.removeStorage(ctx, project)
}

func (r runnerProjects) removeUnusedStorage(ctx context.Context, storageInUse map[string]bool) error {
	folders, err := os.ReadDir(r.storageParentFolder)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not list the storage folders of the runner projects: %w", err)
	}
	for _, folder := range folders {
		if !storageInUse[folder.Name()] {
			r.removeStorage(ctx, folder.Name())
		}
	}
	return nil
}

func (r runnerProjects) removeStorage(ctx context.Context, project string) {
	if err := copyonwrite.Remove(ctx, r.storageFolder(project)); err != nil {
		log.Error(
			"could not remove the storage of a project, so the controller tries again later",
			"project", project, "error", err,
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

func stopProject(ctx context.Context, project string) error {
	stop := exec.CommandContext(ctx, "docker", "compose", "--project-name", project, "stop")
	stop.Stdout, stop.Stderr = os.Stdout, os.Stderr
	if err := stop.Run(); err != nil {
		return fmt.Errorf("could not stop the project %s: %w", project, err)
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
