// Package operation runs the slots of a configuration as one whole. It starts
// them, closes them for a stop, and resets one persisted runner.
package operation

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/google/go-github/v94/github"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/connection/registration"
	"company-self-hosted-runners/internal/description"
	"company-self-hosted-runners/internal/runner"
	"company-self-hosted-runners/internal/slot"
)

// The folders in the folder that is kept.
const (
	recordFolder = "record"
	dataFolder   = "persisted-runners"
)

// Operation is the running runner system.
type Operation struct {
	parts runner.Parts
	// data is the folder that holds the data of the persisted runners.
	data   string
	places []*place
	log    *log.Logger

	// The slots stay filled until open ends. When all ends, every slot ends at
	// once.
	all, open      context.Context
	endAll, closed context.CancelFunc
}

// place is one slot of the operation.
type place struct {
	// name is how the person knows the slot: the name of a persisted runner, or
	// "ephemeral-" with a number.
	name string
	slot slot.Slot
	// ended is closed when the slot has ended for good.
	ended chan struct{}

	mu sync.Mutex
	// close and end close and end the slot until its next reset.
	close, end context.CancelFunc
	// reset is not nil while the slot is being reset.
	reset *reset
	// waits is closed when the slot closes and waits for its job. Every reset
	// makes a new one.
	waits chan struct{}
}

// reset is a reset that goes on.
type reset struct {
	done chan struct{}
	err  error
}

// Start checks what a start must know from GitHub and then fills the slots. The
// folder keeps what the next start needs: the record of the runners on GitHub and
// the data of the persisted runners.
func Start(ctx context.Context, c configuration.Configuration, client *github.Client, parts runner.Parts, folder string, log *log.Logger) (*Operation, error) {
	o := &Operation{parts: parts, data: filepath.Join(folder, dataFolder), log: log}
	for _, path := range []string{filepath.Join(folder, recordFolder), o.data} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	if err := parts.FinishRemovals(ctx, o.data); err != nil {
		return nil, err
	}
	registrar, err := registration.New(client, c.GitHub, filepath.Join(folder, recordFolder))
	if err != nil {
		return nil, err
	}
	if err := registrar.RemoveLeftovers(ctx, nil); err != nil {
		return nil, fmt.Errorf("removing the runners of an earlier run from GitHub: %w", err)
	}
	var names []string
	for _, s := range c.Slots.Persisted {
		names = append(names, s.Name)
	}
	if err := registrar.CheckOwnLabels(ctx, names); err != nil {
		return nil, err
	}
	describer, err := description.NewDescriber(c)
	if err != nil {
		return nil, err
	}
	for n := range c.Slots.Ephemeral {
		name := "ephemeral-" + strconv.Itoa(n+1)
		o.add(name, slot.Slot{Name: name, Description: describer.Ephemeral(), Registrar: registrar})
	}
	for _, name := range names {
		folder := folderOf(name)
		o.add(name, slot.Slot{Name: folder, Description: describer.Persisted(name), Registrar: registrar, Data: filepath.Join(o.data, folder)})
	}
	o.all, o.endAll = context.WithCancel(ctx)
	o.open, o.closed = context.WithCancel(o.all)
	for _, p := range o.places {
		go o.keep(p)
	}
	return o, nil
}

// add adds a slot. What its runner prints gets the name of the slot in front.
func (o *Operation) add(name string, s slot.Slot) {
	s.Log = log.New(o.log.Writer(), o.log.Prefix(), o.log.Flags())
	s.Parts = o.parts
	s.Parts.Output = &jobOutput{log: s.Log, slot: name}
	o.places = append(o.places, &place{name: name, slot: s, ended: make(chan struct{}), waits: make(chan struct{})})
}

// find gives the slot of the persisted runner with the given name, or nil.
func (o *Operation) find(name string) *place {
	for _, p := range o.places {
		if p.slot.Data != "" && p.slot.Name == folderOf(name) {
			return p
		}
	}
	return nil
}

