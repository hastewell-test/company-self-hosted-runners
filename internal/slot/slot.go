// Package slot keeps one slot filled with a registered runner.
//
// Both kinds of slots work in the same way: the machine of a runner starts, a
// runner is registered for one job, it takes that job, and the next one is
// registered. An ephemeral slot gets a new machine for every runner, and a
// persisted slot keeps its machine. Whenever the runner of a slot is gone, for
// whatever reason, the slot is filled again.
package slot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"company-self-hosted-runners/internal/connection/registration"
	"company-self-hosted-runners/internal/description"
	"company-self-hosted-runners/internal/runner"
)

const (
	// A round that failed is tried again after firstWait. The wait doubles
	// with every further failure, up to longestWait.
	firstWait   = time.Second
	longestWait = time.Minute
	// shortestPause is the least time between two registrations of a slot, also
	// after a failure.
	// The sign that a job has ended comes from the runner, where a job can set
	// it. So without this time, one runner could use up the requests that
	// GitHub allows in an hour for all of them.
	shortestPause = 10 * time.Second
	// lastSteps is how long each of the last steps of a slot may take that
	// ends.
	lastSteps = 30 * time.Second
)

// Slot is one place for a runner.
type Slot struct {
	// Name is the name of the machine of the slot.
	Name string
	// Description is what GitHub gets for every runner of the slot.
	Description description.Description
	// Data is the folder with the data of a persisted runner. It is empty for
	// an ephemeral slot.
	Data string

	Parts     runner.Parts
	Registrar *registration.Registrar
	Log       *log.Logger
}

// Keep keeps the slot filled until the context ends. Then the registration of
// a waiting runner is removed and the machine ends, also in the middle of a
// job. GitHub does not remove a runner that has a job, so that one stays in the
// record of the registrar.
func (s Slot) Keep(ctx context.Context) {
	k := &keeper{Slot: s}
	defer k.endMachine(ctx)
	wait := firstWait
	for ctx.Err() == nil {
		err := k.round(ctx)
		if ctx.Err() != nil {
			return
		}
		next := shortestPause - time.Since(k.registeredAt)
		if err == nil {
			wait = firstWait
		} else {
			next = max(next, wait)
			s.Log.Printf("slot %s: %v; the next try is in %s", s.Name, err, next.Round(time.Second))
			wait = min(2*wait, longestWait)
		}
		pause(ctx, next)
	}
}

// pause waits for the given time or until the context ends.
func pause(ctx context.Context, length time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(length):
	}
}

// keeper is a slot that is being kept.
type keeper struct {
	Slot
	// machine is nil while no machine runs.
	machine *runner.Machine
	// registeredAt is the time of the last registration.
	registeredAt time.Time
	// registered holds the runners that were registered and not yet removed.
	registered []string
}

// round fills the slot once and returns when the job of the runner has ended.
func (k *keeper) round(ctx context.Context) error {
	if err := k.startMachine(ctx); err != nil {
		return err
	}
	// The machine ends when this fails, because a new start can help: it ends
	// every program that an earlier job left.
	if err := k.machine.PutFoldersBack(ctx); err != nil {
		k.endMachine(ctx)
		return err
	}
	k.registeredAt = time.Now()
	justInTime, err := k.Registrar.Register(ctx, k.Description)
	if justInTime.Name != "" {
		k.registered = append(k.registered, justInTime.Name)
	}
	if err != nil {
		k.removeRegistered(ctx)
		return err
	}
	k.Log.Printf("slot %s: the runner %s waits for a job", k.Name, justInTime.Name)
	err = k.machine.TakeOneJob(ctx, justInTime.Config)
	// The registration goes first. Otherwise GitHub could send a job to a
	// runner whose machine is gone.
	k.removeRegistered(ctx)
	if k.Data == "" {
		k.endMachine(ctx)
	}
	return err
}

// startMachine starts the machine when none is there that can take a job.
func (k *keeper) startMachine(ctx context.Context) error {
	if k.machine != nil && k.waitUntilFree(ctx) == nil {
		return nil
	}
	machine, err := k.Parts.Start(ctx, k.Name, k.Data)
	if err != nil {
		return fmt.Errorf("starting the machine: %w", err)
	}
	k.machine = machine
	return nil
}

// waitUntilFree waits until the runner can take a job, and says so in the log
// when that takes long. It has no limit, because a job may go on for hours
// after the connection to its runner was lost.
func (k *keeper) waitUntilFree(ctx context.Context) error {
	notice := time.AfterFunc(longestWait, func() {
		k.Log.Printf("slot %s: still waits for the end of the last job on its runner", k.Name)
	})
	defer notice.Stop()
	return k.machine.WaitUntilFree(ctx)
}

// endMachine ends the machine when one is there.
func (k *keeper) endMachine(ctx context.Context) {
	if k.machine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastSteps)
	defer cancel()
	if err := k.machine.End(ctx); err != nil {
		k.Log.Printf("slot %s: ending the machine: %v", k.Name, err)
	}
	// The next start ends what is left under the name of the slot.
	k.machine = nil
}

// removeRegistered removes the runners of the slot whose job has ended or that
// never got one. What cannot be removed now is tried again after the next
// round.
func (k *keeper) removeRegistered(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastSteps)
	defer cancel()
	var left []string
	for _, name := range k.registered {
		if err := k.Registrar.Remove(ctx, name); err != nil {
			left = append(left, name)
			if !errors.Is(err, registration.ErrBusy) {
				k.Log.Printf("slot %s: removing the runner %s: %v", k.Name, name, err)
			}
		}
	}
	k.registered = left
}
