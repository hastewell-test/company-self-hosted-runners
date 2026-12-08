package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/jsonfile"
	"company-self-hosted-runners/blocks/go-library/slotstorage"
)

type registration struct {
	Name       string
	Project    string
	Slot       int
	ScaleSetID int
	RunnerID   int
	RecordedAt time.Time
}

type registrations struct {
	folder string
}

func (r registrations) prepareFolder() error {
	if err := os.MkdirAll(r.folder, 0o755); err != nil {
		return fmt.Errorf("could not make the folder of the registration records: %w", err)
	}
	return nil
}

func (r registrations) record(registered registration) error {
	return jsonfile.Write(r.file(registered.Name), registered)
}

func (r registrations) forget(name string) error {
	if err := os.Remove(r.file(name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove the record of the registration %s: %w", name, err)
	}
	return nil
}

func (r registrations) all() ([]registration, error) {
	files, err := os.ReadDir(r.folder)
	if err != nil {
		return nil, fmt.Errorf("could not list the registration records: %w", err)
	}
	var recorded []registration
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(r.folder, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("could not read the registration record %s: %w", file.Name(), err)
		}
		var registered registration
		if err := json.Unmarshal(data, &registered); err != nil || registered.Name == "" || registered.Project == "" {
			return nil, fmt.Errorf("the registration record %s is not readable", file.Name())
		}
		recorded = append(recorded, registered)
	}
	return recorded, nil
}

func (r registrations) file(name string) string {
	return filepath.Join(r.folder, name+".json")
}

func latestRegistrationOfEachProject(recorded []registration) map[string]registration {
	latest := map[string]registration{}
	for _, registered := range recorded {
		if current, found := latest[registered.Project]; !found || registered.RecordedAt.After(current.RecordedAt) {
			latest[registered.Project] = registered
		}
	}
	return latest
}

func (r registration) storageName() string {
	if r.Slot > 0 {
		return slotstorage.Name(r.Slot)
	}
	return r.Project
}
