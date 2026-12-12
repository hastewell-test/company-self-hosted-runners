package main

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"

	"company-self-hosted-runners/blocks/go-library/command"
	"company-self-hosted-runners/blocks/go-library/imagelayout"
)

const rootlessUser = "rootless"

var errDockerDoesNotAnswer = errors.New("the sandbox's Docker does not answer")

type imageOfName struct {
	held   bool
	digest string
}

func asRootless(ctx context.Context, name string, arguments ...string) (*exec.Cmd, error) {
	return command.AsUser(ctx, rootlessUser, name, arguments...)
}

func dockerAnswers(ctx context.Context) bool {
	info, err := asRootless(ctx, "docker", "info")
	return err == nil && info.Run() == nil
}

func imageNamedBy(ctx context.Context, reference string) (imageOfName, error) {
	inspect, err := asRootless(ctx, "docker", "image", "inspect", "--format", "{{.Descriptor.digest}}", reference)
	if err != nil {
		return imageOfName{}, err
	}
	answer, err := inspect.Output()
	if err == nil {
		digest := strings.TrimRight(string(answer), "\n")
		if !imagelayout.IsDigest(digest) {
			digest = ""
		}
		return imageOfName{held: true, digest: digest}, nil
	}
	if dockerAnswers(ctx) {
		return imageOfName{}, nil
	}
	return imageOfName{}, errDockerDoesNotAnswer
}

func loadLayout(ctx context.Context, layout string) error {
	load, err := asRootless(ctx, "docker", "load", "--quiet")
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
