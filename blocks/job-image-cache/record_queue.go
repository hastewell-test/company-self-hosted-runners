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
	containerCreationsRecord = "container-creations"
	pulledImagesRecord       = "pulled-images"
	madeImagesRecord         = "made-images"
	endedRunnerEntryKind     = "ended-runner"
	slotEntryKind            = "slot"
)

type recordFiles struct {
	containerCreations string
	pulledImages       string
	madeImages         string
}

func (r recordFiles) byName() map[string]string {
	return map[string]string{
		containerCreationsRecord: r.containerCreations,
		pulledImagesRecord:       r.pulledImages,
		madeImagesRecord:         r.madeImages,
	}
}

type recordsInStorage struct {
	runnerDocker recordFiles
	jobDocker    recordFiles
}

func (r recordsInStorage) dockers() map[string]recordFiles {
	return map[string]recordFiles{imagecache.RunnerDocker: r.runnerDocker, imagecache.JobDocker: r.jobDocker}
}

type recordQueue struct {
	folder string
}

func newRecordQueue(cacheFolder string) recordQueue {
	return recordQueue{folder: filepath.Join(cacheFolder, "records-waiting")}
}

func entryName(kind, source string) string {
	return fmt.Sprintf("%020d-%s-%s", time.Now().UnixNano(), kind, source)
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

func entrySource(entry string) string {
	_, kindAndSource, _ := strings.Cut(entry, "-")
	return kindAndSource
}

func (q recordQueue) add(kind, source, runnerFolder string, records recordsInStorage) error {
	if err := durablefile.MakeFolder(q.folder); err != nil {
		return err
	}
	name := entryName(kind, source)
	entry := filepath.Join(q.folder, name)
	partial := entry + ".new"
	defer os.RemoveAll(partial)
	for docker, files := range records.dockers() {
		if err := os.MkdirAll(filepath.Join(partial, docker), 0o755); err != nil {
			return err
		}
		for record, inStorage := range files.byName() {
			if err := copyRecord(runnerFolder, inStorage, filepath.Join(partial, docker, record)); err != nil {
				return err
			}
		}
	}
	if err := durablefile.SyncEverythingIn(partial); err != nil {
		return err
	}
	if err := durablefile.Rename(partial, entry); err != nil {
		return err
	}
	if kind == slotEntryKind {
		q.removeEarlierEntriesOf(kind, source, name)
	}
	return nil
}

func copyRecord(runnerFolder, inStorage, destination string) error {
	data, err := readRecordBeneath(runnerFolder, inStorage)
	if err != nil {
		return nil
	}
	return os.WriteFile(destination, data, 0o644)
}

func readRecordBeneath(runnerFolder, inStorage string) ([]byte, error) {
	relative := filepath.Join(runnerfolder.StorageFolderName, inStorage)
	record, err := openBeneath(runnerFolder, relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var data []byte
	if err == nil {
		data, err = imagecache.ReadEndOfRecord(record)
		record.Close()
	}
	if err != nil {
		log.Warn(
			"skipped a record that could not be read as a plain file",
			"runner_folder", runnerFolder, "record", relative, "error", err,
		)
	}
	return data, err
}

func (q recordQueue) entries() []string {
	files, err := os.ReadDir(q.folder)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Error("could not list the records that wait", "error", err)
		}
		return nil
	}
	var entries []string
	for _, file := range files {
		if isEntry(file) {
			entries = append(entries, file.Name())
		}
	}
	slices.Sort(entries)
	return entries
}

func isEntry(file os.DirEntry) bool {
	return file.IsDir() && !strings.HasSuffix(file.Name(), ".new") && entryKind(file.Name()) != ""
}

func (q recordQueue) removeEarlierEntriesOf(kind, source, latest string) {
	for _, entry := range q.entries() {
		if entry < latest && strings.HasSuffix(entry, "-"+kind+"-"+source) {
			q.remove(entry)
		}
	}
}

func (q recordQueue) remove(entry string) {
	if err := os.RemoveAll(filepath.Join(q.folder, entry)); err != nil {
		log.Error("could not remove records that were taken", "entry", entry, "error", err)
	}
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

func readRecordsBeneath(runnerFolder string, files recordFiles) imagecache.Records {
	return parseRecords(runnerFolder, func(name string) []byte {
		data, _ := readRecordBeneath(runnerFolder, files.byName()[name])
		return data
	})
}

func parseRecords(place string, read func(name string) []byte) imagecache.Records {
	var records imagecache.Records
	readAt := time.Now().UTC()
	var badLines [3]int
	records.Creations, badLines[0] = imagecache.ParseContainerCreations(read(containerCreationsRecord), readAt)
	records.Pulled, badLines[1] = imagecache.ParsePulledImages(read(pulledImagesRecord), readAt)
	records.Made, badLines[2] = imagecache.ParseMadeImages(read(madeImagesRecord), readAt)
	for index, name := range []string{containerCreationsRecord, pulledImagesRecord, madeImagesRecord} {
		if badLines[index] > 0 {
			log.Warn("skipped lines that are not well-formed records", "place", place, "record", name, "lines", badLines[index])
		}
	}
	return records
}
