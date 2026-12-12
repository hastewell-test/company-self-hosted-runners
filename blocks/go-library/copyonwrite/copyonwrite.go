package copyonwrite

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"company-self-hosted-runners/blocks/go-library/command"
	"company-self-hosted-runners/blocks/go-library/taskactivity"

	"golang.org/x/sys/unix"
)

const (
	btrfsMagicNumber    = 0x9123683e
	btrfsSubvolumeInode = 256
)

func OnBtrfs(folder string) bool {
	var fileSystem syscall.Statfs_t
	return syscall.Statfs(folder, &fileSystem) == nil && fileSystem.Type == btrfsMagicNumber
}

func IsSubvolume(folder string) bool {
	var folderInfo syscall.Stat_t
	return OnBtrfs(folder) && syscall.Stat(folder, &folderInfo) == nil && folderInfo.Ino == btrfsSubvolumeInode
}

func CopiesShareData(folder string) bool {
	if OnBtrfs(folder) {
		return true
	}
	source, err := os.CreateTemp(folder, ".clone-test-")
	if err != nil {
		return false
	}
	defer os.Remove(source.Name())
	defer source.Close()
	if _, err := source.WriteString("clone test"); err != nil {
		return false
	}
	destination, err := os.CreateTemp(folder, ".clone-test-")
	if err != nil {
		return false
	}
	defer os.Remove(destination.Name())
	defer destination.Close()
	return unix.IoctlFileClone(int(destination.Fd()), int(source.Fd())) == nil
}

func CopiesShareDataTestedIn(folder, writableFolder string) bool {
	if OnBtrfs(folder) {
		return true
	}
	return onSameFileSystem(folder, writableFolder) && CopiesShareData(writableFolder)
}

func onSameFileSystem(folder, otherFolder string) bool {
	var folderInfo, otherFolderInfo syscall.Stat_t
	return syscall.Stat(folder, &folderInfo) == nil && syscall.Stat(otherFolder, &otherFolderInfo) == nil &&
		folderInfo.Dev == otherFolderInfo.Dev
}

func Copy(ctx context.Context, from, to string, progressed func()) error {
	if IsSubvolume(from) {
		return command.RunQuietly(ctx, progressed, "btrfs", "subvolume", "snapshot", from, to)
	}
	return command.RunQuietly(ctx, progressed, "cp", "--archive", "--reflink=auto", from, to)
}

func MakeEmpty(ctx context.Context, folder string) error {
	if OnBtrfs(filepath.Dir(folder)) {
		return command.RunQuietly(ctx, nil, "btrfs", "subvolume", "create", folder)
	}
	return os.MkdirAll(folder, 0o755)
}

func Remove(ctx context.Context, folder string, progressed func()) error {
	if _, err := os.Lstat(folder); os.IsNotExist(err) {
		return nil
	}
	if IsSubvolume(folder) && command.RunQuietly(ctx, progressed, "btrfs", "subvolume", "delete", folder) == nil {
		return nil
	}
	if progressed == nil {
		return os.RemoveAll(folder)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	stopWatching := taskactivity.Watch(taskactivity.OfThisThread(), progressed)
	defer stopWatching()
	return os.RemoveAll(folder)
}
