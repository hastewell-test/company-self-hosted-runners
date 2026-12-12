package main

import (
	"context"
	"errors"

	"github.com/actions/scaleset"
)

type removalOutcome int

const (
	notTried removalOutcome = iota
	failedOnGitHub
	refusedAsBusy
)

type runnerRemoval struct {
	step
	busy              retryWait
	lastOutcome       removalOutcome
	removedFromGitHub bool
}

func (r *runnerRemoval) begin() {
	r.step.begin()
	r.lastOutcome = notTried
}

func (r *runnerRemoval) noteRefusedAsBusy() {
	r.step = step{}
	r.busy.lengthen()
	r.lastOutcome = refusedAsBusy
}

func (r *runnerRemoval) noteFailed(err error) {
	r.failed(err)
	r.lastOutcome = failedOnGitHub
}

func (r *runnerRemoval) forgetLastOutcome() {
	r.lastOutcome = notTried
}

func (r *runnerRemoval) mayStillSucceed() bool {
	return !r.removedFromGitHub && (r.inFlight || r.lastOutcome == notTried)
}

func (c *controller) removalMayStillSucceed(r *runner) bool {
	return r.removal.mayStillSucceed() && c.canReachOnGitHub(c.scaleSetAt(r.ScaleSet))
}

const (
	removingRunnersProblem       = "removing runners from GitHub"
	removingEndedProjectsProblem = "removing the projects of ended runners"
)

func (r *runner) mayBeRemovedOnceRegistered() bool {
	return !r.removal.removedFromGitHub && r.removal.mayStart() && !r.removal.busy.waits() &&
		(r.phase == ended || !r.isKnownBusy())
}

func (r *runner) mayStartRemoval() bool {
	return r.phase != registering && r.mayBeRemovedOnceRegistered()
}

func (c *controller) removeRunnersNoLongerWanted(ctx context.Context) {
	c.removeSurplusIdleRunners(ctx)
	c.removeRunnersThatTakeNoMoreJobs(ctx)
	c.removeRegistrationsOfEndedRunners(ctx)
}

func (c *controller) removeSurplusIdleRunners(ctx context.Context) {
	if c.takesNoNewJobs {
		return
	}
	for _, t := range c.targetsTakingJobs() {
		c.removeIdleRunnersBeyond(ctx, c.startedRunnersOf(t), c.wantedStartedRunnerCount(t))
	}
}

func (c *controller) removeRunnersThatTakeNoMoreJobs(ctx context.Context) {
	for _, r := range c.runnersByName() {
		if r.phase != started || !r.takesOrAwaitsJob() || (!c.takesNoNewJobs && !c.isDrained(r)) {
			continue
		}
		if c.endsHereInsteadOfThroughGitHub(r) {
			c.endHereUnlessJobHoldsIt(r)
			continue
		}
		c.health.noteStep(removingRunnersProblem, &r.removal.step)
		if r.mayStartRemoval() {
			c.removeFromGitHub(ctx, r)
		}
	}
}

func (c *controller) removeRegistrationsOfEndedRunners(ctx context.Context) {
	for _, r := range c.runnersByName() {
		switch {
		case r.phase != ended:
		case r.removal.removedFromGitHub || c.scaleSetAt(r.ScaleSet) == nil:
			c.forgetRunner(r)
		default:
			c.health.noteStep(removingRunnersProblem, &r.removal.step)
			if r.mayStartRemoval() {
				c.removeFromGitHub(ctx, r)
			}
		}
	}
}

func (c *controller) removeIdleRunnersBeyond(ctx context.Context, startedRunners []*runner, wanted int) {
	surplus := len(startedRunners) - wanted
	for _, r := range startedRunners {
		if r.removal.inFlight {
			surplus--
			c.health.noteStep(removingRunnersProblem, &r.removal.step)
		}
	}
	var failedEarlier *runner
	for _, r := range startedRunners {
		if surplus <= 0 {
			return
		}
		if !r.mayStartRemoval() {
			if failedEarlier == nil && !r.removal.inFlight && r.removal.failure != nil {
				failedEarlier = r
			}
			continue
		}
		if c.removeFromGitHub(ctx, r) {
			surplus--
		}
	}
	if surplus > 0 && failedEarlier != nil {
		c.health.noteStep(removingRunnersProblem, &failedEarlier.removal.step)
	}
}

func (c *controller) removeFromGitHub(ctx context.Context, r *runner) (begun bool) {
	s := c.scaleSetAt(r.ScaleSet)
	if s == nil || s.client == nil {
		return false
	}
	r.removal.begin()
	client, scaleSetID, registered := s.client, s.record.ID, r.registration
	c.inWorker(func() event {
		return runnerRemoved{name: registered.Name, err: removeRegistration(ctx, client, scaleSetID, registered)}
	})
	return true
}

func removeRegistration(ctx context.Context, client *scaleset.Client, scaleSetID int, registered registration) error {
	runnerID := registered.RunnerID
	if runnerID == 0 {
		found, err := client.GetRunnerByName(ctx, registered.Name)
		if err != nil {
			return err
		}
		if found == nil || found.RunnerScaleSetID != scaleSetID {
			return nil
		}
		runnerID = found.ID
	}
	err := client.RemoveRunner(ctx, int64(runnerID))
	if runnerIsGoneFromGitHub(err, runnerID) {
		return nil
	}
	return err
}

type runnerRemoved struct {
	name string
	err  error
}

func (e runnerRemoved) apply(c *controller) {
	r := c.runners[e.name]
	if r == nil {
		return
	}
	switch {
	case errors.Is(e.err, scaleset.JobStillRunningError):
		if r.removal.busy.wait == 0 {
			log.Info("a runner has a job, so it is removed once the job has ended", "registration", r.Name)
		}
		r.removal.noteRefusedAsBusy()
	case e.err != nil:
		if r.removal.failure == nil {
			log.Error("could not remove a runner from GitHub, so the controller tries again later", "registration", r.Name, "error", e.err)
		}
		r.removal.noteFailed(e.err)
	default:
		r.removal.succeeded()
		r.removal.removedFromGitHub = true
		if r.phase == ended {
			c.forgetRunner(r)
			return
		}
		if r.phase == started {
			c.noteProvedWorking(r)
		}
		log.Info("removed a runner from GitHub", "project", r.Project, "registration", r.Name)
	}
}
