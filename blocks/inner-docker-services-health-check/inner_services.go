package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
)

type innerContainer struct {
	ID           string `json:"Id"`
	Name         string
	RestartCount int
	State        struct {
		Status     string
		ExitCode   int
		FinishedAt time.Time
		Health     *struct {
			Status string
			Log    []struct{ Output string }
		}
	}
}

func (o *observation) noteInnerServices(folder string) {
	containers, err := inspectInnerContainers(folder)
	if err != nil {
		o.keepEarlierRecords()
		o.noteProblemSinceFirstSeen("inner services", "could not read the state of the inner services: "+err.Error())
		for _, record := range o.state.Containers {
			o.noteLoopOf(record)
		}
		o.noteWhatEarlierChecksKnew()
		return
	}
	for _, container := range containers {
		o.noteCrashes(container)
	}
	firstStateProblem := len(o.problems)
	for _, container := range containers {
		o.noteStateOf(container)
	}
	o.keepInnerServiceProblems(o.problems[firstStateProblem:])
}

func inspectInnerContainers(folder string) ([]innerContainer, error) {
	listing, err := runDocker("compose", "--project-directory", folder, "ps", "--all", "--quiet")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(listing))
	if len(ids) == 0 {
		return nil, nil
	}
	inspected, err := runDocker(append([]string{"container", "inspect"}, ids...)...)
	if err != nil {
		return nil, err
	}
	var containers []innerContainer
	if err := json.Unmarshal(inspected, &containers); err != nil {
		return nil, fmt.Errorf("could not read what docker container inspect answered: %w", err)
	}
	return containers, nil
}

func runDocker(arguments ...string) ([]byte, error) {
	output, err := exec.Command("docker", arguments...).Output()
	if exitError := (*exec.ExitError)(nil); errors.As(err, &exitError) && len(exitError.Stderr) > 0 {
		err = fmt.Errorf("docker %s failed: %s", arguments[0], bytes.TrimSpace(exitError.Stderr))
	}
	return output, err
}

func (o *observation) noteCrashes(container innerContainer) {
	record, known := o.earlier.Containers[container.ID]
	notSeenSince, newCrashes := record.ObservedAt, container.RestartCount-record.RestartCount
	if !known {
		notSeenSince, newCrashes = o.startedAt, container.RestartCount
	}
	if newCrashes < 0 {
		record.Crashes, newCrashes = health.CrashHistory{}, container.RestartCount
	}
	noteNewCrashes(&record.Crashes, newCrashes, notSeenSince, container.State.FinishedAt)
	record.Name, record.RestartCount, record.ObservedAt = nameOf(container), container.RestartCount, o.now
	o.state.Containers[container.ID] = record
	o.noteLoopOf(record)
}

func (o *observation) noteLoopOf(record containerRecord) {
	if loopingSince, loops := record.Crashes.LoopsAt(o.now); loops {
		o.noteProblemSince(loopingSince, fmt.Sprintf(
			"%s keeps crashing: it crashed again less than %d minutes after an earlier crash, the last time at %s",
			record.Name, int(health.TimeBetweenCrashesOfALoop.Minutes()),
			record.Crashes.LastCrash.UTC().Format(time.RFC3339),
		))
	}
}

func noteNewCrashes(crashes *health.CrashHistory, newCrashes int, notSeenSince, lastExitAt time.Time) {
	if newCrashes == 0 {
		return
	}
	if newCrashes > 1 && lastExitAt.Sub(notSeenSince) < health.TimeBetweenCrashesOfALoop {
		crashes.NoteCrash(lastExitAt)
	}
	crashes.NoteCrash(lastExitAt)
}

func (o *observation) noteStateOf(container innerContainer) {
	name, containerState := nameOf(container), container.State
	switch containerState.Status {
	case "running":
		if containerState.Health != nil && containerState.Health.Status == "unhealthy" {
			o.noteProblemsOfUnhealthy(container)
		}
	case "restarting":
		o.noteProblemSince(containerState.FinishedAt,
			fmt.Sprintf("%s stopped with exit code %d and restarts", name, containerState.ExitCode))
	case "exited":
		if containerState.ExitCode != 0 {
			o.noteProblemSince(containerState.FinishedAt, fmt.Sprintf("%s stopped with exit code %d", name, containerState.ExitCode))
		}
	default:
		o.noteProblemSinceFirstSeen(container.ID+" "+containerState.Status, name+" is "+containerState.Status)
	}
}

func (o *observation) noteProblemsOfUnhealthy(container innerContainer) {
	name, healthLog := nameOf(container), container.State.Health.Log
	var reportedAny bool
	if len(healthLog) > 0 {
		for line := range strings.Lines(healthLog[len(healthLog)-1].Output) {
			if problem, isProblem := health.ParseLine(strings.TrimSpace(line)); isProblem {
				o.noteProblemSince(problem.Since, name+": "+problem.Message)
				reportedAny = true
			}
		}
	}
	if !reportedAny {
		o.noteProblemSinceFirstSeen(container.ID+" unhealthy", name+" is unhealthy")
	}
}

func nameOf(container innerContainer) string {
	return strings.TrimPrefix(container.Name, "/")
}
