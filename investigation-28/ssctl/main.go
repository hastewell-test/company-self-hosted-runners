// ssctl runs one runner scale set for the investigation tests 28 and logs what GitHub sends.
// It prints no key, no token and no runner configuration.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

var (
	mode      = flag.String("mode", "run", "run, list or delete")
	url       = flag.String("url", "", "where the scale set is registered")
	name      = flag.String("name", "", "name of the scale set")
	labels    = flag.String("labels", "", "labels, separated by commas; empty means: the client decides")
	group     = flag.String("group", "", "name of the runner group")
	maxR      = flag.Int("max", 1, "maximum capacity that is sent with each poll")
	minR      = flag.Int("min", 0, "runners that are started ahead and wait")
	acquire   = flag.String("acquire", "all", "all: acquire every available job; none: acquire nothing")
	control   = flag.String("control", "", "folder with the files max, min, acquire, stop that change the behaviour while running")
	spawn     = flag.String("spawn", "", "script that starts a runner: NAME as argument, the configuration on stdin")
	keep      = flag.Bool("keep", false, "do not delete the scale set at the end")
	dumpJit   = flag.Bool("dump-jit", false, "print the settings inside the first runner configuration, without the credentials")
	owner     = flag.String("owner", "", "owner name of the session")
	prefix    = flag.String("runner-prefix", "", "start of the name of each runner")
	deleteAll = flag.String("delete-prefix", "", "mode delete: delete every scale set of the group whose name starts with this")
	onlyLabel = flag.String("only-label", "", "acquire only jobs that ask for this label")
)

func say(format string, a ...any) {
	fmt.Printf("%s SS[%s] %s\n", time.Now().UTC().Format("2006-01-02T15:04:05Z"), *name, fmt.Sprintf(format, a...))
}

func client() (*scaleset.Client, error) {
	inst, _ := strconv.ParseInt(os.Getenv("APP_INSTALLATION_ID"), 10, 64)
	return scaleset.NewClientWithGitHubApp(scaleset.ClientWithGitHubAppConfig{
		GitHubConfigURL: *url,
		GitHubAppAuth: scaleset.GitHubAppAuth{
			ClientID:       os.Getenv("APP_CLIENT_ID"),
			InstallationID: inst,
			PrivateKey:     os.Getenv("APP_KEY"),
		},
		SystemInfo: scaleset.SystemInfo{System: "investigation-28", Subsystem: "ssctl", Version: "0.0.1", CommitSHA: "NA"},
	})
}

func hasLabel(ls []string, want string) bool {
	for _, l := range ls {
		if strings.EqualFold(l, want) {
			return true
		}
	}
	return false
}

func labelNames(ls []scaleset.Label) string {
	out := []string{}
	for _, l := range ls {
		out = append(out, fmt.Sprintf("%s(%s)", l.Name, l.Type))
	}
	return strings.Join(out, ",")
}

func stats(s *scaleset.RunnerScaleSetStatistic) string {
	if s == nil {
		return "none"
	}
	return fmt.Sprintf("available=%d acquired=%d assigned=%d running=%d registered=%d busy=%d idle=%d",
		s.TotalAvailableJobs, s.TotalAcquiredJobs, s.TotalAssignedJobs, s.TotalRunningJobs, s.TotalRegisteredRunners, s.TotalBusyRunners, s.TotalIdleRunners)
}

type scaler struct {
	c       *scaleset.Client
	sc      *scaleset.MessageSessionClient
	l       *listener.Listener
	setID   int
	mu      sync.Mutex
	runners map[string]bool // name -> busy
	seq     int
	last    *scaleset.RunnerScaleSetStatistic
	dumped  bool
}

