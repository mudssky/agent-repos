//go:build !linux && !darwin

package ops

import "errors"

func checkVolume(_, _ string) error         { return errors.New("exclusive relocate requires Linux or macOS") }
func renameExclusive(src, dst string) error { return checkVolume(src, dst) }
