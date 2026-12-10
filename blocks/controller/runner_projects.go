package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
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

func (o observedProjects) anyAlive() bool {
	for _, project := range o {
		if project.alive {
			return true
		}
	}
	return false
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

type strayProjects map[string]*strayProject

type strayProject struct {
	removal step
	alive   bool
}

func (c *controller) lookAfterStrayProjects(ctx context.Context, observed observedProjects) {
	for project, seen := range observed {
		if c.runnerOccupies(project) {
			continue
		}
		stray, known := c.strayProjects[project]
		if !known {
			stray = &strayProject{}
			c.strayProjects[project] = stray
			if seen.alive {
				log.Warn("a runner project runs a registration the controller does not know, so it is left alone", "project", project)
			}
		}
		stray.alive = seen.alive
		if stray.alive {
			continue
		}
		c.health.note(removingEndedProjectsProblem, stray.removal.failure)
		if !stray.removal.mayStart() {
			continue
		}
		stray.removal.begin()
		c.inWorker(func() event { return strayProjectRemoved{project: project, err: removeProject(ctx, project)} })
	}
	for project, stray := range c.strayProjects {
		if _, seen := observed[project]; !seen && !stray.removal.inFlight {
			delete(c.strayProjects, project)
		}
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
	delete(c.strayProjects, e.project)
}

func (c *controller) projectIsOccupied(project string) bool {
	if stray, known := c.strayProjects[project]; known && (stray.alive || stray.removal.inFlight) {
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
