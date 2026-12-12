package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/durablefile"
	"company-self-hosted-runners/blocks/go-library/folderlock"
	"company-self-hosted-runners/blocks/go-library/imagecache"
	"company-self-hosted-runners/blocks/go-library/runnerfolder"
)

const (
	unfinishedRunnerFolderSuffix = ".new"
	tidyingRunnerFoldersProblem  = "tidying the runner folders"
)

func makeRunnerFolder(ctx context.Context, runnerFolder, template, project string, progressed func()) error {
	unfinished := runnerFolder + unfinishedRunnerFolderSuffix
	if err := os.MkdirAll(filepath.Dir(runnerFolder), 0o755); err != nil {
		return fmt.Errorf("could not make the runner folder of the project %s: %w", project, err)
	}
	if err := copyonwrite.Remove(ctx, unfinished, progressed); err != nil {
		return fmt.Errorf("could not remove an unfinished runner folder of the project %s: %w", project, err)
	}
	progressed()
	if err := fillRunnerFolder(ctx, unfinished, template, project, progressed); err != nil {
		return err
	}
	if err := runnerfolder.MakeFoldersInside(unfinished); err != nil {
		return err
	}
	if err := os.Rename(unfinished, runnerFolder); err != nil {
		return fmt.Errorf("could not make the runner folder of the project %s: %w", project, err)
	}
	return nil
}

func fillRunnerFolder(ctx context.Context, runnerFolder, template, project string, progressed func()) error {
	lockedTemplate, err := lockRunnerFolderTemplate(ctx, template)
	if err != nil {
		return fmt.Errorf("could not lock the runner folder template for the project %s: %w", project, err)
	}
	if lockedTemplate == nil {
		if template != "" {
			log.Warn("makes the runner folder empty, because the runner folder template does not exist", "project", project)
		}
		if err := os.Mkdir(runnerFolder, 0o755); err != nil {
			return fmt.Errorf("could not make the runner folder of the project %s: %w", project, err)
		}
		return nil
	}
	defer lockedTemplate.Close()
	progressed()
	if err := copyonwrite.Copy(ctx, template, runnerFolder, progressed); err != nil {
		return fmt.Errorf("could not copy the runner folder template for the project %s: %w", project, err)
	}
	return nil
}

func lockRunnerFolderTemplate(ctx context.Context, template string) (*os.File, error) {
	if template == "" {
		return nil, nil
	}
	lockedTemplate, err := folderlock.Open(ctx, template, syscall.LOCK_SH)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return lockedTemplate, err
}

func (c *controller) tidyRunnerFolders(ctx context.Context) {
	inUse := map[string]bool{}
	for _, r := range c.runners {
		if r.occupiesPlace() {
			inUse[r.runnerFolderName()] = true
		}
	}
	for project := range c.strayProjects {
		inUse[project] = true
		if number, isSlot := slotOfProject(project); isSlot {
			inUse[runnerfolder.SlotName(number)] = true
		}
	}
	seen := map[string]bool{}
	everySourceListed := true
	finishing := context.WithoutCancel(ctx)
	for _, source := range []*runnerSource{c.sources.persisted, c.sources.ephemeral} {
		folders, err := os.ReadDir(source.runnerFoldersParentFolder)
		if err != nil {
			if !os.IsNotExist(err) {
				log.Error("could not list the runner folders", "kind", source.kind, "error", err)
				c.listingRunnerFolders.noteFailureSince(err, time.Now())
				everySourceListed = false
			}
			continue
		}
		for _, folder := range folders {
			seen[folder.Name()] = true
			runnerFolderName := strings.TrimSuffix(folder.Name(), unfinishedRunnerFolderSuffix)
			if inUse[runnerFolderName] {
				continue
			}
			number, isSlot := runnerfolder.SlotOf(runnerFolderName)
			switch {
			case !source.keepsRunnerFolder || (isSlot && strings.HasSuffix(folder.Name(), unfinishedRunnerFolderSuffix)):
				c.tidyInWorker(folder.Name(), func(progressed func()) error {
					return removeRunnerFolder(finishing, source, folder.Name(), progressed)
				})
			case isSlot && number > source.places:
				if c.runnerFolderTidying[folder.Name()] == nil {
					log.Info("hands the runner folder of a slot above the runner count to the job image cache", "slot", number)
				}
				endedRunnerFoldersParentFolder := c.endedRunnerFoldersParentFolder
				c.tidyInWorker(folder.Name(), func(progressed func()) error {
					return handRunnerFolderToImageCache(
						finishing, source, folder.Name(), endedRunnerFoldersParentFolder, progressed,
					)
				})
			}
		}
	}
	if everySourceListed {
		c.listingRunnerFolders.forget()
	}
	c.health.noteFailures(tidyingRunnerFoldersProblem, &c.listingRunnerFolders)
	for _, tidying := range c.runnerFolderTidying {
		c.health.noteStep(tidyingRunnerFoldersProblem, tidying)
	}
	for folder, tidying := range c.runnerFolderTidying {
		if everySourceListed && !seen[folder] && !tidying.inFlight {
			delete(c.runnerFolderTidying, folder)
		}
	}
}

