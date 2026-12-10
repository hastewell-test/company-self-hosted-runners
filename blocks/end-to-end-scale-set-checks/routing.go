package main

import (
	"context"
	"fmt"
	"net/http"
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
	freeOnly  atomic.Bool
	assigned  atomic.Int32
	mutex     sync.Mutex
	runners   []*runner
	stopping  atomic.Bool
	keeperEnd chan struct{}
	poller    *poller
}

// capacity is what the slot set reports with each poll: always its slot count, or only its free slots.
func (s *slotSet) capacity() int {
	if !s.freeOnly.Load() {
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

func (c *checks) startSlotSet(ctx context.Context, name string, slots int, extraLabels []string) *slotSet {
	id := c.scaleSetWithLabels(ctx, name, extraLabels)
	if id == 0 {
		return nil
	}
	s := &slotSet{name: name, id: id, slots: slots, runners: make([]*runner, slots), keeperEnd: make(chan struct{})}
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
	for _, r := range s.runners {
		if r != nil && !hasExited(r) {
			say("removing idle slot runner %s: %v", r.name, c.client.RemoveRunner(ctx, int64(r.id)))
			c.waitExit(r, 15*time.Second)
		}
	}
	if s.poller != nil {
		s.poller.stop()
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

type routingPair struct {
	p           *slotSet
	ephemeralID int
	ephemeral   *poller
}

func (c *checks) startRoutingPair(ctx context.Context) *routingPair {
	pair := &routingPair{p: c.startSlotSet(ctx, "scale-set-checks-p", 2, nil)}
	if pair.p == nil || pair.p.poller == nil {
		return pair
	}
	pair.ephemeralID = c.scaleSetWithLabels(ctx, "scale-set-checks-e", nil)
	if pair.ephemeralID == 0 {
		return pair
	}
	pair.ephemeral = c.pollReporting(ctx, pair.ephemeralID, "e", func() int { return maxCapacity }, c.onDemand(ctx, pair.ephemeralID, "e"))
	return pair
}

func (pair *routingPair) ready() bool {
	return pair.p != nil && pair.p.poller != nil && pair.ephemeral != nil
}

func (c *checks) stopRoutingPair(ctx context.Context, pair *routingPair) {
	if pair.ephemeral != nil {
		pair.ephemeral.stop()
	}
	if pair.ephemeralID != 0 {
		say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, pair.ephemeralID))
	}
	c.stopSlotSet(ctx, pair.p)
}

// routingTrial makes both slots busy with slot-only jobs, then sends a job with only the shared label, and
// returns the kind of runner that ran it ("p" or "e").
func (c *checks) routingTrial(ctx context.Context, pair *routingPair, name string, queueSlotOnlyJob bool) string {
	say("TRIAL %s: p id %d, e id %d, p reports capacity %s", name, pair.p.id, pair.ephemeralID, map[bool]string{true: "free slots", false: "always 2"}[pair.p.freeOnly.Load()])
	busy := []int64{}
	for i := 1; i <= pair.p.slots; i++ {
		run := c.dispatchWith(ctx, fmt.Sprintf("%s-busy%d", name, i), 40, "", `"scale-set-checks-p"`)
		c.waitForJobStart(ctx, run, 2*time.Minute, fmt.Sprintf("%s busy job %d", name, i))
		busy = append(busy, run)
	}
	time.Sleep(5 * time.Second)
	say("%s: every slot is busy; capacity p reports now: %d", name, pair.p.capacity())
	shared := c.dispatchWith(ctx, name+"-shared", 5, "", `"`+overlapLabel+`"`)
	var slotOnly int64
	if queueSlotOnlyJob {
		slotOnly = c.dispatchWith(ctx, name+"-slot-only", 5, "", `"scale-set-checks-p"`)
	}
	c.watchJob(ctx, shared, 3*time.Minute, name+" shared-label job")
	state := c.jobStateQuiet(ctx, shared)
	kind := "?"
	if strings.HasPrefix(state.RunnerName, "checks-p") {
		kind = "p"
	} else if strings.HasPrefix(state.RunnerName, "checks-e") {
		kind = "e"
	}
	say("RESULT %s: shared-label job %s by %s (kind %s)", name, state.Conclusion, state.RunnerName, kind)
	if queueSlotOnlyJob {
		c.watchJob(ctx, slotOnly, 3*time.Minute, name+" slot-only job sent while every slot was busy")
		state := c.jobStateQuiet(ctx, slotOnly)
		say("RESULT %s: slot-only job sent while every slot was busy: status %s conclusion %s by %s", name, state.Status, state.Conclusion, state.RunnerName)
	}
	for i, run := range busy {
		c.watchJob(ctx, run, 2*time.Minute, fmt.Sprintf("%s busy job %d", name, i+1))
	}
	time.Sleep(5 * time.Second)
	return kind
}

// runRouting looks for a pair of scale sets where GitHub gives the shared-label job to the full slot set (as
// on the Linux host in run 48062932155), checks that the same pair repeats that choice, and then lets the slot set
// report only its free slots as capacity.
func (c *checks) runRouting(ctx context.Context) {
	for attempt := 1; attempt <= 5; attempt++ {
		section(fmt.Sprintf("pair %d", attempt))
		pair := c.startRoutingPair(ctx)
		if !pair.ready() {
			c.stopRoutingPair(ctx, pair)
			return
		}
		name := fmt.Sprintf("pair%d", attempt)
		if c.routingTrial(ctx, pair, name+"-first", false) != "p" {
			c.stopRoutingPair(ctx, pair)
			continue
		}
		section(fmt.Sprintf("pair %d gave the shared job to the full slot set: repeat, then free slots as capacity", attempt))
		c.routingTrial(ctx, pair, name+"-again", false)
		pair.p.freeOnly.Store(true)
		c.routingTrial(ctx, pair, name+"-free-slots", true)
		c.stopRoutingPair(ctx, pair)
		return
	}
	say("RESULT: no pair gave the shared-label job to the full slot set")
}

// runRoutingStuck checks whether a job sent while the slot set reports capacity 0 (every slot busy) is still
// given to the slot set once a slot is free, after waiting for about two minutes and about one minute
// (actions-runner-controller issue 4715 saw jobs queued at capacity 0 stay stuck after the capacity came back).
func (c *checks) runRoutingStuck(ctx context.Context) {
	section("stuck check: one slot, capacity = free slots")
	p := c.startSlotSet(ctx, "scale-set-checks-p", 1, nil)
	defer c.stopSlotSet(ctx, p)
	if p == nil || p.poller == nil {
		return
	}
	p.freeOnly.Store(true)
	for _, busySeconds := range []int{150, 75} {
		name := fmt.Sprintf("wait%d", busySeconds)
		busy := c.dispatchWith(ctx, name+"-busy", busySeconds, "", `"scale-set-checks-p"`)
		c.waitForJobStart(ctx, busy, 2*time.Minute, name+" busy job")
		time.Sleep(5 * time.Second)
		say("%s: the slot is busy; capacity p reports now: %d", name, p.capacity())
		queued := c.dispatchWith(ctx, name+"-queued", 5, "", `"scale-set-checks-p"`)
		c.watchJob(ctx, busy, 4*time.Minute, name+" busy job")
		say("%s: busy job ended", name)
		c.watchJob(ctx, queued, 4*time.Minute, name+" job sent while capacity was 0")
		state := c.jobStateQuiet(ctx, queued)
		say("RESULT %s: job sent while capacity was 0: status %s conclusion %s by %s", name, state.Status, state.Conclusion, state.RunnerName)
		if state.Status != "completed" {
			api(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/actions/runs/%d/cancel", repository, queued), nil, nil)
			say("cancelled the job that stayed queued")
			return
		}
	}
}

// runRoutingPending checks how GitHub treats a job queued while another job of the same scale set still waits
// for its runner, for three ways of reporting capacity: always 2; 2 minus assigned jobs; and 0 when every runner
// is spoken for (assigned jobs at least 2), else 2 minus busy runners. Runners start 20 s after the message, as a
// slow sandbox start does, so the second job is queued while the first still waits for its runner.
func (c *checks) runRoutingPending(ctx context.Context) {
	for _, mode := range []string{"max-minus-assigned", "busy-unless-spoken-for"} {
		section("pending check: on-demand set, capacity " + mode)
		var assigned, busy atomic.Int32
		capacity := func() int {
			switch mode {
			case "max-minus-assigned":
				return max(0, maxCapacity-int(assigned.Load()))
			case "busy-unless-spoken-for":
				if int(assigned.Load()) >= maxCapacity {
					return 0
				}
				return max(0, maxCapacity-int(busy.Load()))
			}
			return maxCapacity
		}
		id := c.scaleSetWithLabels(ctx, "scale-set-checks-e", nil)
		if id == 0 {
			return
		}
		start := c.onDemand(ctx, id, "e")
		e := c.pollReporting(ctx, id, "e", capacity, func(message *scaleset.RunnerScaleSetMessage) {
			if s := message.Statistics; s != nil {
				assigned.Store(int32(s.TotalAssignedJobs))
				busy.Store(int32(s.TotalBusyRunners))
			}
			go func() {
				time.Sleep(20 * time.Second)
				start(message)
			}()
		})
		if e == nil {
			say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, id))
			return
		}
		first := c.dispatchWith(ctx, mode+"-first", 60, "", `"scale-set-checks-e"`)
		second := c.dispatchWith(ctx, mode+"-second", 5, "", `"scale-set-checks-e"`)
		c.watchJob(ctx, second, 3*time.Minute, mode+" second job")
		c.watchJob(ctx, first, 2*time.Minute, mode+" first job")
		for _, run := range []int64{first, second} {
			var jobs struct {
				Jobs []struct {
					CreatedAt   string `json:"created_at"`
					StartedAt   string `json:"started_at"`
					CompletedAt string `json:"completed_at"`
				} `json:"jobs"`
			}
			api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs/%d/jobs", repository, run), nil, &jobs)
			if len(jobs.Jobs) > 0 {
				say("RESULT %s run %d: created %s started %s completed %s", mode, run, jobs.Jobs[0].CreatedAt, jobs.Jobs[0].StartedAt, jobs.Jobs[0].CompletedAt)
			}
		}
		e.stop()
		say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, id))
	}
}
