package main

import (
	"context"
	"time"
)

func (c *scaleSetController) endRunnersAfterTheirJobs(ctx context.Context) {
	wait := shortestWaitBeforeRetrying
	loggedStart := false
	for {
		c.mutex.Lock()
		connectErr := c.connectToRegisteredScaleSet(ctx)
		live, _, err := c.runners.lookAfter(ctx, c.registry(), c.scaleSetID)
		var removalErr error
		if err == nil && len(live) > 0 {
			if !loggedStart {
				loggedStart = true
				log.Info("stopped taking jobs, so each runner ends once it has no job", "runners", len(live))
			}
			removalErr = connectErr
			if c.client != nil {
				removalErr = c.runners.removeIdle(ctx, c.client, c.scaleSetID, live, 0)
			}
		}
		c.mutex.Unlock()
		if err == nil && len(live) == 0 {
			problems.Clear(lookingAfterRunners)
			problems.Clear(removingWaitingRunners)
			return
		}
		if err != nil {
			problems.Report(lookingAfterRunners, err)
			log.Error("could not remove the projects that have ended", "error", err)
		}
		if removalErr != nil {
			problems.Report(removingWaitingRunners, removalErr)
		}
		if err != nil || removalErr != nil {
			wait = min(2*wait, longestWaitBeforeRetrying)
		} else {
			wait = shortestWaitBeforeRetrying
		}
		time.Sleep(wait)
	}
}

func (c *scaleSetController) connectToRegisteredScaleSet(ctx context.Context) error {
	if c.client != nil {
		return nil
	}
	client, scaleSetID, err := clientOfRegisteredScaleSet(ctx, c.record)
	if err != nil {
		return err
	}
	c.client, c.scaleSetID = client, scaleSetID
	return nil
}
