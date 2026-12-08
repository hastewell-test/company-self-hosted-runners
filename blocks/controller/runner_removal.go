package main

import (
	"context"
	"errors"

	"github.com/actions/scaleset"
)

type runnerRegistry interface {
	GetRunnerByName(ctx context.Context, runnerName string) (*scaleset.RunnerReference, error)
	RemoveRunner(ctx context.Context, runnerID int64) error
}

type runnerRemoval struct {
	busy    map[int]*retryWait
	leaving map[int]bool
}

func newRunnerRemoval() runnerRemoval {
	return runnerRemoval{busy: map[int]*retryWait{}, leaving: map[int]bool{}}
}

func (r runnerRemoval) noteJobs(message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobStartedMessages {
		r.noteBusy(job.RunnerID)
	}
	for _, job := range message.JobCompletedMessages {
		r.leaving[job.RunnerID] = true
	}
}

func (r runnerRemoval) noteBusy(runnerID int) {
	busy, found := r.busy[runnerID]
	if !found {
		busy = &retryWait{}
		r.busy[runnerID] = busy
	}
	busy.lengthen()
}

func (r runnerRemoval) staying(live []liveRunner) []liveRunner {
	isLive := map[int]bool{}
	var staying []liveRunner
	for _, runner := range live {
		isLive[runner.registration.RunnerID] = true
		if !r.leaving[runner.registration.RunnerID] {
			staying = append(staying, runner)
		}
	}
	for runnerID := range r.busy {
		if !isLive[runnerID] {
			delete(r.busy, runnerID)
		}
	}
	for runnerID := range r.leaving {
		if !isLive[runnerID] {
			delete(r.leaving, runnerID)
		}
	}
	return staying
}

func (r runnerRemoval) removeIdle(
	ctx context.Context, registry runnerRegistry, scaleSetID int, live []liveRunner, wanted int,
) (removed []int, err error) {
	staying := r.staying(live)
	surplus := len(staying) - wanted
	for _, runner := range staying {
		if surplus <= 0 {
			break
		}
		runnerID := runner.registration.RunnerID
		if busy, found := r.busy[runnerID]; found && busy.waits() {
			continue
		}
		if runner.registration.ScaleSetID != scaleSetID {
			r.leaving[runnerID] = true
			removed = append(removed, runnerID)
			surplus--
			continue
		}
		removalErr := removeFromGitHub(ctx, registry, scaleSetID, runner.registration)
		switch {
		case errors.Is(removalErr, scaleset.JobStillRunningError):
			r.noteBusy(runnerID)
		case removalErr != nil:
			err = removalErr
			log.Error("could not remove a runner that waits without a job", "project", runner.project, "error", removalErr)
		default:
			r.leaving[runnerID] = true
			removed = append(removed, runnerID)
			surplus--
			log.Info("removed a runner that waited without a job", "project", runner.project)
		}
	}
	if err != nil {
		problems.Report(removingWaitingRunners, err)
	} else {
		problems.Clear(removingWaitingRunners)
	}
	return removed, err
}
