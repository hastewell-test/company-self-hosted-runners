package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

type strayRunnerAdoption struct {
	isPossible   bool
	registration string
	slot         int
	lookingUp    step
	isOver       bool
}

func (c *controller) adoptionOf(project string, seen observedProject) strayRunnerAdoption {
	adoption := strayRunnerAdoption{registration: seen.registration}
	slot, isSlot := slotOfProject(project)
	if isSlot {
		adoption.slot = slot
	}
	adoption.isPossible = c.appUnusable == nil && seen.registration != "" && (isSlot || isEphemeralProjectName(project))
	return adoption
}

func (a *strayRunnerAdoption) mayStillSucceed() bool {
	return a.isPossible && !a.isOver
}

func (a *strayRunnerAdoption) mayStillSucceedWithoutFailing() bool {
	return a.mayStillSucceed() && (a.lookingUp.inFlight || a.lookingUp.failure == nil)
}

func (c *controller) strayRunnerMayStillBeAdoptedOrRetried() bool {
	for _, stray := range c.strayProjects {
		if stray.adoption.mayStillSucceed() {
			return true
		}
	}
	return false
}

func (c *controller) strayRunnerMayStillBeAdopted() bool {
	for _, stray := range c.strayProjects {
		if stray.adoption.mayStillSucceedWithoutFailing() {
			return true
		}
	}
	return false
}

func (c *controller) adoptStrayRunner(ctx context.Context, project string, stray *strayProject) {
	adoption := &stray.adoption
	c.health.noteStep("looking up on GitHub the runners the controller has no record of", &adoption.lookingUp)
	if !adoption.lookingUp.mayStart() {
		return
	}
	adoption.lookingUp.begin()
	app, places, name := c.app, c.knownPlaces(), adoption.registration
	c.inWorker(func() event {
		lookedUp := strayRunnerLookedUp{project: project, registration: name}
		lookedUp.scaleSet, lookedUp.runnerID, lookedUp.err = findRunnerOnGitHub(ctx, app, places, name)
		return lookedUp
	})
}

func (c *controller) knownPlaces() []string {
	var places []string
	addPlace := func(url string) {
		if url != "" && !slices.ContainsFunc(places, func(place string) bool { return isSamePlace(place, url) }) {
			places = append(places, url)
		}
	}
	for _, t := range c.targets {
		addPlace(t.settings.URL)
	}
	for _, s := range c.scaleSets {
		addPlace(s.record.URL)
	}
	return places
}

func findRunnerOnGitHub(
	ctx context.Context, app githubapp.App, places []string, name string,
) (scaleSet scaleSetAddress, runnerID int, err error) {
	for _, place := range places {
		client, err := scaleSetClient(ctx, app, place)
		if errors.Is(err, githubapp.ErrNotInstalled) {
			continue
		}
		if err != nil {
			return scaleSetAddress{}, 0, err
		}
		found, err := client.GetRunnerByName(ctx, name)
		if err != nil {
			return scaleSetAddress{}, 0, err
		}
		if found != nil && found.RunnerScaleSetID > 0 {
			return scaleSetAddress{URL: place, ID: found.RunnerScaleSetID}, found.ID, nil
		}
	}
	return scaleSetAddress{}, 0, nil
}

type strayRunnerLookedUp struct {
	project      string
	registration string
	scaleSet     scaleSetAddress
	runnerID     int
	err          error
}

func (e strayRunnerLookedUp) apply(c *controller) {
	stray := c.strayProjects[e.project]
	if stray == nil {
		return
	}
	adoption := &stray.adoption
	switch {
	case e.err != nil:
		adoption.lookingUp.failed(e.err)
		log.Error(
			"could not look up on GitHub a runner the controller has no record of, so it tries again later",
			"project", e.project, "registration", e.registration, "error", e.err,
		)
	case e.runnerID == 0 || c.runners[e.registration] != nil:
		adoption.lookingUp.succeeded()
		adoption.isOver = true
		if stray.alive {
			logStrayRunnerLeftAlone(e.project)
		}
	default:
		c.takeOverStrayRunner(e, stray)
	}
}

func (c *controller) takeOverStrayRunner(e strayRunnerLookedUp, stray *strayProject) {
	registered := registration{
		Name:     e.registration,
		Project:  e.project,
		Slot:     stray.adoption.slot,
		ScaleSet: e.scaleSet,
		RunnerID: e.runnerID,
	}
	if err := c.registrations.write(registered.Name, registered); err != nil {
		stray.adoption.lookingUp.failed(err)
		log.Error("could not record the registration of a runner found on GitHub, so the controller tries again later", "error", err)
		return
	}
	r := &runner{registration: registered, phase: ending}
	if stray.alive {
		r.phase, r.startedAt, r.provedWorking = started, time.Now(), true
	}
	c.runners[registered.Name] = r
	stray.adoption.lookingUp.succeeded()
	delete(c.strayProjects, e.project)
	c.knowScaleSetAt(registered.ScaleSet)
	log.Warn(
		"found on GitHub the registration of a runner project the controller had no record of, "+
			"so the controller records it again and looks after the runner",
		"project", registered.Project, "registration", registered.Name,
	)
	c.endIfAlreadyClaimedForEnding(r)
}

func logStrayRunnerLeftAlone(project string) {
	log.Warn("a runner project runs a registration the controller does not know, so it is left alone", "project", project)
}
