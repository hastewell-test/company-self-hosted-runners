// Package registration registers classic runners on GitHub, removes a
// registration, and makes a runner take no new jobs.
//
// An ephemeral runner is registered just in time: GitHub gives a
// configuration for that one runner, and the runner application starts with
// it. A persisted runner is registered with a registration token and the
// runner application's own configuration step, so that its registration files
// can be kept and it comes back as the same runner.
package registration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v94/github"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/description"
)

// Runner is a runner as GitHub lists it.
type Runner struct {
	ID     int64
	Name   string
	Online bool
	Busy   bool
	Labels []string
}

// JustInTime is what starts one ephemeral runner.
type JustInTime struct {
	RunnerID int64
	// Config is passed to the runner application with "--jitconfig". It
	// registers this one runner and nothing else.
	Config string
}

// Persisted is what the runner application's configuration step needs to
// register one persisted runner.
type Persisted struct {
	// Token is the registration token. It registers any runner at the place
	// for one hour, so it must be out of reach before the first job.
	Token string
	// Arguments are the arguments of "config.sh" besides the token.
	Arguments []string
}

// ErrBusy is returned when a runner that has a job cannot be removed.
var ErrBusy = errors.New("the runner has a job")

// Registrar talks to GitHub about the runners of one place.
type Registrar struct {
	client *github.Client
	place  configuration.GitHub
}

// New makes a Registrar for the place of the configuration.
func New(client *github.Client, place configuration.GitHub) *Registrar {
	return &Registrar{client: client, place: place}
}

// RegisterEphemeral registers an ephemeral runner with the given name.
func (r *Registrar) RegisterEphemeral(ctx context.Context, name string, d description.Description) (JustInTime, error) {
	groupID, err := r.runnerGroupID(ctx, d.RunnerGroup)
	if err != nil {
		return JustInTime{}, err
	}
	request := github.CreateJITConfigRequest{
		Name:          name,
		RunnerGroupID: groupID,
		Labels:        labelsForGitHub(d),
	}
	var config *github.JITRunnerConfig
	if r.place.Repository.IsSet() {
		config, _, err = r.client.Actions.CreateRepoJITConfig(ctx, r.place.Repository.Owner, r.place.Repository.Name, request)
	} else {
		config, _, err = r.client.Actions.CreateOrgJITConfig(ctx, r.place.Organization, request)
	}
	if err != nil {
		return JustInTime{}, fmt.Errorf("registering the ephemeral runner %q: %w", name, err)
	}
	return JustInTime{RunnerID: config.GetRunner().GetID(), Config: config.GetEncodedJITConfig()}, nil
}

// RegisterPersisted gives what registers a persisted runner with the given
// name. The update of the runner application is off, because the runner system
// brings the newest one itself. GitHub turns it off for an ephemeral runner.
func (r *Registrar) RegisterPersisted(ctx context.Context, name string, d description.Description) (Persisted, error) {
	var token *github.RegistrationToken
	var err error
	if r.place.Repository.IsSet() {
		token, _, err = r.client.Actions.CreateRegistrationToken(ctx, r.place.Repository.Owner, r.place.Repository.Name)
	} else {
		token, _, err = r.client.Actions.CreateOrganizationRegistrationToken(ctx, r.place.Organization)
	}
	if err != nil {
		return Persisted{}, fmt.Errorf("getting a registration token for %q: %w", name, err)
	}
	arguments := []string{
		"--unattended",
		"--url", r.url(),
		"--name", name,
		"--labels", strings.Join(d.Labels, ","),
		"--disableupdate",
	}
	if d.RunnerGroup != "" {
		arguments = append(arguments, "--runnergroup", d.RunnerGroup)
	}
	if !d.GitHubDefaultLabels {
		arguments = append(arguments, "--no-default-labels")
	}
	return Persisted{Token: token.GetToken(), Arguments: arguments}, nil
}

// Find gives the runner with the given name, and false when GitHub lists none.
func (r *Registrar) Find(ctx context.Context, name string) (Runner, bool, error) {
	options := &github.ListRunnersOptions{Name: &name}
	var runners *github.Runners
	var err error
	if r.place.Repository.IsSet() {
		runners, _, err = r.client.Actions.ListRunners(ctx, r.place.Repository.Owner, r.place.Repository.Name, options)
	} else {
		runners, _, err = r.client.Actions.ListOrganizationRunners(ctx, r.place.Organization, options)
	}
	if err != nil {
		return Runner{}, false, fmt.Errorf("looking for the runner %q: %w", name, err)
	}
	for _, runner := range runners.Runners {
		if runner.GetName() == name {
			return fromGitHub(runner), true, nil
		}
	}
	return Runner{}, false, nil
}

// All gives every runner that GitHub lists at the place.
func (r *Registrar) All(ctx context.Context) ([]Runner, error) {
	var all []Runner
	options := &github.ListRunnersOptions{ListOptions: github.ListOptions{PerPage: 100}}
	for {
		var runners *github.Runners
		var response *github.Response
		var err error
		if r.place.Repository.IsSet() {
			runners, response, err = r.client.Actions.ListRunners(ctx, r.place.Repository.Owner, r.place.Repository.Name, options)
		} else {
			runners, response, err = r.client.Actions.ListOrganizationRunners(ctx, r.place.Organization, options)
		}
		if err != nil {
			return nil, fmt.Errorf("listing the runners: %w", err)
		}
		for _, runner := range runners.Runners {
			all = append(all, fromGitHub(runner))
		}
		if response.NextPage == 0 {
			return all, nil
		}
		options.Page = response.NextPage
	}
}

