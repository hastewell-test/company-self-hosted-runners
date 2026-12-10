package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/actions/scaleset"
)

// Cross-set slot check (step C6 of the scale set move): one slot folder serves runners of two scale sets with
// disjoint labels in turn, as a persisted slot that the any-kind scale set borrows and gives back. A ready runner of
// set p is removed while idle, a runner of set q starts in the same folder and runs a job, then set p again; at the
// end a ready runner of set p is killed (sudden stop) and set q takes the folder over.

const crossSetSlot = "cross-set-slot"

func (c *checks) runCrossSetSlot(ctx context.Context) {
	ids := map[string]int{}
	for _, kind := range []string{"p", "q"} {
		id := c.scaleSetWithOnlyItsOwnLabel(ctx, "scale-set-checks-"+kind)
		if id == 0 {
			return
		}
		ids[kind] = id
		defer func() { say("removed scale set %s: %v", kind, c.client.DeleteRunnerScaleSet(ctx, id)) }()
		session := c.poll(ctx, id, kind, func(*scaleset.RunnerScaleSetMessage) {})
		if session == nil {
			return
		}
		defer session.stop()
	}
	os.RemoveAll(filepath.Join(slotsDir, crossSetSlot))

	start := func(kind string) *runner {
		name := randomName("checks-" + kind)
		config, err := c.client.GenerateJitRunnerConfig(
			ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, ids[kind],
		)
		if err != nil {
			say("could not configure %s: %v", name, err)
			return nil
		}
		return c.startRunnerWithConfig(ctx, crossSetSlot, name, config)
	}
	runJob := func(kind, step, expectMarker string) {
		r := start(kind)
		if r == nil {
			return
		}
		run := c.dispatchWith(ctx, step, 5, expectMarker, `"scale-set-checks-`+kind+`"`)
		c.watchJob(ctx, run, 3*time.Minute, "job "+step+" of set "+kind)
		state := c.jobStateQuiet(ctx, run)
		say("RESULT %s: %s by %s (set %s, expects marker %q)", step, state.Conclusion, state.RunnerName, kind, expectMarker)
		c.waitExit(r, time.Minute)
		c.listSlot(crossSetSlot)
	}

	section("X1: a job of set p in the slot folder")
	runJob("p", "X1", "")

	section("X2: a ready runner of set p is removed while idle, as when the any-kind set borrows the slot")
	if ready := start("p"); ready != nil {
		time.Sleep(10 * time.Second)
		say("RESULT X2: remove the idle runner of set p: error=%v", c.client.RemoveRunner(ctx, int64(ready.id)))
		c.waitExit(ready, time.Minute)
		c.listSlot(crossSetSlot)
	}

	section("X3: a runner of set q in the same folder runs a job and finds what set p's job left")
	runJob("q", "X3", "X1")

	section("X4: a runner of set p in the same folder again, after set q's job")
	runJob("p", "X4", "X3")

	section("X5: a ready runner of set p is killed (sudden stop) and removed; set q takes the folder over")
	if ready := start("p"); ready != nil {
		time.Sleep(10 * time.Second)
		freeze(ready, syscall.SIGKILL)
		<-ready.exited
		say("RESULT X5a: remove the killed idle runner of set p: error=%v", c.client.RemoveRunner(ctx, int64(ready.id)))
		c.listSlot(crossSetSlot)
	}
	runJob("q", "X5", "X4")
}

func (c *checks) scaleSetWithOnlyItsOwnLabel(ctx context.Context, name string) int {
	group, _ := c.client.GetRunnerGroupByName(ctx, runnerGroup)
	if existing, err := c.client.GetRunnerScaleSet(ctx, group.ID, name); err == nil && existing != nil {
		c.client.DeleteRunnerScaleSet(ctx, existing.ID)
	}
	created, err := c.client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name: name, RunnerGroupID: group.ID, Labels: []scaleset.Label{{Name: name}},
	})
	if err != nil {
		say("could not register %s: %v", name, err)
		return 0
	}
	say("registered scale set %s (id %d) with only its own label", name, created.ID)
	return created.ID
}
