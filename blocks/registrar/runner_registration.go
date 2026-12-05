package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"company-self-hosted-runners/blocks/go-library/githubapp"
)

func (r *registrar) register(name, folder string, folderInfo os.FileInfo, registrationToken string) error {
	runnerFolder, owner, err := openRunnerFolder(folder, folderInfo)
	if err != nil {
		return err
	}
	defer runnerFolder.Close()
	if err := r.program.reset(); err != nil {
		return err
	}
	err = r.program.configure(name, registrationToken, r.wanted)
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
	if err := removeRunnerFromGitHub(ctx, record.setting("url"), record.runnerID); err != nil {
		return err
	}
	if err := r.registrations.remove(name); err != nil {
		return err
	}
	log.Info("removed the runner from GitHub", "runner", name)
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
