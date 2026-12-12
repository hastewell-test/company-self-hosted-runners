package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

type state struct {
	FirstSeen            map[string]time.Time
	Containers           map[string]containerRecord
	InnerServiceProblems []keptProblem
}

type containerRecord struct {
	Name         string
	RestartCount int
	ObservedAt   time.Time
	Crashes      health.CrashHistory
}

type keptProblem struct {
	Message string
	Since   time.Time
	Key     string
}

func newState() state {
	return state{FirstSeen: map[string]time.Time{}, Containers: map[string]containerRecord{}}
}

func readState(file string) state {
	read := newState()
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return read
	}
	if err == nil {
		err = json.Unmarshal(data, &read)
	}
	if err != nil || read.FirstSeen == nil || read.Containers == nil {
		fmt.Fprintf(os.Stderr, "could not read what earlier checks saw, so this check starts anew: %v\n", err)
		return newState()
	}
	return read
}

func writeState(file string, written state) {
	if err := jsonfile.Write(file, written); err != nil {
		fmt.Fprintf(os.Stderr, "could not keep what this check saw, so the next check starts anew: %v\n", err)
	}
}
