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

type checks struct {
	client     *scaleset.Client
	scaleSetID int
	session    *scaleset.MessageSessionClient
	pollStop   context.CancelFunc
	pollDone   chan struct{}
	onAvailable func(ctx context.Context, jobs []*scaleset.JobAvailable)
	mutex      sync.Mutex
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
	c.run(ctx)
}

func (c *checks) setUp(ctx context.Context) error {
	app, err := githubapp.FromSettings(quietLog)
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
	// Step 1: a second configuration for a name that is still registered.
	section("step 1: name still registered (point c)")
	r1 := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r1 == nil {
		return
	}
	_, err := c.client.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: r1.name, WorkFolder: "_work"}, c.scaleSetID)
	say("RESULT 1: second configuration for still-registered name %s: error=%v runnerExists=%v conflict=%v",
		r1.name, err, errors.Is(err, scaleset.RunnerExistsError), errors.Is(err, scaleset.ConflictError))

	// Step 2: planned stop with an idle runner: session closed, then a job is queued.
	section("step 2: drain with an idle runner (point d)")
	c.openSession(ctx, true)
	time.Sleep(10 * time.Second)
	c.closeSession(ctx)
	runA := c.dispatch(ctx, "A", 5, "")
	c.watchJob(ctx, runA, 75*time.Second, "job A while the session is closed and an idle runner is online")
	say("RESULT 2a: runner %s log shows a job: %v", r1.name, logHas(r1.logFile, "Running job"))
	err = c.client.RemoveRunner(ctx, int64(r1.id))
	say("RESULT 2b: remove idle runner %s: error=%v jobStillRunning=%v", r1.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.waitExit(r1, 90*time.Second)
	c.jobState(ctx, runA, "job A after the idle runner was removed")
	config := c.retryConfigForName(ctx, "checks-slot-1", "after the idle runner was removed (point c)")

	// Step 3: the host comes back: same slot folder, same name, the queued job runs.
	section("step 3: start again, queued job runs on the same slot (points b, d)")
	c.openSession(ctx, true)
	r1b := c.startRunnerWithConfig(ctx, "slot-1", "checks-slot-1", config)
	if r1b == nil {
		return
	}
	c.waitForJobEnd(ctx, runA, 4*time.Minute, "job A after the start")
	c.waitExit(r1b, 2*time.Minute)
	c.measureRemoval(ctx, "checks-slot-1", "after its one job ended (point c)")
	c.listSlot("slot-1")

	// Step 4: drain with a busy runner, on the same slot folder with a third registration.
	section("step 4: drain with a busy runner; slot state kept across registrations (points b, d)")
	r1c := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r1c == nil {
		return
	}
	runB := c.dispatch(ctx, "B", 60, "A")
	c.waitForJobStart(ctx, runB, 3*time.Minute, "job B")
	c.closeSession(ctx)
	err = c.client.RemoveRunner(ctx, int64(r1c.id))
	say("RESULT 4a: remove busy runner %s: error=%v jobStillRunning=%v", r1c.name, err, errors.Is(err, scaleset.JobStillRunningError))
	runC := c.dispatch(ctx, "C", 5, "")
	c.waitForJobEnd(ctx, runB, 3*time.Minute, "job B (busy during the drain; expects marker A from the earlier registration)")
	c.waitExit(r1c, 2*time.Minute)
	c.jobState(ctx, runC, "job C queued during the drain")
	c.measureRemoval(ctx, "checks-slot-1", "after its job ended during the drain")
	c.listSlot("slot-1")

	// Step 5: a job is given to an idle runner that cannot take it, and the runner is removed then.
	section("step 5: job given to an idle runner at the moment it is removed (point a, frozen runner)")
	r2 := c.startRunner(ctx, "slot-2", "checks-slot-2")
	if r2 == nil {
		return
	}
	freeze(r2, syscall.SIGSTOP)
	say("froze runner %s, so it cannot take a job", r2.name)
	assigned := make(chan struct{}, 1)
	c.onAvailable = func(ctx context.Context, jobs []*scaleset.JobAvailable) { notify(assigned) }
	c.openSession(ctx, true)
	select {
	case <-assigned:
	case <-time.After(3 * time.Minute):
		say("no job became available within 3 minutes")
	}
	c.onAvailable = nil
	time.Sleep(15 * time.Second)
	c.jobState(ctx, runC, "job C after it was acquired, runner frozen")
	err = c.client.RemoveRunner(ctx, int64(r2.id))
	say("RESULT 5a: remove frozen idle runner %s with job C acquired: error=%v jobStillRunning=%v", r2.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.watchJob(ctx, runC, 4*time.Minute, "job C after its runner was removed")
	freeze(r2, syscall.SIGCONT)
	say("let runner %s go on", r2.name)
	select {
	case <-r2.exited:
		say("RESULT 5b: frozen runner ended after it went on, exit %v", r2.command.ProcessState)
	case <-time.After(45 * time.Second):
		say("RESULT 5b: frozen runner still runs 45 s after it went on; log shows job: %v; stopping it", logHas(r2.logFile, "Running job"))
		freeze(r2, syscall.SIGKILL)
	}
	tail(r2.logFile, 15)
	r3 := c.startRunner(ctx, "slot-2", "checks-slot-2")
	if r3 != nil {
		c.waitForJobEnd(ctx, runC, 4*time.Minute, "job C on a new runner")
		c.waitExit(r3, 2*time.Minute)
	}

	// Step 6: the same moment without freezing: remove the runner right after taking the job.
	section("step 6: remove an idle runner right after the job is taken (point a, race)")
	r4 := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r4 == nil {
		return
	}
	removed := make(chan struct{}, 1)
	c.closeSession(ctx)
	c.onAvailable = func(ctx context.Context, jobs []*scaleset.JobAvailable) {
		err := c.client.RemoveRunner(ctx, int64(r4.id))
		say("RESULT 6a: remove idle runner %s right after acquire: error=%v jobStillRunning=%v", r4.name, err, errors.Is(err, scaleset.JobStillRunningError))
		notify(removed)
	}
	c.openSession(ctx, true)
	runD := c.dispatch(ctx, "D", 5, "")
	select {
	case <-removed:
	case <-time.After(3 * time.Minute):
		say("job D never became available")
	}
	c.onAvailable = nil
	c.watchJob(ctx, runD, 3*time.Minute, "job D after its runner was removed right after acquire")
	c.waitExit(r4, 30*time.Second)
	say("runner %s log shows a job: %v", r4.name, logHas(r4.logFile, "Running job"))
	if state := c.jobState(ctx, runD, "job D"); state.Status != "completed" {
		r5 := c.startRunner(ctx, "slot-2", "checks-slot-2")
		if r5 != nil {
			c.waitForJobEnd(ctx, runD, 4*time.Minute, "job D on a new runner")
			c.waitExit(r5, 2*time.Minute)
		}
	}
	c.listSlot("slot-1")
	c.listSlot("slot-2")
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
	select {
	case <-r.exited:
		say("runner %s (id %d) program ended: %v", r.name, r.id, r.command.ProcessState)
	case <-time.After(limit):
		say("runner %s (id %d) program still runs after %s; stopping it", r.name, r.id, limit)
		freeze(r, syscall.SIGKILL)
		<-r.exited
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
	body, _ := json.Marshal(map[string]any{"ref": probeRef, "inputs": map[string]string{
		"step": step, "seconds": fmt.Sprint(seconds), "expect-marker": expectMarker,
		"checks-run": os.Getenv("GITHUB_RUN_ID"),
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
