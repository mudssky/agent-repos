//go:build unix

// Synced from modules/modules/filelock/go; edit upstream and re-sync.

package filelock

import (
	"os"
	"syscall"
)

func lockFileBlocking(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}

func tryLockFileNonBlocking(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFile(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}