// keep keeps one slot, and starts it again after each reset.
func (o *Operation) keep(p *place) {
	defer close(p.ended)
	for {
		ctx, end := context.WithCancel(o.all)
		open, closeSlot := context.WithCancel(ctx)
		release := context.AfterFunc(o.open, closeSlot)
		p.mu.Lock()
		p.close, p.end = closeSlot, end
		waits := p.waits
		p.slot.Waits = sync.OnceFunc(func() { close(waits) })
		if p.reset != nil {
			closeSlot()
		}
		p.mu.Unlock()

		p.slot.Registered = p.slot.Keep(ctx, open)
		release()
		end()

		p.mu.Lock()
		r := p.reset
		p.mu.Unlock()
		if r == nil {
			return
		}
		r.err = o.parts.RemoveData(o.all, p.slot.Data)
		p.mu.Lock()
		p.reset, p.waits = nil, make(chan struct{})
		p.mu.Unlock()
		close(r.done)
	}
}

// Ended is closed when every slot has ended for good.
func (o *Operation) Ended() <-chan struct{} {
	ended := make(chan struct{})
	go func() {
		for _, p := range o.places {
			<-p.ended
		}
		close(ended)
	}()
	return ended
}

// errStopping says that a stop has begun.
var errStopping = errors.New("the runner system is stopping; start it again when it has stopped")

// Ready fails when a stop has begun. It names the data of persisted runners that
// the configuration does not name any more, because nothing removes them by
// itself.
func (o *Operation) Ready(tell func(string)) error {
	if o.open.Err() != nil {
		return errStopping
	}
	entries, err := os.ReadDir(o.data)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name, known := nameOf(entry.Name())
		if known && o.find(name) == nil {
			tell(fmt.Sprintf("The configuration does not name the persisted runner %q any more, and its files still take space. \"reset\" with this name removes them.", name))
		}
	}
	return nil
}

// Stop takes no new jobs and returns when every running job has ended. With
// force, the running jobs are broken. It tells what it waits for.
func (o *Operation) Stop(force bool, tell func(string)) {
	o.closed()
	if force {
		o.endAll()
	}
	var places sync.WaitGroup
	for _, p := range o.places {
		places.Go(func() { p.wait(p.ended, tell) })
	}
	places.Wait()
}

// Reset throws the persisted runner with the given name away with everything on
// it, and its slot gets a fresh one. It waits for the running job. With force, the
// job is broken. The data of a runner that the configuration does not name any more
// are removed too.
func (o *Operation) Reset(name string, force bool, tell func(string)) error {
	p := o.find(name)
	if p == nil {
		return o.removeUnused(name)
	}
	if o.open.Err() != nil {
		return errStopping
	}
	r := p.beginReset(force)
	p.wait(r.done, tell)
	select {
	case <-r.done:
		return r.err
	default:
		return errStopping
	}
}

// beginReset closes the slot for a reset, or joins the reset that goes on.
func (p *place) beginReset(force bool) *reset {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reset == nil {
		p.reset = &reset{done: make(chan struct{})}
	}
	if p.close != nil {
		p.close()
		if force {
			p.end()
		}
	}
	return p.reset
}

// wait waits until the channel done is closed or the slot has ended for good. It
// tells when that takes until the end of a job.
func (p *place) wait(done <-chan struct{}, tell func(string)) {
	p.mu.Lock()
	waits := p.waits
	p.mu.Unlock()
	select {
	case <-done:
		return
	case <-p.ended:
		return
	case <-waits:
		tell(fmt.Sprintf("The job on %s still runs. Waiting for its end.", p.name))
	}
	select {
	case <-done:
	case <-p.ended:
	}
	tell(fmt.Sprintf("The job on %s has ended.", p.name))
}

// removeUnused removes the data of a persisted runner that has no slot.
func (o *Operation) removeUnused(name string) error {
	data := filepath.Join(o.data, folderOf(name))
	if _, err := os.Stat(data); err == nil {
		return o.parts.RemoveData(o.all, data)
	}
	var names []string
	for _, p := range o.places {
		if p.slot.Data != "" {
			names = append(names, p.name)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("there is no persisted runner %q, and the configuration names none", name)
	}
	return fmt.Errorf("there is no persisted runner %q; the persisted runners are: %s", name, strings.Join(names, ", "))
}
