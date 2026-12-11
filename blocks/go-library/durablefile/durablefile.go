package durablefile

import (
	"fmt"
	"os"
	"path/filepath"
)

func Write(file string, data []byte) error {
	if err := writeAndSync(file+".new", data); err != nil {
		os.Remove(file + ".new")
		return fmt.Errorf("could not write %s: %w", file, err)
	}
	return Rename(file+".new", file)
}

func Rename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return SyncFolder(filepath.Dir(to))
}

func SyncFile(file string) error {
	opened, err := os.Open(file)
	if err != nil {
		return err
	}
	defer opened.Close()
	if err := opened.Sync(); err != nil {
		return fmt.Errorf("could not make %s durable: %w", file, err)
	}
	return nil
}

func SyncFolder(folder string) error {
	return SyncFile(folder)
}

func writeAndSync(file string, data []byte) error {
	written, err := os.Create(file)
	if err != nil {
		return err
	}
	if _, err := written.Write(data); err != nil {
		written.Close()
		return err
	}
	if err := written.Sync(); err != nil {
		written.Close()
		return err
	}
	return written.Close()
}
