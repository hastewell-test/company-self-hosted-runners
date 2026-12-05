package main

import (
	"context"
	"fmt"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

func scaleSetClient(ctx context.Context, app githubapp.App, configURL string) (*scaleset.Client, error) {
	installationID, err := app.InstallationID(ctx, configURL)
	if err != nil {
		return nil, err
	}
	client, err := scaleset.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: configURL,
		InstallationID:  installationID,
		SystemInfo:      systemInfo,
	}, scaleset.JWTProviderFunc(app.JWT))
	if err != nil {
		return nil, fmt.Errorf("could not make the GitHub client: %w", err)
	}
	return client, nil
}
