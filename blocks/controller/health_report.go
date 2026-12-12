package main

import (
	"errors"
	"maps"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
)

type healthReport struct {
	problems               *health.Problems
	reported               map[string]notedProblem
	noted                  map[string]notedProblem
	recordsRunnerLookAfter bool
	notesOfRunnerLookAfter []healthNote
}

type notedProblem struct {
	failure error
	since   time.Time
}

type healthNote struct {
	work    string
	problem func() (failure error, since time.Time)
}

func newHealthReport(problems *health.Problems) healthReport {
	return healthReport{
		problems: problems,
		reported: map[string]notedProblem{},
		noted:    map[string]notedProblem{},
	}
}

func (h *healthReport) noteFailures(work string, f *ongoingFailure) {
	h.noteFrom(healthNote{work: work, problem: f.problem})
}

func (h *healthReport) noteStep(work string, s *step) {
	h.noteFrom(healthNote{work: work, problem: s.problem})
}

func (h *healthReport) noteFrom(n healthNote) {
	if h.recordsRunnerLookAfter {
		h.notesOfRunnerLookAfter = append(h.notesOfRunnerLookAfter, n)
	}
	failure, since := n.problem()
	h.noteSince(n.work, failure, since)
}

func (h *healthReport) noteSince(work string, failure error, since time.Time) {
	if failure == nil {
		return
	}
	problem := notedProblem{failure: failure, since: since}
	if noted, found := h.noted[work]; !found || problem.lastedLongerThan(noted) {
		h.noted[work] = problem
	}
}

func (p notedProblem) lastedLongerThan(other notedProblem) bool {
	switch {
	case !p.since.Equal(other.since):
		return p.since.Before(other.since)
	default:
		return errors.Is(other.failure, errStepMadeNoProgress) && !errors.Is(p.failure, errStepMadeNoProgress)
	}
}

func (h *healthReport) noteDuringRunnerLookAfter(lookAfter func()) {
	h.notesOfRunnerLookAfter = nil
	h.recordsRunnerLookAfter = true
	lookAfter()
	h.recordsRunnerLookAfter = false
}

func (h *healthReport) noteAgainWhatTheLastRunnerLookAfterNoted() {
	for _, n := range h.notesOfRunnerLookAfter {
		failure, since := n.problem()
		h.noteSince(n.work, failure, since)
	}
}

func (h *healthReport) publish() {
	for work, noted := range h.noted {
		if reported, found := h.reported[work]; !found || reported.failure.Error() != noted.failure.Error() ||
			!reported.since.Equal(noted.since) {
			h.problems.Report(work, noted.failure, noted.since)
			h.reported[work] = noted
		}
	}
	for work := range maps.Clone(h.reported) {
		if _, still := h.noted[work]; !still {
			h.problems.Clear(work)
			delete(h.reported, work)
		}
	}
	clear(h.noted)
}

func (c *controller) noteProblemsOfMissingRunners() {
	for _, t := range c.targetsTakingJobs() {
		if c.missesRunners(t) {
			c.health.noteFailures(registeringRunnersProblem(t), &t.registeringRunners.ongoingFailure)
		}
	}
	if c.sourceMissesRunners(c.sources.ephemeral) {
		c.health.noteFailures(runningEphemeralRunnersProblem, &c.ephemeralPlacesRetry.ongoingFailure)
	}
	occupied := c.slotsHoldingRunners()
	slotsWanted := c.sourceMissesRunners(c.sources.persisted)
	for number, slot := range c.slots {
		if occupied[number+1] || slotsWanted {
			c.health.noteFailures(slotProblem(number+1), &slot.retry.ongoingFailure)
		}
	}
}

func registeringRunnersProblem(t *target) string {
	return "registering runners for the " + t.name + " scale set"
}

func (c *controller) noteRunnerStepsInFlight() {
	for _, r := range c.runners {
		switch r.phase {
		case registering:
			if s := c.scaleSetAt(r.ScaleSet); s != nil {
				if t := c.targetOf(s); t != nil {
					c.health.noteFrom(healthNote{work: registeringRunnersProblem(t), problem: r.stepWhileIn(registering)})
				}
			}
		case starting:
			c.health.noteFrom(healthNote{work: placeProblem(r), problem: r.stepWhileIn(starting)})
		}
	}
}

func (r *runner) stepWhileIn(phase runnerPhase) func() (failure error, since time.Time) {
	s := &r.registering
	if phase == starting {
		s = &r.starting
	}
	return func() (failure error, since time.Time) {
		if r.phase != phase {
			return nil, time.Time{}
		}
		return s.problem()
	}
}
