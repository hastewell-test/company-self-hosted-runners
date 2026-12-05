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

func makeRunnerStorage(ctx context.Context, storage, storageTemplate, project string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(storage), 0o755); err != nil {
		return "", fmt.Errorf("could not make the storage of the project %s: %w", project, err)
	}
	template, err := lockStorageTemplate(storageTemplate)
	if err != nil {
		return "", fmt.Errorf("could not lock the storage template for the project %s: %w", project, err)
	}
	if template == nil {
		if err := os.Mkdir(storage, 0o755); err != nil {
			return "", fmt.Errorf("could not make the storage of the project %s: %w", project, err)
		}
		return storage, nil
	}
	defer template.Close()
	if err := copyStorageTemplate(ctx, storageTemplate, storage, project); err != nil {
		return "", err
	}
	return storage, nil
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

func copyStorageTemplate(ctx context.Context, storageTemplate, storage, project string) error {
	if err := copyonwrite.Copy(ctx, storageTemplate, storage); err != nil {
		return fmt.Errorf("could not copy the storage template for the project %s: %w", project, err)
	}
	return nil
}
