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

func (n runnerNamer) newName() string {
	random := make([]byte, 4)
	rand.Read(random)
	return n.prefix + hex.EncodeToString(random)
}
