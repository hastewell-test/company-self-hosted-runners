package health

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	problemsFile             = "/run/problems"
	timeBeforeAProblemCounts = 90 * time.Second
)

type Problems struct {
	log     *slog.Logger
	mutex   sync.Mutex
	current map[string]problem
}

type problem struct {
	message string
	since   time.Time
}

func NewProblems(log *slog.Logger) *Problems {
	problems := &Problems{log: log, current: map[string]problem{}}
	problems.write()
	return problems
}

func (p *Problems) Report(work string, err error) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	reported, found := p.current[work]
	if !found {
		reported.since = time.Now()
		time.AfterFunc(timeBeforeAProblemCounts, p.lockAndWrite)
	}
	reported.message = fmt.Sprintf("%s: %v", work, err)
	p.current[work] = reported
	p.write()
}

func (p *Problems) Clear(work string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if _, found := p.current[work]; !found {
		return
	}
	delete(p.current, work)
	p.write()
}

func (p *Problems) lockAndWrite() {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.write()
}

func (p *Problems) write() {
	var err error
	if counting := p.counting(); len(counting) == 0 {
		if err = os.Remove(problemsFile); os.IsNotExist(err) {
			err = nil
		}
	} else {
		err = writeLines(problemsFile, counting)
	}
	if err != nil {
		p.log.Error("could not record the problems for the health check, so the health may be wrong", "error", err)
	}
}

func (p *Problems) counting() []string {
	var messages []string
	for _, current := range p.current {
		if time.Since(current.since) >= timeBeforeAProblemCounts {
			messages = append(messages, current.message)
		}
	}
	slices.Sort(messages)
	return messages
}

func writeLines(file string, lines []string) error {
	if err := os.WriteFile(file+".new", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
