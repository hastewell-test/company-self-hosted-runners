package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

const registrationLabel = "registration-of-runner"

type observedProject struct {
	registration string
	alive        bool
}

type observedProjects map[string]observedProject

func observeRunnerProjects(ctx context.Context) (observedProjects, error) {
	listing, err := exec.CommandContext(
		ctx, "docker", "ps", "--all", "--filter", "label="+registrationLabel,
		"--format", `{{.Label "com.docker.compose.project"}}	{{.Label "`+registrationLabel+`"}}	{{.State}}`,
	).Output()
	if err != nil {
		return nil, fmt.Errorf("could not list the runner containers: %w", err)
	}
	observed := observedProjects{}
	lines := bufio.NewScanner(bytes.NewReader(listing))
	for lines.Scan() {
		fields := strings.Split(lines.Text(), "\t")
		if len(fields) != 3 || fields[0] == "" {
			continue
		}
		project := observed[fields[0]]
		project.registration = fields[1]
		project.alive = project.alive || fields[2] == "running" || fields[2] == "restarting" || fields[2] == "paused"
		observed[fields[0]] = project
	}
	return observed, nil
}

const listingRunnerProjectsProblem = "listing the runner projects"

func (c *controller) listRunnerProjects(ctx context.Context) {
	c.health.noteStep(listingRunnerProjectsProblem, &c.listingProjects)
	if c.listingProjects.inFlight || !c.listingIsDue {
		return
	}
	c.listingIsDue = false
	c.listingProjects.begin()
	clear(c.projectsChangedSinceListing)
	c.inWorker(func() event {
		observed, err := observeRunnerProjects(context.WithoutCancel(ctx))
		return runnerProjectsListed{observed: observed, err: err}
	})
}

type runnerProjectsListed struct {
	observed observedProjects
	err      error
}

func (e runnerProjectsListed) apply(c *controller) {
	if e.err != nil {
		if !c.listingProjects.waits() {
			log.Error("could not list the runner projects, so the controller tries again later", "error", e.err)
		}
		c.listingProjects.failed(e.err)
		return
	}
	c.listingProjects.succeeded()
	if !c.start.isDone {
		c.start.projectsAreKnown, c.start.projects = true, e.observed
		return
	}
	c.followRunnerProjects(e.observed)
	c.followStrayProjects(e.observed)
}

func (c *controller) noteProjectChanged(project string) {
	c.projectsChangedSinceListing[project] = true
}

func (o observedProjects) anyAlive() bool {
	for _, project := range o {
		if project.alive {
			return true
		}
	}
	return false
}

func startProject(ctx context.Context, project, composeFile string, progressed func(), variables ...string) error {
	up := exec.CommandContext(
		ctx, "docker", "compose", "--progress", "json", "--project-name", project, "--file", composeFile, "up", "--detach",
	)
	up.Env = append(environmentWithoutPrivateKey(), variables...)
	up.Stdout = os.Stdout
	events, err := up.StderrPipe()
	if err == nil {
		err = up.Start()
	}
	if err != nil {
		return fmt.Errorf("could not start the project %s: %w", project, err)
	}
	composeFailure := followComposeProgress(events, project, progressed)
	if err := up.Wait(); err != nil {
		if composeFailure != "" {
			return fmt.Errorf("could not start the project %s: %s", project, composeFailure)
		}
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

type strayProjects map[string]*strayProject

type strayProject struct {
	removal  step
	alive    bool
	adoption strayRunnerAdoption
}

func (c *controller) followStrayProjects(observed observedProjects) {
	for project, seen := range observed {
		if c.runnerOccupies(project) || c.projectsChangedSinceListing[project] {
			continue
		}
		stray, known := c.strayProjects[project]
		if !known {
			stray = &strayProject{adoption: c.adoptionOf(project, seen)}
			c.strayProjects[project] = stray
			if seen.alive && !stray.adoption.isPossible {
				logStrayRunnerLeftAlone(project)
			}
		}
		stray.alive = seen.alive
	}
	for project, stray := range c.strayProjects {
		_, seen := observed[project]
		if !seen && !stray.removal.inFlight && !stray.adoption.lookingUp.inFlight && !c.projectsChangedSinceListing[project] {
			delete(c.strayProjects, project)
		}
	}
}

func (c *controller) lookAfterStrayProjects(ctx context.Context) {
	for project, stray := range c.strayProjects {
		if stray.adoption.mayStillSucceed() {
			c.adoptStrayRunner(ctx, project, stray)
			continue
		}
		if stray.alive {
			continue
		}
		c.health.noteStep(removingEndedProjectsProblem, &stray.removal)
		if !stray.removal.mayStart() {
			continue
		}
		attempt := stray.removal.begin()
		persisted, endedRunnerFoldersParentFolder, recordsInStorage :=
			c.sources.persisted, c.endedRunnerFoldersParentFolder, c.recordsInStorage
		c.inWorker(func() event {
			if err := removeProject(ctx, project); err != nil {
				return strayProjectRemoved{project: project, err: err}
			}
			if slot, isSlot := slotOfProject(project); isSlot {
				attempt.made()
				handSlotRecordsToImageCache(
					persisted, runnerfolder.SlotName(slot), endedRunnerFoldersParentFolder, recordsInStorage, attempt.made,
				)
			}
			return strayProjectRemoved{project: project}
		})
	}
}

type strayProjectRemoved struct {
	project string
	err     error
}

func (e strayProjectRemoved) apply(c *controller) {
	stray := c.strayProjects[e.project]
	if stray == nil {
		return
	}
	if e.err != nil {
		stray.removal.failed(e.err)
		log.Error("could not remove a runner project that has ended", "project", e.project, "error", e.err)
		return
	}
	log.Info("removed a runner project that has ended", "project", e.project)
	stray.removal.succeeded()
	delete(c.strayProjects, e.project)
	c.noteProjectChanged(e.project)
}

func (c *controller) projectIsOccupied(project string) bool {
	if stray, known := c.strayProjects[project]; known && (stray.alive || stray.removal.inFlight || stray.adoption.mayStillSucceed()) {
		return true
	}
	return c.runnerOccupies(project)
}

func (c *controller) runnerOccupies(project string) bool {
	for _, r := range c.runners {
		if r.Project == project && r.occupiesProject() {
			return true
		}
	}
	return false
}
