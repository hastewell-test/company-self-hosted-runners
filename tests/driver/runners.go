package main

import (
	"context"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/description"
	"company-self-hosted-runners/internal/runner"
	"company-self-hosted-runners/internal/slot"
)

// init adds the commands for the machines of the runners.
func init() {
	commands["start-runner"] = command{"<name of the machine> [data folder]", 1, startRunner}
	commands["take-one-job"] = command{"<name of the machine> [data folder], with the registration on the standard input", 1, takeOneJob}
	commands["remove-data"] = command{"<data folder>", 1, removeData}
	commands["keep-slots"] = command{"<folder of the record> <folder for the data>", 2, keepSlots}
}

// parts are the parts of the runners of a test, which the environment names.
func parts() runner.Parts {
	p := runner.Parts{
		Isolation: os.Getenv("ISOLATION"),
		Programs:  os.Getenv("PROGRAMS"),
		Image:     os.Getenv("IMAGE"),
		Openings:  strings.Fields(os.Getenv("OPENINGS")),
		Output:    os.Stderr,
	}
	if registry, address, given := strings.Cut(os.Getenv("CACHE"), "="); given {
		p.Caches = []runner.Cache{{Registry: registry, Address: address}}
	}
	return p
}

// startRunner starts the machine of a runner and leaves it running.
func startRunner(ctx context.Context, _ configuration.Configuration, arguments []string) error {
	_, err := parts().Start(ctx, arguments[0], dataOf(arguments))
	return err
}

// takeOneJob starts a machine, lets the runner take a job, and ends it.
func takeOneJob(ctx context.Context, _ configuration.Configuration, arguments []string) error {
	registration, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	machine, err := parts().Start(ctx, arguments[0], dataOf(arguments))
	if err != nil {
		return err
	}
	defer machine.End(ctx)
	return machine.TakeOneJob(ctx, string(registration))
}

// removeData removes the data of a persisted runner.
func removeData(ctx context.Context, _ configuration.Configuration, arguments []string) error {
	return parts().RemoveData(ctx, arguments[0])
}

// dataOf gives the data folder of the arguments, or none.
func dataOf(arguments []string) string {
	if len(arguments) > 1 {
		return arguments[1]
	}
	return ""
}

// keepSlots keeps the slots of the configuration until the driver gets a
// signal to end.
func keepSlots(ctx context.Context, c configuration.Configuration, arguments []string) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	describer, err := description.NewDescriber(c)
	if err != nil {
		return err
	}
	var slots sync.WaitGroup
	keep := func(name string, d description.Description, data string) {
		s := slot.Slot{Name: name, Description: d, Data: data, Parts: parts(), Registrar: registrar, Log: log.Default()}
		slots.Go(func() { s.Keep(ctx) })
	}
	for n := range c.Slots.Ephemeral {
		name := "test-ephemeral-" + strconv.Itoa(n+1)
		keep(name, describer.Ephemeral(), "")
	}
	for _, s := range c.Slots.Persisted {
		keep("test-"+s.Name, describer.Persisted(s.Name), filepath.Join(arguments[1], s.Name))
	}
	slots.Wait()
	return nil
}
