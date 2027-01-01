// Package description makes what GitHub gets to describe the runners: the start
// of their names, their labels and, in an organization, their runner group.
//
// The labels that the runner system makes are a word and a value joined by a
// colon: "owner:<login>", "kind:ephemeral" or "kind:persisted",
// "processor:x64" or "processor:arm64", and for each persisted runner
// "runner:<its name>". The free labels of the person come after them, and
// GitHub's default labels when the setting asks for them.
package description

import (
	"fmt"
	"runtime"
	"strings"

	"company-self-hosted-runners/internal/configuration"
)

// kind is the kind of a runner.
type kind string

// The two kinds of runner.
const (
	ephemeral kind = "ephemeral"
	persisted kind = "persisted"
)

// Description is what GitHub gets for one runner.
type Description struct {
	// Name is what the name of the runner on GitHub starts with: the name of
	// the slot of a persisted runner, and "ephemeral" for an ephemeral one.
	Name   string
	Labels []string
	// RunnerGroup is empty when the runners are registered at a repository.
	RunnerGroup string
}

// Describer makes the descriptions of the runners from the configuration.
type Describer struct {
	configuration configuration.Configuration
	processor     string
}

// NewDescriber makes a Describer for the processor of this computer.
func NewDescriber(c configuration.Configuration) (Describer, error) {
	processor, err := processorLabel(runtime.GOARCH)
	if err != nil {
		return Describer{}, err
	}
	return Describer{configuration: c, processor: processor}, nil
}

// Ephemeral describes an ephemeral runner.
func (d Describer) Ephemeral() Description {
	return d.describe(ephemeral, string(ephemeral), "")
}

// Persisted describes the persisted runner of the slot with the given name.
func (d Describer) Persisted(name string) Description {
	return d.describe(persisted, name, OwnLabel(name))
}

// OwnLabel is the label that only the persisted runner with the given name
// carries.
func OwnLabel(name string) string {
	return configuration.RunnerLabel + name
}

// describe puts the labels together. The own label is empty for a runner that
// has none.
func (d Describer) describe(kind kind, name, ownLabel string) Description {
	var labels []string
	if owner := d.configuration.Runners.Owner; owner != "" {
		labels = append(labels, configuration.OwnerLabel+owner)
	}
	labels = append(labels, configuration.KindLabel+string(kind), configuration.ProcessorLabel+d.processor)
	if ownLabel != "" {
		labels = append(labels, ownLabel)
	}
	labels = append(labels, d.configuration.Runners.Labels...)
	if d.configuration.Runners.GitHubDefaultLabels {
		labels = append(labels, "self-hosted", "Linux", strings.ToUpper(d.processor))
	}
	return Description{Name: name, Labels: labels, RunnerGroup: d.configuration.GitHub.RunnerGroup}
}

// processorLabel gives GitHub's name for a processor kind of Go.
func processorLabel(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "x64", nil
	case "arm64":
		return "arm64", nil
	}
	return "", fmt.Errorf("the processor kind %q is not one that the runner system runs on (x64 or arm64)", goarch)
}
