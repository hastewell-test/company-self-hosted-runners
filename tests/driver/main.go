// Command driver lets the tests run the parts of the runner system from
// outside. It is test code and no part of the product.
//
// Every command takes the configuration file first and prints its answer as
// JSON. A failure goes to the error output with exit status 1.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/google/go-github/v94/github"
	"golang.org/x/oauth2"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/connection/access"
	"company-self-hosted-runners/internal/connection/registration"
	"company-self-hosted-runners/internal/description"
)

// command is one command of the driver. Its arguments come after the
// configuration file.
type command struct {
	arguments string
	// A command takes at least this many arguments.
	least int
	run   func(ctx context.Context, c configuration.Configuration, arguments []string) error
}

var commands = map[string]command{
	"configuration":     {"", 0, printConfiguration},
	"describe":          {"ephemeral | persisted <slot>", 1, describe},
	"token":             {"", 0, makeToken},
	"renewal":           {"", 0, countRenewals},
	"register":          {"<folder of the record> <file for the configuration of the runner> ephemeral | persisted <slot>", 3, register},
	"has-job":           {"<folder of the record> <name>", 2, hasJob},
	"remove":            {"<folder of the record> <name>", 2, remove},
	"remove-leftovers":  {"<folder of the record> [names of the runners that are alive]", 1, removeLeftovers},
	"check-own-labels":  {"<folder of the record>", 1, checkOwnLabels},
	"runners-on-github": {"", 0, runnersOnGitHub},
	"runners-of-group":  {"<name of the group>", 1, runnersOfGroup},
}

// main runs the command that the arguments name.
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run finds the command and gives it the configuration.
func run(arguments []string) error {
	if len(arguments) < 2 {
		return errors.New("usage: driver <command> <configuration file> [arguments]")
	}
	name, file, rest := arguments[0], arguments[1], arguments[2:]
	command, known := commands[name]
	if !known {
		return fmt.Errorf("unknown command %q", name)
	}
	if len(rest) < command.least {
		return fmt.Errorf("usage: driver %s <configuration file> %s", name, command.arguments)
	}
	c, err := configuration.Read(file)
	if err != nil {
		return err
	}
	return command.run(context.Background(), c, rest)
}

// printConfiguration prints the configuration as the other parts get it.
func printConfiguration(_ context.Context, c configuration.Configuration, _ []string) error {
	return printJSON(c)
}

// describe prints the description of one runner.
func describe(_ context.Context, c configuration.Configuration, kind []string) error {
	d, err := descriptionOf(c, kind)
	if err != nil {
		return err
	}
	return printJSON(d)
}

// makeToken makes a token and prints what is no secret of it.
func makeToken(_ context.Context, c configuration.Configuration, _ []string) error {
	a, err := access.New(c.GitHub)
	if err != nil {
		return err
	}
	token, err := a.Token()
	if err != nil {
		return err
	}
	return printJSON(map[string]any{"expires": token.Expiry, "type": token.TokenType})
}

// countRenewals sends two requests with a token that holds, and two with a
// token that has ended, and prints how many tokens were made each time.
func countRenewals(ctx context.Context, c configuration.Configuration, _ []string) error {
	a, err := access.New(c.GitHub)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	for name, lifetime := range map[string]time.Duration{"holds": time.Hour, "ended": -time.Hour} {
		source := &countingSource{access: a, lifetime: lifetime}
		client, err := github.NewClient(github.WithTokenSource(source))
		if err != nil {
			return err
		}
		for range 2 {
			if _, _, err := client.Actions.ListOrganizationRunners(ctx, c.GitHub.Organization, nil); err != nil {
				return err
			}
		}
		counts[name] = source.made
	}
	return printJSON(counts)
}

// countingSource makes real tokens, says that they end after the lifetime, and
// counts them.
type countingSource struct {
	access   *access.Access
	lifetime time.Duration
	made     int
}

// Token makes one token.
func (s *countingSource) Token() (*oauth2.Token, error) {
	token, err := s.access.Token()
	if err != nil {
		return nil, err
	}
	s.made++
	token.Expiry = time.Now().Add(s.lifetime)
	return token, nil
}

