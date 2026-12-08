package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/actions/scaleset"
)

type registrationCleanUp struct {
	registrations     registrations
	retries           map[string]*cleanUpRetry
	removedFromGitHub map[string]bool
}

type cleanUpRetry struct {
	retryWait
	failed bool
}

func newRegistrationCleanUp(recorded registrations) registrationCleanUp {
	return registrationCleanUp{
		registrations:     recorded,
		retries:           map[string]*cleanUpRetry{},
		removedFromGitHub: map[string]bool{},
	}
}

func (c registrationCleanUp) removeUnused(
	ctx context.Context, registry runnerRegistry, scaleSetID int,
	recorded []registration, live []liveRunner, remainingProjects map[string]bool,
) {
	inUse := map[string]bool{}
	for _, runner := range live {
		inUse[runner.registration.Name] = true
	}
	latest := latestRegistrationOfEachProject(recorded)
	for _, registered := range recorded {
		if inUse[registered.Name] || c.waitsToRetry(registered.Name) {
			continue
		}
		if !c.removedFromGitHub[registered.Name] {
			if err := removeFromGitHub(ctx, registry, scaleSetID, registered); err != nil {
				c.retryLater(registered.Name, err)
				continue
			}
			delete(c.retries, registered.Name)
			c.removedFromGitHub[registered.Name] = true
		}
		ownsRemainingProject := remainingProjects[registered.Project] && latest[registered.Project].Name == registered.Name
		if ownsRemainingProject {
			continue
		}
		if err := c.registrations.forget(registered.Name); err != nil {
			log.Error("could not forget a removed registration, so the controller tries again later", "error", err)
			continue
		}
		delete(c.removedFromGitHub, registered.Name)
	}
	c.reportFailures()
}

func removeFromGitHub(ctx context.Context, registry runnerRegistry, scaleSetID int, registered registration) error {
	if registered.ScaleSetID != scaleSetID {
		return nil
	}
	runnerID := registered.RunnerID
	if runnerID == 0 {
		found, err := registry.GetRunnerByName(ctx, registered.Name)
		if err != nil {
			return err
		}
		if found == nil || found.RunnerScaleSetID != scaleSetID {
			return nil
		}
		runnerID = found.ID
	}
	err := registry.RemoveRunner(ctx, int64(runnerID))
	if isGone(err) {
		return nil
	}
	return err
}

func isGone(err error) bool {
	return errors.Is(err, scaleset.RunnerNotFoundError) || errors.Is(err, scaleset.NotFoundError)
}

func (c registrationCleanUp) waitsToRetry(name string) bool {
	retry, found := c.retries[name]
	return found && retry.waits()
}

func (c registrationCleanUp) retryLater(name string, err error) {
	retry, found := c.retries[name]
	if !found {
		retry = &cleanUpRetry{}
		c.retries[name] = retry
		if errors.Is(err, scaleset.JobStillRunningError) {
			log.Info("a registration still has a job, so the controller removes it once the job has ended", "registration", name)
		} else {
			log.Error("could not remove a registration from GitHub, so the controller tries again later", "registration", name, "error", err)
		}
	}
	retry.lengthen()
	retry.failed = !errors.Is(err, scaleset.JobStillRunningError)
	if retry.failed {
		problems.Report(removingUnusedRegistrations, fmt.Errorf("%s: %w", name, err))
	}
}

func (c registrationCleanUp) reportFailures() {
	for _, retry := range c.retries {
		if retry.failed {
			return
		}
	}
	problems.Clear(removingUnusedRegistrations)
}
