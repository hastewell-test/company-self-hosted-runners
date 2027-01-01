// Package registration registers classic runners on GitHub, removes a
// registration, and says whether a runner has a job.
//
// Both kinds of runners are registered in the same way: just in time, for
// exactly one job. GitHub gives a configuration for that one runner, and the
// runner application starts with it. When the job has ended, GitHub removes
// the registration. A persisted runner keeps its machine and is registered
// anew for its next job.
package registration

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v94/github"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/description"
)

// randomLength is the number of random characters in the name of a runner. The
// longest name of a slot leaves room for them.
const randomLength = 26

// JustInTime is what starts one runner for one job.
type JustInTime struct {
	// Name is the name of the runner on GitHub. No other runner has it.
	Name string
	// Config is passed to the runner application with "--jitconfig". It
	// registers this one runner and nothing else.
	Config string
}

// ErrBusy is returned when a runner that has a job cannot be removed.
var ErrBusy = errors.New("the runner has a job")

// Registrar talks to GitHub about the runners of one place, and keeps the
// record of the runners that it registered there.
type Registrar struct {
	client *github.Client
	place  configuration.GitHub
	record *record
}

// New makes a Registrar for the place of the configuration. The record lives
// in the given folder.
func New(client *github.Client, place configuration.GitHub, folder string) (*Registrar, error) {
	record, err := openRecord(folder)
	if err != nil {
		return nil, err
	}
	return &Registrar{client: client, place: place, record: record}, nil
}

// Register registers a runner for one job.
func (r *Registrar) Register(ctx context.Context, d description.Description) (JustInTime, error) {
	groupID, err := r.runnerGroupID(ctx, d.RunnerGroup)
	if err != nil {
		return JustInTime{}, err
	}
	// The random part lets no two runners have one name, also not the runners
	// of two computers. So a name in the record always means our own runner.
	name := d.Name + "-" + strings.ToLower(rand.Text()[:randomLength])
	if err := r.record.add(entry{Name: name, Place: r.placeName()}); err != nil {
		return JustInTime{}, err
	}
	config, err := r.createConfig(ctx, github.CreateJITConfigRequest{Name: name, RunnerGroupID: groupID, Labels: d.Labels})
	if err != nil {
		err = fmt.Errorf("registering the runner %q: %w", name, err)
		if isRefusal(err) {
			return JustInTime{}, errors.Join(err, r.record.delete(name))
		}
		return JustInTime{}, err
	}
	if config.GetRunner().GetID() == 0 || config.GetEncodedJITConfig() == "" {
		return JustInTime{}, fmt.Errorf("registering the runner %q: GitHub answered without its id or its configuration", name)
	}
	if err := r.record.setID(name, config.GetRunner().GetID()); err != nil {
		return JustInTime{}, err
	}
	return JustInTime{Name: name, Config: config.GetEncodedJITConfig()}, nil
}

// HasJob says whether a runner that this Registrar registered has a job now.
func (r *Registrar) HasJob(ctx context.Context, name string) (bool, error) {
	e, err := r.record.get(name)
	if err != nil {
		return false, err
	}
	runner, err := r.lookUp(ctx, e)
	if err != nil {
		return false, err
	}
	return runner.GetBusy(), nil
}

// Remove removes the registration of a runner that this Registrar registered.
// It gives ErrBusy when the runner has a job. It is also the last step for a
// runner whose job has ended: GitHub has removed that one already, and Remove
// takes it out of the record.
func (r *Registrar) Remove(ctx context.Context, name string) error {
	e, err := r.record.get(name)
	if err != nil {
		return err
	}
	runner, err := r.lookUp(ctx, e)
	if err != nil {
		return err
	}
	if runner != nil {
		if err := r.removeFromGitHub(ctx, runner); err != nil {
			return err
		}
	}
	return r.record.delete(name)
}

// RemoveLeftovers removes the runners of the record that a hard stop left
// behind, which are all besides the ones in alive. GitHub still shows a dead
// runner as online for a while, so its answer cannot tell the two apart. A
// runner that GitHub still counts as busy stays in the record for the next
// start.
//
// A runner of another place than the one of the configuration is only taken
// out of the record. The key may not reach that place any more, and GitHub
// removes such a runner by itself after a day.
func (r *Registrar) RemoveLeftovers(ctx context.Context, alive []string) error {
	living := map[string]bool{}
	for _, name := range alive {
		living[name] = true
	}
	for _, e := range r.record.all() {
		if living[e.Name] {
			continue
		}
		if e.Place != r.placeName() {
			if err := r.record.delete(e.Name); err != nil {
				return err
			}
			continue
		}
		if err := r.Remove(ctx, e.Name); err != nil && !errors.Is(err, ErrBusy) {
			return err
		}
	}
	return nil
}

