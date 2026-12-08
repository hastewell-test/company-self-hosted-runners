package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/copyonwrite"
	"company-self-hosted-runners/blocks/go-library/folderlock"
)

const unfinishedStorageSuffix = ".new"

func makeRunnerStorage(ctx context.Context, storage, storageTemplate, project string) error {
	unfinished := storage + unfinishedStorageSuffix
	if err := os.MkdirAll(filepath.Dir(storage), 0o755); err != nil {
		return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
	}
	if err := copyonwrite.Remove(ctx, unfinished); err != nil {
		return fmt.Errorf("could not remove an unfinished storage of the project %s: %w", project, err)
	}
	if err := fillStorage(ctx, unfinished, storageTemplate, project); err != nil {
		return err
	}
	if err := os.Rename(unfinished, storage); err != nil {
		return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
	}
	return nil
}

func fillStorage(ctx context.Context, storage, storageTemplate, project string) error {
	template, err := lockStorageTemplate(storageTemplate)
	if err != nil {
		return fmt.Errorf("could not lock the storage template for the project %s: %w", project, err)
	}
	if template == nil {
		if storageTemplate != "" {
			log.Warn("makes the runner storage empty, because the storage template does not exist", "project", project)
		}
		if err := os.Mkdir(storage, 0o755); err != nil {
			return fmt.Errorf("could not make the storage of the project %s: %w", project, err)
		}
		return nil
	}
	defer template.Close()
	if err := copyonwrite.Copy(ctx, storageTemplate, storage); err != nil {
		return fmt.Errorf("could not copy the storage template for the project %s: %w", project, err)
	}
	return nil
}

func lockStorageTemplate(storageTemplate string) (*os.File, error) {
	if storageTemplate == "" {
		return nil, nil
	}
	template, err := folderlock.Open(storageTemplate, syscall.LOCK_SH)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return template, err
}
