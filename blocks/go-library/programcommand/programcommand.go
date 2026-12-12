package programcommand

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/health"
)

type Command struct {
	run func(ctx context.Context, log *slog.Logger, failureMessage string)
}

func RunOnce[S any](readSettings func(context.Context) (S, error), work func(context.Context, S) error) Command {
	return Command{run: func(ctx context.Context, log *slog.Logger, failureMessage string) {
		runOnce(ctx, log, failureMessage, readSettings, work)
	}}
}

func KeepRunning[S any](
	readSettings func(context.Context) (S, error), work func(context.Context, S, *health.Problems) error,
) Command {
	return Command{run: func(ctx context.Context, log *slog.Logger, failureMessage string) {
		keepRunning(ctx, log, failureMessage, readSettings, work)
	}}
}

func RunTheOneNamedByTheArgument(log *slog.Logger, failureMessage string, commands map[string]Command) {
	if len(os.Args) == 2 {
		if command, found := commands[os.Args[1]]; found {
			command.Run(log, failureMessage)
			return
		}
	}
	log.Error(
		"stopped, because the command is none of "+strings.Join(slices.Sorted(maps.Keys(commands)), ", "),
		"arguments", os.Args[1:],
	)
	os.Exit(1)
}

func (c Command) Run(log *slog.Logger, failureMessage string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c.run(ctx, log, failureMessage)
}

func runOnce[S any](
	ctx context.Context, log *slog.Logger, failureMessage string,
	readSettings func(context.Context) (S, error), work func(context.Context, S) error,
) {
	settings, err := readSettings(ctx)
	switch {
	case errors.Is(err, context.Canceled):
		stopBecause(log, "stopped before it had read its settings", err)
	case err != nil:
		stopBecause(log, "stopped, because a setting is wrong", err)
	}
	if err := work(ctx, settings); err != nil {
		stopBecause(log, failureMessage, err)
	}
}

func keepRunning[S any](
	ctx context.Context, log *slog.Logger, failureMessage string,
	readSettings func(context.Context) (S, error), work func(context.Context, S, *health.Problems) error,
) {
	problems, err := health.NewProblems(log)
	if err != nil {
		stopBecause(log, "stopped, because it cannot record problems for the health check", err)
	}
	settings, err := readSettings(ctx)
	if err != nil {
		problems.WaitUntilStoppedBecauseSettingsAreUnusable(ctx, err)
		return
	}
	if err := work(ctx, settings, problems); err != nil && ctx.Err() == nil {
		stopBecause(log, failureMessage, err)
	}
}

func stopBecause(log *slog.Logger, message string, err error) {
	log.Error(message, "error", err)
	os.Exit(1)
}
