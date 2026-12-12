package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

type targetSession struct {
	generation         int
	running            bool
	startedAt          time.Time
	cancel             context.CancelFunc
	retry              failureWait
	jobCountsKnown     bool
	askingForJobsWorks bool
	jobs               jobBook
}

func (c *controller) lookAfterSessions(ctx context.Context) {
	for _, t := range c.targets {
		if !c.wantsSession(t) {
			c.endSession(t)
			continue
		}
		if !t.session.askingForJobsWorks {
			c.health.noteFailures("taking jobs from GitHub for the "+t.name+" scale set", &t.session.retry.ongoingFailure)
		}
		if !t.session.running && !t.session.retry.waits() {
			c.startSession(ctx, t)
		}
	}
}

func (c *controller) wantsSession(t *target) bool {
	return !c.takesNoNewJobs && t.isWanted && t.scaleSet != nil && c.someSourceCanStartRunners(t)
}

func (c *controller) someSourceCanStartRunners(t *target) bool {
	for _, source := range t.sources {
		if source.keepsRunnerFolder && source.places > 0 {
			return true
		}
	}
	return c.runnerFolderTemplate.outcomeKnown
}

func (c *controller) startSession(ctx context.Context, t *target) {
	sessionCtx, cancel := context.WithCancel(ctx)
	t.session.generation++
	t.session.running, t.session.startedAt, t.session.cancel = true, time.Now(), cancel
	scaler := &targetScaler{controller: c, target: t.name, generation: t.session.generation}
	client, scaleSetID, maxRunners, host := t.scaleSet.client, t.scaleSet.record.ID, t.maxRunners, c.host
	c.inWorker(func() event {
		err := scaler.takeJobs(sessionCtx, client, scaleSetID, maxRunners, host)
		return sessionEnded{
			target: scaler.target, generation: scaler.generation, scaleSetID: scaleSetID,
			cancelled: sessionCtx.Err() != nil, err: err,
		}
	})
}

func (s *targetSession) noteAskingForJobsWorks() {
	s.askingForJobsWorks = true
	s.retry.forget()
}

func (c *controller) endSession(t *target) {
	if t.session.running {
		t.session.cancel()
	}
}

func (c *controller) endSessions() {
	for _, t := range c.targets {
		c.endSession(t)
	}
}

func (c *controller) stopUsingScaleSet(t *target) {
	t.scaleSet = nil
	c.endSession(t)
}

type targetScaler struct {
	controller *controller
	target     string
	generation int
	session    *scaleset.MessageSessionClient
}

func (s *targetScaler) takeJobs(ctx context.Context, client *scaleset.Client, scaleSetID, maxRunners int, host string) error {
	session, err := client.MessageSessionClient(ctx, scaleSetID, host)
	if err != nil {
		return fmt.Errorf("could not open the connection for jobs: %w", err)
	}
	defer func() {
		if err := session.Close(context.WithoutCancel(ctx)); err != nil {
			log.Error("could not close the connection for jobs", "scale_set", s.target, "error", err)
		}
	}()
	if session.Session().MessageQueueURL == "" {
		return errors.New("GitHub opened the connection for jobs without an address to ask for jobs")
	}
	jobListener, err := listener.New(session, listener.Config{ScaleSetID: scaleSetID, MaxRunners: maxRunners})
	if err != nil {
		return fmt.Errorf("could not start listening for jobs: %w", err)
	}
	s.session = session
	return jobListener.Run(ctx, s)
}

func (s *targetScaler) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	if message != nil {
		logGitHubMessage(s.target, message)
		if err := s.acquireAvailableJobs(ctx, message); err != nil {
			return err
		}
	}
	s.controller.queue(jobMessage{target: s.target, generation: s.generation, message: message})
	return nil
}

