package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

const (
	orgURL        = "https://github.com/hastewell-test"
	scaleSetName  = "scale-set-checks"
	runnerGroup   = "member-hosted"
	probeWorkflow = "end-to-end-scale-set-probe.yml"
	maxCapacity   = 2
)

var (
	started      = time.Now()
	programDir   = "/tmp/runner-program"
	slotsDir     = "/tmp/slots"
	logsDir      = "/tmp/runner-logs"
	repository   = os.Getenv("GITHUB_REPOSITORY")
	githubToken  = os.Getenv("GH_TOKEN")
	probeRef     = os.Getenv("PROBE_REF")
	quietLog     = slog.New(slog.NewTextHandler(io.Discard, nil))
	registration = 0
)

func say(format string, args ...any) {
	fmt.Printf("%s +%5.1fs  %s\n", time.Now().UTC().Format("15:04:05.000"), time.Since(started).Seconds(), fmt.Sprintf(format, args...))
}

func section(title string) {
	fmt.Printf("\n===== %s =====\n", title)
	say("start of %s", title)
}

var app githubapp.App

type checks struct {
	client      *scaleset.Client
	scaleSetID  int
	session     *scaleset.MessageSessionClient
	pollStop    context.CancelFunc
	pollDone    chan struct{}
	onAvailable func(ctx context.Context, jobs []*scaleset.JobAvailable)
	mutex       sync.Mutex
}

type runner struct {
	name    string
	slot    string
	id      int
	command *exec.Cmd
	exited  chan struct{}
	logFile string
}

func main() {
	ctx := context.Background()
	c := &checks{}
	if err := c.setUp(ctx); err != nil {
		say("SET-UP FAILED: %v", err)
		os.Exit(1)
	}
	defer c.tearDown(ctx)
	if os.Getenv("CHECKS") == "recovery" {
		c.runRecovery(ctx)
		return
	}
	if os.Getenv("CHECKS") == "label-forms" {
		c.runLabelForms(ctx)
		return
	}
	if os.Getenv("CHECKS") == "cross-set-slot" {
		c.runCrossSetSlot(ctx)
		return
	}
	if os.Getenv("CHECKS") == "overlap" {
		c.runOverlap(ctx)
		return
	}
	if os.Getenv("CHECKS") == "overlap-order" {
		c.runOverlapOrder(ctx)
		return
	}
	if os.Getenv("CHECKS") == "routing-pending" {
		c.runRoutingPending(ctx)
		return
	}
	if os.Getenv("CHECKS") == "routing-stuck" {
		c.runRoutingStuck(ctx)
		return
	}
	if os.Getenv("CHECKS") == "routing" {
		c.runRouting(ctx)
		return
	}
	if os.Getenv("CHECKS") == "labels" {
		c.runLabels(ctx)
		return
	}
	c.run(ctx)
}

func (c *checks) setUp(ctx context.Context) error {
	var err error
	app, err = githubapp.FromSettings(quietLog)
	if err != nil {
		return err
	}
	installationID, err := app.InstallationID(ctx, orgURL)
	if err != nil {
		return err
	}
	client, err := scaleset.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: orgURL,
		InstallationID:  installationID,
		SystemInfo:      scaleset.SystemInfo{System: "scale-set-checks", Version: "1"},
	}, scaleset.JWTProviderFunc(app.JWT))
	if err != nil {
		return err
	}
	c.client = client
	group, err := client.GetRunnerGroupByName(ctx, runnerGroup)
	if err != nil {
		return fmt.Errorf("runner group: %w", err)
	}
	if existing, err := client.GetRunnerScaleSet(ctx, group.ID, scaleSetName); err == nil && existing != nil {
		say("removing a scale set %s left from an earlier run (id %d)", scaleSetName, existing.ID)
		if err := client.DeleteRunnerScaleSet(ctx, existing.ID); err != nil {
			return err
		}
	}
	scaleSet, err := client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name: scaleSetName, RunnerGroupID: group.ID, Labels: []scaleset.Label{{Name: scaleSetName}},
	})
	if err != nil {
		return fmt.Errorf("create scale set: %w", err)
	}
	c.scaleSetID = scaleSet.ID
	say("registered scale set %s id %d in group %s", scaleSetName, scaleSet.ID, runnerGroup)
	return nil
}

func (c *checks) tearDown(ctx context.Context) {
	section("tear down")
	c.closeSession(ctx)
	if err := c.client.DeleteRunnerScaleSet(ctx, c.scaleSetID); err != nil {
		say("could not remove the scale set: %v", err)
	} else {
		say("removed the scale set")
	}
}

