//go:build !unix && !windows

// Synced from modules/modules/filelock/go; edit upstream and re-sync.

package filelock

import "os"

func lockFileBlocking(_ *os.File) error {
	return nil
}

func tryLockFileNonBlocking(_ *os.File) error {
	return nil
}

func unlockFile(_ *os.File) error {
	return nil
}
