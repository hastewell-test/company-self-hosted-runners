package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/actions/scaleset"
)

// Routing checks (step C4 of the scale set move): a scale set with fixed runner slots (like the persisted
// runners) and an on-demand scale set (like the ephemeral runners) share a label. Every slot is busy with a job
// only the slot set matches; then a job with only the shared label comes. Which scale set does GitHub give it to,
// and does the capacity the slot set reports change that?

type slotSet struct {
	name      string
	id        int
	slots     int
	freeOnly  bool
	assigned  atomic.Int32
	mutex     sync.Mutex
	runners   []*runner
	stopping  atomic.Bool
	keeperEnd chan struct{}
	poller    *poller
}

// capacity is what the slot set reports with each poll: always its slot count, or only its free slots.
func (s *slotSet) capacity() int {
	if !s.freeOnly {
		return s.slots
	}
	return max(0, s.slots-int(s.assigned.Load()))
}

func (c *checks) pollReporting(ctx context.Context, scaleSetID int, kind string, capacity func() int, onMessage func(*scaleset.RunnerScaleSetMessage)) *poller {
	host, _ := os.Hostname()
	session, err := c.client.MessageSessionClient(ctx, scaleSetID, host+"-"+kind)
	if err != nil {
		say("could not open the session of %s: %v", kind, err)
		return nil
	}
	pollCtx, stop := context.WithCancel(ctx)
	p := &poller{done: make(chan struct{})}
	p.stop = func() { stop(); <-p.done; say("closed the session of %s: %v", kind, session.Close(ctx)) }
	if s := session.Session().Statistics; s != nil {
		onMessage(&scaleset.RunnerScaleSetMessage{MessageID: -1, Statistics: s})
	}
	go func() {
		defer close(p.done)
		lastID := 0
		for pollCtx.Err() == nil {
			reported := capacity()
			message, err := session.GetMessage(pollCtx, lastID, reported)
			if pollCtx.Err() != nil {
				return
			}
			if err != nil {
				say("%s: poll error: %v", kind, err)
				time.Sleep(2 * time.Second)
				continue
			}
			if message == nil {
				continue
			}
			lastID = message.MessageID
			for _, job := range message.JobAvailableMessages {
				say("%s: MESSAGE JobAvailable run=%d (capacity sent %d)", kind, job.WorkflowRunID, reported)
			}
			for _, job := range message.JobAssignedMessages {
				say("%s: MESSAGE JobAssigned run=%d (capacity sent %d)", kind, job.WorkflowRunID, reported)
			}
			for _, job := range message.JobStartedMessages {
				say("%s: MESSAGE JobStarted run=%d runner=%s", kind, job.WorkflowRunID, job.RunnerName)
			}
			for _, job := range message.JobCompletedMessages {
				say("%s: MESSAGE JobCompleted run=%d runner=%s", kind, job.WorkflowRunID, job.RunnerName)
			}
			if s := message.Statistics; s != nil {
				say("%s: STATS assigned=%d running=%d registered=%d busy=%d idle=%d (capacity sent %d)",
					kind, s.TotalAssignedJobs, s.TotalRunningJobs, s.TotalRegisteredRunners, s.TotalBusyRunners, s.TotalIdleRunners, reported)
			}
			if len(message.JobAvailableMessages) > 0 {
				ids := []int64{}
				for _, job := range message.JobAvailableMessages {
					ids = append(ids, job.RunnerRequestID)
				}
				_, err := session.AcquireJobs(pollCtx, ids)
				say("%s: acquired %v: error=%v", kind, ids, err)
			}
			onMessage(message)
			session.DeleteMessage(pollCtx, message.MessageID)
		}
	}()
	return p
}

func (c *checks) startSlotSet(ctx context.Context, name string, slots int, freeOnly bool, extraLabels []string) *slotSet {
	id := c.scaleSetWithLabels(ctx, name, extraLabels)
	if id == 0 {
		return nil
	}
	s := &slotSet{name: name, id: id, slots: slots, freeOnly: freeOnly, runners: make([]*runner, slots), keeperEnd: make(chan struct{})}
	s.poller = c.pollReporting(ctx, id, "p", s.capacity, func(message *scaleset.RunnerScaleSetMessage) {
		if message.Statistics != nil {
			s.assigned.Store(int32(message.Statistics.TotalAssignedJobs))
		}
	})
	if s.poller == nil {
		return s
	}
	for slot := range slots {
		s.runners[slot] = c.runnerFor(ctx, id, fmt.Sprintf("p-slot-%d", slot+1), "checks-p")
	}
	go func() {
		defer close(s.keeperEnd)
		for !s.stopping.Load() {
			for slot := range slots {
				s.mutex.Lock()
				r := s.runners[slot]
				s.mutex.Unlock()
				if r != nil && !hasExited(r) {
					continue
				}
				if s.stopping.Load() {
					return
				}
				started := c.runnerFor(ctx, id, fmt.Sprintf("p-slot-%d", slot+1), "checks-p")
				s.mutex.Lock()
				s.runners[slot] = started
				s.mutex.Unlock()
				say("p: slot %d restarted", slot+1)
			}
			time.Sleep(2 * time.Second)
		}
	}()
	return s
}

func hasExited(r *runner) bool {
	select {
	case <-r.exited:
		return true
	default:
		return false
	}
}

