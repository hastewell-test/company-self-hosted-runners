package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

func (c *controller) lookAfterScaleSets(ctx context.Context) {
	if c.appUnusable != nil {
		return
	}
	finishing := context.WithoutCancel(ctx)
	if !c.takesNoNewJobs {
		for _, t := range c.targets {
			if t.isWanted && t.scaleSet == nil {
				c.registerScaleSetOf(ctx, t)
			}
		}
	}
	for _, s := range c.scaleSets {
		switch {
		case c.isRetired(s) && !c.hasRunners(s):
			c.health.note("removing the scale set "+s.record.Name+", which is no longer wanted", s.deleting.failure)
			c.deleteScaleSet(finishing, s)
		case s.client == nil && c.hasRunners(s):
			c.health.note("connecting to the scale set "+s.record.Name, s.connecting.failure)
			c.connectToScaleSet(finishing, s)
		}
	}
}

func (c *controller) registerScaleSetOf(ctx context.Context, t *target) {
	var recorded *scaleSet
	for _, s := range c.scaleSets {
		switch {
		case s.record.matches(t.settings):
			recorded = s
		case s.record.hasSameNameAndGroupAs(t.settings) || s.record.sharesLabelWith(t.settings):
			return
		}
	}
	c.health.note("registering the "+t.name+" scale set", t.registeringScaleSet.failure)
	if !t.registeringScaleSet.mayStart() {
		return
	}
	if recorded == nil {
		recorded = &scaleSet{key: "scale-set-" + randomPart()}
		if err := c.recordScaleSet(recorded, scaleSetRecord{scaleSetSettings: t.settings}); err != nil {
			t.registeringScaleSet.noteFailure(err)
			log.Error("could not record the scale set before registering it", "scale_set", t.name, "error", err)
			return
		}
	}
	t.registeringScaleSet.begin()
	app, settings, key, id := c.app, t.settings, recorded.key, recorded.record.ID
	c.inWorker(func() event {
		registered := scaleSetRegistered{target: t.name, key: key}
		registered.client, registered.found, registered.created, registered.err = registerScaleSet(ctx, app, settings, id)
		return registered
	})
}

func registerScaleSet(
	ctx context.Context, app githubapp.App, settings scaleSetSettings, recordedID int,
) (client *scaleset.Client, found *scaleset.RunnerScaleSet, created bool, err error) {
	client, err = scaleSetClient(ctx, app, settings.URL)
	if err != nil {
		return nil, nil, false, err
	}
	if recordedID > 0 {
		found, err = client.GetRunnerScaleSetByID(ctx, recordedID)
		if errors.Is(err, scaleset.NotFoundError) {
			return client, nil, false, nil
		}
		if err != nil {
			return nil, nil, false, fmt.Errorf("could not look up the scale set %q: %w", settings.Name, err)
		}
		return client, found, false, nil
	}
	groupID, err := runnerGroupID(ctx, client, settings.RunnerGroup)
	if err != nil {
		return nil, nil, false, err
	}
	if found, err = client.GetRunnerScaleSet(ctx, groupID, settings.Name); err != nil {
		return nil, nil, false, fmt.Errorf("could not look up the scale set %q: %w", settings.Name, err)
	}
	if found != nil {
		return client, found, false, nil
	}
	found, err = client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name:          settings.Name,
		RunnerGroupID: groupID,
		Labels:        labelsOf(settings.Labels),
	})
	if err != nil {
		return nil, nil, false, fmt.Errorf("could not register the scale set %q: %w", settings.Name, err)
	}
	return client, found, true, nil
}

type scaleSetRegistered struct {
	target  string
	key     string
	client  *scaleset.Client
	found   *scaleset.RunnerScaleSet
	created bool
	err     error
}

func (e scaleSetRegistered) apply(c *controller) {
	t, s := c.targetNamed(e.target), c.scaleSets[e.key]
	switch {
	case t == nil:
	case s == nil:
		t.registeringScaleSet.abandon()
	case e.err != nil:
		t.registeringScaleSet.failed(e.err)
		log.Error("could not register the scale set, so the controller tries again later", "scale_set", t.name, "error", e.err)
	case e.found == nil:
		t.registeringScaleSet.succeeded()
		log.Warn("the recorded scale set is no longer on GitHub, so the controller registers it again", "scale_set", s.record.Name)
		c.noteRunnersRemovedWith(s)
		c.forgetScaleSet(s)
	default:
		c.noteScaleSetOnGitHub(t, s, e)
	}
}

func (c *controller) noteScaleSetOnGitHub(t *target, s *scaleSet, e scaleSetRegistered) {
	onGitHub := scaleSetRecord{
		scaleSetSettings: scaleSetSettings{
			URL:         s.record.URL,
			Name:        e.found.Name,
			RunnerGroup: s.record.RunnerGroup,
			Labels:      labelNames(e.found.Labels),
		},
		ID: e.found.ID,
	}
	if e.found.RunnerGroupName != "" {
		onGitHub.RunnerGroup = e.found.RunnerGroupName
	}
	if err := c.recordScaleSet(s, onGitHub); err != nil {
		t.registeringScaleSet.failed(err)
		log.Error("could not record the registered scale set", "scale_set", t.name, "error", err)
		return
	}
	t.registeringScaleSet.succeeded()
	s.useClient(withScaleSetID(e.client, onGitHub.ID))
	if !onGitHub.matches(t.settings) {
		log.Info(
			"the scale set on GitHub has other labels or another name, so the controller removes it "+
				"before it registers the scale set again, because GitHub keeps the labels of a registered scale set",
			"scale_set", onGitHub.Name, "group", onGitHub.RunnerGroup, "labels", strings.Join(onGitHub.Labels, ","),
		)
		return
	}
	t.scaleSet = s
	if e.created {
		log.Info("registered the scale set", "scale_set", onGitHub.Name, "group", onGitHub.RunnerGroup)
	} else {
		log.Info("found the registered scale set", "scale_set", onGitHub.Name, "group", onGitHub.RunnerGroup)
	}
}

