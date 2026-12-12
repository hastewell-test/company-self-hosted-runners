package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

const (
	endedRunnerEntryKind = "ended-runner"
	slotEntryKind        = "slot"
)

type recordQueue struct {
	folder        string
	settledFolder string
}

func newRecordQueue(cacheFolder string) recordQueue {
	return recordQueue{
		folder:        filepath.Join(cacheFolder, "records-waiting"),
		settledFolder: filepath.Join(cacheFolder, "records-settled"),
	}
}

func entryName(at time.Time, kind, source string) string {
	return fmt.Sprintf("%020d-%s-%s", at.UnixNano(), kind, source)
}

func handOverEntry(handOver string) (entry, kind, source string, isHandOver bool) {
	endedAt, _, isHandOver := runnerfolder.ParseHandOverName(handOver)
	if !isHandOver {
		return "", "", "", false
	}
	kind, source = endedRunnerEntryKind, handOver
	if slot, isSlotRecords := runnerfolder.SlotOfRecordsFolder(handOver); isSlotRecords {
		kind, source = slotEntryKind, slot
	}
	return entryName(endedAt, kind, source), kind, source, true
}

func entryKind(entry string) string {
	_, rest, _ := strings.Cut(entry, "-")
	for _, kind := range []string{endedRunnerEntryKind, slotEntryKind} {
		if strings.HasPrefix(rest, kind+"-") {
			return kind
		}
	}
	return ""
}

func entryKindAndSource(entry string) string {
	_, kindAndSource, _ := strings.Cut(entry, "-")
	return kindAndSource
}

func sourceOf(entry, kind string) string {
	return strings.TrimPrefix(entryKindAndSource(entry), kind+"-")
}

func (q recordQueue) add(entry, runnerFolder string, records imagecache.RecordsInStorage) error {
	if err := durablefile.MakeFolder(q.folder); err != nil {
		return err
	}
	partial := filepath.Join(q.folder, entry) + ".new"
	defer os.RemoveAll(partial)
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	for _, record := range records {
		if err := os.MkdirAll(filepath.Join(partial, record.Docker), 0o755); err != nil {
			return err
		}
		if err := copyRecord(runnerFolder, record.Path, filepath.Join(partial, record.Docker, record.Kind)); err != nil {
			return err
		}
	}
	if err := durablefile.SyncEverythingIn(partial); err != nil {
		return err
	}
	if err := durablefile.Rename(partial, filepath.Join(q.folder, entry)); err != nil {
		return err
	}
	if entryKind(entry) == slotEntryKind {
		q.removeEarlierOfSlot(entry)
	}
	return nil
}

func copyRecord(runnerFolder, inStorage, destination string) error {
	data, err := imagecache.ReadRecordInRunnerFolder(runnerFolder, inStorage)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		log.Warn(
			"skipped a record that could not be read as a plain file",
			"runner_folder", runnerFolder, "record", inStorage, "error", err,
		)
		return nil
	}
	return os.WriteFile(destination, data, 0o644)
}

func (q recordQueue) entries() ([]string, error) {
	entries, err := entriesIn(q.folder)
	if err != nil {
		return nil, fmt.Errorf("could not list the records that wait: %w", err)
	}
	return entries, nil
}

func (q recordQueue) settledEntries() ([]string, error) {
	entries, err := entriesIn(q.settledFolder)
	if err != nil {
		return nil, fmt.Errorf("could not list the records that no longer wait: %w", err)
	}
	return entries, nil
}

func entriesIn(folder string) ([]string, error) {
	files, err := listIfPresent(folder)
	if err != nil {
		return nil, err
	}
	var entries []string
	for _, file := range files {
		if isEntry(file) {
			entries = append(entries, file.Name())
		}
	}
	slices.Sort(entries)
	return entries, nil
}

func listIfPresent(folder string) ([]os.DirEntry, error) {
	files, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return files, err
}

func isEntry(file os.DirEntry) bool {
	return file.IsDir() && !strings.HasSuffix(file.Name(), ".new") && entryKind(file.Name()) != ""
}

type queueState struct {
	waiting []string
	settled []string
}

func (q recordQueue) state() (queueState, error) {
	waiting, err := q.entries()
	if err != nil {
		return queueState{}, err
	}
	settled, err := q.settledEntries()
	if err != nil {
		return queueState{}, err
	}
	return queueState{waiting: waiting, settled: settled}, nil
}

func (s queueState) knowsHandOver(entry string) bool {
	kind := entryKind(entry)
	return slices.ContainsFunc(slices.Concat(s.waiting, s.settled), func(known string) bool {
		if kind == endedRunnerEntryKind {
			return entryKind(known) == kind && sourceOf(known, kind) == sourceOf(entry, kind)
		}
		return known == entry
	})
}

func (s queueState) holdsNewerOfSlot(entry string) bool {
	return slices.ContainsFunc(slices.Concat(s.waiting, s.settled), func(known string) bool {
		return entryKind(known) == slotEntryKind && sourceOf(known, slotEntryKind) == sourceOf(entry, slotEntryKind) &&
			known > entry
	})
}

