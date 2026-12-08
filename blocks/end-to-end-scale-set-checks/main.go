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
	// Step 1: no message session at all; an idle runner is online; a job is queued.
	section("step 1: idle runner, no message session (point d); name after a normal end (point c)")
	r := c.startRunner(ctx, "slot-1", "checks-slot-1")
	if r == nil {
		return
	}
	runA := c.dispatch(ctx, "A", 5, "")
	c.watchJob(ctx, runA, 2*time.Minute, "job A with no message session open")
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
	c.listSlot("slot-1")

	// Step 3: planned stop with a busy runner: removal is refused, the job finishes, the runner ends.
	section("step 3: drain with a busy runner (point d)")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	runC := c.dispatch(ctx, "C", 45, "B")
	c.waitForJobStart(ctx, runC, 2*time.Minute, "job C")
	err := c.client.RemoveRunner(ctx, int64(r.id))
	say("RESULT 3a: remove busy runner %s: error=%v jobStillRunning=%v", r.name, err, errors.Is(err, scaleset.JobStillRunningError))
	c.watchJob(ctx, runC, 2*time.Minute, "job C after the refused removal")
	c.waitExit(r, time.Minute)

	// Step 4: planned stop with an idle runner: removal works, the program ends, a new job waits.
	section("step 4: drain with an idle runner (point d)")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	err = c.client.RemoveRunner(ctx, int64(r.id))
	say("RESULT 4a: remove idle runner %s: error=%v", r.name, err)
	c.waitExit(r, time.Minute)
	runD := c.dispatch(ctx, "D", 5, "")
	c.watchJob(ctx, runD, 40*time.Second, "job D with no runner")
	if r = c.startRunner(ctx, "slot-1", "checks-slot-1"); r == nil {
		return
	}
	c.watchJob(ctx, runD, 2*time.Minute, "job D after a runner started again")
	c.waitExit(r, time.Minute)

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
	if r = c.startRunner(ctx, "slot-2", "checks-slot-2"); r != nil {
		c.watchJob(ctx, runE, 3*time.Minute, "job E on a new runner")
		c.waitExit(r, time.Minute)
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
	c.listSlot("slot-2")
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
