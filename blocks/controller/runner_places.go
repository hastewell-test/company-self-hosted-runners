package main

import (
	"fmt"
	"time"

	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

type slot struct {
	retry failureWait
}

func (c *controller) slotNumbered(number int) *slot {
	if number < 1 || number > len(c.slots) {
		return nil
	}
	return c.slots[number-1]
}

func (s *slot) waits() bool {
	return s != nil && s.retry.waits()
}

const runningEphemeralRunnersProblem = "running ephemeral runners"

func slotProblem(number int) string {
	return fmt.Sprintf("running the runner of slot %d", number)
}

func placeProblem(r *runner) string {
	if r.isOnSlot() {
		return slotProblem(r.Slot)
	}
	return runningEphemeralRunnersProblem
}

func (c *controller) retryOfPlaceOf(r *runner) *failureWait {
	if !r.isOnSlot() {
		return &c.ephemeralPlacesRetry
	}
	if s := c.slotNumbered(r.Slot); s != nil {
		return &s.retry
	}
	return nil
}

func (c *controller) noteRunnerDidNotWork(r *runner, err error, since time.Time) {
	if retry := c.retryOfPlaceOf(r); retry != nil {
		retry.noteFailureSince(err, since)
	}
	log.Error(
		"a runner did not work, so the controller starts a runner in its place again later",
		"kind", c.sources.of(r).kind, "slot", r.Slot, "project", r.Project, "error", err,
	)
}

const timeAliveThatProvesARunnerWorks = 90 * time.Second

func (c *controller) noteProvedWorking(r *runner) {
	r.provedWorking = true
	if retry := c.retryOfPlaceOf(r); retry != nil {
		retry.noteSuccess()
	}
}

func (c *controller) slotCanTakeNewRunner(number int) bool {
	runnerFolderName := runnerfolder.SlotName(number)
	canMakeRunnerFolder := c.runnerFolderTemplate.outcomeKnown || c.sources.persisted.hasKeptRunnerFolder(runnerFolderName)
	return canMakeRunnerFolder && !c.slotNumbered(number).waits() && !c.runnerFolderIsBeingTidied(runnerFolderName)
}

func (c *controller) ephemeralPlacesCanTakeNewRunners() bool {
	return c.runnerFolderTemplate.outcomeKnown && !c.ephemeralPlacesRetry.waits()
}

func (c *controller) placeCanTakeNewRunner(r *runner) bool {
	if r.isOnSlot() {
		return c.slotCanTakeNewRunner(r.Slot)
	}
	return c.ephemeralPlacesCanTakeNewRunners()
}

func (c *controller) slotsHoldingRunners() map[int]bool {
	holding := map[int]bool{}
	for _, r := range c.runners {
		if r.occupiesPlace() && r.isOnSlot() {
			holding[r.Slot] = true
		}
	}
	return holding
}
