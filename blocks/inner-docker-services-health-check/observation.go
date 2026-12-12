package main

import (
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
)

type observation struct {
	now       time.Time
	startedAt time.Time
	earlier   state
	state     state
	problems  []observedProblem
}

type observedProblem struct {
	message string
	since   time.Time
	key     string
}

func newObservation(now, startedAt time.Time, earlier state) *observation {
	return &observation{now: now, startedAt: startedAt, earlier: earlier, state: newState()}
}

func (o *observation) noteProblemSince(since time.Time, message string) {
	o.problems = append(o.problems, observedProblem{message: message, since: since})
}

func (o *observation) noteProblemSinceFirstSeen(key, message string) {
	o.problems = append(o.problems, observedProblem{message: message, key: key})
}

func (o *observation) noteImagePreparation(failedMarker string) {
	if failedAt, failed := timeOfMarker(failedMarker); failed {
		o.noteProblemSince(failedAt, "could not prepare the images of the inner services at start")
	}
}

func (o *observation) problemsThatCount() []health.Problem {
	var counting []health.Problem
	for _, observed := range o.problems {
		since := observed.since
		if observed.key != "" {
			since = o.firstSeen(observed.key)
		}
		if since.Before(o.startedAt) {
			since = o.startedAt
		}
		if health.Counts(since, o.now) {
			counting = append(counting, health.Problem{Since: since, Message: observed.message})
		}
	}
	return counting
}

func (o *observation) keepEarlierRecords() {
	for key, seen := range o.earlier.FirstSeen {
		o.state.FirstSeen[key] = seen
	}
	for id, record := range o.earlier.Containers {
		o.state.Containers[id] = record
	}
	o.state.InnerServiceProblems = o.earlier.InnerServiceProblems
}

func (o *observation) keepInnerServiceProblems(problems []observedProblem) {
	for _, problem := range problems {
		o.state.InnerServiceProblems = append(o.state.InnerServiceProblems,
			keptProblem{Message: problem.message, Since: problem.since, Key: problem.key})
	}
}

func (o *observation) noteWhatEarlierChecksKnew() {
	for _, kept := range o.earlier.InnerServiceProblems {
		o.problems = append(o.problems, observedProblem{message: kept.Message, since: kept.Since, key: kept.Key})
	}
}

func (o *observation) firstSeen(key string) time.Time {
	seen, found := o.earlier.FirstSeen[key]
	if !found {
		seen = o.now
	}
	o.state.FirstSeen[key] = seen
	return seen
}