func (c *checks) run(ctx context.Context) {
	// Normal operation: the message session is open and waiting jobs are acquired, as the controller does.
	c.openSession(ctx, true)

	// Step 1: one job on a slot; when GitHub frees the name after a normal end.
	section("step 1: one job, name after a normal end (point c)")
	r := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r == nil {
		return
	}
	runA := c.dispatch(ctx, "A", 5, "")
	c.watchJob(ctx, runA, 2*time.Minute, "job A")
	c.waitExit(r, time.Minute)
	c.measureRemoval(ctx, "checks-slot-1", "after its one job ended normally (no removal by us)")
	c.listSlot("slot-1")

	// Step 2: the same slot folder with a new registration keeps what the earlier job left.
	section("step 2: slot state kept across registrations (point b)")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	runB := c.dispatch(ctx, "B", 5, "A")
	c.watchJob(ctx, runB, 2*time.Minute, "job B (expects marker A from the earlier registration)")
	c.waitExit(r, time.Minute)

	// Step 3: planned stop with a busy runner: session closed, removal refused, the job finishes.
	section("step 3: drain with a busy runner (point d)")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	runC := c.dispatch(ctx, "C", 45, "B")
	c.waitForJobStart(ctx, runC, 2*time.Minute, "job C")
	c.closeSession(ctx)
	err := c.client.RemoveRunner(ctx, int64(r.id))
	say("RESULT 3a: remove busy runner %s: error=%v jobStillRunning=%v", r.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.watchJob(ctx, runC, 2*time.Minute, "job C after the refused removal")
	c.waitExit(r, time.Minute)

	// Step 4: an idle runner with the session closed for a minute: does it still get a new job?
	section("step 4: idle runner after the session closed (point d)")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	say("session closed since step 3; waiting 60 s more")
	time.Sleep(60 * time.Second)
	runD := c.dispatch(ctx, "D", 5, "")
	c.watchJob(ctx, runD, 60*time.Second, "job D, idle runner online, session closed")
	err = c.client.RemoveRunner(ctx, int64(r.id))
	say("RESULT 4a: remove the idle (or used) runner %s: error=%v jobStillRunning=%v", r.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.waitExit(r, time.Minute)
	c.jobState(ctx, runD, "job D after the runner was removed")
	c.openSession(ctx, true)
	if state := c.jobStateQuiet(ctx, runD); state.Status != "completed" {
		if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r != nil {
			c.watchJob(ctx, runD, 2*time.Minute, "job D after the session opened and a runner started again")
			c.waitExit(r, time.Minute)
		}
	}

	// Step 5: the job goes to a runner that is frozen (cannot take it), and the runner is removed then.
	section("step 5: job given to an idle runner that is removed before it takes it (point a, frozen before the job)")
	r2 := c.startRunner(ctx, "slot-2", "checks-slot-2")
	if r2 == nil {
		return
	}
	freeze(r2, syscall.SIGSTOP)
	say("froze runner %s", r2.name)
	runE := c.dispatch(ctx, "E", 5, "")
	c.watchJob(ctx, runE, 30*time.Second, "job E while its only runner is frozen")
	err = c.client.RemoveRunner(ctx, int64(r2.id))
	say("RESULT 5a: remove frozen idle runner %s: error=%v jobStillRunning=%v", r2.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.watchJob(ctx, runE, 2*time.Minute, "job E after its runner was removed")
	freeze(r2, syscall.SIGCONT)
	say("let runner %s go on", r2.name)
	c.waitExit(r2, 45*time.Second)
	say("RESULT 5b: the removed runner's log shows a job: %v", logHas(r2.logFile, "Running job"))
	c.watchJob(ctx, runE, 20*time.Second, "job E after the removed runner went on")
	if state := c.jobStateQuiet(ctx, runE); state.Status != "completed" {
		if r = c.startRunner(ctx, "slot-2", "checks-slot-2"); r != nil {
			c.watchJob(ctx, runE, 3*time.Minute, "job E on a new runner")
			c.waitExit(r, time.Minute)
		}
	}

	// Step 6: the runner has just received the job message (before it takes the job) and is removed then.
	section("step 6: job message received, runner removed before it takes the job (point a, at receipt)")
	if r2 = c.startRunner(ctx, "slot-2", "checks-slot-2"); r2 == nil {
		return
	}
	runF := c.dispatch(ctx, "F", 5, "")
	diag := newestDiag("slot-2")
	deadline := time.Now().Add(2 * time.Minute)
	for !logHas(diag, "' received.") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	freeze(r2, syscall.SIGSTOP)
	say("froze runner %s at the job message (seen: %v)", r2.name, logHas(diag, "' received."))
	tail(diag, 4)
	err = c.client.RemoveRunner(ctx, int64(r2.id))
	say("RESULT 6a: remove runner %s holding the job message: error=%v jobStillRunning=%v", r2.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.watchJob(ctx, runF, 90*time.Second, "job F after its runner was removed at receipt")
	freeze(r2, syscall.SIGCONT)
	c.waitExit(r2, 45*time.Second)
	say("RESULT 6b: the removed runner's log shows a job: %v", logHas(r2.logFile, "Running job"))
	tail(diag, 25)
	if state := c.jobStateQuiet(ctx, runF); state.Status != "completed" {
		if r = c.startRunner(ctx, "slot-2", "checks-slot-2"); r != nil {
			c.watchJob(ctx, runF, 3*time.Minute, "job F on a new runner")
			c.waitExit(r, time.Minute)
		}
	}
	c.jobState(ctx, runF, "job F at the end")
	c.listSlot("slot-1")
	c.listSlot("slot-2")
}

func (c *checks) runLabels(ctx context.Context) {
	c.openSession(ctx, true)
	section("labels: what GitHub lists for a scale set runner, and whether self-hosted reaches it")
	r := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r == nil {
		return
	}
	token, err := app.AccessToken(ctx, orgURL)
	if err != nil {
		say("could not get an access token: %v", err)
		return
	}
	defer githubapp.RevokeAccessToken(ctx, token)
	var answer struct {
		Runners []struct {
			Name   string `json:"name"`
			Labels []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"labels"`
		} `json:"runners"`
	}
	status, err := githubapp.CallAPI(ctx, http.MethodGet, "/orgs/hastewell-test/actions/runners?name=checks-slot-1", token, &answer)
	say("RESULT L1: GitHub lists the runner (status %d, error %v): %+v", status, err, answer.Runners)
	run := c.dispatchWith(ctx, "L", 5, "", `["self-hosted","scale-set-checks"]`)
	c.watchJob(ctx, run, 75*time.Second, "job L with runs-on [self-hosted, scale-set-checks]")
	if state := c.jobStateQuiet(ctx, run); state.Status != "completed" {
		api(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/actions/runs/%d/cancel", repository, run), nil, nil)
		say("cancelled job L")
	}
	err = c.client.RemoveRunner(ctx, int64(r.id))
	say("removed the runner (error %v)", err)
	c.waitExit(r, time.Minute)
}

func randomName(prefix string) string {
	return fmt.Sprintf("%s-%x", prefix, time.Now().UnixNano()&0xffffff)
}

func (c *checks) config(ctx context.Context, name string) *scaleset.RunnerScaleSetJitRunnerConfig {
	config, err := c.client.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, c.scaleSetID)
	if err != nil {
		say("could not get a configuration for %s: %v", name, err)
		return nil
	}
	return config
}

func (c *checks) removeUntilDone(ctx context.Context, what string, ids map[string]int, runs map[string]int64, limit time.Duration) {
	begin := time.Now()
	last := map[string]string{}
	for time.Since(begin) < limit && len(ids) > 0 {
		for name, id := range ids {
			err := c.client.RemoveRunner(ctx, int64(id))
			result := "removed"
			if errors.Is(err, scaleset.JobStillRunningError) {
				result = "refused: job still running"
			} else if err != nil {
				result = "error: " + err.Error()
			}
			if result != last[name] {
				say("RESULT %s: remove %s (id %d) at +%.0fs: %s", what, name, id, time.Since(begin).Seconds(), result)
				last[name] = result
			}
			if result == "removed" || strings.Contains(result, "404") {
				reference, err := c.client.GetRunnerByName(ctx, name)
				say("RESULT %s: after removal GitHub lists %s: %v (err %v)", what, name, reference, err)
				delete(ids, name)
			}
		}
		for job, run := range runs {
			state := c.jobStateQuiet(ctx, run)
			key := "job " + job
			text := state.Status + "/" + state.Conclusion + "/" + state.RunnerName
			if text != last[key] {
				say("STATE %s job %s at +%.0fs: %s", what, job, time.Since(begin).Seconds(), text)
				last[key] = text
			}
		}
		time.Sleep(15 * time.Second)
	}
}

func (c *checks) runRecovery(ctx context.Context) {
	c.openSession(ctx, true)

	section("R1: killed runners, one with a started job and one with a job handed over but not taken")
	n1 := randomName("checks-slot-1")
	r1 := c.startRunnerWithConfig(ctx, "slot-1", n1, c.config(ctx, n1))
	if r1 == nil {
		return
	}
	run1 := c.dispatch(ctx, "K1", 120, "")
	c.waitForJobStart(ctx, run1, 2*time.Minute, "job K1")
	n2 := randomName("checks-slot-2")
	r2 := c.startRunnerWithConfig(ctx, "slot-2", n2, c.config(ctx, n2))
	if r2 == nil {
		return
	}
	freeze(r2, syscall.SIGSTOP)
	run2 := c.dispatch(ctx, "K2", 5, "")
	time.Sleep(20 * time.Second)
	c.jobState(ctx, run2, "job K2 handed to the frozen runner")
	freeze(r1, syscall.SIGKILL)
	freeze(r2, syscall.SIGCONT)
	freeze(r2, syscall.SIGKILL)
	<-r1.exited
	<-r2.exited
	say("killed %s (job K1 running) and %s (job K2 handed over)", n1, n2)
	n3 := randomName("checks-slot-3")
	r3 := c.startRunnerWithConfig(ctx, "slot-3", n3, c.config(ctx, n3))
	say("started a spare runner %s to take a job GitHub gives up", n3)
	c.removeUntilDone(ctx, "R1", map[string]int{n1: r1.id, n2: r2.id}, map[string]int64{"K1": run1, "K2": run2}, 6*time.Minute)
	c.jobState(ctx, run1, "job K1 at the end")
	c.jobState(ctx, run2, "job K2 at the end")
	if r3 != nil {
		select {
		case <-r3.exited:
		default:
			say("spare runner log shows a job: %v; removing it: %v", logHas(r3.logFile, "Running job"), c.client.RemoveRunner(ctx, int64(r3.id)))
		}
		c.waitExit(r3, time.Minute)
	}

	section("R2: killed idle runner, then a new registration in the folder it left")
	n4 := randomName("checks-slot-4")
	r4 := c.startRunnerWithConfig(ctx, "slot-4", n4, c.config(ctx, n4))
	if r4 == nil {
		return
	}
	freeze(r4, syscall.SIGKILL)
	<-r4.exited
	left, _ := exec.Command("sh", "-c", "ls -A "+filepath.Join(slotsDir, "slot-4")+" | grep '^\\.'").CombinedOutput()
	say("RESULT R2a: files the killed runner left: %s", strings.Fields(string(left)))
	c.removeUntilDone(ctx, "R2b", map[string]int{n4: r4.id}, nil, time.Minute)
	n5 := randomName("checks-slot-4")
	r5 := c.startRunnerWithConfig(ctx, "slot-4", n5, c.config(ctx, n5))
	say("RESULT R2c: new registration in the left folder listens: %v", r5 != nil)
	if r5 != nil {
		tail(r5.logFile, 6)
		run5 := c.dispatch(ctx, "K5", 5, "")
		c.watchJob(ctx, run5, 2*time.Minute, "job K5 in the left folder")
		c.waitExit(r5, time.Minute)
	}

	section("R3: registration removed before the runner program starts")
	n6 := randomName("checks-slot-5")
	config6 := c.config(ctx, n6)
	if config6 != nil {
		say("RESULT R3a: remove before start: %v", c.client.RemoveRunner(ctx, int64(config6.Runner.ID)))
		folder := filepath.Join(slotsDir, "slot-5")
		os.MkdirAll(folder, 0o755)
		exec.Command("cp", "--archive", programDir+"/.", folder+"/").Run()
		command := exec.Command("./run.sh")
		command.Dir = folder
		command.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", "ACTIONS_RUNNER_INPUT_JITCONFIG=" + config6.EncodedJITConfig}
		output, _ := command.CombinedOutput()
		say("RESULT R3b: program ended: %v", command.ProcessState)
		fmt.Println(string(output))
	}

	section("R4: runner program self-update in a kept slot")
	if version, err := os.ReadFile("/tmp/runner-program-old/version"); err == nil {
		n7 := randomName("checks-slot-6")
		r7 := c.startRunnerFrom(ctx, "slot-6", n7, c.config(ctx, n7), "/tmp/runner-program-old")
		say("started %s with the older program %s", n7, strings.TrimSpace(string(version)))
		if r7 != nil {
			run7 := c.dispatch(ctx, "K7", 5, "")
			c.watchJob(ctx, run7, 4*time.Minute, "job K7 on the older program")
			c.waitExit(r7, 2*time.Minute)
			tail(r7.logFile, 20)
			installed, _ := exec.Command("sh", "-c", "cd "+filepath.Join(slotsDir, "slot-6")+" && ls -d bin* externals* 2>&1; ./config.sh --version 2>&1 | tail -1").CombinedOutput()
			say("RESULT R4: slot-6 after the job: %s", installed)
		}
	}

	section("R5: a scale set with the label self-hosted")
	group, _ := c.client.GetRunnerGroupByName(ctx, runnerGroup)
	other, err := c.client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name: scaleSetName + "-two", RunnerGroupID: group.ID,
		Labels: []scaleset.Label{{Name: scaleSetName + "-two"}, {Name: "self-hosted"}, {Name: "Linux"}},
	})
	if err != nil {
		say("RESULT R5a: scale set with self-hosted refused: %v", err)
		return
	}
	labels := []string{}
	for _, label := range other.Labels {
		labels = append(labels, label.Name)
	}
	say("RESULT R5a: scale set with self-hosted registered, labels %v", labels)
	defer func() { say("removed the second scale set: %v", c.client.DeleteRunnerScaleSet(ctx, other.ID)) }()
	c.closeSession(ctx)
	first := c.scaleSetID
	c.scaleSetID = other.ID
	c.openSession(ctx, true)
	n8 := randomName("checks-two")
	r8 := c.startRunnerWithConfig(ctx, "slot-7", n8, c.config(ctx, n8))
	if r8 != nil {
		run8 := c.dispatchWith(ctx, "K8", 5, "", `["self-hosted","Linux","scale-set-checks-two"]`)
		c.watchJob(ctx, run8, 90*time.Second, "job K8 with runs-on [self-hosted, Linux, scale-set-checks-two]")
		if state := c.jobStateQuiet(ctx, run8); state.Status != "completed" {
			api(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/actions/runs/%d/cancel", repository, run8), nil, nil)
			say("cancelled job K8")
			say("removing %s: %v", n8, c.client.RemoveRunner(ctx, int64(r8.id)))
		}
		c.waitExit(r8, time.Minute)
	}
	c.closeSession(ctx)
	c.scaleSetID = first
}

const overlapLabel = "checks-overlap"

type poller struct {
	stop func()
	done chan struct{}
}

func (c *checks) poll(ctx context.Context, scaleSetID int, kind string, onMessage func(*scaleset.RunnerScaleSetMessage)) *poller {
	host, _ := os.Hostname()
	session, err := c.client.MessageSessionClient(ctx, scaleSetID, host+"-"+kind)
	if err != nil {
		say("could not open the session of %s: %v", kind, err)
		return nil
	}
	pollCtx, stop := context.WithCancel(ctx)
	p := &poller{done: make(chan struct{})}
	p.stop = func() { stop(); <-p.done; say("closed the session of %s: %v", kind, session.Close(ctx)) }
	go func() {
		defer close(p.done)
		lastID := 0
		for pollCtx.Err() == nil {
			message, err := session.GetMessage(pollCtx, lastID, maxCapacity)
			if pollCtx.Err() != nil {
				return
			}
			if err != nil || message == nil {
				continue
			}
			lastID = message.MessageID
			for _, job := range message.JobAssignedMessages {
				say("%s: MESSAGE JobAssigned run=%d", kind, job.WorkflowRunID)
			}
			if len(message.JobAvailableMessages) > 0 {
				ids := []int64{}
				for _, job := range message.JobAvailableMessages {
					ids = append(ids, job.RunnerRequestID)
				}
				session.AcquireJobs(pollCtx, ids)
				say("%s: acquired %v", kind, ids)
			}
			onMessage(message)
			session.DeleteMessage(pollCtx, message.MessageID)
		}
	}()
	return p
}

func (c *checks) scaleSetFor(ctx context.Context, name string) int {
	group, _ := c.client.GetRunnerGroupByName(ctx, runnerGroup)
	if existing, err := c.client.GetRunnerScaleSet(ctx, group.ID, name); err == nil && existing != nil {
		c.client.DeleteRunnerScaleSet(ctx, existing.ID)
	}
	created, err := c.client.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name: name, RunnerGroupID: group.ID, Labels: []scaleset.Label{{Name: name}, {Name: overlapLabel}},
	})
	if err != nil {
		say("could not register %s: %v", name, err)
		return 0
	}
	say("registered scale set %s (id %d) with labels [%s %s]", name, created.ID, name, overlapLabel)
	return created.ID
}

func (c *checks) runnerFor(ctx context.Context, scaleSetID int, slot, prefix string) *runner {
	name := randomName(prefix)
	config, err := c.client.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, scaleSetID)
	if err != nil {
		say("could not configure %s: %v", name, err)
		return nil
	}
	os.RemoveAll(filepath.Join(slotsDir, slot))
	return c.startRunnerWithConfig(ctx, slot, name, config)
}

// onDemand starts a runner of the scale set whenever GitHub reports more assigned jobs than runners, as the ephemeral controller does.
func (c *checks) onDemand(ctx context.Context, scaleSetID int, kind string) func(*scaleset.RunnerScaleSetMessage) {
	var mutex sync.Mutex
	var running []*runner
	count := 0
	return func(message *scaleset.RunnerScaleSetMessage) {
		mutex.Lock()
		defer mutex.Unlock()
		alive := running[:0]
		for _, r := range running {
			select {
			case <-r.exited:
			default:
				alive = append(alive, r)
			}
		}
		running = alive
		if message.Statistics == nil {
			return
		}
		for len(running) < min(maxCapacity, message.Statistics.TotalAssignedJobs) {
			count++
			r := c.runnerFor(ctx, scaleSetID, fmt.Sprintf("%s-%d", kind, count), "checks-"+kind)
			if r == nil {
				return
			}
			say("%s: started %s for an assigned job", kind, r.name)
			running = append(running, r)
		}
	}
}

func (c *checks) jobsInTurn(ctx context.Context, step string, count int, beforeEach func()) {
	for i := 1; i <= count; i++ {
		if beforeEach != nil {
			beforeEach()
		}
		run := c.dispatchWith(ctx, fmt.Sprintf("%s%d", step, i), 5, "", `"`+overlapLabel+`"`)
		c.watchJob(ctx, run, 2*time.Minute, fmt.Sprintf("job %s%d runs-on %s", step, i, overlapLabel))
		state := c.jobStateQuiet(ctx, run)
		say("RESULT %s%d: %s by %s", step, i, state.Conclusion, state.RunnerName)
		time.Sleep(5 * time.Second)
	}
}

func (c *checks) runOverlap(ctx context.Context) {
	ephemeralID := c.scaleSetFor(ctx, "scale-set-checks-e")
	if ephemeralID == 0 {
		return
	}
	defer func() { say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, ephemeralID)) }()
	ephemeral := c.poll(ctx, ephemeralID, "e", c.onDemand(ctx, ephemeralID, "e"))
	if ephemeral == nil {
		return
	}
	defer ephemeral.stop()

	section("O1 (today's shape): a classic registered runner with the label, beside an on-demand scale set with the same label")
	token, err := app.AccessToken(ctx, orgURL)
	if err != nil {
		say("no access token: %v", err)
		return
	}
	var registration struct{ Token string }
	status, err := githubapp.CallAPI(ctx, http.MethodPost, "/orgs/hastewell-test/actions/runners/registration-token", token, &registration)
	say("registration token: status %d error %v", status, err)
	folder := filepath.Join(slotsDir, "classic")
	os.MkdirAll(folder, 0o755)
	exec.Command("cp", "--archive", programDir+"/.", folder+"/").Run()
	configure := exec.Command("./config.sh", "--unattended", "--url", orgURL, "--token", registration.Token,
		"--name", "checks-classic", "--labels", overlapLabel, "--runnergroup", runnerGroup, "--work", "_work", "--replace")
	configure.Dir = folder
	configure.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8"}
	output, err := configure.CombinedOutput()
	say("classic runner configured: %v %s", err, strings.TrimSpace(string(output[max(0, len(output)-200):])))
	logFile := filepath.Join(logsDir, "classic.log")
	logOutput, _ := os.Create(logFile)
	classic := exec.Command("./run.sh")
	classic.Dir, classic.Env, classic.Stdout, classic.Stderr = folder, configure.Env, logOutput, logOutput
	classic.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	classic.Start()
	for i := 0; i < 60 && !logHas(logFile, "Listening for Jobs"); i++ {
		time.Sleep(time.Second)
	}
	say("classic runner listens: %v", logHas(logFile, "Listening for Jobs"))
	c.jobsInTurn(ctx, "T", 4, nil)
	syscall.Kill(-classic.Process.Pid, syscall.SIGINT)
	classic.Wait()
	var runners struct {
		Runners []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"runners"`
	}
	githubapp.CallAPI(ctx, http.MethodGet, "/orgs/hastewell-test/actions/runners?per_page=100", token, &runners)
	for _, r := range runners.Runners {
		if r.Name == "checks-classic" {
			status, err := githubapp.CallAPI(ctx, http.MethodDelete, fmt.Sprintf("/orgs/hastewell-test/actions/runners/%d", r.ID), token, nil)
			say("removed the classic runner: status %d error %v", status, err)
		}
	}
	githubapp.RevokeAccessToken(ctx, token)

	section("O2 (new shape): a scale set with one ready runner, beside the on-demand scale set, same label")
	persistedID := c.scaleSetFor(ctx, "scale-set-checks-p")
	if persistedID == 0 {
		return
	}
	defer func() { say("removed scale set p: %v", c.client.DeleteRunnerScaleSet(ctx, persistedID)) }()
	persisted := c.poll(ctx, persistedID, "p", func(*scaleset.RunnerScaleSetMessage) {})
	if persisted == nil {
		return
	}
	defer persisted.stop()
	var ready *runner
	keepReady := func() {
		if ready != nil {
			select {
			case <-ready.exited:
				ready = nil
			default:
				return
			}
		}
		ready = c.runnerFor(ctx, persistedID, "p-slot", "checks-p")
	}
	c.jobsInTurn(ctx, "N", 4, keepReady)
	if ready != nil {
		select {
		case <-ready.exited:
		default:
			say("removing the ready runner: %v", c.client.RemoveRunner(ctx, int64(ready.id)))
			c.waitExit(ready, time.Minute)
		}
	}
}

// runOverlapOrder separates the two causes run 6 could not tell apart: the scale set with a ready runner is
// registered first and the on-demand one second (run 6 had the reverse order), and then the ready runner is busy.
func (c *checks) runOverlapOrder(ctx context.Context) {
	persistedID := c.scaleSetFor(ctx, "scale-set-checks-p")
	if persistedID == 0 {
		return
	}
	defer func() { say("removed scale set p: %v", c.client.DeleteRunnerScaleSet(ctx, persistedID)) }()
	persisted := c.poll(ctx, persistedID, "p", func(*scaleset.RunnerScaleSetMessage) {})
	if persisted == nil {
		return
	}
	defer persisted.stop()
	ephemeralID := c.scaleSetFor(ctx, "scale-set-checks-e")
	if ephemeralID == 0 {
		return
	}
	defer func() { say("removed scale set e: %v", c.client.DeleteRunnerScaleSet(ctx, ephemeralID)) }()
	ephemeral := c.poll(ctx, ephemeralID, "e", c.onDemand(ctx, ephemeralID, "e"))
	if ephemeral == nil {
		return
	}
	defer ephemeral.stop()

	var ready *runner
	keepReady := func() {
		if ready != nil {
			select {
			case <-ready.exited:
				ready = nil
			default:
				return
			}
		}
		ready = c.runnerFor(ctx, persistedID, "p-slot", "checks-p")
	}
	section("O3: the scale set with a ready runner is the older one; jobs in turn")
	c.jobsInTurn(ctx, "R", 3, keepReady)

	section("O4: the ready runner is busy with a long job; a second job comes")
	keepReady()
	long := c.dispatchWith(ctx, "B1", 90, "", `"`+overlapLabel+`"`)
	for i := 0; i < 24 && c.jobStateQuiet(ctx, long).Status != "in_progress"; i++ {
		time.Sleep(5 * time.Second)
	}
	say("STATE B1: %+v", c.jobStateQuiet(ctx, long))
	second := c.dispatchWith(ctx, "B2", 5, "", `"`+overlapLabel+`"`)
	c.watchJob(ctx, second, 3*time.Minute, "job B2 runs-on "+overlapLabel)
	say("RESULT B2: %+v", c.jobStateQuiet(ctx, second))
	c.watchJob(ctx, long, 2*time.Minute, "job B1 runs-on "+overlapLabel)
	say("RESULT B1: %+v", c.jobStateQuiet(ctx, long))
	if ready != nil {
		select {
		case <-ready.exited:
		default:
			say("removing the ready runner: %v", c.client.RemoveRunner(ctx, int64(ready.id)))
			c.waitExit(ready, time.Minute)
		}
	}
}

func newestDiag(slot string) string {
	files, _ := filepath.Glob(filepath.Join(slotsDir, slot, "_diag", "Runner_*.log"))
	if len(files) == 0 {
		return ""
	}
	return files[len(files)-1]
}

func notify(channel chan struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}

// ---- runners ----

func (c *checks) retryConfigForName(ctx context.Context, name, when string) *scaleset.RunnerScaleSetJitRunnerConfig {
	begin := time.Now()
	for attempt := 1; ; attempt++ {
		config, err := c.client.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: "_work"}, c.scaleSetID)
		if err == nil {
			say("RESULT: configuration for name %s %s worked after %.1fs (attempt %d)", name, when, time.Since(begin).Seconds(), attempt)
			return config
		}
		if attempt == 1 {
			say("configuration for name %s %s refused at first: %v", name, when, err)
		}
		if time.Since(begin) > 3*time.Minute {
			say("RESULT: configuration for name %s %s still refused after 3 minutes: %v", name, when, err)
			return nil
		}
		time.Sleep(2 * time.Second)
	}
}

func (c *checks) measureRemoval(ctx context.Context, name, when string) {
	begin := time.Now()
	for {
		reference, err := c.client.GetRunnerByName(ctx, name)
		if err == nil && reference == nil {
			say("RESULT: GitHub no longer lists runner %s %s, %.1fs after the runner program ended", name, when, time.Since(begin).Seconds())
			return
		}
		if time.Since(begin) > 3*time.Minute {
			say("RESULT: GitHub still lists runner %s %s after 3 minutes (err=%v)", name, when, err)
			return
		}
		time.Sleep(time.Second)
	}
}

func (c *checks) startRunner(ctx context.Context, slot, name string) *runner {
	config := c.retryConfigForName(ctx, name, "for a new registration")
	if config == nil {
		return nil
	}
	return c.startRunnerWithConfig(ctx, slot, name, config)
}

func (c *checks) startRunnerWithConfig(ctx context.Context, slot, name string, config *scaleset.RunnerScaleSetJitRunnerConfig) *runner {
	return c.startRunnerFrom(ctx, slot, name, config, programDir)
}

func (c *checks) startRunnerFrom(ctx context.Context, slot, name string, config *scaleset.RunnerScaleSetJitRunnerConfig, programDir string) *runner {
	if config == nil {
		return nil
	}
	folder := filepath.Join(slotsDir, slot)
	if _, err := os.Stat(filepath.Join(folder, "run.sh")); err != nil {
		if err := exec.Command("cp", "--archive", programDir+"/.", folder+"/").Run(); err != nil {
			os.MkdirAll(folder, 0o755)
			if err := exec.Command("cp", "--archive", programDir+"/.", folder+"/").Run(); err != nil {
				say("could not copy the runner program: %v", err)
				return nil
			}
		}
	}
	registration++
	logFile := filepath.Join(logsDir, fmt.Sprintf("%02d-%s.log", registration, name))
	output, _ := os.Create(logFile)
	command := exec.Command("./run.sh")
	command.Dir = folder
	command.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8",
		"ACTIONS_RUNNER_INPUT_JITCONFIG=" + config.EncodedJITConfig,
	}
	command.Stdout, command.Stderr = output, output
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		say("could not start the runner program: %v", err)
		return nil
	}
	r := &runner{name: name, slot: slot, id: config.Runner.ID, command: command, exited: make(chan struct{}), logFile: logFile}
	go func() { command.Wait(); output.Close(); close(r.exited) }()
	deadline := time.Now().Add(2 * time.Minute)
	for !logHas(logFile, "Listening for Jobs") {
		select {
		case <-r.exited:
			say("runner %s ended before it listened for jobs", name)
			tail(logFile, 20)
			return nil
		case <-time.After(time.Second):
		}
		if time.Now().After(deadline) {
			say("runner %s did not listen for jobs within 2 minutes", name)
			tail(logFile, 20)
			return nil
		}
	}
	say("runner %s (id %d) listens for jobs in %s", name, r.id, folder)
	return r
}

func (c *checks) waitExit(r *runner, limit time.Duration) {
	if r == nil {
		return
	}
	select {
	case <-r.exited:
		say("runner %s (id %d) program ended: %v", r.name, r.id, r.command.ProcessState)
	case <-time.After(limit):
		say("runner %s (id %d) program still runs after %s; stopping it and removing its registration", r.name, r.id, limit)
		freeze(r, syscall.SIGKILL)
		<-r.exited
		say("removing the killed runner's registration: error=%v", c.client.RemoveRunner(context.Background(), int64(r.id)))
	}
	tail(r.logFile, 6)
}

func freeze(r *runner, signal syscall.Signal) {
	syscall.Kill(-r.command.Process.Pid, signal)
}

func logHas(file, text string) bool {
	data, _ := os.ReadFile(file)
	return bytes.Contains(data, []byte(text))
}

func tail(file string, lines int) {
	data, _ := os.ReadFile(file)
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	for _, line := range all {
		fmt.Printf("      | %s\n", line)
	}
}

func (c *checks) listSlot(slot string) {
	folder := filepath.Join(slotsDir, slot)
	output, _ := exec.Command("sh", "-c", "cd "+folder+" && ls -A && echo '-- _diag:' && ls _diag | sed 's/_[0-9-]*\\.log$//' | sort | uniq -c && echo '-- _work:' && find _work -maxdepth 3 | sort && du -sh . _diag _work").CombinedOutput()
	say("slot %s holds:\n%s", slot, output)
}

// ---- message session ----

func (c *checks) openSession(ctx context.Context, acquire bool) {
	host, _ := os.Hostname()
	session, err := c.client.MessageSessionClient(ctx, c.scaleSetID, host)
	if err != nil {
		say("could not open the message session: %v", err)
		return
	}
	c.session = session
	pollCtx, stop := context.WithCancel(ctx)
	c.pollStop, c.pollDone = stop, make(chan struct{})
	say("opened the message session")
	go func() {
		defer close(c.pollDone)
		lastID := 0
		for pollCtx.Err() == nil {
			message, err := session.GetMessage(pollCtx, lastID, maxCapacity)
			if pollCtx.Err() != nil {
				return
			}
			if err != nil {
				say("poll error: %v", err)
				time.Sleep(2 * time.Second)
				continue
			}
			if message == nil {
				continue
			}
			lastID = message.MessageID
			describe(message)
			if len(message.JobAvailableMessages) > 0 && acquire {
				ids := []int64{}
				for _, job := range message.JobAvailableMessages {
					ids = append(ids, job.RunnerRequestID)
				}
				acquired, err := session.AcquireJobs(pollCtx, ids)
				say("acquired jobs %v -> %v error=%v", ids, acquired, err)
				if handler := c.onAvailable; handler != nil {
					handler(ctx, message.JobAvailableMessages)
				}
			}
			if err := session.DeleteMessage(pollCtx, message.MessageID); err != nil && pollCtx.Err() == nil {
				say("could not delete message %d: %v", message.MessageID, err)
			}
		}
	}()
}

func (c *checks) closeSession(ctx context.Context) {
	if c.session == nil {
		return
	}
	c.pollStop()
	<-c.pollDone
	err := c.session.Close(ctx)
	say("closed the message session (error=%v)", err)
	c.session = nil
}

func describe(message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobAvailableMessages {
		say("MESSAGE JobAvailable request=%d run=%d", job.RunnerRequestID, job.WorkflowRunID)
	}
	for _, job := range message.JobAssignedMessages {
		say("MESSAGE JobAssigned request=%d run=%d", job.RunnerRequestID, job.WorkflowRunID)
	}
	for _, job := range message.JobStartedMessages {
		say("MESSAGE JobStarted request=%d run=%d runner=%s", job.RunnerRequestID, job.WorkflowRunID, job.RunnerName)
	}
	for _, job := range message.JobCompletedMessages {
		say("MESSAGE JobCompleted request=%d run=%d runner=%s result=%s", job.RunnerRequestID, job.WorkflowRunID, job.RunnerName, job.Result)
	}
	if s := message.Statistics; s != nil {
		say("STATS available=%d acquired=%d assigned=%d running=%d registered=%d busy=%d idle=%d",
			s.TotalAvailableJobs, s.TotalAcquiredJobs, s.TotalAssignedJobs, s.TotalRunningJobs,
			s.TotalRegisteredRunners, s.TotalBusyRunners, s.TotalIdleRunners)
	}
}

// ---- probe jobs ----

type jobState struct {
	Status, Conclusion, RunnerName string
}

func (c *checks) dispatch(ctx context.Context, step string, seconds int, expectMarker string) int64 {
	return c.dispatchWith(ctx, step, seconds, expectMarker, `"scale-set-checks"`)
}

func (c *checks) dispatchWith(ctx context.Context, step string, seconds int, expectMarker, runsOn string) int64 {
	body, _ := json.Marshal(map[string]any{"ref": probeRef, "inputs": map[string]string{
		"step": step, "seconds": fmt.Sprint(seconds), "expect-marker": expectMarker,
		"checks-run": os.Getenv("GITHUB_RUN_ID"), "runs-on": runsOn,
	}})
	status, _ := api(ctx, http.MethodPost, "/repos/"+repository+"/actions/workflows/"+probeWorkflow+"/dispatches", body, nil)
	say("dispatched probe job %s (%d s, expects marker %q): status %d", step, seconds, expectMarker, status)
	title := "Scale set probe " + step + " " + os.Getenv("GITHUB_RUN_ID")
	for i := 0; i < 30; i++ {
		var runs struct {
			WorkflowRuns []struct {
				ID           int64  `json:"id"`
				DisplayTitle string `json:"display_title"`
			} `json:"workflow_runs"`
		}
		api(ctx, http.MethodGet, "/repos/"+repository+"/actions/workflows/"+probeWorkflow+"/runs?per_page=20", nil, &runs)
		for _, run := range runs.WorkflowRuns {
			if run.DisplayTitle == title {
				say("probe job %s is run %d", step, run.ID)
				return run.ID
			}
		}
		time.Sleep(2 * time.Second)
	}
	say("could not find the run of probe job %s", step)
	return 0
}

func (c *checks) jobState(ctx context.Context, runID int64, what string) jobState {
	var jobs struct {
		Jobs []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			RunnerName string `json:"runner_name"`
		} `json:"jobs"`
	}
	api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs/%d/jobs", repository, runID), nil, &jobs)
	state := jobState{Status: "unknown"}
	if len(jobs.Jobs) > 0 {
		state = jobState{jobs.Jobs[0].Status, jobs.Jobs[0].Conclusion, jobs.Jobs[0].RunnerName}
	}
	say("STATE %s (run %d): status=%s conclusion=%s runner=%s", what, runID, state.Status, state.Conclusion, state.RunnerName)
	return state
}

