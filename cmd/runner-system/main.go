// Command runner-system starts and stops the runner system on a computer, and
// resets a runner. It is the program of the image of the runner system. The same
// program is the runner system itself, inside its outer machine.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/place"
)

const usage = `Usage, in the folder that holds configuration.yaml:

  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "${PWD}:/configuration" IMAGE COMMAND

Commands:
  start            Starts the runner system.
  stop             Takes no new jobs, waits for the running ones, and stops.
  stop --force     Stops at once. Running jobs are broken.
  reset RUNNER     Throws a persisted runner away with everything on it, and makes
                   a fresh one. It waits for a running job. With --force, the job
                   is broken.
  logs             Prints what the runner system says.
  remove           Removes everything that a stopped runner system keeps.

With --name NAME, every command is for another runner system on the same computer.
`

const (
	// configurationFolder is where the person hands in the folder with the
	// configuration file.
	configurationFolder = "/configuration"
	configurationFile   = "configuration.yaml"
	// lastWait is how long a forced stop waits for the runner system itself.
	// After that, its outer machine ends with everything in it.
	lastWait = time.Minute
)

// call is one command line of the person.
type call struct {
	place     place.Place
	force     bool
	arguments []string
}

// command is one command. It takes exactly the given number of arguments.
type command struct {
	arguments int
	force     bool // whether it takes --force
	run       func(ctx context.Context, c call) error
}

var commands = map[string]command{
	"start":  {0, false, start},
	"stop":   {0, true, stop},
	"reset":  {1, true, reset},
	"logs":   {0, false, logs},
	"remove": {0, false, remove},
}

