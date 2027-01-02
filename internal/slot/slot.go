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
	// lastSteps is how long the last steps of a slot may take that ends.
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

// Keep keeps the slot filled until the context ends. Then the machine ends at
// once, also in the middle of a job, and its registration is removed.
func (s Slot) Keep(ctx context.Context) {
	k := &keeper{Slot: s}
	defer k.endMachine(context.WithoutCancel(ctx))
	wait := firstWait
	for ctx.Err() == nil {
		err := k.round(ctx)
		if err == nil {
			wait = firstWait
			continue
		}
		if ctx.Err() != nil {
			return
		}
		s.Log.Printf("slot %s: %v; the next try is in %s", s.Name, err, wait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, longestWait)
	}
}

// keeper is a slot that is being kept.
type keeper struct {
	Slot
	// machine is nil while no machine runs.
	machine *runner.Machine
	// registered holds the runners that were registered and not yet removed.
	registered []string
}

// round fills the slot once and returns when the job of the runner has ended.
func (k *keeper) round(ctx context.Context) error {
	if err := k.startMachine(ctx); err != nil {
		return err
	}
	justInTime, err := k.Registrar.Register(ctx, k.Description)
	if justInTime.Name != "" {
		k.registered = append(k.registered, justInTime.Name)
	}
	if err == nil {
		k.Log.Printf("slot %s: the runner %s waits for a job", k.Name, justInTime.Name)
		err = k.machine.TakeOneJob(ctx, justInTime.Config)
		if k.Data == "" {
			k.endMachine(ctx)
		}
	}
	k.removeRegistered(context.WithoutCancel(ctx))
	return err
}

// startMachine starts the machine when none is there that can take a job.
func (k *keeper) startMachine(ctx context.Context) error {
	if k.machine != nil && k.machine.Runs(ctx) {
		return nil
	}
	machine, err := k.Parts.Start(ctx, k.Name, k.Data)
	if err != nil {
		return fmt.Errorf("starting the machine: %w", err)
	}
	k.machine = machine
	return nil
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
	ctx, cancel := context.WithTimeout(ctx, lastSteps)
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