// Get gives the runner with the given id, and false when GitHub lists none.
func (r *Registrar) Get(ctx context.Context, id int64) (Runner, bool, error) {
	var runner *github.Runner
	var err error
	if r.place.Repository.IsSet() {
		runner, _, err = r.client.Actions.GetRunner(ctx, r.place.Repository.Owner, r.place.Repository.Name, id)
	} else {
		runner, _, err = r.client.Actions.GetOrganizationRunner(ctx, r.place.Organization, id)
	}
	if isStatus(err, http.StatusNotFound) {
		return Runner{}, false, nil
	}
	if err != nil {
		return Runner{}, false, fmt.Errorf("reading the runner %d: %w", id, err)
	}
	return fromGitHub(runner), true, nil
}

// HasJob says whether the runner with the given id has a job now.
func (r *Registrar) HasJob(ctx context.Context, id int64) (bool, error) {
	runner, found, err := r.Get(ctx, id)
	if err != nil || !found {
		return false, err
	}
	return runner.Busy, nil
}

// Remove removes the registration of the runner with the given id. It gives
// ErrBusy when the runner has a job, and nothing when GitHub lists no such
// runner.
func (r *Registrar) Remove(ctx context.Context, id int64) error {
	var err error
	if r.place.Repository.IsSet() {
		_, err = r.client.Actions.RemoveRunner(ctx, r.place.Repository.Owner, r.place.Repository.Name, id)
	} else {
		_, err = r.client.Actions.RemoveOrganizationRunner(ctx, r.place.Organization, id)
	}
	switch {
	case isStatus(err, http.StatusNotFound):
		return nil
	case isStatus(err, http.StatusUnprocessableEntity):
		return fmt.Errorf("removing the runner %d: %w", id, ErrBusy)
	case err != nil:
		return fmt.Errorf("removing the runner %d: %w", id, err)
	}
	return nil
}

// TakeNoNewJobs makes a persisted runner take no new jobs: it removes every
// label of the runner, so that no job can ask for it any more. A job that the
// runner has goes on.
//
// An ephemeral runner needs no such step: it never takes a second job, and a
// waiting one is removed. Its labels could not be removed anyway, because
// GitHub keeps the labels of a just-in-time runner as read-only.
func (r *Registrar) TakeNoNewJobs(ctx context.Context, id int64) error {
	request, err := r.client.NewRequest(ctx, http.MethodDelete, r.runnerPath(id)+"/labels", nil)
	if err != nil {
		return err
	}
	if _, err := r.client.Do(request, nil); err != nil {
		return fmt.Errorf("removing the labels of the runner %d: %w", id, err)
	}
	return nil
}

// runnerPath is the path of a runner in the REST API.
func (r *Registrar) runnerPath(id int64) string {
	if r.place.Repository.IsSet() {
		return fmt.Sprintf("repos/%s/%s/actions/runners/%d", r.place.Repository.Owner, r.place.Repository.Name, id)
	}
	return fmt.Sprintf("orgs/%s/actions/runners/%d", r.place.Organization, id)
}

// runnerGroupID finds the id of the runner group. At a repository, the runner
// has no group, and GitHub takes the id 1.
func (r *Registrar) runnerGroupID(ctx context.Context, name string) (int64, error) {
	if r.place.Repository.IsSet() {
		return 1, nil
	}
	options := &github.ListOrgRunnerGroupOptions{ListOptions: github.ListOptions{PerPage: 100}}
	for {
		groups, response, err := r.client.Actions.ListOrganizationRunnerGroups(ctx, r.place.Organization, options)
		if err != nil {
			return 0, fmt.Errorf("listing the runner groups: %w", err)
		}
		for _, group := range groups.RunnerGroups {
			if group.GetName() == name {
				return group.GetID(), nil
			}
		}
		if response.NextPage == 0 {
			return 0, fmt.Errorf("the organization %s has no runner group %q", r.place.Organization, name)
		}
		options.Page = response.NextPage
	}
}

// url is the address that a runner registers at.
func (r *Registrar) url() string {
	if r.place.Repository.IsSet() {
		return "https://github.com/" + r.place.Repository.String()
	}
	return "https://github.com/" + r.place.Organization
}

// labelsForGitHub adds GitHub's default labels when the setting asks for them.
// The registration step of the runner application adds them by itself; a
// just-in-time runner gets only the labels that the request names.
func labelsForGitHub(d description.Description) []string {
	if !d.GitHubDefaultLabels {
		return d.Labels
	}
	return append([]string{"self-hosted", "Linux", d.GitHubProcessorLabel}, d.Labels...)
}

// fromGitHub takes from GitHub's answer what the runner system uses.
func fromGitHub(runner *github.Runner) Runner {
	var labels []string
	for _, label := range runner.Labels {
		labels = append(labels, label.GetName())
	}
	return Runner{
		ID:     runner.GetID(),
		Name:   runner.GetName(),
		Online: runner.GetStatus() == "online",
		Busy:   runner.GetBusy(),
		Labels: labels,
	}
}

// isStatus says whether GitHub refused a request with the given status.
func isStatus(err error, status int) bool {
	var response *github.ErrorResponse
	return errors.As(err, &response) && response.Response != nil && response.Response.StatusCode == status
}
