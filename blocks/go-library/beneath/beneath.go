package beneath

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func Open(root, relative string, flags int) (*os.File, error) {
	rootFolder, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	defer rootFolder.Close()
	path := filepath.Join(root, relative)
	descriptor, err := unix.Openat2(int(rootFolder.Fd()), relative, &unix.OpenHow{
		Flags:   uint64(flags | unix.O_CLOEXEC | unix.O_NOFOLLOW),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(descriptor), path), nil
}
