package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openBeneath(root, relative string, isFolder bool) (*os.File, error) {
	rootFolder, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	defer rootFolder.Close()
	flags := uint64(unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOFOLLOW)
	if isFolder {
		flags |= unix.O_DIRECTORY
	}
	descriptor, err := unix.Openat2(int(rootFolder.Fd()), relative, &unix.OpenHow{
		Flags:   flags,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(root, relative), Err: err}
	}
	file := os.NewFile(uintptr(descriptor), filepath.Join(root, relative))
	info, err := file.Stat()
	if err != nil || (!isFolder && !info.Mode().IsRegular()) {
		file.Close()
		return nil, fmt.Errorf("%s is not a regular file", filepath.Join(root, relative))
	}
	return file, nil
}

func readAtMost(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("the file is larger than %d bytes", limit)
	}
	return data, nil
}

func removeBeneath(root, relative string) error {
	folder, err := openBeneath(root, filepath.Dir(relative), true)
	if err != nil {
		return err
	}
	defer folder.Close()
	if err := unix.Unlinkat(int(folder.Fd()), filepath.Base(relative), 0); err != nil {
		return &os.PathError{Op: "remove", Path: filepath.Join(root, relative), Err: err}
	}
	return nil
}

func readLimited(file string, limit int64) ([]byte, error) {
	opened, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	return readAtMost(opened, limit)
}
