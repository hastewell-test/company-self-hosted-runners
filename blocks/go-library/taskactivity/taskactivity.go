package taskactivity

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const timeBetweenSamples = 5 * time.Second

func OfProcess(pid int) string {
	return fmt.Sprintf("/proc/%d", pid)
}

func OfThisThread() string {
	return fmt.Sprintf("/proc/self/task/%d", unix.Gettid())
}

func Watch(task string, progressed func()) (stop func()) {
	stopped := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(timeBetweenSamples)
		defer ticker.Stop()
		before, _ := read(task)
		for {
			select {
			case <-stopped:
				return
			case <-ticker.C:
				now, err := read(task)
				if err == nil && now != before {
					progressed()
				}
				before = now
			}
		}
	}()
	return func() {
		close(stopped)
		<-finished
	}
}

type activity struct {
	userTime, systemTime                   string
	voluntarySwitches, involuntarySwitches string
}

func read(task string) (activity, error) {
	var now activity
	stat, err := os.ReadFile(filepath.Join(task, "stat"))
	if err != nil {
		return now, err
	}
	afterName := stat[bytes.LastIndexByte(stat, ')')+1:]
	fields := strings.Fields(string(afterName))
	if len(fields) < 13 {
		return now, fmt.Errorf("the kernel's stat of %s has too few fields", task)
	}
	now.userTime, now.systemTime = fields[11], fields[12]
	status, err := os.ReadFile(filepath.Join(task, "status"))
	if err != nil {
		return now, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		name, value, _ := strings.Cut(line, ":")
		switch name {
		case "voluntary_ctxt_switches":
			now.voluntarySwitches = strings.TrimSpace(value)
		case "nonvoluntary_ctxt_switches":
			now.involuntarySwitches = strings.TrimSpace(value)
		}
	}
	return now, nil
}
