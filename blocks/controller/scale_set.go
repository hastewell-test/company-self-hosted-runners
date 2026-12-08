package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"github.com/actions/scaleset"
)

type scaleSetSettings struct {
	URL         string
	Name        string
	RunnerGroup string
	Labels      []string
}

type registeredScaleSet struct {
	URL         string
	Name        string
	RunnerGroup string
	ID          int
}

func (r registeredScaleSet) isRegisteredAs(wanted scaleSetSettings) bool {
	return r.URL == wanted.URL && r.Name == wanted.Name && strings.EqualFold(r.RunnerGroup, wanted.RunnerGroup)
}

type scaleSetRecord struct {
	file string
}

func (r scaleSetRecord) read() (registeredScaleSet, bool, error) {
	var registered registeredScaleSet
	data, err := os.ReadFile(r.file)
	if os.IsNotExist(err) {
		return registered, false, nil
	}
	if err != nil {
		return registered, false, fmt.Errorf("could not read the record of the registered scale set: %w", err)
	}
	if err := json.Unmarshal(data, &registered); err != nil || registered.ID <= 0 || registered.URL == "" {
		return registered, false, fmt.Errorf("the record of the registered scale set is not readable: %s", r.file)
	}
	return registered, true, nil
}

func (r scaleSetRecord) write(registered registeredScaleSet) error {
	return jsonfile.Write(r.file, registered)
}

func (r scaleSetRecord) remove() error {
	if err := os.Remove(r.file); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove the record of the registered scale set: %w", err)
	}
	return nil
}

func removeScaleSetRegisteredOtherwise(
	ctx context.Context, app githubapp.App, record scaleSetRecord, wanted scaleSetSettings,
) error {
	registered, found, err := record.read()
	if err != nil || !found || registered.isRegisteredAs(wanted) {
		return err
	}
	if err := removeScaleSet(ctx, app, registered); err != nil {
		return err
	}
	return record.remove()
}

func reconcileScaleSet(
	ctx context.Context, client *scaleset.Client, record scaleSetRecord, wanted scaleSetSettings,
) (*scaleset.RunnerScaleSet, error) {
	groupID, err := runnerGroupID(ctx, client, wanted.RunnerGroup)
	if err != nil {
		return nil, err
	}
	wantedScaleSet := &scaleset.RunnerScaleSet{
		Name:          wanted.Name,
		RunnerGroupID: groupID,
		Labels:        labelsOf(wanted.Labels),
	}
	scaleSet, err := registerOrUpdateScaleSet(ctx, client, wantedScaleSet, wanted)
	if err != nil {
		return nil, err
	}
	if err := record.write(registeredScaleSet{
		URL:         wanted.URL,
		Name:        wanted.Name,
		RunnerGroup: wanted.RunnerGroup,
		ID:          scaleSet.ID,
	}); err != nil {
		return nil, err
	}
	return scaleSet, nil
}

