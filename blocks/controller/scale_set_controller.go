package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/slotstorage"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

type scaleSetController struct {
	client          *scaleset.Client
	session         listener.Client
	scaleSetID      int
	jobListener     *listener.Listener
	record          scaleSetRecord
	maxRunners      int
	readyRunners    int
	runners         *runners
	storageTemplate storageTemplate
	runnerNames     runnerNamer
	assignedJobs    int
	runningJobs     int
	mutex           sync.Mutex
}

func (c *scaleSetController) takeJobsUntilDisconnected(
	ctx context.Context, app githubapp.App, wanted scaleSetSettings, host string,
) error {
	if err := removeScaleSetRegisteredOtherwise(ctx, app, c.record, wanted); err != nil {
		return err
	}
	client, err := scaleSetClient(ctx, app, wanted.URL)
	if err != nil {
		return err
	}
	scaleSet, err := reconcileScaleSet(ctx, client, c.record, wanted)
	if err != nil {
		return err
	}
	infoWithScaleSet := systemInfo
	infoWithScaleSet.ScaleSetID = scaleSet.ID
	client.SetSystemInfo(infoWithScaleSet)

	session, err := client.MessageSessionClient(ctx, scaleSet.ID, host)
	if err != nil {
		return fmt.Errorf("could not open the connection for jobs: %w", err)
	}
	defer func() {
		if err := session.Close(context.WithoutCancel(ctx)); err != nil {
			log.Error("could not close the connection for jobs", "error", err)
		}
	}()
	if session.Session().MessageQueueURL == "" {
		return errors.New("GitHub opened the connection for jobs without an address to ask for jobs")
	}

	jobListener, err := listener.New(session, listener.Config{ScaleSetID: scaleSet.ID, MaxRunners: c.maxRunners})
	if err != nil {
		return fmt.Errorf("could not start listening for jobs: %w", err)
	}
	c.mutex.Lock()
	c.client, c.session, c.scaleSetID, c.jobListener = client, session, scaleSet.ID, jobListener
	c.mutex.Unlock()
	problems.Clear(takingJobs)
	log.Info(
		"started listening for jobs",
		"scale_set", scaleSet.Name, "labels", strings.Join(wanted.Labels, ","), "max_runners", c.maxRunners,
	)
	return jobListener.Run(ctx, c)
}

func (c *scaleSetController) waitForTemplateIfEveryRunnerNeedsNewStorage(ctx context.Context) bool {
	if c.runners.projects.keepStorage {
		return true
	}
	return c.storageTemplate.waitForOutcome(ctx)
}

func (c *scaleSetController) registry() runnerRegistry {
	if c.client == nil {
		return nil
	}
	return c.client
}

func (c *scaleSetController) lookAfterRunnersEvery(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mutex.Lock()
			live, storageInUse, err := c.runners.lookAfter(ctx, c.registry(), c.scaleSetID)
			if err == nil && c.client != nil {
				err = c.startWantedRunners(ctx, c.runners.staying(live), storageInUse)
			}
			c.mutex.Unlock()
			if err == nil {
				problems.Clear(lookingAfterRunners)
			} else if ctx.Err() == nil {
				problems.Report(lookingAfterRunners, err)
				log.Error("could not remove the projects that have ended or start the wanted runners", "error", err)
			}
		}
	}
}

func (c *scaleSetController) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	logGitHubMessage(message)
	if err := c.acquireAvailableJobs(ctx, message); err != nil {
		return err
	}
	if message != nil {
		c.runners.noteJobs(message)
		if message.Statistics != nil {
			c.assignedJobs = message.Statistics.TotalAssignedJobs
			c.runningJobs = message.Statistics.TotalRunningJobs
			c.jobListener.SetMaxRunners(c.freeCapacity())
		}
	}
	live, storageInUse, err := c.runners.lookAfter(ctx, c.registry(), c.scaleSetID)
	if err != nil {
		return err
	}
	c.runners.removeIdle(ctx, c.client, c.scaleSetID, live, c.wantedRunnerCount())
	return c.startWantedRunners(ctx, c.runners.staying(live), storageInUse)
}

func (c *scaleSetController) acquireAvailableJobs(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	if message == nil || len(message.JobAvailableMessages) == 0 {
		return nil
	}
	jobRequestIDs := make([]int64, 0, len(message.JobAvailableMessages))
	for _, job := range message.JobAvailableMessages {
		jobRequestIDs = append(jobRequestIDs, job.RunnerRequestID)
	}
	if _, err := c.session.AcquireJobs(ctx, jobRequestIDs); err != nil {
		return fmt.Errorf("could not take the waiting jobs: %w", err)
	}
	return nil
}