// main runs a command of the person, or one that runs inside the outer machine.
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	var err error
	if len(os.Args) > 1 && inside[os.Args[1]] != nil {
		err = inside[os.Args[1]](ctx, os.Args[2:])
	} else {
		err = run(ctx, os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run finds the command of the person and runs it.
func run(ctx context.Context, line []string) error {
	var c call
	var system string
	flags := flag.NewFlagSet("runner-system", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&system, "name", "runner-system", "")
	flags.BoolVar(&c.force, "force", false, "")
	// An option may stand before and after an argument.
	for rest := line; len(rest) > 0; {
		if err := flags.Parse(rest); err != nil {
			return wrong(err)
		}
		if rest = flags.Args(); len(rest) > 0 {
			c.arguments, rest = append(c.arguments, rest[0]), rest[1:]
		}
	}
	if len(c.arguments) == 0 {
		return wrong(errors.New("a command is missing"))
	}
	name := c.arguments[0]
	c.arguments = c.arguments[1:]
	command, known := commands[name]
	switch {
	case !known:
		return wrong(fmt.Errorf("there is no command %q", name))
	case len(c.arguments) != command.arguments:
		return wrong(fmt.Errorf("the command %q takes %d arguments", name, command.arguments))
	case c.force && !command.force:
		return wrong(fmt.Errorf("the command %q takes no --force", name))
	}
	c.place = placeOf(system)
	if err := c.place.CheckName(); err != nil {
		return err
	}
	return command.run(ctx, c)
}

// placeOf gives the place of the runner system with the given name. The other
// parts lie in the image of this command.
func placeOf(name string) place.Place {
	return place.Place{Name: name, Programs: "/usr/local/lib/runner-system", EnvironmentFile: "/usr/local/share/basic-environment.tar"}
}

// wrong adds the usage to an error in a command line.
func wrong(err error) error {
	return fmt.Errorf("%w\n\n%s", err, usage)
}

// start reads the configuration and starts the runner system.
//
// The outer machine gets folders of the volume, and the Docker of the computer
// takes them by their path on the computer. So the start goes on in a second
// container, which has the volume at just this path.
func start(ctx context.Context, c call) error {
	handed, err := readConfiguration()
	if err != nil {
		return err
	}
	state, err := c.place.State(ctx)
	if err != nil {
		return err
	}
	if state == place.Running {
		if err := c.place.Ask(ctx, os.Stdout, "ready"); err != nil {
			return fmt.Errorf("the runner system is there, but it takes no commands: %w", err)
		}
		fmt.Println("The runner system runs already. A changed configuration counts after a stop and a start.")
		return nil
	}
	folder, err := c.place.Volume(ctx)
	if err != nil {
		return err
	}
	self, err := place.ThisContainer(ctx)
	if err != nil {
		return err
	}
	input, err := json.Marshal(handed)
	if err != nil {
		return err
	}
	fmt.Println("Starting the runner system.")
	second := exec.CommandContext(ctx, "docker", "run", "--rm", "--interactive", "--volumes-from", self.ID,
		"--volume", c.place.Name+":"+folder, self.Image, "start-in-volume", c.place.Name, folder)
	second.Stdin, second.Stdout, second.Stderr = strings.NewReader(string(input)), os.Stdout, os.Stderr
	// Docker passes the signal on, and the second container cleans up.
	second.Cancel = func() error { return second.Process.Signal(os.Interrupt) }
	second.WaitDelay = lastWait
	if err := second.Run(); err != nil {
		return errors.New("the runner system did not start")
	}
	fmt.Printf("The runner system runs and offers %s.\n", offer(handed.Configuration.Slots))
	return nil
}

// readConfiguration reads the configuration file and the key of the app.
func readConfiguration() (place.HandOver, error) {
	c, err := configuration.Read(filepath.Join(configurationFolder, configurationFile))
	if errors.Is(err, os.ErrNotExist) {
		return place.HandOver{}, fmt.Errorf("there is no file %s in the folder that is handed in at %s", configurationFile, configurationFolder)
	}
	if err != nil {
		return place.HandOver{}, err
	}
	key, err := os.ReadFile(c.GitHub.App.PrivateKeyFile)
	if err != nil {
		return place.HandOver{}, fmt.Errorf("reading the private key of the app, which must lie in the folder of the configuration file: %w", err)
	}
	return place.HandOver{Configuration: c, Key: key}, nil
}

// offer says which runners there are.
func offer(slots configuration.Slots) string {
	parts := []string{}
	switch {
	case slots.Ephemeral == 1:
		parts = append(parts, "1 ephemeral runner")
	case slots.Ephemeral > 1:
		parts = append(parts, fmt.Sprintf("%d ephemeral runners", slots.Ephemeral))
	}
	for _, s := range slots.Persisted {
		parts = append(parts, fmt.Sprintf("the persisted runner %q", s.Name))
	}
	return strings.Join(parts, ", ")
}

// stop stops the runner system and ends its outer machine.
func stop(ctx context.Context, c call) error {
	state, err := c.place.State(ctx)
	if err != nil {
		return err
	}
	switch state {
	case place.Gone:
		fmt.Println("The runner system does not run.")
		return nil
	case place.Running:
		if err := askToStop(ctx, c); err != nil {
			return err
		}
	}
	// From here on, nothing may be left half done.
	if err := c.place.End(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	fmt.Println("The runner system has stopped.")
	return nil
}

// askToStop returns when the outer machine can end.
func askToStop(ctx context.Context, c call) error {
	if !c.force {
		fmt.Println("The runner system takes no new jobs.")
		if err := c.place.Ask(ctx, os.Stdout, "stop"); err != nil {
			if ctx.Err() != nil {
				return errors.New("the stop goes on, and the runner system stays idle at its end; \"stop\" again finishes it")
			}
			return fmt.Errorf("%w\nthe runner system did not stop; \"stop --force\" ends it in any case", err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, lastWait)
	defer cancel()
	if err := c.place.Ask(ctx, os.Stdout, "stop", "--force"); err != nil {
		fmt.Printf("The runner system did not end by itself: %v\n", err)
	}
	return nil
}

// reset resets one persisted runner.
func reset(ctx context.Context, c call) error {
	if err := mustRun(ctx, c, "start it, and then reset the runner"); err != nil {
		return err
	}
	// After the dashes, a name that looks like an option is a name.
	if err := c.place.Ask(ctx, os.Stdout, "reset", fmt.Sprintf("--force=%t", c.force), "--", c.arguments[0]); err != nil {
		return err
	}
	fmt.Printf("Everything on the runner %q is gone.\n", c.arguments[0])
	return nil
}

// logs prints the log of the running runner system.
func logs(ctx context.Context, c call) error {
	if err := mustRun(ctx, c, "its log ended with it"); err != nil {
		return err
	}
	return c.place.Logs(ctx, os.Stdout)
}

// mustRun fails when the runner system does not run.
func mustRun(ctx context.Context, c call, advice string) error {
	state, err := c.place.State(ctx)
	if err == nil && state != place.Running {
		err = fmt.Errorf("the runner system does not run; %s", advice)
	}
	return err
}

// remove removes what a stopped runner system keeps.
func remove(ctx context.Context, c call) error {
	state, err := c.place.State(ctx)
	if err != nil {
		return err
	}
	switch state {
	case place.Running, place.Unfinished:
		return errors.New("the runner system runs; stop it first")
	case place.Ended:
		if err := c.place.End(ctx); err != nil {
			return err
		}
	}
	if err := c.place.Remove(ctx); err != nil {
		return err
	}
	fmt.Println("Nothing of the runner system runs or is kept on this computer, besides two images in its Docker. When you need them no more, remove them with:")
	images, err := c.place.Images(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("  docker image rm %s\n", strings.Join(images, " "))
	return nil
}
