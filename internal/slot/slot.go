// Package slot keeps one slot filled with a registered runner.
//
// Both kinds of slots work in the same way: the machine of a runner starts, a
// runner is registered for one job, it takes that job, and the next one is
// registered. An ephemeral slot gets a new machine for every runner, and a
// persisted slot keeps its machine. Whenever the runner of a slot is gone, for
// whatever reason, the slot is filled again. A slot that closes lets a running job
// finish and takes no new one.
package slot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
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
	// askAgain is the time between two questions whether the runner of a slot
	// that closes still has its job.
	askAgain = 10 * time.Second
	// lookUp is how long a runner without a job takes at most to say so.
	lookUp = 3 * time.Second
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

	// Registered holds the runners of the slot that GitHub still knows from an
	// earlier Keep.
	Registered []string

	Parts     runner.Parts
	Registrar *registration.Registrar
	Log       *log.Logger
	// Waits is called when the slot closes and waits for a job. It may be
	// called more than once.
	Waits func()
}

// Keep keeps the slot filled until the context open ends. Then the slot closes:
// it takes no new job, a waiting runner is removed, and a running job may finish.
//
// When ctx ends, the slot ends at once, also in the middle of a job. GitHub does
// not remove a runner that has a job, so that one stays in the record of the
// registrar. The context open must come from ctx.
//
// At the end, the machine is gone. The data of a persisted runner stays. Keep
// returns the runners that GitHub did not remove yet, because they had a job.
func (s Slot) Keep(ctx, open context.Context) []string {
	k := &keeper{Slot: s}
	k.fill(ctx, open)
	k.close(ctx)
	return k.Registered
}

// fill fills the slot again and again until the context open ends.
func (k *keeper) fill(ctx, open context.Context) {
	wait := firstWait
	for open.Err() == nil {
		err := k.round(ctx, open)
		if open.Err() != nil {
			return
		}
		next := shortestPause - time.Since(k.registeredAt)
		if err == nil {
			wait = firstWait
		} else {
			next = max(next, wait)
			k.Log.Printf("slot %s: %v; the next try is in %s", k.Name, err, next.Round(time.Second))
			wait = min(2*wait, longestWait)
		}
		pause(open, next)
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
}

// close is the end of the slot. A job can still run when the connection to its
// runner was lost. It may finish, unless ctx has ended.
func (k *keeper) close(ctx context.Context) {
	if k.machine != nil && ctx.Err() == nil {
		// Without a job, the answer comes at once.
		notice := time.AfterFunc(lookUp, k.Waits)
		defer notice.Stop()
		if err := k.waitUntilFree(ctx); err != nil && ctx.Err() == nil {
			k.Log.Printf("slot %s: waiting for the end of the last job: %v", k.Name, err)
		}
	}
	k.removeRegistered(ctx)
	k.endMachine(ctx)
}

// round fills the slot once and returns when the job of the runner has ended.
func (k *keeper) round(ctx, open context.Context) error {
	if err := k.startMachine(open); err != nil {
		return err
	}
	// The machine ends when this fails, because a new start can help: it ends
	// every program that an earlier job left.
	if err := k.machine.PutFoldersBack(open); err != nil {
		k.endMachine(ctx)
		return err
	}
	// A registration that has begun goes on when the slot closes. So its end is
	// always known, and the runner is removed below.
	k.registeredAt = time.Now()
	justInTime, err := k.Registrar.Register(ctx, k.Description)
	if justInTime.Name != "" {
		k.Registered = append(k.Registered, justInTime.Name)
	}
	if err != nil {
		k.removeRegistered(ctx)
		return err
	}
	k.Log.Printf("slot %s: the runner %s waits for a job", k.Name, justInTime.Name)
	err = k.takeOneJob(ctx, open, justInTime)
	// The registration goes first. Otherwise GitHub could send a job to a
	// runner whose machine is gone.
	k.removeRegistered(ctx)
	if k.Data == "" {
		k.endMachine(ctx)
	}
	return err
}

// takeOneJob returns when the job of the runner has ended. When the slot closes,
// a runner that still waits for its job is removed instead.
func (k *keeper) takeOneJob(ctx, open context.Context, justInTime registration.JustInTime) error {
	waiting, leave := context.WithCancel(ctx)
	defer leave()
	ended := make(chan error, 1)
	go func() { ended <- k.machine.TakeOneJob(waiting, justInTime.Config) }()
	select {
	case err := <-ended:
		return err
	case <-open.Done():
	}
	told := false
	for ctx.Err() == nil {
		err := k.Registrar.Remove(ctx, justInTime.Name)
		if err == nil {
			// GitHub knows the runner no more, so no job can come or be lost.
			k.Registered = slices.DeleteFunc(k.Registered, func(name string) bool { return name == justInTime.Name })
			k.endMachine(ctx)
			leave()
			<-ended
			return nil
		}
		if !errors.Is(err, registration.ErrBusy) {
			k.Log.Printf("slot %s: %v; the next try is in %s", k.Name, err, askAgain)
		} else if !told {
			k.Log.Printf("slot %s: closes when the job on its runner has ended", k.Name)
			k.Waits()
			told = true
		}
		select {
		case err := <-ended:
			return err
		case <-time.After(askAgain):
		}
	}
	return <-ended
}

// startMachine starts the machine when none is there that can take a job.
func (k *keeper) startMachine(ctx context.Context) error {
	if k.machine != nil {
		err := k.waitUntilFree(ctx)
		// Without the second part, a slot that closes would end a job that
		// still runs.
		if err == nil || ctx.Err() != nil {
			return err
		}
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
	for _, name := range k.Registered {
		if err := k.Registrar.Remove(ctx, name); err != nil {
			left = append(left, name)
			if !errors.Is(err, registration.ErrBusy) {
				k.Log.Printf("slot %s: removing the runner %s: %v", k.Name, name, err)
			}
		}
	}
	k.Registered = left
}
