package main

import (
	"slices"
	"time"

	"github.com/actions/scaleset"
)

type jobBook struct {
	assigned       int
	running        int
	waitingSince   map[int64]time.Time
	sessionStarted time.Time
}

func newJobBook() jobBook {
	return jobBook{waitingSince: map[int64]time.Time{}, sessionStarted: time.Now()}
}

func (b *jobBook) note(message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobAssignedMessages {
		assignedAt := job.ScaleSetAssignTime
		if assignedAt.IsZero() {
			assignedAt = time.Now()
		}
		b.waitingSince[job.RunnerRequestID] = assignedAt
	}
	for _, job := range message.JobStartedMessages {
		delete(b.waitingSince, job.RunnerRequestID)
	}
	for _, job := range message.JobCompletedMessages {
		delete(b.waitingSince, job.RunnerRequestID)
	}
	if statistics := message.Statistics; statistics != nil {
		b.assigned = statistics.TotalAssignedJobs
		b.running = statistics.TotalRunningJobs
		if b.waitingCount() == 0 {
			clear(b.waitingSince)
		}
	}
}

func (b *jobBook) waitingCount() int {
	return max(0, b.assigned-b.running)
}

func (b *jobBook) waitingJobsOldestFirst() []time.Time {
	var waiting []time.Time
	for _, since := range b.waitingSince {
		waiting = append(waiting, since)
	}
	for len(waiting) < b.waitingCount() {
		waiting = append(waiting, b.sessionStarted)
	}
	slices.SortFunc(waiting, func(a, b time.Time) int { return a.Compare(b) })
	return waiting[:b.waitingCount()]
}
