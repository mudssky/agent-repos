//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package view

import (
	"errors"
	"os"
)

func tryLock(_ *os.File) error {
	return errors.New("view locking is unavailable on this platform")
}
