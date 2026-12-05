package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

const forgetRegistrationRequest = ".forget-registration"

func (r *registrar) register(name, folder string, folderInfo os.FileInfo, registrationToken string) error {
	runnerFolder, owner, err := openRunnerFolder(folder, folderInfo)
	if err != nil {
		return err
	}
	defer runnerFolder.Close()
	if err := r.program.reset(); err != nil {
		return err
	}
	err = removeRequestToForgetRegistration(runnerFolder)
	if err == nil {
		err = r.program.configure(name, registrationToken, r.wanted)
	}
	if err == nil {
		err = r.recordRegistration(name)
	}
	if err == nil {
		err = r.program.handOverRegistration(runnerFolder, owner)
	}
	if resetError := r.program.reset(); err == nil {
		err = resetError
	}
	if err != nil {
		return err
	}
	log.Info("registered the runner", "runner", name)
	return nil
}

func (r *registrar) recordRegistration(name string) error {
	runnerID, err := r.program.registeredRunnerID()
	if err != nil {
		return err
	}
	return r.registrations.write(name, r.wanted, runnerID)
}

func (r *registrar) unregister(ctx context.Context, name string) error {
	record, found, err := r.registrations.read(name)
	if err != nil || !found {
		return err
	}
	if !runnerIDPattern.MatchString(record.runnerID) {
		return r.registrations.remove(name)
	}
	err = removeRunnerFromGitHub(ctx, record.setting("url"), record.runnerID)
	if errors.Is(err, githubapp.ErrNotInstalled) {
		return r.leaveRegistrationOnGitHub(name, record)
	}
	if err != nil {
		return err
	}
	if err := r.registrations.remove(name); err != nil {
		return err
	}
	log.Info("removed the runner from GitHub", "runner", name)
	return nil
}

func (r *registrar) leaveRegistrationOnGitHub(name string, record registrationRecord) error {
	if err := askRunnerToForgetRegistration(filepath.Join(r.runnersFolder, name)); err != nil {
		return err
	}
	if err := r.registrations.remove(name); err != nil {
		return err
	}
	log.Warn(
		"the app is not installed where the runner is registered, so the runner forgets that registration once it "+
			"has no job, and stays listed there as offline until someone removes it",
		"runner", name, "url", record.setting("url"),
	)
	return nil
}

func askRunnerToForgetRegistration(folder string) error {
	folderInfo, err := os.Lstat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not look at the folder of the runner: %w", err)
	}
	runnerFolder, _, err := openRunnerFolder(folder, folderInfo)
	if err != nil {
		return err
	}
	defer runnerFolder.Close()
	if err := runnerFolder.WriteFile(forgetRegistrationRequest, nil, 0o644); err != nil {
		return fmt.Errorf("could not ask the runner to forget its registration: %w", err)
	}
	return nil
}

func removeRequestToForgetRegistration(runnerFolder *os.Root) error {
	if err := runnerFolder.Remove(forgetRegistrationRequest); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("could not remove the request to forget the registration: %w", err)
	}
	return nil
}

func removeRunnerFromGitHub(ctx context.Context, configURL, runnerID string) error {
	app, err := githubapp.FromSettings(log)
	if err != nil {
		return err
	}
	placePath, err := githubapp.PlaceAPIPath(configURL)
	if err != nil {
		return err
	}
	accessToken, err := app.AccessToken(ctx, configURL)
	if err != nil {
		return err
	}
	defer githubapp.RevokeAccessToken(ctx, accessToken)
	status, err := githubapp.CallAPI(ctx, http.MethodDelete, placePath+"/actions/runners/"+runnerID, accessToken, nil)
	if err != nil {
		return fmt.Errorf("could not ask GitHub to remove the runner: %w", err)
	}
	if status != http.StatusNoContent && status != http.StatusNotFound {
		return fmt.Errorf("GitHub did not remove the runner (it answered %d %s)", status, http.StatusText(status))
	}
	return nil
}
