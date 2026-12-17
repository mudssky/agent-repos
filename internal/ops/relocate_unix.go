//go:build linux || darwin

package ops

import (
	"errors"

	"golang.org/x/sys/unix"
)

func checkVolume(src, parent string) error {
	var a, b unix.Stat_t
	if err := unix.Stat(src, &a); err != nil {
		return err
	}
	if err := unix.Stat(parent, &b); err != nil {
		return err
	}
	if a.Dev != b.Dev {
		return errors.New("cross-device move requires manual review")
	}
	return nil
}
