package main

import "slices"

func (c *controller) countsFor(t *target, r *runner) bool {
	return t.scaleSet != nil && t.scaleSet.holds(r) && c.targetUsesKindOf(t, r)
}

func (c *controller) staysFor(t *target, r *runner) bool {
	return r.takesOrAwaitsJob() && c.countsFor(t, r) && !c.isBeingReplaced(r)
}

func (c *controller) stillCounts(r *runner) bool {
	if c.takesNoNewJobs {
		return false
	}
	return slices.ContainsFunc(c.targets, func(t *target) bool { return c.staysFor(t, r) })
}

func (c *controller) stayingRunnersOf(t *target) []*runner {
	var staying []*runner
	for _, r := range c.runnersByName() {
		if c.staysFor(t, r) {
			staying = append(staying, r)
		}
	}
	return staying
}

func (c *controller) busyRunnersServingNoTargetOn(s *scaleSet) []*runner {
	var busy []*runner
	for _, r := range c.runners {
		if s != nil && s.holds(r) && r.isKnownBusy() && c.isDrained(r) {
			busy = append(busy, r)
		}
	}
	return busy
}

func (c *controller) isDrained(r *runner) bool {
	s := c.scaleSetAt(r.ScaleSet)
	if s == nil {
		return false
	}
	role, t := c.roleOf(s)
	return role == retired || (role == servesTarget && !c.targetUsesKindOf(t, r))
}

func (c *controller) startedRunnersOf(t *target) []*runner {
	var startedRunners []*runner
	for _, r := range c.stayingRunnersOf(t) {
		if r.phase == started {
			startedRunners = append(startedRunners, r)
		}
	}
	return startedRunners
}

func (c *controller) wantedStartedRunnerCount(t *target) int {
	return max(0, t.wantedRunnerCount()-(len(c.stayingRunnersOf(t))-len(c.startedRunnersOf(t))))
}

func (c *controller) jobsWithoutRunnerCount(t *target) int {
	runnerCount := len(c.stayingRunnersOf(t))
	jobsWithRunner := runnerCount + len(c.busyRunnersServingNoTargetOn(t.scaleSet))
	return min(max(0, t.session.jobs.assigned-jobsWithRunner), max(0, t.maxRunners-runnerCount))
}

func (c *controller) readyRunnersMissingOf(t *target) int {
	return max(0, t.wantedRunnerCount()-len(c.stayingRunnersOf(t))-c.jobsWithoutRunnerCount(t))
}

func (c *controller) missesRunners(t *target) bool {
	return c.jobsWithoutRunnerCount(t)+c.readyRunnersMissingOf(t) > 0
}

func (c *controller) sourceMissesRunners(source *runnerSource) bool {
	for _, t := range c.targetsTakingJobs() {
		if slices.Contains(t.sources, source) && c.missesRunners(t) {
			return true
		}
	}
	return false
}