func (s queueState) countWaitingEndedRunners() int {
	count := 0
	for _, entry := range s.waiting {
		if entryKind(entry) == endedRunnerEntryKind {
			count++
		}
	}
	return count
}

func (q recordQueue) settle(entries ...string) error {
	if len(entries) == 0 {
		return nil
	}
	if err := durablefile.MakeFolder(q.settledFolder); err != nil {
		return fmt.Errorf("could not make the folder of the records that no longer wait: %w", err)
	}
	var failed []error
	for _, entry := range entries {
		if err := q.settleOne(entry); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (q recordQueue) settleOne(entry string) error {
	settled := filepath.Join(q.settledFolder, entry)
	if _, err := os.Lstat(filepath.Join(q.folder, entry)); errors.Is(err, os.ErrNotExist) {
		if err := durablefile.MakeFolder(settled); err != nil {
			return fmt.Errorf("could not note the records %s as no longer waiting: %w", entry, err)
		}
	} else if err := durablefile.Rename(filepath.Join(q.folder, entry), settled); err != nil {
		return fmt.Errorf("could not note the records %s as no longer waiting: %w", entry, err)
	}
	if err := removeEverythingIn(settled); err != nil {
		log.Warn("could not empty the note of records that no longer wait", "entry", entry, "error", err)
	}
	if entryKind(entry) == slotEntryKind {
		q.removeEarlierOfSlot(entry)
	}
	return nil
}

func removeEverythingIn(folder string) error {
	files, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	var failed []error
	for _, file := range files {
		failed = append(failed, os.RemoveAll(filepath.Join(folder, file.Name())))
	}
	return errors.Join(failed...)
}

func (q recordQueue) removeEarlierOfSlot(latest string) {
	slot := sourceOf(latest, slotEntryKind)
	for _, folder := range []string{q.folder, q.settledFolder} {
		files, err := listIfPresent(folder)
		if err != nil {
			log.Error("could not remove the earlier records of a slot", "slot", slot, "error", err)
			continue
		}
		for _, file := range files {
			entry := file.Name()
			if !isEntry(file) || entry >= latest || entryKind(entry) != slotEntryKind || sourceOf(entry, slotEntryKind) != slot {
				continue
			}
			if err := os.RemoveAll(filepath.Join(folder, entry)); err != nil {
				log.Error("could not remove the earlier records of a slot, so they stay beside its newer ones",
					"slot", slot, "entry", entry, "error", err)
			}
		}
	}
}

func (q recordQueue) forgetSettledHandOversNotIn(handOvers []string) error {
	settled, err := q.settledEntries()
	if err != nil {
		return err
	}
	var failed []error
	for _, entry := range settled {
		if entryKind(entry) != endedRunnerEntryKind || slices.Contains(handOvers, sourceOf(entry, endedRunnerEntryKind)) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(q.settledFolder, entry)); err != nil {
			failed = append(failed, fmt.Errorf("could not forget the records %s that no longer wait: %w", entry, err))
		}
	}
	return errors.Join(failed...)
}

func (q recordQueue) removeLeftovers() {
	files, _ := os.ReadDir(q.folder)
	for _, file := range files {
		if !isEntry(file) {
			log.Info("removed a leftover in the records that wait", "leftover", file.Name())
			if err := os.RemoveAll(filepath.Join(q.folder, file.Name())); err != nil {
				log.Error("could not remove a leftover in the records that wait", "leftover", file.Name(), "error", err)
			}
		}
	}
}

func (q recordQueue) read(entry string) map[string]imagecache.Records {
	records := map[string]imagecache.Records{}
	for _, docker := range []string{imagecache.RunnerDocker, imagecache.JobDocker} {
		folder := filepath.Join(q.folder, entry, docker)
		records[docker] = parseRecords(folder, func(name string) []byte {
			data, err := readLimited(filepath.Join(folder, name), imagecache.LargestRecord)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Error("could not read a record that waits", "record", filepath.Join(folder, name), "error", err)
			}
			return data
		})
	}
	return records
}

func parseRecords(place string, read func(name string) []byte) imagecache.Records {
	var records imagecache.Records
	readAt := time.Now().UTC()
	var badLines [3]int
	records.Creations, badLines[0] = imagecache.ParseContainerCreations(read(imagecache.ContainerCreationsRecord), readAt)
	records.Pulled, badLines[1] = imagecache.ParsePulledImages(read(imagecache.PulledImagesRecord), readAt)
	records.Made, badLines[2] = imagecache.ParseMadeImages(read(imagecache.MadeImagesRecord), readAt)
	for index, name := range imagecache.RecordKinds {
		if badLines[index] > 0 {
			log.Warn("skipped lines that are not well-formed records", "place", place, "record", name, "lines", badLines[index])
		}
	}
	return records
}
