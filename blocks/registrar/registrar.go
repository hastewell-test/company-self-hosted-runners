package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

type registrar struct {
	runnersFolder      string
	runnerNames        map[string]bool
	wanted             registrationSettings
	app                githubapp.App
	registrations      registrationRecords
	registrationTokens registrationTokens
	program            runnerProgram
	retryAfter         map[string]time.Time
}

func (r *registrar) lookAfterRunners(ctx context.Context) (somethingToCleanUpStays bool) {
	somethingToCleanUpStays = r.removeRegistrationsWithoutFolder(ctx)
	for _, name := range visibleEntries(r.runnersFolder) {
		if ctx.Err() != nil {
			return true
		}
		if r.lookAfterRunnerFolder(ctx, name) {
			somethingToCleanUpStays = true
		}
	}
	return somethingToCleanUpStays
}

func (r *registrar) removeRegistrationsWithoutFolder(ctx context.Context) (registrationStays bool) {
	for _, name := range visibleEntries(r.registrations.folder) {
		if ctx.Err() != nil {
			return true
		}
		if !isFile(filepath.Join(r.registrations.folder, name)) || isUnfinished(name) || r.runnerNames[name] ||
			isFolder(filepath.Join(r.runnersFolder, name)) {
			continue
		}
		registrationStays = true
		if r.isWaitingToRetry(name) {
			continue
		}
		if err := r.unregister(ctx, name); err != nil {
			r.retryLater(ctx, name, "could not remove the runner from GitHub", err)
		}
	}
	return registrationStays
}

func (r *registrar) lookAfterRunnerFolder(ctx context.Context, name string) (folderStays bool) {
	folder := filepath.Join(r.runnersFolder, name)
	folderInfo, err := os.Lstat(folder)
	if err != nil || !folderInfo.IsDir() {
		return false
	}
	switch {
	case r.isWaitingToRetry(name):
		return true
	case !r.runnerNames[strings.TrimSuffix(name, unfinishedSuffix)]:
		return !r.removeRunner(ctx, name, folder)
	case isUnfinished(name) || isOwnedByRoot(folderInfo):
		return true
	case isFile(filepath.Join(folder, ".runner")):
		r.unregisterIfSettingsChanged(ctx, name)
		return true
	default:
		r.registerOrRetryLater(ctx, name, folder, folderInfo)
		return true
	}
}

func (r *registrar) removeRunner(ctx context.Context, name, folder string) (removed bool) {
	if err := r.unregister(ctx, name); err != nil {
		r.retryLater(ctx, name, "could not remove the runner from GitHub", err)
		return false
	}
	if err := os.RemoveAll(folder); err != nil {
		r.retryLater(ctx, name, "could not remove the folder of the runner", err)
		return false
	}
	log.Info("removed the folder of the runner, because it is not one of the runners", "runner", name)
	return true
}

func (r *registrar) unregisterIfSettingsChanged(ctx context.Context, name string) {
	if !r.registrations.holdsOtherSettings(name, r.wanted) {
		return
	}
	if err := r.unregister(ctx, name); err != nil {
		r.retryLater(ctx, name, "could not remove the runner from GitHub, where it is registered with other settings", err)
		return
	}
	log.Info(
		"the runner was registered with other settings, so it gets a new registration once it has stopped",
		"runner", name,
	)
}

func (r *registrar) registerOrRetryLater(ctx context.Context, name, folder string, folderInfo os.FileInfo) {
	registrationToken, err := r.registrationTokens.get(ctx, r.app, r.wanted.URL)
	if err == nil {
		err = r.register(name, folder, folderInfo, registrationToken)
	}
	if err != nil {
		r.registrationTokens.forget()
		r.retryLater(ctx, name, "could not register the runner", err)
	}
}

func (r *registrar) isWaitingToRetry(name string) bool {
	return time.Now().Before(r.retryAfter[name])
}

func (r *registrar) retryLater(ctx context.Context, name, problem string, err error) {
	if ctx.Err() != nil {
		return
	}
	log.Error(problem+", so the registrar tries again in a minute", "runner", name, "error", err)
	r.retryAfter[name] = time.Now().Add(waitBeforeRetry)
	problems.Report(lookingAfterRunner(name), fmt.Errorf("%s: %w", problem, err))
}

func (r *registrar) forgetProblemsSolvedSince(roundStart time.Time) {
	for name, retryTime := range r.retryAfter {
		if !retryTime.After(roundStart) {
			delete(r.retryAfter, name)
			problems.Clear(lookingAfterRunner(name))
		}
	}
}

func lookingAfterRunner(name string) string {
	return "looking after the runner " + name
}

const unfinishedSuffix = ".new"

func isUnfinished(name string) bool {
	return strings.HasSuffix(name, unfinishedSuffix)
}

func isOwnedByRoot(info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == 0
}

func visibleEntries(folder string) []string {
	entries, _ := os.ReadDir(folder)
	var names []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	return names
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
