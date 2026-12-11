package main

import (
	"context"
	"slices"
	"time"
)

type waitingJob struct {
	target *target
	since  time.Time
}

type placesForNewRunners struct {
	emptySlots              []int
	ephemeralPlaces         int
	spareReadyRunners       []spareReadyRunner
	keptForSingleSourceJobs map[*runnerSource]int
}

func (c *controller) registerWantedRunners(ctx context.Context) {
	free := c.findFreePlaces()
	jobs := c.waitingJobsToServe()
	readyRunnersMissing := c.readyRunnersMissing()
	free.keepRoomForSingleSourceJobs(jobs)
	for _, job := range jobs {
		free.releaseRoomKeptFor(job)
		c.registerRunnerForJob(ctx, job.target, &free)
	}
	for _, t := range c.targetsThatMayRegisterRunners() {
		for range readyRunnersMissing[t] {
			if !c.registerRunnerInFirstSourceWithRoom(ctx, t, &free) {
				break
			}
		}
	}
}

func (c *controller) targetsTakingJobs() []*target {
	var targets []*target
	for _, t := range c.targets {
		if t.isWanted && t.scaleSet != nil && t.scaleSet.client != nil && t.session.jobCountsKnown {
			targets = append(targets, t)
		}
	}
	return targets
}

func (c *controller) targetsThatMayRegisterRunners() []*target {
	var targets []*target
	for _, t := range c.targetsTakingJobs() {
		if !t.registeringRunners.waits() {
			targets = append(targets, t)
		}
	}
	return targets
}

func (c *controller) waitingJobsToServe() []waitingJob {
	var jobs []waitingJob
	for _, t := range c.targetsThatMayRegisterRunners() {
		for _, since := range newestWaitingJobs(t.session.jobs.waitingJobsOldestFirst(), c.jobsWithoutRunnerCount(t)) {
			jobs = append(jobs, waitingJob{target: t, since: since})
		}
	}
	slices.SortStableFunc(jobs, func(a, b waitingJob) int { return a.since.Compare(b.since) })
	return jobs
}

func newestWaitingJobs(waitingOldestFirst []time.Time, withoutRunner int) []time.Time {
	count := min(len(waitingOldestFirst), withoutRunner)
	return waitingOldestFirst[len(waitingOldestFirst)-count:]
}

func (c *controller) readyRunnersMissing() map[*target]int {
	missing := map[*target]int{}
	for _, t := range c.targetsThatMayRegisterRunners() {
		missing[t] = c.readyRunnersMissingOf(t)
	}
	return missing
}

func (c *controller) findFreePlaces() placesForNewRunners {
	persisted, ephemeral := c.sources.persisted, c.sources.ephemeral
	free := placesForNewRunners{keptForSingleSourceJobs: map[*runnerSource]int{}}
	occupied := c.slotsHoldingRunners()
	ephemeralInUse := 0
	for _, r := range c.runners {
		if r.occupiesPlace() && !r.isOnSlot() {
			ephemeralInUse++
		}
	}
	for number := 1; number <= persisted.places; number++ {
		if !occupied[number] && c.slotCanTakeNewRunner(number) && !c.projectIsOccupied(slotProjectName(number)) {
			free.emptySlots = append(free.emptySlots, number)
		}
	}
	if c.ephemeralPlacesCanTakeNewRunners() {
		free.ephemeralPlaces = max(0, ephemeral.places-ephemeralInUse)
	}
	free.spareReadyRunners = c.spareReadyRunners()
	return free
}

func (f *placesForNewRunners) keepRoomForSingleSourceJobs(jobs []waitingJob) {
	for _, job := range jobs {
		if len(job.target.sources) == 1 {
			f.keptForSingleSourceJobs[job.target.sources[0]]++
		}
	}
}

func (f *placesForNewRunners) releaseRoomKeptFor(job waitingJob) {
	if len(job.target.sources) == 1 {
		f.keptForSingleSourceJobs[job.target.sources[0]]--
	}
}

func (f *placesForNewRunners) roomIn(source *runnerSource) int {
	if source.keepsRunnerFolder {
		return len(f.emptySlots)
	}
	return f.ephemeralPlaces
}

func (f *placesForNewRunners) hasRoomBeyondKeptIn(source *runnerSource) bool {
	return f.roomIn(source) > f.keptForSingleSourceJobs[source]
}

func (c *controller) registerRunnerForJob(ctx context.Context, t *target, free *placesForNewRunners) {
	if len(t.sources) == 1 {
		source := t.sources[0]
		if !c.registerRunnerIn(ctx, t, source, free) {
			c.takeOverSpareReadyRunner(ctx, t, source, free)
		}
		return
	}
	for _, source := range t.sources {
		if free.hasRoomBeyondKeptIn(source) && c.registerRunnerIn(ctx, t, source, free) {
			return
		}
		if c.takeOverSpareReadyRunner(ctx, t, source, free) {
			return
		}
	}
	c.registerRunnerInFirstSourceWithRoom(ctx, t, free)
}

func (c *controller) registerRunnerInFirstSourceWithRoom(ctx context.Context, t *target, free *placesForNewRunners) bool {
	for _, source := range t.sources {
		if c.registerRunnerIn(ctx, t, source, free) {
			return true
		}
	}
	return false
}

func (c *controller) registerRunnerIn(ctx context.Context, t *target, source *runnerSource, free *placesForNewRunners) bool {
	if free.roomIn(source) == 0 {
		return false
	}
	if source.keepsRunnerFolder {
		number := free.emptySlots[0]
		free.emptySlots = free.emptySlots[1:]
		return c.registerRunner(ctx, t, number, slotProjectName(number), "")
	}
	free.ephemeralPlaces--
	return c.registerRunner(ctx, t, 0, ephemeralProjectName(), "")
}
