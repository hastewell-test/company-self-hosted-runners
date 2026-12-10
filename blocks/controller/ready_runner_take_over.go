package main

import (
	"cmp"
	"context"
	"slices"
)

type spareReadyRunner struct {
	runner *runner
	owner  *target
}

func (c *controller) spareReadyRunners() []spareReadyRunner {
	var spare []spareReadyRunner
	for _, owner := range c.targetsTakingJobs() {
		staying := c.stayingRunnersOf(owner)
		count := len(staying) - owner.session.jobs.assigned
		for _, r := range staying {
			if r.removal.inFlight {
				count--
			}
		}
		slices.SortStableFunc(staying, func(a, b *runner) int { return cmp.Compare(a.phase, b.phase) })
		for _, r := range staying {
			if count <= 0 {
				break
			}
			if !r.waitsForReplacedRunner() && r.mayBeRemovedOnceRegistered() && c.placeCanTakeNewRunner(r) {
				spare = append(spare, spareReadyRunner{runner: r, owner: owner})
				count--
			}
		}
	}
	return spare
}

func (c *controller) takeOverSpareReadyRunner(ctx context.Context, t *target, source *runnerSource, free *placesForNewRunners) bool {
	index := slices.IndexFunc(free.spareReadyRunners, func(spare spareReadyRunner) bool {
		return spare.owner != t && c.sources.of(spare.runner) == source
	})
	if index < 0 {
		return false
	}
	spare := free.spareReadyRunners[index].runner
	free.spareReadyRunners = slices.Delete(free.spareReadyRunners, index, index+1)
	project := spare.Project
	if !spare.isOnSlot() {
		project = ephemeralProjectName()
	}
	if !c.registerRunner(ctx, t, spare.Slot, project, spare.Name) {
		return false
	}
	spare.removal.forgetLastOutcome()
	log.Info(
		"takes over the place of a ready runner of another scale set for a waiting job",
		"kind", source.kind, "slot", spare.Slot, "ready_runner", spare.Name, "scale_set", t.name,
	)
	return true
}

func (c *controller) isBeingReplaced(spare *runner) bool {
	for _, r := range c.runners {
		if r.replaces == spare.Name && r.waitsForReplacedRunner() {
			return true
		}
	}
	return false
}

func (c *controller) advanceReplacement(ctx context.Context, r *runner) (placeIsFree bool) {
	replaced := c.runners[r.replaces]
	switch {
	case replaced == nil || replaced.phase == ended:
		return true
	case replaced.removal.removedFromGitHub || replaced.removal.inFlight:
	case replaced.isKnownBusy() || replaced.removal.lastOutcome != notTried:
		log.Info(
			"the ready runner took a job or could not be removed, so its place stays with it",
			"slot", r.Slot, "ready_runner", replaced.Name, "registration", r.Name,
		)
		r.markEnded()
	case replaced.mayStartRemoval():
		c.removeFromGitHub(context.WithoutCancel(ctx), replaced)
	}
	return false
}
