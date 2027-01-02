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
	"iter"
	"net/http"
	"strings"

	"github.com/google/go-github/v94/github"

	"company-self-hosted-runners/internal/configuration"
	"company-self-hosted-runners/internal/description"
)

// aPage is the largest page of a list that GitHub gives.
var aPage = github.ListOptions{PerPage: 100}

// JustInTime is what starts one runner for one job.
type JustInTime struct {
	// Name is the name of the runner on GitHub. No other runner has it.
	Name string
	// Config is what the runner application takes as its just-in-time
	// configuration. It registers this one runner and nothing else.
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
//
// When it fails and it is not clear whether GitHub registered the runner, the
// name comes back with the error, and the runner stays in the record. Remove
// takes it away once GitHub answers again.
func (r *Registrar) Register(ctx context.Context, d description.Description) (JustInTime, error) {
	groupID, err := r.runnerGroupID(ctx, d.RunnerGroup)
	if err != nil {
		return JustInTime{}, err
	}
	// The random part lets no two runners have one name, also not the runners
	// of two computers. So a name in the record always means our own runner.
	name := d.Name + "-" + strings.ToLower(rand.Text()[:configuration.RandomLength])
	if err := r.record.add(entry{Name: name, Place: r.placeName()}); err != nil {
		return JustInTime{}, err
	}
	config, err := r.createConfig(ctx, github.CreateJITConfigRequest{Name: name, RunnerGroupID: groupID, Labels: d.Labels})
	if err != nil {
		err = fmt.Errorf("registering the runner %q: %w", name, err)
		if isRefusal(err) {
			return JustInTime{}, errors.Join(err, r.record.delete(name))
		}
		return JustInTime{Name: name}, err
	}
	if config.GetRunner().GetID() == 0 || config.GetEncodedJITConfig() == "" {
		return JustInTime{Name: name}, fmt.Errorf("registering the runner %q: GitHub answered without its id or its configuration", name)
	}
	if err := r.record.setID(name, config.GetRunner().GetID()); err != nil {
		return JustInTime{Name: name}, err
	}
	return JustInTime{Name: name, Config: config.GetEncodedJITConfig()}, nil
}

// HasJob says whether a runner that this Registrar registered has a job now.
func (r *Registrar) HasJob(ctx context.Context, name string) (bool, error) {
	e, err := r.entryHere(name)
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
	e, err := r.entryHere(name)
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
	for runner, err := range r.listed(ctx, &github.ListRunnersOptions{ListOptions: aPage}) {
		if err != nil {
			return fmt.Errorf("listing the runners: %w", err)
		}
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
	e, err := r.entryHere(runner.GetName())
	return err == nil && e.fits(runner)
}

// entryHere gives the entry with the given name, and refuses an entry of
// another place.
func (r *Registrar) entryHere(name string) (entry, error) {
	e, err := r.record.get(name)
	if err != nil {
		return entry{}, err
	}
	if e.Place != r.placeName() {
		return entry{}, fmt.Errorf("the runner %q is registered at %s, and not at %s", name, e.Place, r.placeName())
	}
	return e, nil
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

// lookUp gives the runner of an entry from GitHub, and nil when GitHub has none
// that fits the entry. It asks by the id first, because the list of GitHub could
// be behind. GitHub also answers "not found" when the app does not reach the
// place any more. So a runner counts as gone only when the list answers too.
// When the list still shows a runner that was not found, the id is asked once
// more, because the list has shown by then that the app reaches the place.
func (r *Registrar) lookUp(ctx context.Context, e entry) (*github.Runner, error) {
	if e.ID != 0 {
		runner, err := r.byID(ctx, e.ID)
		if err != nil && !isStatus(err, http.StatusNotFound) {
			return nil, fmt.Errorf("looking for the runner %q: %w", e.Name, err)
		}
		if err == nil && e.fits(runner) {
			return runner, nil
		}
	}
	for runner, err := range r.listed(ctx, &github.ListRunnersOptions{Name: &e.Name}) {
		if err != nil {
			return nil, fmt.Errorf("looking for the runner %q: %w", e.Name, err)
		}
		if !e.fits(runner) {
			continue
		}
		if e.ID == 0 {
			return runner, nil
		}
		runner, err := r.byID(ctx, e.ID)
		if isStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("looking for the runner %q: %w", e.Name, err)
		}
		return runner, nil
	}
	return nil, nil
}

// byID asks GitHub for the runner with the given id.
func (r *Registrar) byID(ctx context.Context, id int64) (*github.Runner, error) {
	var runner *github.Runner
	var err error
	if r.place.Repository.IsSet() {
		runner, _, err = r.client.Actions.GetRunner(ctx, r.place.Repository.Owner, r.place.Repository.Name, id)
	} else {
		runner, _, err = r.client.Actions.GetOrganizationRunner(ctx, r.place.Organization, id)
	}
	return runner, err
}

// listed goes through the runners that GitHub lists at the place.
func (r *Registrar) listed(ctx context.Context, options *github.ListRunnersOptions) iter.Seq2[*github.Runner, error] {
	if r.place.Repository.IsSet() {
		return r.client.Actions.ListRunnersIter(ctx, r.place.Repository.Owner, r.place.Repository.Name, options)
	}
	return r.client.Actions.ListOrganizationRunnersIter(ctx, r.place.Organization, options)
}

// removeFromGitHub removes a runner from GitHub. A runner that is gone by then
// is no failure. A runner that has a job is not removed. GitHub also refuses to
// remove it, which covers a job that came a moment ago, but GitHub does not
// document this refusal.
func (r *Registrar) removeFromGitHub(ctx context.Context, runner *github.Runner) error {
	if runner.GetBusy() {
		return fmt.Errorf("removing the runner %q: %w", runner.GetName(), ErrBusy)
	}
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
	for group, err := range r.client.Actions.ListOrganizationRunnerGroupsIter(ctx, r.place.Organization, &github.ListOrgRunnerGroupOptions{ListOptions: aPage}) {
		if err != nil {
			return 0, fmt.Errorf("listing the runner groups: %w", err)
		}
		if group.GetName() == name {
			return group.GetID(), nil
		}
	}
	return 0, fmt.Errorf("the organization %s has no runner group %q", r.place.Organization, name)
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
