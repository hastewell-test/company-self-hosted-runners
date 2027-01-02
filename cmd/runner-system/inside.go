package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"

	"company-self-hosted-runners/internal/connection/access"
	"company-self-hosted-runners/internal/control"
	"company-self-hosted-runners/internal/operation"
	"company-self-hosted-runners/internal/place"
	"company-self-hosted-runners/internal/runner"
)

// controlSocket is where the runner system takes the commands. It lies in the
// container of the runner system, where nothing else runs.
const controlSocket = "/run/runner-system.sock"

// inside holds the commands that the commands of the person use. They run in the
// second container of a start, and in the container of the runner system.
var inside = map[string]func(ctx context.Context, arguments []string) error{
	"start-in-volume": startInVolume,
	"keep":            keep,
	"ask":             ask,
}

// startInVolume is the second part of a start. Its arguments are the name of the
// runner system and the path of its volume.
func startInVolume(ctx context.Context, arguments []string) error {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	var handed place.HandOver
	if err := json.Unmarshal(input, &handed); err != nil {
		return err
	}
	return placeOf(arguments[0]).Start(ctx, arguments[1], handed)
}

// keep is the runner system itself. It runs until a stop has ended every slot.
// When it fails, Docker starts it again.
func keep(ctx context.Context, _ []string) error {
	logger := log.New(os.Stderr, "", log.LstdFlags)
	c, err := place.ReadConfiguration()
	if err != nil {
		return err
	}
	a, err := access.New(c.GitHub)
	if err != nil {
		return err
	}
	client, err := a.Client()
	if err != nil {
		return err
	}
	group, err := os.ReadFile("/run/machine-cgroup-parent")
	if err != nil {
		return err
	}
	parts := runner.Parts{
		Isolation:    filepath.Join(place.Programs, "isolation"),
		Programs:     filepath.Join(place.Programs, "inside-a-runner"),
		Image:        place.Environment,
		ControlGroup: strings.TrimSpace(string(group)),
	}
	// After a failure of this program, the machines of the runners still run.
	if err := parts.EndAll(ctx); err != nil {
		return err
	}
	o, err := operation.Start(ctx, c, client, parts, place.Kept, logger)
	if err != nil {
		return err
	}
	if err := os.Remove(controlSocket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", controlSocket)
	if err != nil {
		return err
	}
	return control.Serve(listener, o, o.Ended())
}

// ask sends a command to the runner system in the same container.
func ask(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("ask", flag.ContinueOnError)
	force := flags.Bool("force", false, "")
	if err := flags.Parse(arguments[1:]); err != nil {
		return err
	}
	client := control.Client{Socket: controlSocket, Tell: func(line string) { fmt.Println(line) }}
	switch arguments[0] {
	case "ready":
		return client.WaitUntilReady(ctx)
	case "stop":
		return client.Stop(ctx, *force)
	case "reset":
		return client.Reset(ctx, flags.Arg(0), *force)
	}
	return fmt.Errorf("the runner system takes no command %q", arguments[0])
}
