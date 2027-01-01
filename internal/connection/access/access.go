// Package access holds the key of the app for the runners and makes
// short-lived tokens from it.
//
// The key and the tokens stay inside the runner system. No runner and no job
// gets them.
package access

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/go-github/v94/github"
	"golang.org/x/oauth2"

	"company-self-hosted-runners/internal/configuration"
)

// A token of the installation is renewed when less than this time is left.
const renewBefore = 5 * time.Minute

// An app token (a JWT) lives this long; GitHub takes at most 10 minutes.
const appTokenLifetime = 9 * time.Minute

// A request that GitHub does not answer in this time fails.
const requestTimeout = 30 * time.Second

// Access makes tokens for the place where the runners are registered.
type Access struct {
	clientID string
	key      *rsa.PrivateKey
	place    configuration.GitHub
}

// New reads the key of the app. The key file is read once, here.
func New(g configuration.GitHub) (*Access, error) {
	data, err := os.ReadFile(g.App.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("reading the private key of the app: %w", err)
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM(data)
	if err != nil {
		return nil, fmt.Errorf("the file %q does not hold the private key of a GitHub App: %w", g.App.PrivateKeyFile, err)
	}
	return &Access{clientID: g.App.ClientID, key: key, place: g}, nil
}

// Client gives a client of the GitHub REST API that speaks as the app's
// installation at the place, with a token that is renewed as needed.
func (a *Access) Client() (*github.Client, error) {
	return github.NewClient(github.WithTokenSource(a), github.WithTimeout(requestTimeout))
}

// Token makes a new token of the installation with the one permission that
// registering runners needs at the place. It is the oauth2.TokenSource that
// Client uses; the client keeps the token until shortly before it ends.
func (a *Access) Token() (*oauth2.Token, error) {
	ctx := context.Background()
	apps, err := a.appClient()
	if err != nil {
		return nil, err
	}
	installationID, err := a.installationID(ctx, apps)
	if err != nil {
		return nil, err
	}
	request := github.CreateInstallationTokenRequest{Permissions: a.permissions()}
	if a.place.Repository.IsSet() {
		request.Repositories = []string{a.place.Repository.Name}
	}
	token, _, err := apps.Apps.CreateInstallationToken(ctx, installationID, request)
	if err != nil {
		return nil, fmt.Errorf("getting a token of the app's installation at %s: %w", a.placeName(), err)
	}
	if token.GetToken() == "" || token.GetExpiresAt().IsZero() {
		return nil, errors.New("GitHub answered without a token or without its end")
	}
	return &oauth2.Token{
		AccessToken: token.GetToken(),
		TokenType:   "Bearer",
		Expiry:      token.GetExpiresAt().Add(-renewBefore),
	}, nil
}

// permissions names the one permission that registering needs at the place.
func (a *Access) permissions() *github.InstallationPermissions {
	write := "write"
	if a.place.Repository.IsSet() {
		return &github.InstallationPermissions{Administration: &write}
	}
	return &github.InstallationPermissions{OrganizationSelfHostedRunners: &write}
}

// installationID finds the installation of the app at the place.
func (a *Access) installationID(ctx context.Context, apps *github.Client) (int64, error) {
	var installation *github.Installation
	var err error
	if a.place.Repository.IsSet() {
		installation, _, err = apps.Apps.GetRepositoryInstallation(ctx, a.place.Repository.Owner, a.place.Repository.Name)
	} else {
		installation, _, err = apps.Apps.GetOrganizationInstallation(ctx, a.place.Organization)
	}
	if err != nil {
		return 0, fmt.Errorf("finding the installation of the app at %s: %w", a.placeName(), err)
	}
	if installation.GetID() == 0 {
		return 0, fmt.Errorf("GitHub answered without the id of the installation at %s", a.placeName())
	}
	return installation.GetID(), nil
}

// placeName names the place in a message.
func (a *Access) placeName() string {
	if a.place.Repository.IsSet() {
		return a.place.Repository.String()
	}
	return a.place.Organization
}

// appClient gives a client that speaks as the app itself, with a fresh JWT.
func (a *Access) appClient() (*github.Client, error) {
	now := time.Now()
	claims := jwt.RegisteredClaims{
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)), // allows for a clock that is a little behind
		ExpiresAt: jwt.NewNumericDate(now.Add(appTokenLifetime)),
		Issuer:    a.clientID,
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(a.key)
	if err != nil {
		return nil, fmt.Errorf("signing the app token: %w", err)
	}
	return github.NewClient(github.WithAuthToken(signed), github.WithTimeout(requestTimeout))
}
