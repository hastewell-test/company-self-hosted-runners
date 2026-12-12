package main

import (
	"context"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/health"
)

const startedNoRunnersMessage = "started no runners, because no scale set has labels and places for runners"

type controller struct {
	targets                        []*target
	sources                        runnerSources
	scaleSets                      map[string]*scaleSet
	runners                        map[string]*runner
	slots                          []*slot
	registrations                  recordFolder[registration]
	scaleSetRecords                recordFolder[scaleSetRecord]
	endedRunnerFoldersParentFolder string
	runnerFolderTemplate           runnerFolderTemplate
	start                          controllerStart
	startedAnewAt                  time.Time
	app                            githubapp.App
	appUnusable                    error
	host                           string
	takesNoNewJobs                 bool
	strayProjects                  strayProjects
	runnerFolderTidying            map[string]*step
	listingRunnerFolders           ongoingFailure
	ephemeralPlacesRetry           failureWait
	listingProjects                step
	listingIsDue                   bool
	projectsChangedSinceListing    map[string]bool
	health                         healthReport
	workers                        sync.WaitGroup
	eventsMutex                    sync.Mutex
	events                         []event
	wake                           chan struct{}
}

type controllerParts struct {
	targets                        []*target
	sources                        runnerSources
	registrations                  recordFolder[registration]
	scaleSetRecords                recordFolder[scaleSetRecord]
	startedAnew                    runnersStartedAnewRecord
	endedRunnerFoldersParentFolder string
	runnerFolderTemplate           runnerFolderTemplate
	templateMaker                  *templateMaker
	app                            githubapp.App
	appUnusable                    error
	host                           string
	problems                       *health.Problems
}

type event interface {
	apply(c *controller)
}

func newController(parts controllerParts) (*controller, error) {
	c := &controller{
		targets:                        parts.targets,
		sources:                        parts.sources,
		scaleSets:                      map[string]*scaleSet{},
		runners:                        map[string]*runner{},
		registrations:                  parts.registrations,
		scaleSetRecords:                parts.scaleSetRecords,
		endedRunnerFoldersParentFolder: parts.endedRunnerFoldersParentFolder,
		runnerFolderTemplate:           parts.runnerFolderTemplate,
		start:                          controllerStart{startedAnew: parts.startedAnew, templateMaker: parts.templateMaker},
		app:                            parts.app,
		appUnusable:                    parts.appUnusable,
		host:                           parts.host,
		strayProjects:                  strayProjects{},
		runnerFolderTidying:            map[string]*step{},
		projectsChangedSinceListing:    map[string]bool{},
		listingIsDue:                   true,
		health:                         newHealthReport(parts.problems),
		wake:                           make(chan struct{}, 1),
	}
	for range parts.sources.persisted.places {
		c.slots = append(c.slots, &slot{})
	}
	if err := c.loadScaleSets(); err != nil {
		return nil, err
	}
	return c, nil
}

type controllerStart struct {
	startedAnew      runnersStartedAnewRecord
	templateMaker    *templateMaker
	projectsAreKnown bool
	projects         observedProjects
	isDone           bool
}

func (c *controller) startOnceProjectsAreKnown(ctx context.Context) error {
	if c.start.isDone || !c.start.projectsAreKnown {
		return nil
	}
	observed := c.start.projects
	if err := c.loadRunners(observed); err != nil {
		return err
	}
	c.followStrayProjects(observed)
	c.knowScaleSetsOfRecordedRunners()
	c.knowLeftoverScaleSetsOfUnwantedTargets()
	var err error
	if c.startedAnewAt, err = noteWhenRunnersStartedAnew(c.start.startedAnew, observed.anyAlive()); err != nil {
		return err
	}
	maker := c.start.templateMaker
	c.start = controllerStart{isDone: true}
	if maker != nil && anyTargetWanted(c.targets) {
		c.learnRunnerFolderTemplateOutcome(ctx, *maker)
	}
	return nil
}

func (c *controller) queue(e event) {
	c.eventsMutex.Lock()
	c.events = append(c.events, e)
	c.eventsMutex.Unlock()
	c.wakeUp()
}

func (c *controller) wakeUp() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *controller) inWorker(work func() event) {
	c.workers.Go(func() { c.queue(work()) })
}

func (c *controller) applyEvents() {
	c.eventsMutex.Lock()
	events := c.events
	c.events = nil
	c.eventsMutex.Unlock()
	for _, e := range events {
		e.apply(c)
		if _, isListing := e.(runnerProjectsListed); !isListing {
			c.listingIsDue = true
		}
	}
}

func (c *controller) lookAfterEverythingUntilDone(ctx context.Context) error {
	ticker := time.NewTicker(lookAfterEverythingEvery)
	defer ticker.Stop()
	stopRequested := ctx.Done()
	for {
		c.applyEvents()
		if err := c.startOnceProjectsAreKnown(ctx); err != nil {
			c.workers.Wait()
			return err
		}
		c.lookAfterEverything(ctx)
		if c.isDone(ctx) {
			break
		}
		select {
		case <-stopRequested:
			stopRequested = nil
			c.listingIsDue = true
		case <-ticker.C:
			c.listingIsDue = true
		case <-c.wake:
		}
	}
	c.endSessions()
	c.workers.Wait()
	if !anyTargetWanted(c.targets) {
		log.Info(startedNoRunnersMessage)
	}
	return nil
}

func (c *controller) noteWhetherItTakesNewJobs(ctx context.Context) {
	takesNoNewJobs := ctx.Err() != nil || !anyTargetWanted(c.targets)
	if takesNoNewJobs && !c.takesNoNewJobs && len(c.runners) > 0 {
		log.Info("takes no new jobs, so each runner ends once it has no job", "runners", len(c.runners))
	}
	c.takesNoNewJobs = takesNoNewJobs
}

func (c *controller) lookAfterEverything(ctx context.Context) {
	c.listRunnerProjects(ctx)
	if !c.start.isDone {
		c.health.publish()
		return
	}
	c.noteWhetherItTakesNewJobs(ctx)
	c.lookAfterScaleSets(ctx)
	c.lookAfterSessions(ctx)
	if c.listingProjects.failure == nil {
		c.health.noteDuringRunnerLookAfter(func() {
			c.lookAfterRunners(ctx)
			c.tidyRunnerFolders(ctx)
		})
	} else {
		c.health.noteAgainWhatTheLastRunnerLookAfterNoted()
	}
	c.health.publish()
}

func (c *controller) isDone(ctx context.Context) bool {
	if !c.start.isDone || !c.takesNoNewJobs {
		return false
	}
	for _, r := range c.runners {
		if r.phase != ended || c.removalMayStillSucceed(r) {
			return false
		}
	}
	if c.strayRunnerMayStillBeAdopted() {
		return false
	}
	if ctx.Err() != nil || c.appUnusable != nil {
		return true
	}
	return len(c.scaleSets) == 0
}