func (c *controller) connectToScaleSet(ctx context.Context, s *scaleSet) {
	if !s.connecting.mayStart() {
		return
	}
	s.connecting.begin()
	app, key, record := c.app, s.key, s.record
	c.inWorker(func() event {
		client, err := scaleSetClient(ctx, app, record.URL)
		return scaleSetConnected{key: key, client: withScaleSetID(client, record.ID), err: err}
	})
}

type scaleSetConnected struct {
	key    string
	client *scaleset.Client
	err    error
}

func (e scaleSetConnected) apply(c *controller) {
	s := c.scaleSets[e.key]
	if s == nil || s.client != nil {
		return
	}
	switch {
	case errors.Is(e.err, githubapp.ErrNotInstalled):
		s.connecting.succeeded()
		c.forgetScaleSetWhereAppIsNotInstalled(s)
	case e.err != nil:
		s.connecting.failed(e.err)
		log.Error("could not connect to the scale set, so the controller tries again later", "scale_set", s.record.Name, "error", e.err)
	default:
		s.useClient(e.client)
	}
}

func (c *controller) deleteScaleSet(ctx context.Context, s *scaleSet) {
	if !s.deleting.mayStart() {
		return
	}
	s.deleting.begin()
	app, client, key, record := c.app, s.client, s.key, s.record
	c.inWorker(func() event {
		return scaleSetDeleted{key: key, err: deleteScaleSetFromGitHub(ctx, app, client, record)}
	})
}

func deleteScaleSetFromGitHub(ctx context.Context, app githubapp.App, client *scaleset.Client, record scaleSetRecord) error {
	var err error
	if client == nil {
		if client, err = scaleSetClient(ctx, app, record.URL); err != nil {
			return err
		}
	}
	id := record.ID
	if id == 0 {
		groupID, err := runnerGroupID(ctx, client, record.RunnerGroup)
		if err != nil {
			return err
		}
		found, err := client.GetRunnerScaleSet(ctx, groupID, record.Name)
		if err != nil {
			return fmt.Errorf("could not look up the scale set %q: %w", record.Name, err)
		}
		if found == nil {
			return nil
		}
		id = found.ID
	}
	if err := client.DeleteRunnerScaleSet(ctx, id); err != nil && !errors.Is(err, scaleset.NotFoundError) {
		return fmt.Errorf("could not remove the scale set %q from GitHub: %w", record.Name, err)
	}
	return nil
}

type scaleSetDeleted struct {
	key string
	err error
}

func (e scaleSetDeleted) apply(c *controller) {
	s := c.scaleSets[e.key]
	if s == nil {
		return
	}
	switch {
	case errors.Is(e.err, githubapp.ErrNotInstalled):
		s.deleting.succeeded()
		c.forgetScaleSetWhereAppIsNotInstalled(s)
	case e.err != nil:
		s.deleting.failed(e.err)
		log.Error("could not remove a scale set that is no longer wanted", "scale_set", s.record.Name, "error", e.err)
	default:
		s.deleting.succeeded()
		log.Info("removed the scale set from GitHub", "scale_set", s.record.Name, "group", s.record.RunnerGroup, "url", s.record.URL)
		c.forgetScaleSet(s)
	}
}

func (c *controller) forgetScaleSetWhereAppIsNotInstalled(s *scaleSet) {
	log.Warn(
		"the app is not installed where the scale set is registered, so the scale set and its runners stay "+
			"registered there until someone removes them",
		"scale_set", s.record.Name, "group", s.record.RunnerGroup, "url", s.record.URL,
	)
	c.forgetScaleSet(s)
}

func scaleSetClient(ctx context.Context, app githubapp.App, configURL string) (*scaleset.Client, error) {
	installationID, err := app.InstallationID(ctx, configURL)
	if err != nil {
		return nil, err
	}
	client, err := scaleset.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: configURL,
		InstallationID:  installationID,
		SystemInfo:      systemInfo,
	}, scaleset.JWTProviderFunc(app.JWT))
	if err != nil {
		return nil, fmt.Errorf("could not make the GitHub client: %w", err)
	}
	return client, nil
}

func withScaleSetID(client *scaleset.Client, id int) *scaleset.Client {
	if client != nil {
		info := systemInfo
		info.ScaleSetID = id
		client.SetSystemInfo(info)
	}
	return client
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

func labelsOf(names []string) []scaleset.Label {
	labels := make([]scaleset.Label, 0, len(names))
	for _, name := range names {
		labels = append(labels, scaleset.Label{Name: name})
	}
	return labels
}

func labelNames(labels []scaleset.Label) []string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, label.Name)
	}
	return names
}
