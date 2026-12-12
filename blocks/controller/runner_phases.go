package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/actions/scaleset"
)

func (c *controller) followRunnerProjects(observed observedProjects) {
	for _, r := range c.runners {
		if r.phase != started || c.projectsChangedSinceListing[r.Project] {
			continue
		}
		project := observed[r.Project]
		switch {
		case project.registration != r.Name || !project.alive:
			log.Info("a runner has ended", "project", r.Project, "registration", r.Name)
			r.phase = ending
		case r.removal.removedFromGitHub:
			r.phase = ending
		case !r.provedWorking && time.Since(r.startedAt) >= timeAliveThatProvesARunnerWorks:
			c.noteProvedWorking(r)
		}
	}
}

func (c *controller) lookAfterRunners(ctx context.Context) {
	finishing := context.WithoutCancel(ctx)
	c.noteRunnerStepsInFlight()
	c.endRunners(finishing)
	c.lookAfterStrayProjects(finishing)
	c.removeRunnersNoLongerWanted(finishing)
	c.startOrGiveUpRegisteredRunners(ctx)
	if !c.takesNoNewJobs {
		c.noteProblemsOfMissingRunners()
		c.registerWantedRunners(ctx)
	}
}

func (c *controller) registerRunner(ctx context.Context, t *target, slot int, project, replaces string) bool {
	r := &runner{
		registration: registration{
			Name:     t.runnerNames.newRegistration(slot),
			Project:  project,
			Slot:     slot,
			ScaleSet: t.scaleSet.record.address(),
		},
		phase:    registering,
		replaces: replaces,
	}
	if err := c.registrations.write(r.Name, r.registration); err != nil {
		t.registeringRunners.noteFailure(err)
		log.Error("could not record a new registration", "scale_set", t.name, "error", err)
		return false
	}
	c.runners[r.Name] = r
	r.registering.begin()
	client, scaleSetID, name, targetName := t.scaleSet.client, r.ScaleSet.ID, r.Name, t.name
	c.inWorker(func() event {
		config, err := client.GenerateJitRunnerConfig(
			ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, scaleSetID,
		)
		if err == nil && config.Runner == nil {
			err = fmt.Errorf("GitHub answered the just-in-time configuration of %s without its runner", name)
		}
		if err != nil {
			return runnerRegistered{name: name, target: targetName, cancelled: ctx.Err() != nil, err: err}
		}
		return runnerRegistered{name: name, target: targetName, runnerID: config.Runner.ID, jitConfig: config.EncodedJITConfig}
	})
	return true
}

type runnerRegistered struct {
	name      string
	target    string
	runnerID  int
	jitConfig string
	cancelled bool
	err       error
}

func (e runnerRegistered) apply(c *controller) {
	r, t := c.runners[e.name], c.targetNamed(e.target)
	if r == nil || t == nil {
		return
	}
	if e.err != nil {
		r.markEnded()
		if e.cancelled {
			r.registering.abandon()
			return
		}
		r.registering.failed(e.err)
		t.registeringRunners.noteFailureSince(e.err, r.registering.failingSince)
		log.Error("could not register a runner, so the controller tries again later", "scale_set", t.name, "error", e.err)
		if scaleSetIsGoneFromGitHub(e.err, r.ScaleSet.ID) && t.scaleSet != nil && r.ScaleSet.is(t.scaleSet.record.address()) {
			log.Warn("GitHub does not know the scale set any more, so the controller looks it up again", "scale_set", t.name)
			c.stopUsingScaleSet(t)
		}
		return
	}
	r.registering.succeeded()
	t.registeringRunners.noteSuccess()
	r.RunnerID, r.jitConfig, r.phase = e.runnerID, e.jitConfig, registered
	if err := c.registrations.write(r.Name, r.registration); err != nil {
		log.Error("could not record the id of a new registration, so it is found by its name later", "error", err)
	}
}

func (c *controller) giveUpRegisteredRunnersThatNoLongerCount() {
	for _, r := range c.runners {
		if r.phase == registered && !c.stillCounts(r) {
			r.markEnded()
		}
	}
}

