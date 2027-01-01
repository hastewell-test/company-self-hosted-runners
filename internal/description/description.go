// Package description makes what GitHub gets to describe the runners: their
// labels and, in an organization, their runner group.
//
// The labels that the runner system makes are a word and a value joined by a
// colon: "owner:<login>", "kind:ephemeral" or "kind:persisted",
// "processor:x64" or "processor:arm64", and for each persisted runner
// "runner:<its name>". The free labels of the person come after them.
package description

import (
	"fmt"
	"runtime"
	"strings"

	"company-self-hosted-runners/internal/configuration"
)

// Kind is the kind of a runner.
type Kind string

// The two kinds of runner.
const (
	Ephemeral Kind = "ephemeral"
	Persisted Kind = "persisted"
)

// Description is what GitHub gets for one runner.
type Description struct {
	Labels []string
	// RunnerGroup is empty when the runners are registered at a repository.
	RunnerGroup string
	// GitHubDefaultLabels says whether the runner also carries the default
	// labels of GitHub ("self-hosted", the operating system, the processor).
	GitHubDefaultLabels bool
	// GitHubProcessorLabel is GitHub's own default label for the processor
	// kind, "X64" or "ARM64".
	GitHubProcessorLabel string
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
	return d.describe(Ephemeral, "")
}

// Persisted describes the persisted runner of the slot with the given name.
func (d Describer) Persisted(name string) Description {
	return d.describe(Persisted, name)
}

// OwnLabel is the label that only the persisted runner with the given name
// carries.
func OwnLabel(name string) string {
	return "runner:" + name
}

// describe puts the labels together: the made labels first, then the free ones.
func (d Describer) describe(kind Kind, name string) Description {
	var labels []string
	if owner := d.configuration.Runners.Owner; owner != "" {
		labels = append(labels, "owner:"+owner)
	}
	labels = append(labels, "kind:"+string(kind), "processor:"+d.processor)
	if kind == Persisted {
		labels = append(labels, OwnLabel(name))
	}
	labels = append(labels, d.configuration.Runners.Labels...)
	return Description{
		Labels:               labels,
		RunnerGroup:          d.configuration.GitHub.RunnerGroup,
		GitHubDefaultLabels:  d.configuration.Runners.GitHubDefaultLabels,
		GitHubProcessorLabel: strings.ToUpper(d.processor),
	}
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
