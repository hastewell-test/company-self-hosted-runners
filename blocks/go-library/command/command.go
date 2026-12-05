package command

import (
	"context"
	"os"
	"os/exec"
)

func RunQuietly(ctx context.Context, name string, arguments ...string) error {
	command := exec.CommandContext(ctx, name, arguments...)
	command.Stderr = os.Stderr
	return command.Run()
}