func (c *controller) startOrGiveUpRegisteredRunners(ctx context.Context) {
	c.giveUpRegisteredRunnersThatNoLongerCount()
	for _, r := range c.runnersByName() {
		switch {
		case r.phase != registered:
		case r.replaces != "" && !c.advanceReplacement(ctx, r):
		case !c.projectIsOccupied(r.Project):
			c.startRunnerProject(ctx, r)
		}
	}
}

func (c *controller) startRunnerProject(ctx context.Context, r *runner) {
	r.phase = starting
	attempt := r.starting.begin()
	source := c.sources.of(r)
	registered, jitConfig := r.registration, r.jitConfig
	template, startedAnewAt := c.runnerFolderTemplate.folder, c.startedAnewAt
	r.jitConfig = ""
	finishing := context.WithoutCancel(ctx)
	c.inWorker(func() event {
		runnerFolder := source.runnerFolder(registered.runnerFolderName())
		if !source.hasKeptRunnerFolder(registered.runnerFolderName()) {
			if err := makeRunnerFolder(finishing, runnerFolder, template, registered.Project, attempt.made); err != nil {
				return runnerStarted{name: registered.Name, err: err}
			}
		}
		variables := []string{
			"RUNNER_REGISTRATION=" + registered.Name,
			"JITCONFIG=" + jitConfig,
			"RUNNER_FOLDER=" + runnerFolder,
			"RUNNERS_STARTED_ANEW_AT=" + strconv.FormatInt(startedAnewAt.Unix(), 10),
		}
		attempt.made()
		err := startProject(finishing, registered.Project, source.composeFile, attempt.made, variables...)
		return runnerStarted{name: registered.Name, err: err}
	})
}

type runnerStarted struct {
	name string
	err  error
}

func (e runnerStarted) apply(c *controller) {
	r := c.runners[e.name]
	if r == nil {
		return
	}
	c.noteProjectChanged(r.Project)
	if e.err != nil {
		r.starting.failed(e.err)
		r.phase = ending
		c.noteRunnerDidNotWork(r, e.err, r.starting.failingSince)
		return
	}
	r.starting.succeeded()
	r.phase, r.startedAt = started, time.Now()
	log.Info("started a runner", "project", r.Project, "registration", r.Name)
}

func (c *controller) endRunners(ctx context.Context) {
	for _, r := range c.runnersByName() {
		if r.phase != ending {
			continue
		}
		c.health.noteStep(removingEndedProjectsProblem, &r.ending)
		if !r.ending.mayStart() {
			continue
		}
		attempt := r.ending.begin()
		source, registered := c.sources.of(r), r.registration
		endedRunnerFoldersParentFolder, recordsInStorage := c.endedRunnerFoldersParentFolder, c.recordsInStorage
		c.inWorker(func() event {
			if err := removeProject(ctx, registered.Project); err != nil {
				return runnerEnded{name: registered.Name, err: err}
			}
			attempt.made()
			if source.keepsRunnerFolder {
				handSlotRecordsToImageCache(
					source, registered.runnerFolderName(), endedRunnerFoldersParentFolder, recordsInStorage, attempt.made,
				)
			} else {
				handRunnerFolderToImageCache(
					ctx, source, registered.runnerFolderName(), endedRunnerFoldersParentFolder, attempt.made,
				)
			}
			return runnerEnded{name: registered.Name}
		})
	}
}

type runnerEnded struct {
	name string
	err  error
}

func (e runnerEnded) apply(c *controller) {
	r := c.runners[e.name]
	if r == nil {
		return
	}
	if e.err != nil {
		r.ending.failed(e.err)
		log.Error("could not remove the project of an ended runner, so the controller tries again later", "project", r.Project, "error", e.err)
		return
	}
	r.ending.succeeded()
	r.markEnded()
	c.noteProjectChanged(r.Project)
	log.Info("removed the project of an ended runner", "project", r.Project)
	if !r.startedAt.IsZero() && !r.provedWorking && !r.removal.removedFromGitHub {
		c.noteRunnerDidNotWork(r, errors.New("the runner ended without taking a job"), time.Now())
	}
}
