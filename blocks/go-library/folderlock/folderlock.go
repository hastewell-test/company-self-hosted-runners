package folderlock

import (
	"os"
	"syscall"
)

func Open(folder string, how int) (*os.File, error) {
	for {
		opened, err := os.Open(folder)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(opened.Fd()), how); err != nil {
			opened.Close()
			return nil, err
		}
		var locked, current syscall.Stat_t
		if syscall.Fstat(int(opened.Fd()), &locked) == nil &&
			syscall.Stat(folder, &current) == nil &&
			locked.Dev == current.Dev &&
			locked.Ino == current.Ino {
			return opened, nil
		}
		opened.Close()
	}
}
