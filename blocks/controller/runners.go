package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"

	"github.com/actions/scaleset"
)

type registration struct {
	Name     string
	Project  string
	Slot     int
	ScaleSet scaleSetAddress
	RunnerID int
}

func (r registration) isOnSlot() bool {
	return r.Slot > 0
}

func (r registration) runnerFolderName() string {
	if r.isOnSlot() {
		return runnerfolder.SlotName(r.Slot)
	}
	return r.Project
}

type runnerPhase int

const (
	registering runnerPhase = iota
	registered
	starting
	started
	ending
	ended
)

type runner struct {
	registration
	phase         runnerPhase
	jitConfig     string
	replaces      string
	startedAt     time.Time
	provedWorking bool
	hasJob        bool
	finishedJob   bool
	removal       runnerRemoval
	ending        step
}

func (r *runner) occupiesPlace() bool {
	return r.phase != ended
}

func (r *runner) occupiesProject() bool {
	return r.phase == starting || r.phase == started || r.phase == ending
}

func (r *runner) markEnded() {
	r.phase = ended
	r.jitConfig = ""
	r.removal.forgetLastOutcome()
	r.removal.busy = retryWait{}
}

func (r *runner) waitsForReplacedRunner() bool {
	return r.replaces != "" && r.phase <= registered
}

func (r *runner) takesOrAwaitsJob() bool {
	return r.phase < ending && !r.finishedJob && !r.removal.removedFromGitHub
}

func (r *runner) isKnownBusy() bool {
	return r.hasJob && !r.finishedJob
}

type registrationRecords struct {
	folder string
}

func (r registrationRecords) write(registered registration) error {
	return jsonfile.Write(r.file(registered.Name), registered)
}

func (r registrationRecords) remove(name string) error {
	if err := os.Remove(r.file(name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove the record of the registration %s: %w", name, err)
	}
	return nil
}

func (r registrationRecords) all() ([]registration, error) {
	if err := durablefile.MakeFolder(r.folder); err != nil {
		return nil, fmt.Errorf("could not make the folder of the registration records: %w", err)
	}
	files, err := os.ReadDir(r.folder)
	if err != nil {
		return nil, fmt.Errorf("could not list the registration records: %w", err)
	}
	var recorded []registration
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.folder, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("could not read the registration record %s: %w", file.Name(), err)
		}
		var registered registration
		if err := json.Unmarshal(data, &registered); err != nil || registered.Name == "" || registered.Project == "" ||
			registered.ScaleSet.URL == "" || registered.ScaleSet.ID <= 0 {
			return nil, fmt.Errorf("the registration record %s is not readable", file.Name())
		}
		recorded = append(recorded, registered)
	}
	return recorded, nil
}

func (r registrationRecords) file(name string) string {
	return filepath.Join(r.folder, name+".json")
}

func (c *controller) loadRunners(observed observedProjects) error {
	recorded, err := c.registrations.all()
	if err != nil {
		return err
	}
	for _, registered := range recorded {
		r := &runner{registration: registered, phase: ended}
		if project, found := observed[registered.Project]; found && project.registration == registered.Name {
			r.phase = ending
			if project.alive {
				r.phase, r.startedAt, r.provedWorking = started, time.Now(), true
			}
		}
		c.runners[registered.Name] = r
	}
	return nil
}

func (c *controller) forgetRunner(r *runner) {
	if err := c.registrations.remove(r.Name); err != nil {
		log.Error("could not forget a removed registration, so the controller tries again later", "error", err)
		return
	}
	delete(c.runners, r.Name)
}

func (c *controller) runnersByName() []*runner {
	runners := slices.Collect(maps.Values(c.runners))
	slices.SortFunc(runners, func(a, b *runner) int { return strings.Compare(a.Name, b.Name) })
	return runners
}

func (c *controller) runnerOfScaleSetWithID(s *scaleSet, runnerID int) *runner {
	for _, r := range c.runners {
		if runnerID > 0 && r.RunnerID == runnerID && s.holds(r) {
			return r
		}
	}
	return nil
}

func (c *controller) noteJobsOfRunners(s *scaleSet, message *scaleset.RunnerScaleSetMessage) {
	for _, job := range message.JobStartedMessages {
		if r := c.runnerOfScaleSetWithID(s, job.RunnerID); r != nil {
			r.hasJob = true
			c.noteProvedWorking(r)
		}
	}
	for _, job := range message.JobCompletedMessages {
		if r := c.runnerOfScaleSetWithID(s, job.RunnerID); r != nil {
			r.hasJob, r.finishedJob = true, true
			c.noteProvedWorking(r)
		}
	}
}
