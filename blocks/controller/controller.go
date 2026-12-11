package main

import (
	"context"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

const startedNoRunnersMessage = "started no runners, because no scale set has labels and places for runners"

type controller struct {
	targets                        []*target
	sources                        runnerSources
	scaleSets                      map[string]*scaleSet
	runners                        map[string]*runner
	slots                          []*slot
	registrations                  registrationRecords
	scaleSetRecords                scaleSetRecords
	endedRunnerFoldersParentFolder string
	runnerFolderTemplate           runnerFolderTemplate
	startedAnewAt                  time.Time
	app                            githubapp.App
	appUnusable                    error
	host                           string
	takesNoNewJobs                 bool
	strayProjects                  strayProjects
	runnerFolderTidying            map[string]*step
	ephemeralPlacesRetry           failureWait
	listingProjects                failureWait
	health                         healthReport
	workers                        sync.WaitGroup
	eventsMutex                    sync.Mutex
	events                         []event
	wake                           chan struct{}
}

type controllerParts struct {
	targets                        []*target
	sources                        runnerSources
	registrations                  registrationRecords
	scaleSetRecords                scaleSetRecords
	startedAnew                    runnersStartedAnewRecord
	endedRunnerFoldersParentFolder string
	runnerFolderTemplate           runnerFolderTemplate
	app                            githubapp.App
	appUnusable                    error
	host                           string
}

type event interface {
	apply(c *controller)
}

func newController(ctx context.Context, parts controllerParts) (*controller, error) {
	c := &controller{
		targets:                        parts.targets,
		sources:                        parts.sources,
		scaleSets:                      map[string]*scaleSet{},
		runners:                        map[string]*runner{},
		registrations:                  parts.registrations,
		scaleSetRecords:                parts.scaleSetRecords,
		endedRunnerFoldersParentFolder: parts.endedRunnerFoldersParentFolder,
		runnerFolderTemplate:           parts.runnerFolderTemplate,
		app:                            parts.app,
		appUnusable:                    parts.appUnusable,
		host:                           parts.host,
		strayProjects:                  strayProjects{},
		runnerFolderTidying:            map[string]*step{},
		health:                         newHealthReport(),
		wake:                           make(chan struct{}, 1),
	}
	for range parts.sources.persisted.places {
		c.slots = append(c.slots, &slot{})
	}
	if err := c.loadScaleSets(); err != nil {
		return nil, err
	}
	observed, err := observeRunnerProjects(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.loadRunners(observed); err != nil {
		return nil, err
	}
	if c.startedAnewAt, err = noteWhenRunnersStartedAnew(parts.startedAnew, observed.anyAlive()); err != nil {
		return nil, err
	}
	return c, nil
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
	}
}

func (c *controller) lookAfterEverythingUntilDone(ctx context.Context) {
	ticker := time.NewTicker(lookAfterEverythingEvery)
	defer ticker.Stop()
	stopRequested := ctx.Done()
	for {
		c.applyEvents()
		c.noteWhetherItTakesNewJobs(ctx)
		c.lookAfterEverything(ctx)
		if c.isDone(ctx) {
			break
		}
		select {
		case <-stopRequested:
			stopRequested = nil
		case <-ticker.C:
		case <-c.wake:
		}
	}
	c.endSessions()
	c.workers.Wait()
	if !anyTargetWanted(c.targets) {
		log.Info(startedNoRunnersMessage)
	}
}

func (c *controller) noteWhetherItTakesNewJobs(ctx context.Context) {
	takesNoNewJobs := ctx.Err() != nil || !anyTargetWanted(c.targets)
	if takesNoNewJobs && !c.takesNoNewJobs && len(c.runners) > 0 {
		log.Info("takes no new jobs, so each runner ends once it has no job", "runners", len(c.runners))
	}
	c.takesNoNewJobs = takesNoNewJobs
}

func (c *controller) lookAfterEverything(ctx context.Context) {
	observed, listed := c.listRunnerProjects(ctx)
	if listed {
		c.followRunnerProjects(observed)
	}
	c.lookAfterScaleSets(ctx)
	c.lookAfterSessions(ctx)
	if listed {
		c.health.noteDuringRunnerLookAfter(func() {
			c.lookAfterRunners(ctx, observed)
			c.tidyRunnerFolders(ctx)
		})
	} else {
		c.health.keepProblemsOfLastRunnerLookAfter()
	}
	c.health.publish()
}

func (c *controller) listRunnerProjects(ctx context.Context) (observedProjects, bool) {
	observed, err := observeRunnerProjects(context.WithoutCancel(ctx))
	if err != nil {
		if !c.listingProjects.waits() {
			log.Error("could not list the runner projects, so the controller tries again later", "error", err)
		}
		c.listingProjects.noteFailure(err)
		c.health.note("listing the runner projects", err)
		return nil, false
	}
	c.listingProjects.noteSuccess()
	return observed, true
}

func (c *controller) isDone(ctx context.Context) bool {
	if !c.takesNoNewJobs {
		return false
	}
	for _, r := range c.runners {
		if r.phase != ended || c.removalMayStillSucceed(r) {
			return false
		}
	}
	if ctx.Err() != nil || c.appUnusable != nil {
		return true
	}
	return len(c.scaleSets) == 0
}