// register registers a runner, keeps its configuration in the file, and prints
// its name. It also prints the name that comes back with an error.
func register(ctx context.Context, c configuration.Configuration, arguments []string) error {
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	d, err := descriptionOf(c, arguments[2:])
	if err != nil {
		return err
	}
	runner, err := registrar.Register(ctx, d)
	if err != nil {
		if runner.Name != "" {
			return errors.Join(err, printJSON(map[string]string{"stays": runner.Name}))
		}
		return err
	}
	if err := os.WriteFile(arguments[1], []byte(runner.Config), 0o600); err != nil {
		return err
	}
	return printJSON(map[string]string{"name": runner.Name})
}

// hasJob prints whether a runner has a job.
func hasJob(ctx context.Context, c configuration.Configuration, arguments []string) error {
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	busy, err := registrar.HasJob(ctx, arguments[1])
	if err != nil {
		return err
	}
	return printJSON(map[string]bool{"has-job": busy})
}

// remove removes a runner.
func remove(ctx context.Context, c configuration.Configuration, arguments []string) error {
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	return registrar.Remove(ctx, arguments[1])
}

// removeLeftovers does what a start does after a hard stop.
func removeLeftovers(ctx context.Context, c configuration.Configuration, arguments []string) error {
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	return registrar.RemoveLeftovers(ctx, arguments[1:])
}

// checkOwnLabels checks the own labels of the persisted slots.
func checkOwnLabels(ctx context.Context, c configuration.Configuration, arguments []string) error {
	registrar, err := newRegistrar(c, arguments[0])
	if err != nil {
		return err
	}
	var names []string
	for _, slot := range c.Slots.Persisted {
		names = append(names, slot.Name)
	}
	return registrar.CheckOwnLabels(ctx, names)
}

// runnersOnGitHub prints the runners of the organization, asked from GitHub
// without the code under test.
func runnersOnGitHub(ctx context.Context, c configuration.Configuration, _ []string) error {
	client, err := newClient(c)
	if err != nil {
		return err
	}
	runners := []*github.Runner{}
	for runner, err := range client.Actions.ListOrganizationRunnersIter(ctx, c.GitHub.Organization, nil) {
		if err != nil {
			return err
		}
		runners = append(runners, runner)
	}
	return printJSON(runners)
}

// runnersOfGroup prints the names of the runners in a runner group, asked from
// GitHub without the code under test.
func runnersOfGroup(ctx context.Context, c configuration.Configuration, arguments []string) error {
	client, err := newClient(c)
	if err != nil {
		return err
	}
	groups, _, err := client.Actions.ListOrganizationRunnerGroups(ctx, c.GitHub.Organization, nil)
	if err != nil {
		return err
	}
	names := []string{}
	for _, group := range groups.RunnerGroups {
		if group.GetName() != arguments[0] {
			continue
		}
		runners, _, err := client.Actions.ListRunnerGroupRunners(ctx, c.GitHub.Organization, group.GetID(), &github.ListOptions{PerPage: 100})
		if err != nil {
			return err
		}
		for _, runner := range runners.Runners {
			names = append(names, runner.GetName())
		}
	}
	return printJSON(names)
}

// descriptionOf makes the description of the runner that the arguments name.
func descriptionOf(c configuration.Configuration, kind []string) (description.Description, error) {
	describer, err := description.NewDescriber(c)
	if err != nil {
		return description.Description{}, err
	}
	switch {
	case len(kind) == 1 && kind[0] == "ephemeral":
		return describer.Ephemeral(), nil
	case len(kind) == 2 && kind[0] == "persisted":
		return describer.Persisted(kind[1]), nil
	}
	return description.Description{}, errors.New("a runner is named with: ephemeral | persisted <slot>")
}

// newClient makes a client of GitHub with the key of the configuration. When
// STAND_IN holds an address, it makes a client of the stand-in with no key.
func newClient(c configuration.Configuration) (*github.Client, error) {
	if address := os.Getenv("STAND_IN"); address != "" {
		return github.NewClient(github.WithURLs(&address, nil))
	}
	a, err := access.New(c.GitHub)
	if err != nil {
		return nil, err
	}
	return a.Client()
}

// newRegistrar makes a registrar with its record in the given folder.
func newRegistrar(c configuration.Configuration, folder string) (*registration.Registrar, error) {
	client, err := newClient(c)
	if err != nil {
		return nil, err
	}
	return registration.New(client, c.GitHub, folder)
}

// printJSON prints an answer.
func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
