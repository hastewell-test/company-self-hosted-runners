package folderlock

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

const busyLockRetryInterval = 100 * time.Millisecond

func Open(ctx context.Context, folder string, how int) (*os.File, error) {
	for {
		opened, err := os.Open(folder)
		if err != nil {
			return nil, err
		}
		if err := lockUnlessStopped(ctx, opened, how); err != nil {
			opened.Close()
			return nil, err
		}
		if isStillAt(opened, folder) {
			return opened, nil
		}
		opened.Close()
	}
}

func lockUnlessStopped(ctx context.Context, opened *os.File, how int) error {
	for {
		err := syscall.Flock(int(opened.Fd()), how|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(busyLockRetryInterval):
		}
	}
}

func isStillAt(opened *os.File, folder string) bool {
	var locked, current syscall.Stat_t
	return syscall.Fstat(int(opened.Fd()), &locked) == nil &&
		syscall.Stat(folder, &current) == nil &&
		locked.Dev == current.Dev &&
		locked.Ino == current.Ino
}
