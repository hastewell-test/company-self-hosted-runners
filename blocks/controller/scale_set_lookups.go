package main

import (
	"context"
	"errors"
	"slices"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

type scaleSetKnowledge int

const (
	fullyKnown scaleSetKnowledge = iota
	knownOnlyByAddress
	knownOnlyByName
)

func (s *scaleSet) knowledge() scaleSetKnowledge {
	switch {
	case !s.hasID():
		return knownOnlyByName
	case s.record.Name == "":
		return knownOnlyByAddress
	default:
		return fullyKnown
	}
}

func (s *scaleSet) isFullyKnown() bool {
	return s.knowledge() == fullyKnown
}

func (c *controller) knowScaleSetsOfRecordedRunners() {
	for _, r := range c.runnersByName() {
		c.knowScaleSetAt(r.ScaleSet)
	}
}

func (c *controller) knowScaleSetAt(address scaleSetAddress) {
	if c.scaleSetAt(address) != nil {
		return
	}
	c.addScaleSet(&scaleSet{
		key:    newScaleSetKey(),
		record: scaleSetRecord{scaleSetSettings: scaleSetSettings{URL: address.URL}, ID: address.ID},
	})
}

func (c *controller) knowLeftoverScaleSetsOfUnwantedTargets() {
	if c.appUnusable != nil {
		return
	}
	for _, t := range c.targets {
		if t.isWanted || !t.hasNameAndPlace() || c.scaleSetNameIsTaken(t.settings) {
			continue
		}
		c.addScaleSet(&scaleSet{
			key: newScaleSetKey(),
			record: scaleSetRecord{scaleSetSettings: scaleSetSettings{
				URL: t.settings.URL, Name: t.settings.Name, RunnerGroup: t.settings.RunnerGroup,
			}},
		})
	}
}

func (c *controller) scaleSetNameIsTaken(settings scaleSetSettings) bool {
	for _, t := range c.targets {
		if t.isWanted && t.settings.hasSameNameAndGroupAs(settings) {
			return true
		}
	}
	for _, s := range c.scaleSets {
		if s.record.hasSameNameAndGroupAs(settings) {
			return true
		}
	}
	return false
}

func (c *controller) lookUpScaleSet(ctx context.Context, s *scaleSet) {
	if !s.lookingUp.mayStart() {
		return
	}
	s.lookingUp.begin()
	app, key, record := c.app, s.key, s.record
	c.inWorker(func() event {
		lookedUp := scaleSetLookedUp{key: key}
		lookedUp.client, lookedUp.found, lookedUp.err = lookUpScaleSetOnGitHub(ctx, app, record)
		return lookedUp
	})
}

func lookUpScaleSetOnGitHub(
	ctx context.Context, app githubapp.App, record scaleSetRecord,
) (*scaleset.Client, *scaleset.RunnerScaleSet, error) {
	client, err := scaleSetClient(ctx, app, record.URL)
	if err != nil {
		return nil, nil, err
	}
	found, err := findScaleSet(ctx, client, record)
	if err != nil {
		return nil, nil, err
	}
	return client, found, nil
}

type scaleSetLookedUp struct {
	key    string
	client *scaleset.Client
	found  *scaleset.RunnerScaleSet
	err    error
}

func (e scaleSetLookedUp) apply(c *controller) {
	s := c.scaleSets[e.key]
	if s == nil {
		return
	}
	switch {
	case errors.Is(e.err, githubapp.ErrNotInstalled):
		s.lookingUp.succeeded()
		c.giveUpLookingUpWhereAppIsNotInstalled(s)
	case e.err != nil:
		s.lookingUp.failed(e.err)
		log.Error(
			"could not look up a scale set on GitHub that the controller knows only by its id or its name, so it tries again later",
			"scale_set", s.record.Name, "scale_set_id", s.record.ID, "url", s.record.URL, "error", e.err,
		)
	case e.found == nil:
		s.lookingUp.succeeded()
		c.noteScaleSetNotFound(s)
	default:
		c.recordScaleSetFound(s, e)
	}
}

func (c *controller) giveUpLookingUpWhereAppIsNotInstalled(s *scaleSet) {
	if s.knowledge() == knownOnlyByAddress {
		c.forgetScaleSetWhereAppIsNotInstalled(s)
		return
	}
	log.Warn(
		"the app is not installed where the settings of a scale set that takes no jobs point, "+
			"so the controller could not check whether a scale set of that name is left there",
		"scale_set", s.record.Name, "group", s.record.RunnerGroup, "url", s.record.URL,
	)
	c.forgetScaleSet(s)
}

func (c *controller) noteScaleSetNotFound(s *scaleSet) {
	if s.knowledge() == knownOnlyByAddress {
		log.Warn(
			"the scale set named in the records of runners is no longer on GitHub, so those runners count as removed",
			"scale_set_id", s.record.ID, "url", s.record.URL,
		)
		c.noteRunnersRemovedWith(s)
	}
	c.forgetScaleSet(s)
}

func (c *controller) recordScaleSetFound(s *scaleSet, e scaleSetLookedUp) {
	onGitHub, err := recordOfScaleSetOnGitHub(s.record, e.found, false)
	if err != nil {
		failRecordingScaleSetFound(s, err)
		return
	}
	others := c.otherEntriesOf(onGitHub, s)
	if slices.ContainsFunc(others, (*scaleSet).hasID) {
		s.lookingUp.succeeded()
		c.forgetScaleSet(s)
		return
	}
	wasKnownOnlyByAddress := s.knowledge() == knownOnlyByAddress
	if err := c.recordScaleSet(s, onGitHub); err != nil {
		failRecordingScaleSetFound(s, err)
		return
	}
	s.lookingUp.succeeded()
	if wasKnownOnlyByAddress {
		log.Info(
			"found on GitHub the scale set named in the records of runners, so the controller records it again",
			"scale_set", onGitHub.Name, "group", onGitHub.RunnerGroup, "url", onGitHub.URL,
		)
	}
	s.useClient(withScaleSetID(e.client, onGitHub.ID))
	c.forgetScaleSets(others)
}

func failRecordingScaleSetFound(s *scaleSet, err error) {
	s.lookingUp.failed(err)
	log.Error(
		"could not record a scale set found on GitHub, so the controller tries again later",
		"scale_set", s.record.Name, "scale_set_id", s.record.ID, "url", s.record.URL, "error", err,
	)
}