func readControl(file string) string {
	if *control == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(*control, file))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func currentInt(file string, def int) int {
	if v := readControl(file); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func base(b scaleset.JobMessageBase) string {
	t := func(x time.Time) string {
		if x.IsZero() {
			return "-"
		}
		return x.UTC().Format("15:04:05")
	}
	return fmt.Sprintf("request=%d job=%q labels=%v queued=%s set_assigned=%s runner_assigned=%s finished=%s",
		b.RunnerRequestID, b.JobDisplayName, b.RequestLabels, t(b.QueueTime), t(b.ScaleSetAssignTime), t(b.RunnerAssignTime), t(b.FinishTime))
}

func (s *scaler) Scale(ctx context.Context, m *scaleset.RunnerScaleSetMessage) error {
	if m == nil {
		say("POLL empty answer (max sent=%d)", currentInt("max", *maxR))
	} else {
		s.last = m.Statistics
		say("MESSAGE id=%d %s", m.MessageID, stats(m.Statistics))
		ids := []int64{}
		for _, j := range m.JobAvailableMessages {
			say("  JobAvailable %s", base(j.JobMessageBase))
			if *onlyLabel != "" && !hasLabel(j.RequestLabels, *onlyLabel) {
				say("  SKIP a job that does not ask for the label %s", *onlyLabel)
				continue
			}
			ids = append(ids, j.RunnerRequestID)
		}
		for _, j := range m.JobAssignedMessages {
			say("  JobAssigned %s", base(j.JobMessageBase))
		}
		for _, j := range m.JobStartedMessages {
			say("  JobStarted runner=%s %s", j.RunnerName, base(j.JobMessageBase))
			s.mu.Lock()
			s.runners[j.RunnerName] = true
			s.mu.Unlock()
		}
		for _, j := range m.JobCompletedMessages {
			say("  JobCompleted result=%s runner=%s %s", j.Result, j.RunnerName, base(j.JobMessageBase))
			s.mu.Lock()
			delete(s.runners, j.RunnerName)
			s.mu.Unlock()
		}
		if len(ids) > 0 {
			acq := *acquire
			if v := readControl("acquire"); v != "" {
				acq = v
			}
			if acq == "all" {
				got, err := s.sc.AcquireJobs(ctx, ids)
				say("  ACQUIRE asked=%v got=%v err=%v", ids, got, err)
			} else {
				say("  ACQUIRE skipped on purpose for %v", ids)
			}
		}
	}
	if s.last == nil {
		return nil
	}
	maxNow := currentInt("max", *maxR)
	minNow := currentInt("min", *minR)
	target := minNow + s.last.TotalAssignedJobs
	if target > maxNow {
		target = maxNow
	}
	if readControl("start") == "none" {
		// the program sees the assigned jobs and starts no runner on purpose
		if s.last.TotalAssignedJobs > 0 {
			say("  NO-START on purpose, assigned=%d", s.last.TotalAssignedJobs)
		}
		target = 0
	}
	s.mu.Lock()
	have := len(s.runners)
	s.mu.Unlock()
	for i := have; i < target; i++ {
		if err := s.start(ctx); err != nil {
			say("  START-RUNNER failed: %v", err)
			break
		}
	}
	return nil
}

func (s *scaler) start(ctx context.Context) error {
	s.seq++
	rn := fmt.Sprintf("%s%d-%d", *prefix, s.seq, time.Now().Unix()%100000)
	jit, err := s.c.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: rn, WorkFolder: "_work"}, s.setID)
	if err != nil {
		return err
	}
	if *dumpJit && !s.dumped {
		s.dumped = true
		dump(jit.EncodedJITConfig)
	}
	cmd := exec.Command("bash", *spawn, rn)
	cmd.Stdin = strings.NewReader(jit.EncodedJITConfig)
	s.mu.Lock()
	s.runners[rn] = false
	s.mu.Unlock()
	say("  START-RUNNER name=%s id=%d", rn, jit.Runner.ID)
	// the start script may return only when the runner has ended, so it must not hold up the next message
	go func(id int) {
		out, err := cmd.CombinedOutput()
		say("  RUNNER-ENDED name=%s id=%d spawn=%q err=%v", rn, id, strings.TrimSpace(string(out)), err)
	}(jit.Runner.ID)
	return nil
}

// dump prints the names of the files inside a runner configuration, and the content of the file ".runner" only.
func dump(encoded string) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		say("JIT cannot decode: %v", err)
		return
	}
	files := map[string]string{}
	if err := json.Unmarshal(raw, &files); err != nil {
		say("JIT is not a list of files: %v", err)
		return
	}
	names := []string{}
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	say("JIT files inside the configuration: %v", names)
	if r, ok := files[".runner"]; ok {
		b, err := base64.StdEncoding.DecodeString(r)
		if err == nil {
			var obj map[string]any
			if json.Unmarshal(b, &obj) == nil {
				keys := []string{}
				for k := range obj {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					say("JIT .runner %s = %v", k, obj[k])
				}
			}
		}
	}
	if c, ok := files[".credentials"]; ok {
		b, err := base64.StdEncoding.DecodeString(c)
		if err == nil {
			var obj map[string]any
			if json.Unmarshal(b, &obj) == nil {
				say("JIT .credentials scheme = %v (the other values are not printed)", obj["scheme"])
			}
		}
	}
}