func (c *checks) watchJob(ctx context.Context, runID int64, limit time.Duration, what string) {
	last := jobState{}
	end := time.Now().Add(limit)
	for time.Now().Before(end) {
		state := c.jobStateQuiet(ctx, runID)
		if state != last {
			say("STATE %s (run %d): status=%s conclusion=%s runner=%s", what, runID, state.Status, state.Conclusion, state.RunnerName)
			last = state
		}
		if state.Status == "completed" {
			return
		}
		time.Sleep(5 * time.Second)
	}
	say("STATE %s (run %d) at the end of %s: status=%s conclusion=%s runner=%s", what, runID, limit, last.Status, last.Conclusion, last.RunnerName)
}

func (c *checks) jobStateQuiet(ctx context.Context, runID int64) jobState {
	var jobs struct {
		Jobs []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			RunnerName string `json:"runner_name"`
		} `json:"jobs"`
	}
	api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs/%d/jobs", repository, runID), nil, &jobs)
	if len(jobs.Jobs) == 0 {
		return jobState{Status: "no job yet"}
	}
	return jobState{jobs.Jobs[0].Status, jobs.Jobs[0].Conclusion, jobs.Jobs[0].RunnerName}
}

func (c *checks) waitForJobStart(ctx context.Context, runID int64, limit time.Duration, what string) {
	end := time.Now().Add(limit)
	for time.Now().Before(end) {
		if state := c.jobStateQuiet(ctx, runID); state.Status == "in_progress" || state.Status == "completed" {
			c.jobState(ctx, runID, what+" started")
			return
		}
		time.Sleep(2 * time.Second)
	}
	c.jobState(ctx, runID, what+" did not start in time")
}

func (c *checks) waitForJobEnd(ctx context.Context, runID int64, limit time.Duration, what string) {
	c.watchJob(ctx, runID, limit, what)
}

func api(ctx context.Context, method, path string, body []byte, answer any) (int, error) {
	request, _ := http.NewRequestWithContext(ctx, method, "https://api.github.com"+path, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+githubToken)
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		say("API %s %s failed: %v", method, path, err)
		return 0, err
	}
	defer response.Body.Close()
	if answer != nil {
		json.NewDecoder(bufio.NewReader(response.Body)).Decode(answer)
	} else {
		io.Copy(io.Discard, response.Body)
	}
	return response.StatusCode, nil
}
