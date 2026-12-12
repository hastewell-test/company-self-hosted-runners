package githubapp

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/setting"

	"github.com/golang-jwt/jwt/v5"
)

const apiAddress = "https://api.github.com/"

var ErrNotInstalled = errors.New("the app is not installed")

type App struct {
	clientID string
	key      *rsa.PrivateKey
	log      *slog.Logger
}

func FromSettings(log *slog.Logger) (App, error) {
	clientID, privateKey := setting.Text("APP_CLIENT_ID"), setting.Text("APP_PRIVATE_KEY")
	if clientID == "" || privateKey == "" {
		return App{}, fmt.Errorf("the setting APP_CLIENT_ID or APP_PRIVATE_KEY is missing")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(privateKey))
	if err != nil {
		return App{}, fmt.Errorf("could not read the private key in the setting APP_PRIVATE_KEY: %w", err)
	}
	return App{clientID: clientID, key: key, log: log}, nil
}

func (a App) JWT(ctx context.Context) (string, error) {
	now, err := a.askGitHubForTime(ctx)
	if err != nil {
		return "", err
	}
	appJWT, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    a.clientID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
	}).SignedString(a.key)
	if err != nil {
		return "", fmt.Errorf("could not sign the token with the app's private key: %w", err)
	}
	return appJWT, nil
}

func (a App) askGitHubForTime(ctx context.Context) (time.Time, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, apiAddress, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("could not make the request for GitHub's time: %w", err)
	}
	response, err := (&http.Client{Timeout: time.Minute}).Do(request)
	if err != nil {
		return time.Time{}, fmt.Errorf("could not ask GitHub for its time: %w", err)
	}
	response.Body.Close()
	now, err := http.ParseTime(response.Header.Get("Date"))
	if err != nil {
		a.log.Warn(
			"could not read the time from GitHub's answer, so the app's token is signed with the computer's clock",
			"status", response.Status,
		)
		return time.Now(), nil
	}
	return now, nil
}

type Place struct {
	Owner      string
	Repository string
}

func ReadPlace(configURL string) (Place, error) {
	parsedConfigURL, err := url.Parse(configURL)
	if err != nil || parsedConfigURL.Host != "github.com" {
		return Place{}, fmt.Errorf("the setting URL is not an address on github.com: %q", configURL)
	}
	switch pathParts := strings.Split(strings.Trim(parsedConfigURL.Path, "/"), "/"); {
	case len(pathParts) == 1 && pathParts[0] != "":
		return Place{Owner: pathParts[0]}, nil
	case len(pathParts) == 2:
		return Place{Owner: pathParts[0], Repository: pathParts[1]}, nil
	default:
		return Place{}, fmt.Errorf("the setting URL is not the address of an organization or a repository: %q", configURL)
	}
}

func (p Place) APIPath() string {
	if p.Repository == "" {
		return "orgs/" + p.Owner
	}
	return "repos/" + p.Owner + "/" + p.Repository
}

func (p Place) Is(other Place) bool {
	return strings.EqualFold(p.Owner, other.Owner) && strings.EqualFold(p.Repository, other.Repository)
}

func (p Place) IsOrganizationOf(repository Place) bool {
	return p.Repository == "" && repository.Repository != "" && strings.EqualFold(p.Owner, repository.Owner)
}

func (a App) InstallationID(ctx context.Context, configURL string) (int64, error) {
	appJWT, err := a.JWT(ctx)
	if err != nil {
		return 0, err
	}
	return askGitHubForInstallationID(ctx, configURL, appJWT)
}

func askGitHubForInstallationID(ctx context.Context, configURL, appJWT string) (int64, error) {
	place, err := ReadPlace(configURL)
	if err != nil {
		return 0, err
	}
	placePath := place.APIPath()
	apiPath := placePath + "/installation"
	var installation struct{ ID int64 }
	status, err := callAPI(ctx, apiPath, appJWT, &installation)
	if err != nil {
		return 0, fmt.Errorf("could not ask GitHub for the app's installation: %w", err)
	}
	if status == http.StatusNotFound {
		return 0, fmt.Errorf("%w at %s", ErrNotInstalled, placePath)
	}
	if status != http.StatusOK || installation.ID == 0 {
		return 0, fmt.Errorf(
			"could not find the app's installation at %s (GitHub answered %d %s)",
			apiPath, status, http.StatusText(status),
		)
	}
	return installation.ID, nil
}

func callAPI(ctx context.Context, apiPath, token string, answer any) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, apiAddress+apiPath, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := (&http.Client{Timeout: time.Minute}).Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		json.NewDecoder(response.Body).Decode(answer)
	}
	return response.StatusCode, nil
}
