package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

type runnerNamer struct {
	prefix string
}

func newRunnerNamer(scaleSetName string) (runnerNamer, error) {
	prefix := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(scaleSetName), "-"), "-")
	if prefix == "" {
		return runnerNamer{}, fmt.Errorf("the scale set name has no letter or digit: %q", scaleSetName)
	}
	return runnerNamer{prefix: prefix + "-"}, nil
}

func (n runnerNamer) newRegistration(slot int) string {
	if slot > 0 {
		return fmt.Sprintf("%s%d-%s", n.prefix, slot, randomPart())
	}
	return n.prefix + randomPart()
}

func slotProjectName(number int) string {
	return fmt.Sprintf("persisted-runner-%d", number)
}

func slotOfProject(project string) (number int, isSlot bool) {
	_, err := fmt.Sscanf(project, "persisted-runner-%d", &number)
	return number, err == nil && slotProjectName(number) == project
}

const ephemeralProjectNamePrefix = "ephemeral-runner-"

func ephemeralProjectName() string {
	return ephemeralProjectNamePrefix + randomPart()
}

func isEphemeralProjectName(project string) bool {
	random, hasPrefix := strings.CutPrefix(project, ephemeralProjectNamePrefix)
	_, err := hex.DecodeString(random)
	return hasPrefix && len(random) == 2*randomPartBytes && err == nil
}

const randomPartBytes = 4

func randomPart() string {
	random := make([]byte, randomPartBytes)
	rand.Read(random)
	return hex.EncodeToString(random)
}
