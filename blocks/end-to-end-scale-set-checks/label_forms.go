package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/actions/scaleset"
)

// Label forms check (step C6b of the scale set move): a scale set whose only label holds a dot, as the per-kind
// labels "<login>.persisted" and "<login>.ephemeral" do, and whether a scale set's name also matches runs-on when
// the scale set has labels of its own.

const (
	labelFormsName  = "scale-set-checks-name"
	labelFormsLabel = "checks-login.persisted"
)

func (c *checks) runLabelForms(ctx context.Context) {
	group, _ := c.client.GetRunnerGroupByName(ctx, runnerGroup)
	if existing, err := c.client.GetRunnerScaleSet(ctx, group.ID, labelFormsName); err == nil && existing != nil {
		c.client.DeleteRunnerScaleSet(ctx, existing.ID)
	}
	created, err := c.client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name: labelFormsName, RunnerGroupID: group.ID, Labels: []scaleset.Label{{Name: labelFormsLabel}},
	})
	if err != nil {
		say("RESULT D0: registering a scale set with the label %q was refused: %v", labelFormsLabel, err)
		return
	}
	defer func() {
		say("removed scale set %s: %v", labelFormsName, c.client.DeleteRunnerScaleSet(ctx, created.ID))
	}()
	registered, err := c.client.GetRunnerScaleSetByID(ctx, created.ID)
	if err != nil {
		say("could not read the scale set back: %v", err)
		return
	}
	var names []string
	for _, label := range registered.Labels {
		names = append(names, label.Type+":"+label.Name)
	}
	say("RESULT D0: registered %s (id %d); GitHub lists its labels as [%s]", labelFormsName, created.ID, strings.Join(names, " "))
	session := c.poll(ctx, created.ID, "label-forms", func(*scaleset.RunnerScaleSetMessage) {})
	if session == nil {
		return
	}
	defer session.stop()

	section("D1: a job asking for the dotted label")
	c.labelFormsJob(ctx, created.ID, "D1", `["`+labelFormsLabel+`"]`)

	section("D2: a job asking only for the scale set's name, which is not one of its labels")
	c.labelFormsJob(ctx, created.ID, "D2", `["`+labelFormsName+`"]`)
}

func (c *checks) labelFormsJob(ctx context.Context, scaleSetID int, step, runsOn string) {
	name := randomName("checks-" + strings.ToLower(step))
	config, err := c.client.GenerateJitRunnerConfig(
		ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, scaleSetID,
	)
	if err != nil {
		say("could not configure %s: %v", name, err)
		return
	}
	r := c.startRunnerWithConfig(ctx, "label-forms", name, config)
	if r == nil {
		return
	}
	run := c.dispatchWith(ctx, step, 5, "", runsOn)
	c.watchJob(ctx, run, 2*time.Minute, "job "+step)
	state := c.jobStateQuiet(ctx, run)
	say("RESULT %s: runs-on %s: status=%s conclusion=%s runner=%s", step, runsOn, state.Status, state.Conclusion, state.RunnerName)
	if state.Status != "completed" {
		api(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/actions/runs/%d/cancel", repository, run), nil, nil)
		say("cancelled job %s", step)
		say("removed the idle runner %s: %v", name, c.client.RemoveRunner(ctx, int64(r.id)))
	}
	c.waitExit(r, time.Minute)
}