func runnerGroupID(ctx context.Context, client *scaleset.Client, runnerGroup string) (int, error) {
	if strings.EqualFold(runnerGroup, scaleset.DefaultRunnerGroup) {
		return 1, nil
	}
	group, err := client.GetRunnerGroupByName(ctx, runnerGroup)
	if err != nil {
		return 0, fmt.Errorf("could not find the runner group %q: %w", runnerGroup, err)
	}
	return group.ID, nil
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

func labelsOf(names []string) []scaleset.Label {
	labels := make([]scaleset.Label, 0, len(names))
	for _, name := range names {
		labels = append(labels, scaleset.Label{Name: name})
	}
	return labels
}

func registerOrUpdateScaleSet(
	ctx context.Context, client *scaleset.Client, wantedScaleSet *scaleset.RunnerScaleSet, wanted scaleSetSettings,
) (*scaleset.RunnerScaleSet, error) {
	scaleSet, err := client.GetRunnerScaleSet(ctx, wantedScaleSet.RunnerGroupID, wanted.Name)
	if err != nil {
		return nil, fmt.Errorf("could not look up the scale set %q: %w", wanted.Name, err)
	}
	if scaleSet == nil {
		if scaleSet, err = client.CreateRunnerScaleSet(ctx, wantedScaleSet); err != nil {
			return nil, fmt.Errorf("could not register the scale set %q: %w", wanted.Name, err)
		}
		log.Info("registered the scale set", "scale_set", wanted.Name, "group", wanted.RunnerGroup)
		return scaleSet, nil
	}
	if !sameLabels(scaleSet.Labels, wantedScaleSet.Labels) {
		if err := client.DeleteRunnerScaleSet(ctx, scaleSet.ID); err != nil {
			return nil, fmt.Errorf(
				"could not remove the scale set %q to register it with its new labels: %w", wanted.Name, err,
			)
		}
		if scaleSet, err = client.CreateRunnerScaleSet(ctx, wantedScaleSet); err != nil {
			return nil, fmt.Errorf("could not register the scale set %q: %w", wanted.Name, err)
		}
		log.Info(
			"registered the scale set again with its new labels, "+
				"because GitHub keeps the labels that a registered scale set has",
			"scale_set", wanted.Name, "group", wanted.RunnerGroup,
		)
		return scaleSet, nil
	}
	if scaleSet, err = client.UpdateRunnerScaleSet(ctx, scaleSet.ID, wantedScaleSet); err != nil {
		return nil, fmt.Errorf("could not update the scale set %q: %w", wanted.Name, err)
	}
	log.Info("updated the scale set", "scale_set", wanted.Name, "group", wanted.RunnerGroup)
	return scaleSet, nil
}

func sameLabels(registered, wanted []scaleset.Label) bool {
	return slices.Equal(sortedLabelNames(registered), sortedLabelNames(wanted))
}

func sortedLabelNames(labels []scaleset.Label) []string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, strings.ToLower(label.Name))
	}
	slices.Sort(names)
	return names
}

func removeScaleSet(ctx context.Context, app githubapp.App, registered registeredScaleSet) error {
	client, err := scaleSetClient(ctx, app, registered.URL)
	if errors.Is(err, githubapp.ErrNotInstalled) {
		log.Warn(
			"the app is not installed where the scale set is registered, so the scale set stays registered there "+
				"until someone removes it",
			"scale_set", registered.Name, "group", registered.RunnerGroup, "url", registered.URL,
		)
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not remove the scale set %q from GitHub: %w", registered.Name, err)
	}
	var requestError *scaleset.RequestResponseError
	err = client.DeleteRunnerScaleSet(ctx, registered.ID)
	if err != nil && !(errors.As(err, &requestError) &&
		requestError.Response != nil &&
		requestError.Response.StatusCode == http.StatusNotFound) {
		return fmt.Errorf("could not remove the scale set %q from GitHub: %w", registered.Name, err)
	}
	log.Info(
		"removed the scale set from GitHub",
		"scale_set", registered.Name, "group", registered.RunnerGroup, "url", registered.URL,
	)
	return nil
}

func removeRegisteredScaleSet(ctx context.Context, record scaleSetRecord, registered registeredScaleSet) error {
	app, err := githubapp.FromSettings(log)
	if err != nil {
		log.Error(
			"could not remove the scale set from GitHub, so it stays there until the app settings are back",
			"scale_set", registered.Name, "error", err,
		)
		return nil
	}
	if err := removeScaleSet(ctx, app, registered); err != nil {
		return err
	}
	if err := record.remove(); err != nil {
		return err
	}
	log.Info(startedNoRunnersMessage)
	return nil
}

func clientOfRegisteredScaleSet(ctx context.Context, record scaleSetRecord) (*scaleset.Client, int, error) {
	registered, found, err := record.read()
	if err != nil {
		return nil, 0, err
	}
	if !found {
		return nil, 0, errors.New("no scale set is registered")
	}
	app, err := githubapp.FromSettings(log)
	if err != nil {
		return nil, 0, err
	}
	client, err := scaleSetClient(ctx, app, registered.URL)
	if err != nil {
		return nil, 0, err
	}
	return client, registered.ID, nil
}
