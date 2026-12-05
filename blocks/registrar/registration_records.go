package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var runnerIDPattern = regexp.MustCompile(`^[0-9]+$`)

type registrationSettings struct {
	URL         string
	Labels      string
	RunnerGroup string
}

func (s registrationSettings) lines() []string {
	return []string{"url=" + s.URL, "labels=" + s.Labels, "runner-group=" + s.RunnerGroup}
}

type registrationRecord struct {
	settingsLines []string
	runnerID      string
}

func (r registrationRecord) setting(name string) string {
	for _, line := range r.settingsLines {
		if value, found := strings.CutPrefix(line, name+"="); found {
			return value
		}
	}
	return ""
}

type registrationRecords struct {
	folder string
}

func (r registrationRecords) prepareFolder() error {
	if err := os.MkdirAll(r.folder, 0o700); err != nil {
		return fmt.Errorf("could not make the folder of the registration records: %w", err)
	}
	if err := os.Chmod(r.folder, 0o700); err != nil {
		return fmt.Errorf("could not make the folder of the registration records private: %w", err)
	}
	return nil
}

func (r registrationRecords) write(name string, settings registrationSettings, runnerID string) error {
	record := filepath.Join(r.folder, name)
	text := strings.Join(append(settings.lines(), "id="+runnerID), "\n") + "\n"
	if err := os.WriteFile(record+unfinishedSuffix, []byte(text), 0o600); err != nil {
		return fmt.Errorf("could not write the registration record: %w", err)
	}
	if err := os.Rename(record+unfinishedSuffix, record); err != nil {
		return fmt.Errorf("could not write the registration record: %w", err)
	}
	return nil
}

func (r registrationRecords) read(name string) (record registrationRecord, found bool, err error) {
	path := filepath.Join(r.folder, name)
	if !isFile(path) {
		return record, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return record, false, fmt.Errorf("could not read the registration record: %w", err)
	}
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if runnerID, isRunnerID := strings.CutPrefix(line, "id="); isRunnerID {
			if record.runnerID == "" {
				record.runnerID = runnerID
			}
		} else {
			record.settingsLines = append(record.settingsLines, line)
		}
	}
	return record, true, nil
}

func (r registrationRecords) holdsOtherSettings(name string, wanted registrationSettings) bool {
	record, found, err := r.read(name)
	return err == nil && found &&
		strings.Join(record.settingsLines, "\n") != strings.Join(wanted.lines(), "\n")
}

func (r registrationRecords) remove(name string) error {
	if err := os.Remove(filepath.Join(r.folder, name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove the registration record: %w", err)
	}
	return nil
}