func groupID(ctx context.Context, c *scaleset.Client) (int, error) {
	if *group == scaleset.DefaultRunnerGroup || *group == "Default" {
		return 1, nil
	}
	g, err := c.GetRunnerGroupByName(ctx, *group)
	if err != nil {
		return 0, err
	}
	return g.ID, nil
}

func main() {
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	c, err := client()
	if err != nil {
		say("CLIENT error: %v", err)
		os.Exit(1)
	}
	gid, err := groupID(ctx, c)
	if err != nil {
		say("GROUP error: %v", err)
		os.Exit(1)
	}
	switch *mode {
	case "list", "delete":
		sets, err := c.ListRunnerScaleSets(ctx, gid)
		if err != nil {
			say("LIST group=%s(%d) error: %v", *group, gid, err)
			os.Exit(1)
		}
		say("LIST group=%s(%d) count=%d", *group, gid, len(sets))
		for _, s := range sets {
			if !strings.HasPrefix(s.Name, "investigation-28-") {
				// a scale set that this piece did not create: its name and labels are not printed
				say("  set id=%d (not created by these tests) created=%s", s.ID, s.CreatedOn.UTC().Format("2006-01-02"))
				continue
			}
			say("  set id=%d name=%s labels=%s created=%s %s", s.ID, s.Name, labelNames(s.Labels), s.CreatedOn.UTC().Format(time.RFC3339), stats(s.Statistics))
			if *mode == "delete" && *deleteAll != "" && strings.HasPrefix(s.Name, *deleteAll) {
				say("  DELETE id=%d name=%s err=%v", s.ID, s.Name, c.DeleteRunnerScaleSet(ctx, s.ID))
			}
		}
		return
	}

	set := &scaleset.RunnerScaleSet{Name: *name, RunnerGroupID: gid, RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}}
	if *labels != "" {
		for _, l := range strings.Split(*labels, ",") {
			set.Labels = append(set.Labels, scaleset.Label{Name: strings.TrimSpace(l)})
		}
	}
	created, err := c.GetRunnerScaleSet(ctx, gid, *name)
	if err == nil && created != nil {
		say("REUSE a scale set with this name exists already: id=%d", created.ID)
	} else {
		created, err = c.CreateRunnerScaleSet(ctx, set)
		if err != nil {
			say("CREATE error: %v", err)
			os.Exit(1)
		}
	}
	say("CREATE ok id=%d name=%s group=%s(%d) labels_asked=%q labels_now=%s", created.ID, created.Name, created.RunnerGroupName, created.RunnerGroupID, *labels, labelNames(created.Labels))
	c.SetSystemInfo(scaleset.SystemInfo{System: "investigation-28", Subsystem: "ssctl", Version: "0.0.1", CommitSHA: "NA", ScaleSetID: created.ID})
	defer func() {
		if *keep {
			say("END the scale set id=%d is kept", created.ID)
			return
		}
		err := c.DeleteRunnerScaleSet(context.Background(), created.ID)
		say("DELETE id=%d err=%v", created.ID, err)
	}()

	on := *owner
	if on == "" {
		on, _ = os.Hostname()
	}
	sc, err := c.MessageSessionClient(ctx, created.ID, on)
	if err != nil {
		say("SESSION error: %v", err)
		return
	}
	defer sc.Close(context.Background())
	say("SESSION ok owner=%s first statistics: %s", on, stats(sc.Session().Statistics))

	l, err := listener.New(sc, listener.Config{ScaleSetID: created.ID, MaxRunners: *maxR})
	if err != nil {
		say("LISTENER error: %v", err)
		return
	}
	// follow the control files: a new maximum takes effect with the next poll, and the file "stop" ends the program
	go func() {
		lastMax := *maxR
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if m := currentInt("max", *maxR); m != lastMax {
				l.SetMaxRunners(m)
				say("CONTROL the maximum that is sent changes from %d to %d with the next poll", lastMax, m)
				lastMax = m
			}
			if readControl("stop") != "" {
				say("CONTROL stop")
				cancel()
				return
			}
		}
	}()
	s := &scaler{c: c, sc: sc, l: l, setID: created.ID, runners: map[string]bool{}}
	err = l.Run(ctx, s)
	if err != nil && !errors.Is(err, context.Canceled) {
		say("LISTENER ended with: %v", err)
	}
}
