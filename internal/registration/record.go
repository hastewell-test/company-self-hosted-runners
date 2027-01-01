package registration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"company-self-hosted-runners/internal/description"
)

// recordFile is the name of the record in the folder of the runner system.
const recordFile = "registered-runners.json"

// Entry is one runner that this runner system registered.
type Entry struct {
	Name string           `json:"name"`
	Kind description.Kind `json:"kind"`
	// ID is 0 until GitHub has given the runner its id.
	ID int64 `json:"id"`
}

// Record is the runner system's own list of the runners that it registered.
// An entry is written before the runner is registered, so that a hard stop
// at any moment leaves the runner findable at the next start.
type Record struct {
	path string

	mu      sync.Mutex
	entries []Entry
}

// OpenRecord reads the record in the given folder, or starts an empty one.
func OpenRecord(folder string) (*Record, error) {
	record := &Record{path: filepath.Join(folder, recordFile)}
	data, err := os.ReadFile(record.path)
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the record of registered runners: %w", err)
	}
	if err := json.Unmarshal(data, &record.entries); err != nil {
		return nil, fmt.Errorf("the record of registered runners %q is damaged: %w", record.path, err)
	}
	return record, nil
}

// Entries gives a copy of the entries.
func (r *Record) Entries() []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Entry(nil), r.entries...)
}

// Add writes an entry for a runner that is about to be registered. It takes
// the place of an earlier entry with the same name.
func (r *Record) Add(name string, kind description.Kind) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.without(name), Entry{Name: name, Kind: kind})
	return r.save()
}

// SetID keeps the id that GitHub gave to the runner with the given name.
func (r *Record) SetID(name string, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.entries {
		if r.entries[i].Name == name {
			r.entries[i].ID = id
			return r.save()
		}
	}
	return fmt.Errorf("the record holds no runner %q", name)
}

// Delete removes the entry of the runner with the given name.
func (r *Record) Delete(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = r.without(name)
	return r.save()
}

// without gives the entries besides the one with the given name.
func (r *Record) without(name string) []Entry {
	return slices.DeleteFunc(slices.Clone(r.entries), func(entry Entry) bool { return entry.Name == name })
}

// save writes the record through a new file, so that a hard stop never
// leaves half a record.
func (r *Record) save() error {
	data, err := json.MarshalIndent(r.entries, "", "  ")
	if err != nil {
		return err
	}
	temporary := r.path + ".new"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	if err := os.Rename(temporary, r.path); err != nil {
		return fmt.Errorf("writing the record of registered runners: %w", err)
	}
	return nil
}

// RemoveLeftovers removes from GitHub the ephemeral runners of the record that
// a hard stop left behind, which are all besides the ones in alive. GitHub
// still shows a dead runner as online for a while, so its answer cannot tell
// the two apart. A runner that GitHub still counts as busy cannot be removed
// yet; its entry stays for the next start. Persisted runners stay, because
// they come back as themselves.
func (r *Registrar) RemoveLeftovers(ctx context.Context, record *Record, alive []string) error {
	for _, entry := range record.Entries() {
		if entry.Kind != description.Ephemeral || slices.Contains(alive, entry.Name) {
			continue
		}
		runner, found, err := r.lookUp(ctx, entry)
		if err != nil {
			return err
		}
		if found {
			err := r.Remove(ctx, runner.ID)
			if errors.Is(err, ErrBusy) {
				continue
			}
			if err != nil {
				return err
			}
		}
		if err := record.Delete(entry.Name); err != nil {
			return err
		}
	}
	return nil
}

// CheckOwnLabels refuses a persisted slot whose own label a runner on GitHub
// carries that is not in the record of this runner system.
func (r *Registrar) CheckOwnLabels(ctx context.Context, record *Record, persistedNames []string) error {
	ours := map[string]bool{}
	for _, entry := range record.Entries() {
		ours[entry.Name] = true
	}
	runners, err := r.All(ctx)
	if err != nil {
		return err
	}
	for _, name := range persistedNames {
		own := strings.ToLower(description.OwnLabel(name))
		for _, runner := range runners {
			if ours[runner.Name] {
				continue
			}
			for _, label := range runner.Labels {
				if strings.ToLower(label) == own {
					return fmt.Errorf("the runner %q on GitHub already carries the label %q, which only the persisted runner %q may carry", runner.Name, description.OwnLabel(name), name)
				}
			}
		}
	}
	return nil
}

// lookUp finds the runner of an entry, by its name when the id is not known.
func (r *Registrar) lookUp(ctx context.Context, entry Entry) (Runner, bool, error) {
	if entry.ID != 0 {
		return r.Get(ctx, entry.ID)
	}
	return r.Find(ctx, entry.Name)
}
