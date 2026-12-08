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
		return runnerNamer{}, fmt.Errorf("the setting SCALE_SET_NAME has no letter or digit: %q", scaleSetName)
	}
	return runnerNamer{prefix: prefix + "-"}, nil
}

func (n runnerNamer) newRunner() (name, project string) {
	name = n.prefix + randomPart()
	return name, name
}

func (n runnerNamer) newSlotRunner(slot int) (name, project string) {
	project = fmt.Sprintf("%s%d", n.prefix, slot)
	return project + "-" + randomPart(), project
}

func randomPart() string {
	random := make([]byte, 4)
	rand.Read(random)
	return hex.EncodeToString(random)
}