func (c *scaleSetController) freeCapacity() int {
	if c.assignedJobs >= c.maxRunners {
		return 0
	}
	return max(0, c.maxRunners-c.runningJobs)
}

func (c *scaleSetController) wantedRunnerCount() int {
	return min(c.maxRunners, c.readyRunners+c.assignedJobs)
}

func (c *scaleSetController) startWantedRunners(
	ctx context.Context, staying []liveRunner, storageInUse map[string]bool,
) error {
	missing := c.wantedRunnerCount() - len(staying)
	if c.runners.projects.keepStorage {
		c.startSlotRunners(ctx, missing, storageInUse)
		return nil
	}
	return c.startFreshRunners(ctx, missing)
}

func (c *scaleSetController) startFreshRunners(ctx context.Context, missing int) error {
	for ; missing > 0; missing-- {
		name, project := c.runnerNames.newRunner()
		if err := c.startRunner(ctx, name, project, 0); err != nil {
			return err
		}
	}
	return nil
}

func (c *scaleSetController) startSlotRunners(ctx context.Context, missing int, storageInUse map[string]bool) {
	for slot := 1; slot <= c.maxRunners && missing > 0; slot++ {
		if storageInUse[slotstorage.Name(slot)] || c.runners.slots.waits(slot) {
			continue
		}
		if !c.storageTemplate.outcomeKnown() && !c.runners.projects.hasKeptStorage(slotstorage.Name(slot)) {
			continue
		}
		missing--
		name, project := c.runnerNames.newSlotRunner(slot)
		if err := c.startRunner(ctx, name, project, slot); err != nil && ctx.Err() == nil {
			c.runners.slots.noteStartFailed(slot, err)
		}
	}
}

func logGitHubMessage(message *scaleset.RunnerScaleSetMessage) {
	if message == nil {
		return
	}
	for _, job := range message.JobAvailableMessages {
		log.Info(
			"GitHub reported a waiting job",
			"repository", job.OwnerName+"/"+job.RepositoryName, "workflow_run", job.WorkflowRunID,
			"job", job.JobDisplayName, "labels", strings.Join(job.RequestLabels, ","),
		)
	}
	for _, job := range message.JobStartedMessages {
		log.Info(
			"GitHub reported a started job",
			"repository", job.OwnerName+"/"+job.RepositoryName, "workflow_run", job.WorkflowRunID,
			"job", job.JobDisplayName,
		)
	}
	for _, job := range message.JobCompletedMessages {
		log.Info(
			"GitHub reported a finished job",
			"repository", job.OwnerName+"/"+job.RepositoryName, "workflow_run", job.WorkflowRunID,
			"job", job.JobDisplayName, "result", job.Result,
		)
	}
	if statistics := message.Statistics; statistics != nil {
		log.Info(
			"GitHub reported its counts of jobs and runners",
			"available_jobs", statistics.TotalAvailableJobs, "acquired_jobs", statistics.TotalAcquiredJobs,
			"assigned_jobs", statistics.TotalAssignedJobs, "running_jobs", statistics.TotalRunningJobs,
			"registered_runners", statistics.TotalRegisteredRunners, "busy_runners", statistics.TotalBusyRunners,
			"idle_runners", statistics.TotalIdleRunners,
		)
	}
}

func (c *scaleSetController) startRunner(ctx context.Context, name, project string, slot int) error {
	registered := registration{Name: name, Project: project, Slot: slot, ScaleSetID: c.scaleSetID, RecordedAt: time.Now()}
	if err := c.runners.registrations.record(registered); err != nil {
		return err
	}
	jitConfig, err := c.client.GenerateJitRunnerConfig(
		ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, c.scaleSetID,
	)
	if err != nil {
		return fmt.Errorf("could not get a just-in-time configuration for a new runner: %w", err)
	}
	if jitConfig.Runner == nil {
		return fmt.Errorf("GitHub answered the just-in-time configuration of %s without its runner", name)
	}
	registered.RunnerID = jitConfig.Runner.ID
	if err := c.runners.registrations.record(registered); err != nil {
		return err
	}
	if err := c.runners.start(ctx, registered, jitConfig.EncodedJITConfig, c.storageTemplate.folder); err != nil {
		return err
	}
	log.Info("started a runner", "project", project, "registration", name)
	return nil
}
