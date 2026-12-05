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
	busy    map[string]bool
	leaving map[string]bool
}

func newRunnerRemoval() runnerRemoval {
	return runnerRemoval{busy: map[string]bool{}, leaving: map[string]bool{}}
}

func (r runnerRemoval) noteJobs(message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobStartedMessages {
		r.busy[job.RunnerName] = true
	}
	for _, job := range message.JobCompletedMessages {
		r.leaving[job.RunnerName] = true
	}
}

func (r runnerRemoval) staying(running []string) []string {
	isRunning := map[string]bool{}
	var staying []string
	for _, runner := range running {
		isRunning[runner] = true
		if !r.leaving[runner] {
			staying = append(staying, runner)
		}
	}
	for _, known := range []map[string]bool{r.busy, r.leaving} {
		for runner := range known {
			if !isRunning[runner] {
				delete(known, runner)
			}
		}
	}
	return staying
}

func (r runnerRemoval) removeIdle(
	ctx context.Context, registry runnerRegistry, scaleSetID int, staying []string, wanted int,
) {
	surplus := len(staying) - wanted
	for _, runner := range staying {
		if surplus <= 0 {
			return
		}
		if r.busy[runner] {
			continue
		}
		registered, err := registry.GetRunnerByName(ctx, runner)
		isRegistered := err == nil && registered != nil && registered.RunnerScaleSetID == scaleSetID
		if isRegistered {
			err = registry.RemoveRunner(ctx, int64(registered.ID))
		}
		switch {
		case errors.Is(err, scaleset.JobStillRunningError):
			r.busy[runner] = true
		case err != nil:
			log.Error("could not remove a runner that waits without a job", "project", runner, "error", err)
		case !isRegistered:
			r.leaving[runner] = true
			surplus--
		default:
			r.leaving[runner] = true
			surplus--
			log.Info("removed a runner that waited without a job", "project", runner)
		}
	}
}
