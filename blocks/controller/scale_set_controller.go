package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

type scaleSetController struct {
	client          *scaleset.Client
	session         listener.Client
	scaleSetID      int
	maxRunners      int
	projects        runnerProjects
	storageTemplate string
	runnerNames     runnerNamer
	runnerRemoval   runnerRemoval
	assignedJobs    int
	mutex           sync.Mutex
}

func (c *scaleSetController) takeJobsUntilDisconnected(
	ctx context.Context, app githubapp.App, record scaleSetRecord, wanted scaleSetSettings, host string,
) error {
	if err := removeScaleSetRegisteredOtherwise(ctx, app, record, wanted); err != nil {
		return err
	}
	client, err := scaleSetClient(ctx, app, wanted.URL)
	if err != nil {
		return err
	}
	scaleSet, err := reconcileScaleSet(ctx, client, record, wanted)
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
	c.client, c.session, c.scaleSetID = client, session, scaleSet.ID
	c.mutex.Unlock()
	problems.Clear(takingJobs)
	log.Info(
		"started listening for jobs",
		"scale_set", scaleSet.Name, "labels", wanted.Labels, "max_runners", c.maxRunners,
	)
	return jobListener.Run(ctx, c)
}

func (c *scaleSetController) removeEndedProjectsEvery(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mutex.Lock()
			running, err := c.projects.removeEnded(ctx)
			if err == nil && c.client != nil {
				err = c.startWantedRunners(ctx, c.runnerRemoval.staying(running))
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

func (c *scaleSetController) stopRunnersAfterTheirJobs(ctx context.Context) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	running, err := c.projects.removeEnded(ctx)
	if err == nil && c.client != nil {
		c.runnerRemoval.removeIdle(ctx, c.client, c.scaleSetID, c.runnerRemoval.staying(running), 0)
	}
	stopRunnersAfterTheirJobs(ctx, c.projects)
}

func (c *scaleSetController) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	logGitHubMessage(message)
	if err := c.acquireAvailableJobs(ctx, message); err != nil {
		return err
	}
	running, err := c.projects.removeEnded(ctx)
	if err != nil {
		return err
	}
	if message != nil {
		c.runnerRemoval.noteJobs(message)
		if message.Statistics != nil {
			c.assignedJobs = message.Statistics.TotalAssignedJobs
		}
	}
	staying := c.runnerRemoval.staying(running)
	c.runnerRemoval.removeIdle(ctx, c.client, c.scaleSetID, staying, c.wantedRunnerCount())
	return c.startWantedRunners(ctx, c.runnerRemoval.staying(running))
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

func (c *scaleSetController) wantedRunnerCount() int {
	return min(c.maxRunners, c.assignedJobs)
}

func (c *scaleSetController) startWantedRunners(ctx context.Context, staying []string) error {
	for running := len(staying); running < c.wantedRunnerCount(); running++ {
		if err := c.startRunner(ctx); err != nil {
			return err
		}
	}
	return nil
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

func (c *scaleSetController) startRunner(ctx context.Context) error {
	name := c.runnerNames.newName()
	jitConfig, err := c.client.GenerateJitRunnerConfig(
		ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, c.scaleSetID,
	)
	if err != nil {
		return fmt.Errorf("could not get a just-in-time configuration for a new runner: %w", err)
	}
	storage, err := makeRunnerStorage(ctx, c.projects.storageFolder(name), c.storageTemplate, name)
	if err != nil {
		return err
	}
	if err := c.projects.start(
		ctx, name, "JITCONFIG="+jitConfig.EncodedJITConfig, "STORAGE_FOLDER="+storage,
	); err != nil {
		return err
	}
	log.Info("started a runner", "project", name)
	return nil
}
