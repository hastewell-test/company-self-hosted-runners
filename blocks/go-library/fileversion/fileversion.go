package fileversion

import (
	"os"
	"syscall"
)

type Version struct {
	found    bool
	device   uint64
	inode    uint64
	modified int64
	size     int64
}

func Read(file string) Version {
	info, err := os.Stat(file)
	if err != nil {
		return Version{}
	}
	ids := info.Sys().(*syscall.Stat_t)
	return Version{
		found:    true,
		device:   uint64(ids.Dev),
		inode:    ids.Ino,
		modified: info.ModTime().UnixNano(),
		size:     info.Size(),
	}
}
