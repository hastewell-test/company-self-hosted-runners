package main

import (
	"context"
	"strconv"
	"time"

	"github.com/actions/scaleset"
)

type liveRunner struct {
	project      string
	registration registration
}

type runners struct {
	projects      runnerProjects
	registrations registrations
	cleanUp       registrationCleanUp
	removal       runnerRemoval
	slots         slotStarts
	startedAnewAt time.Time
}

func newRunners(projects runnerProjects, recorded registrations) *runners {
	return &runners{
		projects:      projects,
		registrations: recorded,
		cleanUp:       newRegistrationCleanUp(recorded),
		removal:       newRunnerRemoval(),
		slots:         newSlotStarts(),
	}
}

func (r *runners) lookAfter(
	ctx context.Context, registry runnerRegistry, scaleSetID int,
) (live []liveRunner, storageInUse map[string]bool, err error) {
	recorded, owned, err := r.ownedProjects(ctx)
	if err != nil {
		return nil, nil, err
	}
	remainingProjects, storageInUse := map[string]bool{}, map[string]bool{}
	for _, project := range owned {
		registered := project.registration
		if project.isAlive() {
			live = append(live, liveRunner{project: project.Name, registration: registered})
			r.slots.noteAlive(registered)
		} else if r.projects.removeEnded(ctx, registered) {
			r.slots.noteEnded(registered)
			continue
		}
		remainingProjects[project.Name] = true
		storageInUse[registered.storageName()] = true
	}
	if registry != nil {
		r.cleanUp.removeUnused(ctx, registry, scaleSetID, recorded, live, remainingProjects)
	}
	if err := r.projects.tidyStorage(ctx, storageInUse); err != nil {
		return nil, nil, err
	}
	return live, storageInUse, nil
}

type ownedProject struct {
	composeProject
	registration registration
}

func (r *runners) ownedProjects(ctx context.Context) (recorded []registration, owned []ownedProject, err error) {
	recorded, err = r.registrations.all()
	if err != nil {
		return nil, nil, err
	}
	projects, err := listComposeProjects(ctx)
	if err != nil {
		return nil, nil, err
	}
	latest := latestRegistrationOfEachProject(recorded)
	for _, project := range projects {
		if registered, isOwned := latest[project.Name]; isOwned {
			owned = append(owned, ownedProject{composeProject: project, registration: registered})
		}
	}
	return recorded, owned, nil
}

func (r *runners) anyAlive(ctx context.Context) (bool, error) {
	_, owned, err := r.ownedProjects(ctx)
	if err != nil {
		return false, err
	}
	for _, project := range owned {
		if project.isAlive() {
			return true, nil
		}
	}
	return false, nil
}

func (r *runners) staying(live []liveRunner) []liveRunner {
	return r.removal.staying(live)
}

func (r *runners) noteJobs(message *scaleset.RunnerScaleSetMessage) {
	r.removal.noteJobs(message)
	for _, job := range message.JobStartedMessages {
		r.slots.noteSucceeded(job.RunnerID)
	}
	for _, job := range message.JobCompletedMessages {
		r.slots.noteSucceeded(job.RunnerID)
	}
}

func (r *runners) removeIdle(
	ctx context.Context, registry runnerRegistry, scaleSetID int, live []liveRunner, wanted int,
) error {
	removed, err := r.removal.removeIdle(ctx, registry, scaleSetID, live, wanted)
	for _, runnerID := range removed {
		r.slots.noteSucceeded(runnerID)
	}
	return err
}

func (r *runners) start(ctx context.Context, registered registration, jitConfig, storageTemplate string) error {
	storageName := registered.storageName()
	if err := r.prepareStorage(ctx, storageName, storageTemplate, registered.Project); err != nil {
		return err
	}
	err := r.projects.start(
		ctx, registered.Project,
		"JITCONFIG="+jitConfig,
		"STORAGE_FOLDER="+r.projects.storageFolder(storageName),
		"RUNNERS_STARTED_ANEW_AT="+strconv.FormatInt(r.startedAnewAt.Unix(), 10),
	)
	if err != nil {
		return err
	}
	if registered.Slot > 0 {
		r.slots.noteStarted(registered.Slot, registered.RunnerID)
	}
	return nil
}

func (r *runners) prepareStorage(ctx context.Context, storageName, storageTemplate, project string) error {
	if r.projects.hasKeptStorage(storageName) {
		return nil
	}
	return makeRunnerStorage(ctx, r.projects.storageFolder(storageName), storageTemplate, project)
}
