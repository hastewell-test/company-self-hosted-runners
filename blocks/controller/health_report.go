package main

import "maps"

type healthReport struct {
	reported          map[string]string
	noted             map[string]error
	ofRunnerLookAfter map[string]error
}

func newHealthReport() healthReport {
	return healthReport{reported: map[string]string{}, noted: map[string]error{}, ofRunnerLookAfter: map[string]error{}}
}

func (h *healthReport) note(work string, failure error) {
	if _, noted := h.noted[work]; failure != nil && !noted {
		h.noted[work] = failure
	}
}

func (h *healthReport) noteDuringRunnerLookAfter(lookAfter func()) {
	before := maps.Clone(h.noted)
	lookAfter()
	clear(h.ofRunnerLookAfter)
	for work, failure := range h.noted {
		if _, notedBefore := before[work]; !notedBefore {
			h.ofRunnerLookAfter[work] = failure
		}
	}
}

func (h *healthReport) keepProblemsOfLastRunnerLookAfter() {
	for work, failure := range h.ofRunnerLookAfter {
		h.note(work, failure)
	}
}

func (h *healthReport) publish() {
	for work, failure := range h.noted {
		if h.reported[work] != failure.Error() {
			problems.Report(work, failure)
			h.reported[work] = failure.Error()
		}
	}
	for work := range maps.Clone(h.reported) {
		if _, still := h.noted[work]; !still {
			problems.Clear(work)
			delete(h.reported, work)
		}
	}
	clear(h.noted)
}

func (c *controller) noteProblemsOfMissingRunners() {
	for _, t := range c.targetsTakingJobs() {
		if c.missesRunners(t) {
			c.health.note("registering runners for the "+t.name+" scale set", t.registeringRunners.failure)
		}
	}
	if c.sourceMissesRunners(c.sources.ephemeral) {
		c.health.note("running ephemeral runners", c.ephemeralPlacesRetry.failure)
	}
	occupied := c.slotsHoldingRunners()
	slotsWanted := c.sourceMissesRunners(c.sources.persisted)
	for number, slot := range c.slots {
		if occupied[number+1] || slotsWanted {
			c.health.note(slotProblem(number+1), slot.retry.failure)
		}
	}
}