func (c *checks) stopSlotSet(ctx context.Context, s *slotSet) {
	if s == nil {
		return
	}
	s.stopping.Store(true)
	<-s.keeperEnd
	if s.poller != nil {
		s.poller.stop()
	}
	for _, r := range s.runners {
		if r != nil && !hasExited(r) {
			say("removing idle slot runner %s: %v", r.name, c.client.RemoveRunner(ctx, int64(r.id)))
			c.waitExit(r, time.Minute)
		}
	}
	say("removed scale set %s: %v", s.name, c.client.DeleteRunnerScaleSet(ctx, s.id))
}

func (c *checks) scaleSetWithLabels(ctx context.Context, name string, extraLabels []string) int {
	group, _ := c.client.GetRunnerGroupByName(ctx, runnerGroup)
	if existing, err := c.client.GetRunnerScaleSet(ctx, group.ID, name); err == nil && existing != nil {
		c.client.DeleteRunnerScaleSet(ctx, existing.ID)
	}
	labels := []scaleset.Label{}
	for _, label := range append(extraLabels, name, overlapLabel) {
		labels = append(labels, scaleset.Label{Name: label})
	}
	created, err := c.client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{Name: name, RunnerGroupID: group.ID, Labels: labels})
	if err != nil {
		say("could not register %s: %v", name, err)
		return 0
	}
	names := []string{}
	for _, label := range created.Labels {
		names = append(names, label.Name)
	}
	say("registered scale set %s (id %d) with labels [%s]", name, created.ID, strings.Join(names, " "))
	return created.ID
}

type routingCase struct {
	title                 string
	slots                 int
	freeOnly              bool
	extraLabels           []string
	busyRunsOn            string
	queueSlotJobWhileFull bool
}

// runRoutingCase returns the runner kind ("p" or "e") that ran the shared-label job.
func (c *checks) runRoutingCase(ctx context.Context, rc routingCase) string {
	section(rc.title)
	p := c.startSlotSet(ctx, "scale-set-checks-p", rc.slots, rc.freeOnly, rc.extraLabels)
	defer c.stopSlotSet(ctx, p)
	if p == nil || p.poller == nil {
		return ""
	}
	ephemeralID := c.scaleSetWithLabels(ctx, "scale-set-checks-e", nil)
	if ephemeralID == 0 {
		return ""
	}
	defer func() { say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, ephemeralID)) }()
	ephemeral := c.pollReporting(ctx, ephemeralID, "e", func() int { return maxCapacity }, c.onDemand(ctx, ephemeralID, "e"))
	if ephemeral == nil {
		return ""
	}
	defer ephemeral.stop()

	busy := []int64{}
	for i := 1; i <= rc.slots; i++ {
		run := c.dispatchWith(ctx, fmt.Sprintf("busy%d", i), 75, "", rc.busyRunsOn)
		c.waitForJobStart(ctx, run, 2*time.Minute, fmt.Sprintf("busy job %d", i))
		busy = append(busy, run)
	}
	time.Sleep(5 * time.Second)
	say("every slot is busy; capacity p reports now: %d", p.capacity())
	shared := c.dispatchWith(ctx, "shared", 5, "", `"`+overlapLabel+`"`)
	var slotOnly int64
	if rc.queueSlotJobWhileFull {
		slotOnly = c.dispatchWith(ctx, "slot-only", 5, "", `"scale-set-checks-p"`)
	}
	c.watchJob(ctx, shared, 3*time.Minute, "shared-label job")
	state := c.jobStateQuiet(ctx, shared)
	kind := "?"
	if strings.HasPrefix(state.RunnerName, "checks-p") {
		kind = "p"
	} else if strings.HasPrefix(state.RunnerName, "checks-e") {
		kind = "e"
	}
	say("RESULT %s: shared-label job %s by %s (kind %s)", rc.title, state.Conclusion, state.RunnerName, kind)
	if rc.queueSlotJobWhileFull {
		c.watchJob(ctx, slotOnly, 3*time.Minute, "slot-only job queued while every slot was busy")
		state := c.jobStateQuiet(ctx, slotOnly)
		say("RESULT %s: slot-only job queued while full: status %s conclusion %s by %s", rc.title, state.Status, state.Conclusion, state.RunnerName)
	}
	for i, run := range busy {
		c.watchJob(ctx, run, 2*time.Minute, fmt.Sprintf("busy job %d", i+1))
	}
	return kind
}

func (c *checks) runRouting(ctx context.Context) {
	busyOnSlots := `"scale-set-checks-p"`
	kind := c.runRoutingCase(ctx, routingCase{
		title: "R1: two slots, capacity always 2, both busy with slot-only jobs", slots: 2, busyRunsOn: busyOnSlots,
	})
	if kind == "e" {
		c.runRoutingCase(ctx, routingCase{
			title: "R1x: as R1 with the default labels self-hosted, Linux, X64 on the slot set", slots: 2, busyRunsOn: busyOnSlots,
			extraLabels: []string{"self-hosted", "Linux", "X64"},
		})
		return
	}
	c.runRoutingCase(ctx, routingCase{
		title: "R3: two slots, capacity = free slots (0 when both busy)", slots: 2, freeOnly: true, busyRunsOn: busyOnSlots,
		queueSlotJobWhileFull: true,
	})
	c.runRoutingCase(ctx, routingCase{
		title: "R2: one slot, capacity always 2, busy with a slot-only job (run 7 O4 had a shared-label busy job)", slots: 1,
		busyRunsOn: busyOnSlots,
	})
}
