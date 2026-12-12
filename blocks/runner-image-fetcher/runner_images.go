package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/command"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type runnerImage struct {
	reference string
	named     reference.Named
	digest    string
	found     *v1.Descriptor
}

func readRunnerImageReferences(ctx context.Context, projectFile string) ([]string, error) {
	config := command.New(ctx, "docker", "compose", "--file", projectFile, "config", "--images")
	var reason strings.Builder
	config.Stderr = io.MultiWriter(os.Stderr, &reason)
	output, err := config.Output()
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("stopped while reading which images the runner images project names: %w", ctx.Err())
	case err != nil && strings.TrimSpace(reason.String()) != "":
		return nil, fmt.Errorf(
			"could not read which images the runner images project names: %w: %s", err, strings.TrimSpace(reason.String()),
		)
	case err != nil:
		return nil, fmt.Errorf("could not read which images the runner images project names: %w", err)
	}
	references := slices.Compact(slices.Sorted(slices.Values(strings.Fields(string(output)))))
	if len(references) == 0 {
		return nil, fmt.Errorf("the runner images project names no image")
	}
	return references, nil
}

func chooseRunnerImages(
	ctx context.Context, check *registryCheck, references []string, saved savedCopy,
) (images []runnerImage, savedVersionsStay error, err error) {
	var notAsked []error
	for _, text := range references {
		image, notAskedForImage, err := chooseRunnerImage(ctx, check, text, saved)
		if err != nil {
			return nil, nil, err
		}
		images = append(images, image)
		if notAskedForImage != nil {
			notAsked = append(notAsked, notAskedForImage)
		}
	}
	return images, errors.Join(notAsked...), nil
}

func chooseRunnerImage(
	ctx context.Context, check *registryCheck, text string, saved savedCopy,
) (image runnerImage, savedVersionStays error, err error) {
	named, err := reference.ParseDockerRef(text)
	if err != nil {
		return runnerImage{}, nil, fmt.Errorf("could not read the runner image name %q: %w", text, err)
	}
	image = runnerImage{reference: text, named: named}
	savedDigest, isSaved := saved.digests[text]
	if digested, isDigested := named.(reference.Digested); isDigested {
		image.digest = digested.Digest().String()
		return image, nil, nil
	}
	found, err := check.find(ctx, named)
	switch {
	case ctx.Err() != nil:
		return image, nil, ctx.Err()
	case err == nil:
		image.digest, image.found = found.Digest.String(), &found
	case isSaved:
		image.digest = savedDigest
		return image, fmt.Errorf("could not ask the registry for the newest version of %s: %w", text, err), nil
	default:
		return image, nil, fmt.Errorf("could not find the runner image %s, and it has no saved copy: %w", text, err)
	}
	return image, nil, nil
}

func digestsText(images []runnerImage) string {
	var text strings.Builder
	for _, image := range images {
		fmt.Fprintf(&text, "%s %s\n", image.reference, image.digest)
	}
	return text.String()
}
