package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/control"
	"company-self-hosted-runners/internal/operation"
	"company-self-hosted-runners/internal/runner"
)

// init adds the commands for the machines of the runners.
func init() {
	commands["start-runner"] = command{"<name of the machine> [data folder]", 1, startRunner}
	commands["take-one-job"] = command{"<name of the machine> [data folder], with the registration on the standard input", 1, takeOneJob}
	commands["remove-data"] = command{"<data folder>", 1, removeData}
	commands["run"] = command{"<folder that is kept>", 1, runSystem}
	commands["ask"] = command{"<folder that is kept> ready | stop [--force] | reset <name> [--force]", 2, ask}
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

// runSystem is the runner system in a folder. It takes commands at the socket of the
// folder, and ends at once when the driver gets a signal to end.
func runSystem(ctx context.Context, c configuration.Configuration, arguments []string) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	client, err := newClient(c)
	if err != nil {
		return err
	}
	o, err := operation.Start(ctx, c, client, parts(), arguments[0], log.Default())
	if err != nil {
		return err
	}
	listener, err := net.Listen("unix", socketOf(arguments[0]))
	if err != nil {
		return err
	}
	return control.Serve(listener, o, o.Ended())
}

// socketOf gives the path of the socket in a folder.
func socketOf(folder string) string { return filepath.Join(folder, "socket") }

// ask sends a command to the runner system in a folder.
func ask(ctx context.Context, _ configuration.Configuration, arguments []string) error {
	client := control.Client{Socket: socketOf(arguments[0]), Tell: func(line string) { fmt.Println(line) }}
	force := slices.Contains(arguments, "--force")
	switch arguments[1] {
	case "ready":
		return client.WaitUntilReady(ctx)
	case "stop":
		return client.Stop(ctx, force)
	case "reset":
		return client.Reset(ctx, arguments[2], force)
	}
	return fmt.Errorf("unknown command %q", arguments[1])
}
