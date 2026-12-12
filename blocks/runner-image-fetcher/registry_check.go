package main

import (
	"context"
	"fmt"

	"company-self-hosted-runners/blocks/go-library/registry"

	"github.com/distribution/reference"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type registryCheck struct {
	client *registry.Client
	failed map[string]error
}

func newRegistryCheck(client *registry.Client) *registryCheck {
	return &registryCheck{client: client, failed: map[string]error{}}
}

func (c *registryCheck) ask(named reference.Named, call func() error) error {
	domain := reference.Domain(named)
	if failure, failed := c.failed[domain]; failed {
		return fmt.Errorf("the registry is not asked again in this check, because asking it failed: %w", failure)
	}
	err := call()
	if registry.IsRegistryProblem(err) {
		c.failed[domain] = err
	}
	return err
}

func (c *registryCheck) find(ctx context.Context, named reference.Named) (found v1.Descriptor, err error) {
	err = c.ask(named, func() error {
		found, err = c.client.Find(ctx, named)
		return err
	})
	return found, err
}

func (c *registryCheck) describe(
	ctx context.Context, named reference.Named, root v1.Descriptor,
) (described registry.Image, err error) {
	err = c.ask(named, func() error {
		described, err = c.client.Describe(ctx, named, root)
		return err
	})
	return described, err
}

func (c *registryCheck) downloadLayers(
	ctx context.Context, named reference.Named, layers []v1.Descriptor, fileOf func(v1.Descriptor) string,
) error {
	return c.ask(named, func() error {
		return c.client.DownloadLayers(ctx, named, layers, fileOf)
	})
}
