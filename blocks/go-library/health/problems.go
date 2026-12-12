package health

import (
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"company-self-hosted-runners/blocks/go-library/setting"
)

const problemsFileSetting = "HEALTH_PROBLEMS_FILE"

type Problems struct {
	log          *slog.Logger
	problemsFile string
	mutex        sync.Mutex
	current      map[string]*reportedProblem
	written      string
	isWritten    bool
}

type reportedProblem struct {
	message             string
	since               time.Time
	reportedWithoutGaps time.Time
	countsAt            *time.Timer
}

func NewProblems(log *slog.Logger) (*Problems, error) {
	settings, err := setting.Required(problemsFileSetting)
	if err != nil {
		return nil, err
	}
	problems := &Problems{log: log, problemsFile: settings[problemsFileSetting], current: map[string]*reportedProblem{}}
	problems.write()
	return problems, nil
}

func (p *Problems) Report(work string, failure error, since time.Time) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	reported, found := p.current[work]
	if !found {
		reported = &reportedProblem{reportedWithoutGaps: time.Now()}
		p.current[work] = reported
	}
	sinceBefore := reported.since
	reported.since = later(since, reported.reportedWithoutGaps)
	reported.message = fmt.Sprintf("%s: %v", work, failure)
	if !reported.since.Equal(sinceBefore) {
		countsIn := time.Until(reported.since.Add(timeBeforeAProblemCounts))
		if reported.countsAt == nil {
			reported.countsAt = time.AfterFunc(countsIn, p.lockAndWrite)
		} else {
			reported.countsAt.Reset(countsIn)
		}
	}
	p.write()
}

func (p *Problems) Clear(work string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	reported, found := p.current[work]
	if !found {
		return
	}
	reported.countsAt.Stop()
	delete(p.current, work)
	p.write()
}

func (p *Problems) lockAndWrite() {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.write()
}

func (p *Problems) write() {
	lines := Lines(p.counting())
	if p.isWritten && lines == p.written {
		return
	}
	var err error
	if lines == "" {
		if err = os.Remove(p.problemsFile); os.IsNotExist(err) {
			err = nil
		}
	} else {
		err = writeFile(p.problemsFile, lines)
	}
	if err != nil {
		p.log.Error("could not record the problems for the health check, so the health may be wrong", "error", err)
		return
	}
	p.written, p.isWritten = lines, true
}

func (p *Problems) counting() []Problem {
	var counting []Problem
	now := time.Now()
	for _, current := range p.current {
		if Counts(current.since, now) {
			counting = append(counting, Problem{Since: current.since, Message: current.message})
		}
	}
	return counting
}

func writeFile(file, content string) error {
	if err := os.WriteFile(file+".new", []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}