// CheckOwnLabels refuses a persisted slot whose own label a runner on GitHub
// carries that this runner system did not register.
func (r *Registrar) CheckOwnLabels(ctx context.Context, slotNames []string) error {
	slotOfLabel := map[string]string{} // in lower case, because GitHub treats labels without case
	for _, name := range slotNames {
		slotOfLabel[strings.ToLower(description.OwnLabel(name))] = name
	}
	runners, err := r.allOnGitHub(ctx)
	if err != nil {
		return err
	}
	for _, runner := range runners {
		if r.isOurs(runner) {
			continue
		}
		for _, label := range runner.Labels {
			if slot, taken := slotOfLabel[strings.ToLower(label.GetName())]; taken {
				return fmt.Errorf("the runner %q on GitHub already carries the label %q, which only the persisted runner %q may carry", runner.GetName(), description.OwnLabel(slot), slot)
			}
		}
	}
	return nil
}

// isOurs says whether the record holds a runner that GitHub lists at the place.
func (r *Registrar) isOurs(runner *github.Runner) bool {
	e, err := r.record.get(runner.GetName())
	return err == nil && e.Place == r.placeName() && e.fits(runner)
}

// createConfig asks GitHub for the configuration of one runner for one job.
func (r *Registrar) createConfig(ctx context.Context, request github.CreateJITConfigRequest) (*github.JITRunnerConfig, error) {
	var config *github.JITRunnerConfig
	var err error
	if r.place.Repository.IsSet() {
		config, _, err = r.client.Actions.CreateRepoJITConfig(ctx, r.place.Repository.Owner, r.place.Repository.Name, request)
	} else {
		config, _, err = r.client.Actions.CreateOrgJITConfig(ctx, r.place.Organization, request)
	}
	return config, err
}

// lookUp gives the runner of an entry as GitHub lists it, and nil when GitHub
// lists none that fits the entry.
func (r *Registrar) lookUp(ctx context.Context, e entry) (*github.Runner, error) {
	options := &github.ListRunnersOptions{Name: &e.Name}
	runners, _, err := r.onePage(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("looking for the runner %q: %w", e.Name, err)
	}
	for _, runner := range runners.Runners {
		if e.fits(runner) {
			return runner, nil
		}
	}
	return nil, nil
}

// allOnGitHub gives every runner that GitHub lists at the place.
func (r *Registrar) allOnGitHub(ctx context.Context) ([]*github.Runner, error) {
	var all []*github.Runner
	options := &github.ListRunnersOptions{ListOptions: github.ListOptions{PerPage: 100}}
	for {
		runners, response, err := r.onePage(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("listing the runners: %w", err)
		}
		all = append(all, runners.Runners...)
		if response.NextPage == 0 {
			return all, nil
		}
		options.Page = response.NextPage
	}
}

// onePage gives one page of the runners that GitHub lists at the place.
func (r *Registrar) onePage(ctx context.Context, options *github.ListRunnersOptions) (*github.Runners, *github.Response, error) {
	if r.place.Repository.IsSet() {
		return r.client.Actions.ListRunners(ctx, r.place.Repository.Owner, r.place.Repository.Name, options)
	}
	return r.client.Actions.ListOrganizationRunners(ctx, r.place.Organization, options)
}

// removeFromGitHub removes a runner from GitHub. A runner that is gone by then
// is no failure. GitHub refuses to remove a runner that has a job.
func (r *Registrar) removeFromGitHub(ctx context.Context, runner *github.Runner) error {
	var err error
	if r.place.Repository.IsSet() {
		_, err = r.client.Actions.RemoveRunner(ctx, r.place.Repository.Owner, r.place.Repository.Name, runner.GetID())
	} else {
		_, err = r.client.Actions.RemoveOrganizationRunner(ctx, r.place.Organization, runner.GetID())
	}
	switch {
	case err == nil || isStatus(err, http.StatusNotFound):
		return nil
	case isStatus(err, http.StatusUnprocessableEntity):
		return fmt.Errorf("removing the runner %q: %w (%w)", runner.GetName(), ErrBusy, err)
	}
	return fmt.Errorf("removing the runner %q: %w", runner.GetName(), err)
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

// placeName names the place in the record, in lower case, because GitHub treats
// these names without case.
func (r *Registrar) placeName() string {
	if r.place.Repository.IsSet() {
		return strings.ToLower(r.place.Repository.String())
	}
	return strings.ToLower(r.place.Organization)
}

// isRefusal says whether GitHub refused a request, so that nothing was
// registered. It also refuses when there were too many requests.
func isRefusal(err error) bool {
	var limit *github.RateLimitError
	var secondLimit *github.AbuseRateLimitError
	if errors.As(err, &limit) || errors.As(err, &secondLimit) {
		return true
	}
	var response *github.ErrorResponse
	return errors.As(err, &response) && response.Response != nil && response.Response.StatusCode/100 == 4
}

// isStatus says whether GitHub refused a request with the given status.
func isStatus(err error, status int) bool {
	var response *github.ErrorResponse
	return errors.As(err, &response) && response.Response != nil && response.Response.StatusCode == status
}
