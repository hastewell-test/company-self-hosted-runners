package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/registry"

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
	config := exec.CommandContext(ctx, "docker", "compose", "--file", projectFile, "config", "--images")
	config.Stderr = os.Stderr
	output, err := config.Output()
	if err != nil {
		return nil, fmt.Errorf("could not read which images the runner images project names: %w", err)
	}
	references := slices.Compact(slices.Sorted(slices.Values(strings.Fields(string(output)))))
	if len(references) == 0 {
		return nil, fmt.Errorf("the runner images project names no image")
	}
	return references, nil
}

func chooseRunnerImages(
	ctx context.Context, pullPolicy string, client *registry.Client, references []string, saved savedCopy,
) ([]runnerImage, error) {
	var images []runnerImage
	for _, text := range references {
		image, err := chooseRunnerImage(ctx, pullPolicy, client, text, saved)
		if err != nil {
			return nil, err
		}
		images = append(images, image)
	}
	return images, nil
}

func chooseRunnerImage(
	ctx context.Context, pullPolicy string, client *registry.Client, text string, saved savedCopy,
) (runnerImage, error) {
	named, err := reference.ParseDockerRef(text)
	if err != nil {
		return runnerImage{}, fmt.Errorf("could not read the runner image name %q: %w", text, err)
	}
	image := runnerImage{reference: text, named: named}
	savedDigest, isSaved := saved.digests[text]
	if digested, isDigested := named.(reference.Digested); isDigested {
		image.digest = digested.Digest().String()
		return image, nil
	}
	if pullPolicy == pullMissing && isSaved {
		image.digest = savedDigest
		return image, nil
	}
	found, err := client.Find(ctx, named)
	switch {
	case ctx.Err() != nil:
		return image, ctx.Err()
	case err == nil:
		image.digest, image.found = found.Digest.String(), &found
	case isSaved:
		log.Info(
			"could not ask the registry for the newest version of a runner image, so its saved version stays",
			"image", text, "error", err,
		)
		image.digest = savedDigest
	default:
		return image, fmt.Errorf("could not find the runner image %s, and it has no saved copy: %w", text, err)
	}
	return image, nil
}

func digestsText(images []runnerImage) string {
	var text strings.Builder
	for _, image := range images {
		fmt.Fprintf(&text, "%s %s\n", image.reference, image.digest)
	}
	return text.String()
}