func (c *controller) tidyInWorker(folder string, tidy func(progressed func()) error) {
	tidying := c.runnerFolderTidying[folder]
	if tidying == nil {
		tidying = &step{}
		c.runnerFolderTidying[folder] = tidying
	}
	if !tidying.mayStart() {
		return
	}
	attempt := tidying.begin()
	c.inWorker(func() event { return runnerFolderTidied{folder: folder, err: tidy(attempt.made)} })
}

type runnerFolderTidied struct {
	folder string
	err    error
}

func (e runnerFolderTidied) apply(c *controller) {
	tidying := c.runnerFolderTidying[e.folder]
	if tidying == nil {
		return
	}
	if e.err != nil {
		tidying.failed(e.err)
		return
	}
	tidying.succeeded()
	delete(c.runnerFolderTidying, e.folder)
}

func (c *controller) runnerFolderIsBeingTidied(runnerFolderName string) bool {
	return c.runnerFolderTidying[runnerFolderName] != nil ||
		c.runnerFolderTidying[runnerFolderName+unfinishedRunnerFolderSuffix] != nil
}

func handRunnerFolderToImageCache(
	ctx context.Context, source *runnerSource, runnerFolderName, endedRunnerFoldersParentFolder string, progressed func(),
) error {
	ended := filepath.Join(endedRunnerFoldersParentFolder, runnerfolder.EndedRunnerFolderName(runnerFolderName, time.Now()))
	err := os.MkdirAll(endedRunnerFoldersParentFolder, 0o755)
	if err == nil {
		err = os.Rename(source.runnerFolder(runnerFolderName), ended)
	}
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	log.Error(
		"could not hand the runner folder to the job image cache, so it is removed",
		"runner_folder", runnerFolderName, "error", err,
	)
	return removeRunnerFolder(ctx, source, runnerFolderName, progressed)
}

func handSlotRecordsToImageCache(
	source *runnerSource, slot, endedRunnerFoldersParentFolder string, recordsInStorage imagecache.RecordsInStorage,
	progressed func(),
) {
	slotFolder := source.runnerFolder(slot)
	if _, err := os.Stat(slotFolder); os.IsNotExist(err) {
		return
	}
	unfinished := filepath.Join(endedRunnerFoldersParentFolder, runnerfolder.UnfinishedSlotRecordsFolderName(slot))
	err := gatherSlotRecords(slotFolder, unfinished, recordsInStorage, progressed)
	if err == nil {
		err = durablefile.Rename(
			unfinished, filepath.Join(endedRunnerFoldersParentFolder, runnerfolder.SlotRecordsFolderName(slot, time.Now())),
		)
	}
	progressed()
	if err != nil {
		log.Error(
			"could not hand the records of the slot to the job image cache, "+
				"so its uses reach the cache with the slot's next job end or at the next host start",
			"slot", slot, "error", err,
		)
		if err := os.RemoveAll(unfinished); err != nil {
			log.Error("could not remove an unfinished hand-over to the job image cache", "folder", unfinished, "error", err)
		}
	}
}

func gatherSlotRecords(
	slotFolder, gathered string, recordsInStorage imagecache.RecordsInStorage, progressed func(),
) error {
	if err := os.RemoveAll(gathered); err != nil {
		return err
	}
	if err := os.MkdirAll(runnerfolder.Storage(gathered), 0o755); err != nil {
		return err
	}
	for _, inStorage := range recordsInStorage {
		progressed()
		data, err := imagecache.ReadRecordInRunnerFolder(slotFolder, inStorage.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			log.Warn(
				"skipped a record that could not be read as a plain file",
				"runner_folder", slotFolder, "record", inStorage.Path, "error", err,
			)
			continue
		}
		record := filepath.Join(runnerfolder.Storage(gathered), inStorage.Path)
		if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(record, data, 0o644); err != nil {
			return err
		}
	}
	progressed()
	return durablefile.SyncEverythingIn(gathered)
}

func removeUnfinishedHandOvers(endedRunnerFoldersParentFolder string) {
	folders, err := os.ReadDir(endedRunnerFoldersParentFolder)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Error("could not list the folders handed to the job image cache", "error", err)
		}
		return
	}
	for _, folder := range folders {
		if !runnerfolder.IsUnfinishedHandOver(folder.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(endedRunnerFoldersParentFolder, folder.Name())); err != nil {
			log.Error("could not remove an unfinished hand-over to the job image cache", "folder", folder.Name(), "error", err)
			continue
		}
		log.Info("removed a hand-over to the job image cache that a stop cut off", "folder", folder.Name())
	}
}

func removeRunnerFolder(ctx context.Context, source *runnerSource, runnerFolderName string, progressed func()) error {
	if err := copyonwrite.Remove(ctx, source.runnerFolder(runnerFolderName), progressed); err != nil {
		log.Error(
			"could not remove a runner folder, so the controller tries again later",
			"runner_folder", runnerFolderName, "error", err,
		)
		return fmt.Errorf("could not remove the runner folder %s: %w", runnerFolderName, err)
	}
	return nil
}
