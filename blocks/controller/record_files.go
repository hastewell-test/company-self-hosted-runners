package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

const (
	recordFileSuffix       = ".json"
	unfinishedRecordSuffix = recordFileSuffix + ".new"
)

type recordFolder[T any] struct {
	folder   string
	kind     string
	isUsable func(T) bool
}

func (r recordFolder[T]) all() (map[string]T, error) {
	if err := durablefile.MakeFolder(r.folder); err != nil {
		return nil, fmt.Errorf("could not make the folder of the %ss: %w", r.kind, err)
	}
	files, err := os.ReadDir(r.folder)
	if err != nil {
		return nil, fmt.Errorf("could not list the %ss: %w", r.kind, err)
	}
	recorded := map[string]T{}
	for _, file := range files {
		path := filepath.Join(r.folder, file.Name())
		switch {
		case strings.HasSuffix(file.Name(), unfinishedRecordSuffix):
			if err := removeUnfinishedRecord(path); err != nil {
				return nil, err
			}
		case strings.HasSuffix(file.Name(), recordFileSuffix):
			record, found, err := readRecordFile(path, r.kind, r.isUsable)
			if err != nil {
				return nil, err
			}
			if found {
				recorded[strings.TrimSuffix(file.Name(), recordFileSuffix)] = record
			}
		}
	}
	return recorded, nil
}

func (r recordFolder[T]) write(key string, record T) error {
	if !r.isUsable(record) {
		return fmt.Errorf("the %s %s is not complete, so the controller does not write it: %+v", r.kind, key, record)
	}
	return jsonfile.Write(r.file(key), record)
}

func (r recordFolder[T]) remove(key string) error {
	if err := durablefile.Remove(r.file(key)); err != nil {
		return fmt.Errorf("could not remove the %s %s: %w", r.kind, key, err)
	}
	return nil
}

func (r recordFolder[T]) file(key string) string {
	return filepath.Join(r.folder, key+recordFileSuffix)
}

func readRecordFile[T any](file, kind string, isUsable func(T) bool) (record T, found bool, err error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return record, false, nil
	}
	if err != nil {
		return record, false, fmt.Errorf("could not read the %s %s: %w", kind, file, err)
	}
	if err := json.Unmarshal(data, &record); err == nil && isUsable(record) {
		return record, true, nil
	}
	log.Warn("a "+kind+" is not usable, so it counts as none and the controller removes it", "file", file)
	if err := durablefile.Remove(file); err != nil {
		return record, false, fmt.Errorf("could not remove the unusable %s %s: %w", kind, file, err)
	}
	var none T
	return none, false, nil
}

func removeUnfinishedRecord(file string) error {
	if err := durablefile.Remove(file); err != nil {
		return fmt.Errorf("could not remove the unfinished record %s: %w", file, err)
	}
	log.Info("removed a record whose writing a stop cut off", "file", file)
	return nil
}
