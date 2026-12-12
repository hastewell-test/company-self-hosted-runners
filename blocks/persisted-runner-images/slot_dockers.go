package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"company-self-hosted-runners/blocks/go-library/command"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
)

const rootlessUser = "rootless"

type slotDocker struct {
	name         string
	run          func(ctx context.Context, name string, arguments ...string) (*exec.Cmd, error)
	pulledRecord string
	madeRecord   string
}

type imageOfName struct {
	held   bool
	digest string
	names  []string
}

var errDockerRefusedRemoval = errors.New("the Docker refused to remove the image")

func asRootless(ctx context.Context, name string, arguments ...string) (*exec.Cmd, error) {
	return command.AsUser(ctx, rootlessUser, name, arguments...)
}

func (d slotDocker) docker(ctx context.Context, arguments ...string) (*exec.Cmd, error) {
	return d.run(ctx, "docker", arguments...)
}

func (d slotDocker) answers(ctx context.Context) bool {
	info, err := d.docker(ctx, "info")
	return err == nil && info.Run() == nil
}

func (d slotDocker) imageNamedBy(ctx context.Context, reference string) (imageOfName, error) {
	inspect, err := d.docker(ctx, "image", "inspect", "--format",
		"{{.Descriptor.digest}}{{range .RepoTags}} {{.}}{{end}}", reference)
	if err != nil {
		return imageOfName{}, err
	}
	answer, err := inspect.Output()
	if err == nil {
		fields := strings.Fields(string(answer))
		named := imageOfName{held: true}
		if len(fields) > 0 && imagelayout.IsDigest(fields[0]) {
			named.digest, named.names = fields[0], fields[1:]
		}
		return named, nil
	}
	if d.answers(ctx) {
		return imageOfName{}, nil
	}
	return imageOfName{}, fmt.Errorf("the %s Docker does not answer", d.name)
}

func (d slotDocker) removeImage(ctx context.Context, reference string) error {
	remove, err := d.docker(ctx, "image", "rm", reference)
	if err != nil {
		return err
	}
	var refusal strings.Builder
	remove.Stderr = &refusal
	if remove.Run() == nil {
		return nil
	}
	if d.answers(ctx) {
		return fmt.Errorf("%w: %s", errDockerRefusedRemoval, strings.TrimSpace(refusal.String()))
	}
	return fmt.Errorf("the %s Docker does not answer", d.name)
}

func (d slotDocker) loadLayout(ctx context.Context, layout string) error {
	load, err := d.docker(ctx, "load", "--quiet")
	if err != nil {
		return err
	}
	load.Stderr = os.Stderr
	stream, err := load.StdinPipe()
	if err != nil {
		return err
	}
	if err := load.Start(); err != nil {
		return err
	}
	written := writeLayoutAsTar(stream, layout)
	return errors.Join(written, load.Wait())
}

func writeLayoutAsTar(stream io.WriteCloser, layout string) error {
	archive := tar.NewWriter(stream)
	if err := archive.AddFS(os.DirFS(layout)); err != nil {
		return errors.Join(err, stream.Close())
	}
	return errors.Join(archive.Close(), stream.Close())
}
