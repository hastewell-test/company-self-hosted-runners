package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"company-self-hosted-runners/blocks/go-library/health"
	"company-self-hosted-runners/blocks/go-library/setting"
)

func main() {
	os.Exit(checkHealth(time.Now()))
}

func checkHealth(now time.Time) (exitCode int) {
	settings, err := setting.Required(
		"INNER_DOCKER_SERVICES_FOLDER", "STARTED_MARKER", "IMAGE_PREPARATION_FAILED_MARKER", "HEALTH_CHECK_STATE_FILE",
	)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	startedAt, hasStarted := timeOfMarker(settings["STARTED_MARKER"])
	if !hasStarted {
		fmt.Println("the sandbox has not started its inner services yet")
		return 1
	}
	stateFile := settings["HEALTH_CHECK_STATE_FILE"]
	earlier := readState(stateFile)
	observation := newObservation(now, startedAt, earlier)
	observation.noteImagePreparation(settings["IMAGE_PREPARATION_FAILED_MARKER"])
	innerDockerServicesFolder := settings["INNER_DOCKER_SERVICES_FOLDER"]
	if _, err := os.Stat(filepath.Join(innerDockerServicesFolder, "compose.yaml")); err == nil {
		observation.noteInnerServices(innerDockerServicesFolder)
	}
	counting := observation.problemsThatCount()
	writeState(stateFile, observation.state)
	if len(counting) == 0 {
		return 0
	}
	fmt.Print(health.Lines(counting))
	return 1
}

func timeOfMarker(marker string) (time.Time, bool) {
	info, err := os.Stat(marker)
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}
