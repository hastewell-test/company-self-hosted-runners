package main

import (
	"errors"
	"fmt"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
)

type slotStarts struct {
	started map[int]*slotStart
}

type slotStart struct {
	runnerID  int
	startedAt time.Time
	succeeded bool
	retry     retryWait
}

func newSlotStarts() slotStarts {
	return slotStarts{started: map[int]*slotStart{}}
}

func (s slotStarts) waits(slot int) bool {
	start, found := s.started[slot]
	return found && start.retry.waits()
}

func (s slotStarts) noteStarted(slot, runnerID int) {
	start := s.of(slot)
	start.runnerID, start.startedAt, start.succeeded = runnerID, time.Now(), false
}

func (s slotStarts) noteAlive(registered registration) {
	start, found := s.started[registered.Slot]
	if found && start.runnerID == registered.RunnerID &&
		time.Since(start.startedAt) >= health.TimeBeforeAProblemCounts {
		s.noteSucceeded(registered.RunnerID)
	}
}

func (s slotStarts) noteStartFailed(slot int, err error) {
	s.noteFailure(slot, err)
	log.Error("could not start the runner of a slot, so the controller tries again later", "slot", slot, "error", err)
}

func (s slotStarts) noteSucceeded(runnerID int) {
	for slot, start := range s.started {
		if start.runnerID == runnerID && !start.succeeded {
			start.succeeded = true
			start.retry = retryWait{}
			problems.Clear(runningSlot(slot))
		}
	}
}

func (s slotStarts) noteEnded(registered registration) {
	start, found := s.started[registered.Slot]
	if !found || start.runnerID != registered.RunnerID || start.succeeded {
		return
	}
	s.noteFailure(registered.Slot, errors.New("the runner ended without taking a job"))
	log.Error("the runner of a slot ended without taking a job, so the controller starts it again later", "slot", registered.Slot)
}

func (s slotStarts) noteFailure(slot int, err error) {
	start := s.of(slot)
	start.retry.lengthen()
	problems.Report(runningSlot(slot), err)
}

func (s slotStarts) of(slot int) *slotStart {
	start, found := s.started[slot]
	if !found {
		start = &slotStart{}
		s.started[slot] = start
	}
	return start
}

func runningSlot(slot int) string {
	return fmt.Sprintf("running the runner of slot %d", slot)
}
