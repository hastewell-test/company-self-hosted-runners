package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

const registrationTokenRefreshMargin = 5 * time.Minute

type registrationTokens struct {
	token        string
	refreshAfter time.Time
}

func (t *registrationTokens) get(ctx context.Context, app githubapp.App, configURL string) (string, error) {
	if t.token != "" && time.Now().Before(t.refreshAfter) {
		return t.token, nil
	}
	placePath, err := githubapp.PlaceAPIPath(configURL)
	if err != nil {
		return "", err
	}
	accessToken, err := app.AccessToken(ctx, configURL)
	if err != nil {
		return "", err
	}
	defer githubapp.RevokeAccessToken(ctx, accessToken)
	var answer struct {
		Token     string
		ExpiresAt time.Time `json:"expires_at"`
	}
	status, err := githubapp.CallAPI(
		ctx, http.MethodPost, placePath+"/actions/runners/registration-token", accessToken, &answer,
	)
	if err != nil {
		return "", fmt.Errorf("could not ask GitHub for a registration token: %w", err)
	}
	if status != http.StatusCreated || answer.Token == "" {
		return "", fmt.Errorf(
			"could not get a registration token (GitHub answered %d %s)", status, http.StatusText(status),
		)
	}
	t.token, t.refreshAfter = answer.Token, answer.ExpiresAt.Add(-registrationTokenRefreshMargin)
	return t.token, nil
}

func (t *registrationTokens) forget() {
	t.token = ""
}
