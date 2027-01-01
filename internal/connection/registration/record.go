package registration

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/google/go-github/v94/github"
)

// recordFile is the name of the record in the folder of the runner system.
const recordFile = "registered-runners.json"

// entry is one runner that this runner system registered.
type entry struct {
	Name string `json:"name"`
	// Place is the organization or the repository where it is registered.
	Place string `json:"place"`
	// ID is 0 until GitHub has given the runner its id.
	ID int64 `json:"id"`
}

// fits says whether a runner that GitHub lists is the runner of the entry.
func (e entry) fits(runner *github.Runner) bool {
	return runner.GetName() == e.Name && (e.ID == 0 || runner.GetID() == e.ID)
}

// record is the runner system's own list of the runners that it registered.
// An entry is written before the runner is registered, so that a hard stop
// at any moment leaves the runner findable at the next start.
type record struct {
	folder string

	mu      sync.Mutex
	entries []entry
}

// openRecord reads the record in the given folder, or starts an empty one.
func openRecord(folder string) (*record, error) {
	r := &record{folder: folder}
	path := filepath.Join(folder, recordFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the record of registered runners: %w", err)
	}
	if err := json.Unmarshal(data, &r.entries); err != nil {
		return nil, fmt.Errorf("the record of registered runners %q is damaged: %w", path, err)
	}
	return r, nil
}

// all gives a copy of the entries.
func (r *record) all() []entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.entries)
}

// get gives the entry with the given name.
func (r *record) get(name string) (entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.index(name)
	if i < 0 {
		return entry{}, fmt.Errorf("the record holds no runner %q", name)
	}
	return r.entries[i], nil
}

// add writes an entry for a runner that is about to be registered.
func (r *record) add(e entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
	return r.save()
}

// setID keeps the id that GitHub gave to the runner with the given name.
func (r *record) setID(name string, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.index(name)
	if i < 0 {
		return fmt.Errorf("the record holds no runner %q", name)
	}
	r.entries[i].ID = id
	return r.save()
}

// delete removes the entry with the given name.
func (r *record) delete(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = slices.DeleteFunc(r.entries, func(e entry) bool { return e.Name == name })
	return r.save()
}

// index finds the entry with the given name, and gives -1 when there is none.
func (r *record) index(name string) int {
	return slices.IndexFunc(r.entries, func(e entry) bool { return e.Name == name })
}

// save writes the record through a new file and waits until the disk holds
// it, so that a loss of power leaves either the old record or the new one.
func (r *record) save() error {
	data, err := json.MarshalIndent(r.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	path := filepath.Join(r.folder, recordFile)
	if err := writeAndSync(path+".new", data); err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	if err := syncFolder(r.folder); err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	return nil
}

// writeAndSync writes a file and waits until the disk holds its content.
func writeAndSync(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	return errors.Join(file.Sync(), file.Close())
}

// syncFolder waits until the disk holds the names of the files in the folder.
func syncFolder(path string) error {
	folder, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
