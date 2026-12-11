package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/githubapp"
	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"github.com/actions/scaleset"
)

type scaleSetSettings struct {
	URL         string
	Name        string
	RunnerGroup string
	Labels      []string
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
	firstPlace, _ := githubapp.PlaceAPIPath(firstURL)
	secondPlace, _ := githubapp.PlaceAPIPath(secondURL)
	return strings.EqualFold(firstPlace, secondPlace)
}

func (r scaleSetRecord) address() scaleSetAddress {
	return scaleSetAddress{URL: r.URL, ID: r.ID}
}

func (s scaleSetSettings) hasSameNameAndGroupAs(other scaleSetSettings) bool {
	return isSamePlace(s.URL, other.URL) && strings.EqualFold(s.RunnerGroup, other.RunnerGroup) &&
		strings.EqualFold(s.Name, other.Name)
}

func (s scaleSetSettings) matches(other scaleSetSettings) bool {
	return s.hasSameNameAndGroupAs(other) && slices.Equal(sortedLowerCase(s.Labels), sortedLowerCase(other.Labels))
}

func (s scaleSetSettings) sharesLabelWith(other scaleSetSettings) bool {
	if !isSamePlace(s.URL, other.URL) {
		return false
	}
	for _, label := range s.Labels {
		if slices.ContainsFunc(other.Labels, func(otherLabel string) bool { return strings.EqualFold(label, otherLabel) }) {
			return true
		}
	}
	return false
}

func sortedLowerCase(labels []string) []string {
	lowered := make([]string, 0, len(labels))
	for _, label := range labels {
		lowered = append(lowered, strings.ToLower(label))
	}
	slices.Sort(lowered)
	return lowered
}

type scaleSetRecords struct {
	folder string
}

func (r scaleSetRecords) all() (map[string]scaleSetRecord, error) {
	if err := durablefile.MakeFolder(r.folder); err != nil {
		return nil, fmt.Errorf("could not make the folder of the scale set records: %w", err)
	}
	files, err := os.ReadDir(r.folder)
	if err != nil {
		return nil, fmt.Errorf("could not list the scale set records: %w", err)
	}
	recorded := map[string]scaleSetRecord{}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.folder, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("could not read the scale set record %s: %w", file.Name(), err)
		}
		var record scaleSetRecord
		if err := json.Unmarshal(data, &record); err != nil || record.URL == "" || record.Name == "" || record.ID < 0 {
			return nil, fmt.Errorf("the scale set record %s is not readable", file.Name())
		}
		recorded[strings.TrimSuffix(file.Name(), ".json")] = record
	}
	return recorded, nil
}

func (r scaleSetRecords) write(key string, record scaleSetRecord) error {
	return jsonfile.Write(filepath.Join(r.folder, key+".json"), record)
}

func (r scaleSetRecords) remove(key string) error {
	if err := os.Remove(filepath.Join(r.folder, key+".json")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove the scale set record %s: %w", key, err)
	}
	return nil
}

type scaleSet struct {
	key        string
	record     scaleSetRecord
	client     *scaleset.Client
	connecting step
	deleting   step
}

func (s *scaleSet) holds(r *runner) bool {
	return s.record.ID > 0 && r.ScaleSet.is(s.record.address())
}

func (s *scaleSet) useClient(client *scaleset.Client) {
	s.client = client
	s.connecting = step{}
}

func (c *controller) canReachOnGitHub(s *scaleSet) bool {
	return s != nil && c.appUnusable == nil && (s.client != nil || s.connecting.failure == nil)
}

func (c *controller) loadScaleSets() error {
	recorded, err := c.scaleSetRecords.all()
	if err != nil {
		return err
	}
	for key, record := range recorded {
		c.scaleSets[key] = &scaleSet{key: key, record: record}
		if c.appUnusable != nil {
			log.Error(
				"could not reach the scale set on GitHub, so it stays there until the app settings are back",
				"scale_set", record.Name, "group", record.RunnerGroup, "url", record.URL, "error", c.appUnusable,
			)
		}
	}
	return nil
}

func (c *controller) recordScaleSet(s *scaleSet, record scaleSetRecord) error {
	if err := c.scaleSetRecords.write(s.key, record); err != nil {
		return err
	}
	s.record = record
	c.scaleSets[s.key] = s
	return nil
}

func (c *controller) forgetScaleSet(s *scaleSet) {
	if err := c.scaleSetRecords.remove(s.key); err != nil {
		log.Error("could not forget a scale set, so the controller tries again later", "error", err)
		return
	}
	delete(c.scaleSets, s.key)
	for _, t := range c.targets {
		if t.scaleSet == s {
			c.stopUsingScaleSet(t)
		}
	}
}

func (c *controller) noteRunnersRemovedWith(s *scaleSet) {
	for _, r := range c.runners {
		if s.holds(r) {
			r.removal.removedFromGitHub = true
		}
	}
}

func (c *controller) scaleSetAt(address scaleSetAddress) *scaleSet {
	for _, s := range c.scaleSets {
		if s.record.ID > 0 && s.record.address().is(address) {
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
)

func (c *controller) roleOf(s *scaleSet) (scaleSetRole, *target) {
	if t := c.targetOf(s); t != nil {
		return servesTarget, t
	}
	if c.isAwaitedByTarget(s) {
		return awaitsTarget, nil
	}
	return retired, nil
}

func (c *controller) isRetired(s *scaleSet) bool {
	role, _ := c.roleOf(s)
	return role == retired
}

func (c *controller) hasRunners(s *scaleSet) bool {
	for _, r := range c.runners {
		if s.holds(r) {
			return true
		}
	}
	return false
}
