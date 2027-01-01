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
	"strconv"

	"github.com/google/go-github/v94/github"

	"github.com/hastewell/company-self-hosted-runners/internal/configuration"
	"github.com/hastewell/company-self-hosted-runners/internal/description"
	"github.com/hastewell/company-self-hosted-runners/internal/githubaccess"
	"github.com/hastewell/company-self-hosted-runners/internal/registration"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: driver <command> <configuration file> [arguments]")
	}
	command, file, rest := args[0], args[1], args[2:]
	c, err := configuration.Read(file)
	if err != nil {
		return err
	}
	if command == "configuration" {
		return printJSON(c)
	}
	if command == "describe" {
		return describe(c, rest)
	}
	return withGitHub(context.Background(), c, command, rest)
}

func describe(c configuration.Configuration, rest []string) error {
	describer, err := description.NewDescriber(c)
	if err != nil {
		return err
	}
	switch {
	case len(rest) == 1 && rest[0] == "ephemeral":
		return printJSON(describer.Ephemeral())
	case len(rest) == 2 && rest[0] == "persisted":
		return printJSON(describer.Persisted(rest[1]))
	}
	return errors.New("usage: describe <file> ephemeral | persisted <name>")
}

func withGitHub(ctx context.Context, c configuration.Configuration, command string, rest []string) error {
	access, err := githubaccess.New(c.GitHub)
	if err != nil {
		return err
	}
	if command == "token" {
		token, err := access.Token()
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"expires": token.Expiry, "type": token.TokenType})
	}
	client, err := access.Client()
	if err != nil {
		return err
	}
	if command == "runners-of-group" { // <name of the group>
		if err := needs(rest, 1); err != nil {
			return err
		}
		return runnersOfGroup(ctx, client, c.GitHub.Organization, rest[0])
	}
	registrar := registration.New(client, c.GitHub)
	describer, err := description.NewDescriber(c)
	if err != nil {
		return err
	}
	switch command {
	case "list":
		runners, err := registrar.All(ctx)
		if err != nil {
			return err
		}
		return printJSON(runners)
	case "register-ephemeral": // <name> <record folder> <file for the configuration of the runner>
		if err := needs(rest, 3); err != nil {
			return err
		}
		record, err := openAndAdd(rest[1], rest[0], description.Ephemeral)
		if err != nil {
			return err
		}
		jit, err := registrar.RegisterEphemeral(ctx, rest[0], describer.Ephemeral())
		if err != nil {
			return err
		}
		if err := record.SetID(rest[0], jit.RunnerID); err != nil {
			return err
		}
		if err := os.WriteFile(rest[2], []byte(jit.Config), 0o600); err != nil {
			return err
		}
		return printJSON(map[string]int64{"id": jit.RunnerID})
	case "register-persisted": // <name> <record folder> <file for the token>
		if err := needs(rest, 3); err != nil {
			return err
		}
		if _, err := openAndAdd(rest[1], rest[0], description.Persisted); err != nil {
			return err
		}
		persisted, err := registrar.RegisterPersisted(ctx, rest[0], describer.Persisted(rest[0]))
		if err != nil {
			return err
		}
		if err := os.WriteFile(rest[2], []byte(persisted.Token), 0o600); err != nil {
			return err
		}
		return printJSON(map[string]any{"url": persisted.URL, "arguments": persisted.Arguments})
	case "set-id": // <name> <record folder> <id>
		if err := needs(rest, 3); err != nil {
			return err
		}
		record, err := registration.OpenRecord(rest[1])
		if err != nil {
			return err
		}
		id, err := strconv.ParseInt(rest[2], 10, 64)
		if err != nil {
			return err
		}
		return record.SetID(rest[0], id)
	case "find": // <name>
		if err := needs(rest, 1); err != nil {
			return err
		}
		runner, found, err := registrar.Find(ctx, rest[0])
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"found": found, "runner": runner})
	case "get", "has-job", "remove", "take-no-new-jobs": // <id>
		if err := needs(rest, 1); err != nil {
			return err
		}
		id, err := strconv.ParseInt(rest[0], 10, 64)
		if err != nil {
			return err
		}
		return byID(ctx, registrar, command, id)
	case "remove-leftovers": // <record folder>
		if err := needs(rest, 1); err != nil {
			return err
		}
		record, err := registration.OpenRecord(rest[0])
		if err != nil {
			return err
		}
		if err := registrar.RemoveLeftovers(ctx, record); err != nil {
			return err
		}
		return printJSON(record.Entries())
	case "check-own-labels": // <record folder>
		if err := needs(rest, 1); err != nil {
			return err
		}
		record, err := registration.OpenRecord(rest[0])
		if err != nil {
			return err
		}
		var names []string
		for _, slot := range c.Slots.Persisted {
			names = append(names, slot.Name)
		}
		return registrar.CheckOwnLabels(ctx, record, names)
	}
	return fmt.Errorf("unknown command %q", command)
}

func byID(ctx context.Context, registrar *registration.Registrar, command string, id int64) error {
	switch command {
	case "get":
		runner, found, err := registrar.Get(ctx, id)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"found": found, "runner": runner})
	case "has-job":
		busy, err := registrar.HasJob(ctx, id)
		if err != nil {
			return err
		}
		return printJSON(map[string]bool{"has-job": busy})
	case "remove":
		err := registrar.Remove(ctx, id)
		if errors.Is(err, registration.ErrBusy) {
			return fmt.Errorf("busy: %w", err)
		}
		return err
	default:
		return registrar.TakeNoNewJobs(ctx, id)
	}
}

// runnersOfGroup prints the names of the runners in a runner group of the
// organization, asked from GitHub without the code under test.
func runnersOfGroup(ctx context.Context, client *github.Client, organization, name string) error {
	groups, _, err := client.Actions.ListOrganizationRunnerGroups(ctx, organization, nil)
	if err != nil {
		return err
	}
	names := []string{}
	for _, group := range groups.RunnerGroups {
		if group.GetName() != name {
			continue
		}
		runners, _, err := client.Actions.ListRunnerGroupRunners(ctx, organization, group.GetID(), &github.ListOptions{PerPage: 100})
		if err != nil {
			return err
		}
		for _, runner := range runners.Runners {
			names = append(names, runner.GetName())
		}
	}
	return printJSON(names)
}

func openAndAdd(folder, name string, kind description.Kind) (*registration.Record, error) {
	record, err := registration.OpenRecord(folder)
	if err != nil {
		return nil, err
	}
	return record, record.Add(name, kind)
}

func needs(rest []string, count int) error {
	if len(rest) != count {
		return fmt.Errorf("the command needs %d arguments", count)
	}
	return nil
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
