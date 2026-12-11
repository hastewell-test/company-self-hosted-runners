package main

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/setting"
)

type target struct {
	name                string
	settings            scaleSetSettings
	isWanted            bool
	maxRunners          int
	readyRunners        int
	sources             []*runnerSource
	runnerNames         runnerNamer
	scaleSet            *scaleSet
	registeringScaleSet step
	session             targetSession
	registeringRunners  failureWait
}

func readTargets(sources runnerSources) ([]*target, error) {
	definitions := []struct {
		name           string
		settingsPrefix string
		sources        []*runnerSource
	}{
		{"persisted", "PERSISTED_SCALE_SET_", []*runnerSource{sources.persisted}},
		{"ephemeral", "EPHEMERAL_SCALE_SET_", []*runnerSource{sources.ephemeral}},
		{"any-kind", "ANY_KIND_SCALE_SET_", []*runnerSource{sources.persisted, sources.ephemeral}},
	}
	var targets []*target
	for _, definition := range definitions {
		t, err := readTarget(definition.name, definition.settingsPrefix, definition.sources)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	if err := checkEverySourceIsUsed(targets, sources.persisted, sources.ephemeral); err != nil {
		return nil, err
	}
	if err := checkScaleSetNamesAreDistinct(targets); err != nil {
		return nil, err
	}
	if err := checkLabelsAreNotShared(targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func readTarget(name, settingsPrefix string, sources []*runnerSource) (*target, error) {
	t := &target{name: name, sources: sources}
	for _, source := range sources {
		t.maxRunners += source.places
	}
	labelList := setting.Text(settingsPrefix + "LABELS")
	memberLabels, err := scaleSetLabels(labelList, false)
	if err != nil {
		return nil, err
	}
	t.isWanted = len(memberLabels) > 0 && t.maxRunners > 0
	nameAndPlace, err := readScaleSetNameAndPlace(settingsPrefix)
	if !t.isWanted {
		if err == nil {
			t.settings = nameAndPlace
		}
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if t.readyRunners, err = setting.WholeNumber(settingsPrefix + "READY_RUNNERS"); err != nil {
		return nil, err
	}
	addDefaultLabels, err := setting.YesOrNo(settingsPrefix + "ADD_DEFAULT_RUNNER_LABELS")
	if err != nil {
		return nil, err
	}
	labels, err := scaleSetLabels(labelList, addDefaultLabels)
	if err != nil {
		return nil, err
	}
	t.settings = nameAndPlace
	t.settings.Labels = labels
	if t.runnerNames, err = newRunnerNamer(t.settings.Name); err != nil {
		return nil, err
	}
	return t, nil
}

func readScaleSetNameAndPlace(settingsPrefix string) (scaleSetSettings, error) {
	settings, err := setting.Required(settingsPrefix+"NAME", settingsPrefix+"URL", settingsPrefix+"RUNNER_GROUP")
	if err != nil {
		return scaleSetSettings{}, err
	}
	if _, err := githubapp.PlaceAPIPath(settings[settingsPrefix+"URL"]); err != nil {
		return scaleSetSettings{}, err
	}
	return scaleSetSettings{
		URL:         settings[settingsPrefix+"URL"],
		Name:        settings[settingsPrefix+"NAME"],
		RunnerGroup: settings[settingsPrefix+"RUNNER_GROUP"],
	}, nil
}

func checkEverySourceIsUsed(targets []*target, sources ...*runnerSource) error {
	for _, source := range sources {
		used := source.places == 0
		for _, t := range targets {
			used = used || (t.isWanted && slices.Contains(t.sources, source))
		}
		if !used {
			return fmt.Errorf(
				"there are %d places for %s runners, but no scale set takes jobs for them, "+
					"because the labels of every scale set that could use them are empty",
				source.places, source.kind,
			)
		}
	}
	return nil
}

func checkScaleSetNamesAreDistinct(targets []*target) error {
	for i, first := range targets {
		for _, second := range targets[i+1:] {
			if first.isWanted && second.isWanted && isSamePlace(first.settings.URL, second.settings.URL) &&
				strings.EqualFold(first.settings.RunnerGroup, second.settings.RunnerGroup) &&
				strings.EqualFold(first.settings.Name, second.settings.Name) {
				return fmt.Errorf(
					"the %s and %s scale sets both have the name %q in the same place and runner group; "+
						"give each scale set a name of its own",
					first.name, second.name, first.settings.Name,
				)
			}
		}
	}
	return nil
}

func checkLabelsAreNotShared(targets []*target) error {
	for i, first := range targets {
		for _, second := range targets[i+1:] {
			if !first.isWanted || !second.isWanted {
				continue
			}
			for _, label := range first.settings.Labels {
				if slices.ContainsFunc(second.settings.Labels, func(other string) bool { return strings.EqualFold(other, label) }) {
					return fmt.Errorf(
						"the %s and %s scale sets both have the label %q, so GitHub would choose between them "+
							"at random for a job that asks for it; give each scale set labels of its own",
						first.name, second.name, label,
					)
				}
			}
		}
	}
	return nil
}

func (c *controller) targetNamed(name string) *target {
	for _, t := range c.targets {
		if t.name == name {
			return t
		}
	}
	return nil
}

func (t *target) hasNameAndPlace() bool {
	return t.settings.Name != "" && t.settings.URL != "" && t.settings.RunnerGroup != ""
}

func anyTargetWanted(targets []*target) bool {
	return slices.ContainsFunc(targets, func(t *target) bool { return t.isWanted })
}

func (c *controller) targetUsesKindOf(t *target, r *runner) bool {
	return slices.Contains(t.sources, c.sources.of(r))
}

func (t *target) wantedRunnerCount() int {
	return min(t.maxRunners, t.readyRunners+t.session.jobs.assigned)
}

func scaleSetLabels(labelList string, addDefaultLabels bool) ([]string, error) {
	var labels []string
	if addDefaultLabels {
		processorLabel, found := processorLabels[runtime.GOARCH]
		if !found {
			return nil, fmt.Errorf("the runner program has no label for the processor %s", runtime.GOARCH)
		}
		labels = append(labels, "self-hosted", "Linux", processorLabel)
	}
	for _, label := range strings.Split(labelList, ",") {
		label = strings.TrimSpace(label)
		isNew := !slices.ContainsFunc(labels, func(known string) bool { return strings.EqualFold(known, label) })
		if label != "" && isNew {
			labels = append(labels, label)
		}
	}
	return labels, nil
}

var processorLabels = map[string]string{"amd64": "X64", "arm64": "ARM64", "arm": "ARM"}
