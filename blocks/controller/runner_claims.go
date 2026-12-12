package main

import (
	"errors"
	"fmt"
	"os"

	"company-self-hosted-runners/blocks/go-library/beneath"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"

	"golang.org/x/sys/unix"
)

const (
	claimedByTheController                 = "controller"
	endingRunnersGitHubCannotRemoveProblem = "ending idle runners that GitHub cannot remove"
)

type claimOutcome int

const (
	claimsFolderNotReady claimOutcome = iota
	claimedForEnding
	heldByJob
)

func openRunnerClaims(runnerFolder, claimsInStorage string) (claims *os.File, ready bool, err error) {
	claims, err = beneath.Open(runnerfolder.Storage(runnerFolder), claimsInStorage, unix.O_RDONLY|unix.O_DIRECTORY)
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.EXDEV):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("could not open the runner claims in %s: %w", runnerFolder, err)
	}
	return claims, true, nil
}

func claimRunnerForEnding(runnerFolder, claimsInStorage, registrationName string) (claimOutcome, error) {
	claims, ready, err := openRunnerClaims(runnerFolder, claimsInStorage)
	if !ready {
		return claimsFolderNotReady, err
	}
	defer claims.Close()
	folder := int(claims.Fd())
	for range 2 {
		err := unix.Symlinkat(claimedByTheController, folder, registrationName)
		if err == nil {
			return claimedForEnding, nil
		}
		if !errors.Is(err, unix.EEXIST) {
			return 0, fmt.Errorf("could not claim the runner %s for its ending: %w", registrationName, err)
		}
		claimedByController, err := isClaimedByTheController(folder, registrationName)
		switch {
		case err == nil && claimedByController:
			return claimedForEnding, nil
		case err == nil:
			return heldByJob, nil
		case !errors.Is(err, unix.ENOENT):
			return 0, fmt.Errorf("could not read the claim of the runner %s: %w", registrationName, err)
		}
	}
	return heldByJob, nil
}

func runnerIsClaimedForEnding(runnerFolder, claimsInStorage, registrationName string) (bool, error) {
	claims, ready, err := openRunnerClaims(runnerFolder, claimsInStorage)
	if !ready {
		return false, err
	}
	defer claims.Close()
	claimedByController, err := isClaimedByTheController(int(claims.Fd()), registrationName)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	return claimedByController, err
}

func isClaimedByTheController(claimsFolder int, registrationName string) (bool, error) {
	claimant := make([]byte, len(claimedByTheController)+1)
	length, err := unix.Readlinkat(claimsFolder, registrationName, claimant)
	if errors.Is(err, unix.EINVAL) {
		return false, nil
	}
	return err == nil && string(claimant[:length]) == claimedByTheController, err
}

func (c *controller) endsHereInsteadOfThroughGitHub(r *runner) bool {
	return c.takesNoNewJobs && !r.removal.inFlight && r.removal.lastOutcome != refusedAsBusy && !c.removalMayStillSucceed(r)
}

func (c *controller) endHereUnlessJobHoldsIt(r *runner) {
	if r.isKnownBusy() {
		return
	}
	c.health.noteStep(endingRunnersGitHubCannotRemoveProblem, &r.claimingForEnding)
	if !r.claimingForEnding.mayStart() {
		return
	}
	r.claimingForEnding.begin()
	runnerFolder := c.sources.of(r).runnerFolder(r.runnerFolderName())
	claimsInStorage, name := c.runnerClaimsInStorage, r.Name
	c.inWorker(func() event {
		outcome, err := claimRunnerForEnding(runnerFolder, claimsInStorage, name)
		return runnerClaimed{name: name, outcome: outcome, err: err}
	})
}

type runnerClaimed struct {
	name    string
	outcome claimOutcome
	err     error
}

func (e runnerClaimed) apply(c *controller) {
	r := c.runners[e.name]
	if r == nil {
		return
	}
	if e.err != nil {
		if r.claimingForEnding.failure == nil {
			log.Error("could not end an idle runner that GitHub cannot remove, so the controller tries again later",
				"registration", r.Name, "error", e.err)
		}
		r.claimingForEnding.failed(e.err)
		return
	}
	r.claimingForEnding.succeeded()
	if r.phase != started {
		return
	}
	switch e.outcome {
	case claimsFolderNotReady:
		r.claimingForEnding.retry.lengthen()
	case heldByJob:
		log.Info("a runner that GitHub cannot remove has a job, so it ends once the job has ended", "registration", r.Name)
		r.hasJob = true
	case claimedForEnding:
		log.Info("ends an idle runner here, because GitHub cannot remove it now", "project", r.Project, "registration", r.Name)
		c.endHere(r)
	}
}

func (c *controller) endHere(r *runner) {
	c.noteProvedWorking(r)
	r.phase = ending
}

func (c *controller) endRunnersAlreadyClaimedForEnding() {
	for _, r := range c.runners {
		c.endIfAlreadyClaimedForEnding(r)
	}
}

func (c *controller) endIfAlreadyClaimedForEnding(r *runner) {
	if r.phase != started {
		return
	}
	runnerFolder := c.sources.of(r).runnerFolder(r.runnerFolderName())
	claimed, err := runnerIsClaimedForEnding(runnerFolder, c.runnerClaimsInStorage, r.Name)
	if err != nil {
		log.Error("could not read whether the controller claimed a runner for its ending, so the runner stays started and a job given to it may fail",
			"registration", r.Name, "error", err)
		return
	}
	if claimed {
		log.Info("ends a runner here, because the controller claimed it for its ending before the controller started again",
			"project", r.Project, "registration", r.Name)
		c.endHere(r)
	}
}
