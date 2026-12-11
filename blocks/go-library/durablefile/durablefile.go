package durablefile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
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
	return syncFoldersOf(from, to)
}

func PutFolderInPlace(next, folder string) error {
	err := unix.Renameat2(unix.AT_FDCWD, next, unix.AT_FDCWD, folder, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.ENOENT) {
		if _, nextErr := os.Lstat(next); nextErr == nil {
			err = os.Rename(next, folder)
		}
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: next, New: folder, Err: err}
	}
	return syncFoldersOf(next, folder)
}

func Remove(file string) error {
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncFolder(filepath.Dir(file))
}

func MakeFolder(folder string) error {
	if info, err := os.Stat(folder); err == nil {
		if info.IsDir() {
			return nil
		}
		return &fs.PathError{Op: "mkdir", Path: folder, Err: unix.ENOTDIR}
	}
	parent := filepath.Dir(folder)
	if parent != folder {
		if err := MakeFolder(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		if info, statErr := os.Lstat(folder); statErr == nil && info.IsDir() {
			return nil
		}
		return err
	}
	return SyncFolder(parent)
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

func SyncEverythingIn(folder string) error {
	return filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() && !entry.IsDir() {
			return nil
		}
		return SyncFile(path)
	})
}

func SyncFileSystemOf(folder string) error {
	opened, err := os.Open(folder)
	if err != nil {
		return err
	}
	defer opened.Close()
	if err := unix.Syncfs(int(opened.Fd())); err != nil {
		return &fs.PathError{Op: "syncfs", Path: folder, Err: err}
	}
	return nil
}

func syncFoldersOf(from, to string) error {
	if err := SyncFolder(filepath.Dir(to)); err != nil {
		return err
	}
	if filepath.Dir(from) == filepath.Dir(to) {
		return nil
	}
	return SyncFolder(filepath.Dir(from))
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