func (s *targetScaler) acquireAvailableJobs(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	if len(message.JobAvailableMessages) == 0 {
		return nil
	}
	jobRequestIDs := make([]int64, 0, len(message.JobAvailableMessages))
	for _, job := range message.JobAvailableMessages {
		jobRequestIDs = append(jobRequestIDs, job.RunnerRequestID)
	}
	if _, err := s.session.AcquireJobs(ctx, jobRequestIDs); err != nil {
		return fmt.Errorf("could not take the waiting jobs: %w", err)
	}
	return nil
}

type jobMessage struct {
	target     string
	generation int
	message    *scaleset.RunnerScaleSetMessage
}

func (e jobMessage) apply(c *controller) {
	t := c.targetNamed(e.target)
	if t == nil || !t.session.running || t.session.generation != e.generation {
		return
	}
	switch {
	case e.message == nil:
		t.session.noteAskingForJobsWorks()
		return
	case e.message.MessageID != listener.InitialMessageID:
		t.session.noteAskingForJobsWorks()
	default:
		t.session.jobCountsKnown = true
		t.session.jobs = newJobBook()
		log.Info(
			"started listening for jobs",
			"scale_set", t.settings.Name, "labels", strings.Join(t.settings.Labels, ","), "max_runners", t.maxRunners,
		)
	}
	t.session.jobs.note(e.message)
	if t.scaleSet != nil {
		c.noteJobsOfRunners(t.scaleSet, e.message)
	}
}

type sessionEnded struct {
	target     string
	generation int
	scaleSetID int
	cancelled  bool
	err        error
}

func (e sessionEnded) apply(c *controller) {
	t := c.targetNamed(e.target)
	if t == nil || t.session.generation != e.generation {
		return
	}
	session := &t.session
	session.cancel()
	session.running, session.jobCountsKnown, session.askingForJobsWorks, session.jobs = false, false, false, newJobBook()
	if e.cancelled {
		return
	}
	if time.Since(session.startedAt) > longestWaitBeforeRetrying {
		session.retry.resetBackoff()
	}
	session.retry.noteFailure(e.err)
	log.Error(
		"could not take jobs from GitHub, so the controller tries again after a wait",
		"scale_set", t.name, "error", e.err, "wait", session.retry.retry.wait.String(),
	)
	if scaleSetIsGoneFromGitHub(e.err, e.scaleSetID) {
		log.Warn("GitHub does not know the scale set any more, so the controller looks it up again", "scale_set", t.name)
		c.stopUsingScaleSet(t)
	}
}

func logGitHubMessage(target string, message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobAvailableMessages {
		log.Info(
			"GitHub reported a waiting job",
			"scale_set", target, "repository", job.OwnerName+"/"+job.RepositoryName,
			"workflow_run", job.WorkflowRunID, "job", job.JobDisplayName, "labels", strings.Join(job.RequestLabels, ","),
		)
	}
	for _, job := range message.JobStartedMessages {
		log.Info(
			"GitHub reported a started job",
			"scale_set", target, "repository", job.OwnerName+"/"+job.RepositoryName,
			"workflow_run", job.WorkflowRunID, "job", job.JobDisplayName, "runner", job.RunnerName,
		)
	}
	for _, job := range message.JobCompletedMessages {
		log.Info(
			"GitHub reported a finished job",
			"scale_set", target, "repository", job.OwnerName+"/"+job.RepositoryName,
			"workflow_run", job.WorkflowRunID, "job", job.JobDisplayName, "result", job.Result,
		)
	}
	if statistics := message.Statistics; statistics != nil {
		log.Info(
			"GitHub reported its counts of jobs and runners",
			"scale_set", target,
			"available_jobs", statistics.TotalAvailableJobs, "acquired_jobs", statistics.TotalAcquiredJobs,
			"assigned_jobs", statistics.TotalAssignedJobs, "running_jobs", statistics.TotalRunningJobs,
			"registered_runners", statistics.TotalRegisteredRunners, "busy_runners", statistics.TotalBusyRunners,
			"idle_runners", statistics.TotalIdleRunners,
		)
	}
}
