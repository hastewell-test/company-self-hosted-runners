package main

import (
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

type scaleSetSettings struct {
	URL                   string
	Name                  string
	RunnerGroup           string
	Labels                []string
	RunnerSelfUpdateIsOff bool
}

type scaleSetRecord struct {
	scaleSetSettings
	ID int
}

type scaleSetAddress struct {
	URL string
	ID  int
}

func (a scaleSetAddress) is(other scaleSetAddress) bool {
	return a.ID == other.ID && isSamePlace(a.URL, other.URL)
}

func isSamePlace(firstURL, secondURL string) bool {
	first, second, bothRead := readPlaces(firstURL, secondURL)
	return bothRead && first.Is(second)
}

func someJobCanUseRunnersOfBoth(firstURL, secondURL string) bool {
	first, second, bothRead := readPlaces(firstURL, secondURL)
	return bothRead && (first.Is(second) || first.IsOrganizationOf(second) || second.IsOrganizationOf(first))
}

func isPlace(url string) bool {
	_, err := githubapp.ReadPlace(url)
	return err == nil
}

func readPlaces(firstURL, secondURL string) (first, second githubapp.Place, bothRead bool) {
	first, firstErr := githubapp.ReadPlace(firstURL)
	second, secondErr := githubapp.ReadPlace(secondURL)
	return first, second, firstErr == nil && secondErr == nil
}

func (r scaleSetRecord) address() scaleSetAddress {
	return scaleSetAddress{URL: r.URL, ID: r.ID}
}

func (s scaleSetSettings) hasSameNameAndGroupAs(other scaleSetSettings) bool {
	return isSamePlace(s.URL, other.URL) && strings.EqualFold(s.RunnerGroup, other.RunnerGroup) &&
		strings.EqualFold(s.Name, other.Name)
}

func (s scaleSetSettings) matches(other scaleSetSettings) bool {
	return s.hasSameNameAndGroupAs(other) && slices.Equal(sortedLowerCase(s.Labels), sortedLowerCase(other.Labels)) &&
		s.RunnerSelfUpdateIsOff == other.RunnerSelfUpdateIsOff
}

func (s scaleSetSettings) labelSharedWith(other scaleSetSettings) string {
	if !someJobCanUseRunnersOfBoth(s.URL, other.URL) {
		return ""
	}
	for _, label := range s.Labels {
		if slices.ContainsFunc(other.Labels, func(otherLabel string) bool { return strings.EqualFold(label, otherLabel) }) {
			return label
		}
	}
	return ""
}

func sortedLowerCase(labels []string) []string {
	lowered := make([]string, 0, len(labels))
	for _, label := range labels {
		lowered = append(lowered, strings.ToLower(label))
	}
	slices.Sort(lowered)
	return lowered
}

func scaleSetRecordsIn(folder string) recordFolder[scaleSetRecord] {
	return recordFolder[scaleSetRecord]{
		folder: folder,
		kind:   "scale set record",
		isUsable: func(record scaleSetRecord) bool {
			return isPlace(record.URL) && record.Name != "" && record.RunnerGroup != "" && record.ID >= 0
		},
	}
}

type scaleSet struct {
	key        string
	record     scaleSetRecord
	client     *scaleset.Client
	lookingUp  step
	connecting step
	deleting   step
}

func (s *scaleSet) hasID() bool {
	return s.record.ID > 0
}

func (s *scaleSet) holds(r *runner) bool {
	return s.hasID() && r.ScaleSet.is(s.record.address())
}

func (s *scaleSet) useClient(client *scaleset.Client) {
	s.client = client
	s.connecting = step{}
}

func (c *controller) canReachOnGitHub(s *scaleSet) bool {
	return s != nil && c.appUnusable == nil &&
		(s.client != nil || (s.connecting.failure == nil && s.lookingUp.failure == nil))
}

func (c *controller) loadScaleSets() error {
	recorded, err := c.scaleSetRecords.all()
	if err != nil {
		return err
	}
	for key, record := range recorded {
		c.addScaleSet(&scaleSet{key: key, record: record})
	}
	return nil
}

func (c *controller) addScaleSet(s *scaleSet) {
	c.scaleSets[s.key] = s
	if c.appUnusable != nil {
		log.Error(
			"could not reach the scale set on GitHub, so it stays there until the app settings are back",
			"scale_set", s.record.Name, "scale_set_id", s.record.ID, "group", s.record.RunnerGroup, "url", s.record.URL,
			"error", c.appUnusable,
		)
	}
}

func newScaleSetKey() string {
	return "scale-set-" + randomPart()
}

func (c *controller) recordScaleSet(s *scaleSet, record scaleSetRecord) error {
	if err := c.scaleSetRecords.write(s.key, record); err != nil {
		return err
	}
	s.record = record
	c.scaleSets[s.key] = s
	return nil
}

func (c *controller) forgetScaleSet(s *scaleSet) (forgotten bool) {
	if err := c.scaleSetRecords.remove(s.key); err != nil {
		log.Error("could not forget a scale set, so the controller tries again later", "error", err)
		return false
	}
	delete(c.scaleSets, s.key)
	for _, t := range c.targets {
		if t.scaleSet == s {
			c.stopUsingScaleSet(t)
		}
	}
	return true
}

func (c *controller) noteRunnersRemovedWith(s *scaleSet) {
	for _, r := range c.runners {
		if s.holds(r) {
			r.removal.removedFromGitHub = true
		}
	}
}

func (c *controller) otherEntriesOf(onGitHub scaleSetRecord, s *scaleSet) []*scaleSet {
	var others []*scaleSet
	for _, other := range c.scaleSets {
		if other != s && other.isEntryOf(onGitHub) {
			others = append(others, other)
		}
	}
	return others
}

func (s *scaleSet) isEntryOf(onGitHub scaleSetRecord) bool {
	if !s.hasID() {
		return s.record.hasSameNameAndGroupAs(onGitHub.scaleSetSettings)
	}
	return s.record.address().is(onGitHub.address())
}

func (c *controller) forgetScaleSets(entries []*scaleSet) {
	for _, s := range entries {
		c.forgetScaleSet(s)
	}
}

func (c *controller) scaleSetAt(address scaleSetAddress) *scaleSet {
	for _, s := range c.scaleSets {
		if s.hasID() && s.record.address().is(address) {
			return s
		}
	}
	return nil
}

func (c *controller) isAwaitedByTarget(s *scaleSet) bool {
	for _, t := range c.targets {
		if t.isWanted && t.scaleSet == nil && s.record.matches(t.settings) {
			return true
		}
	}
	return false
}

func (c *controller) targetOf(s *scaleSet) *target {
	for _, t := range c.targets {
		if t.scaleSet == s {
			return t
		}
	}
	return nil
}

type scaleSetRole int

const (
	servesTarget scaleSetRole = iota
	awaitsTarget
	retired
	notKnownYet
)

func (c *controller) roleOf(s *scaleSet) (scaleSetRole, *target) {
	if t := c.targetOf(s); t != nil {
		return servesTarget, t
	}
	if c.isAwaitedByTarget(s) {
		return awaitsTarget, nil
	}
	if !s.isFullyKnown() {
		return notKnownYet, nil
	}
	return retired, nil
}

func (c *controller) mayHaveRunners(s *scaleSet) bool {
	return c.hasRunners(s) || c.strayRunnerMayStillBeAdoptedOrRetried()
}

func (c *controller) hasRunners(s *scaleSet) bool {
	for _, r := range c.runners {
		if s.holds(r) {
			return true
		}
	}
	return false
}
