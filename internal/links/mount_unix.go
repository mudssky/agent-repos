//go:build !windows

package links

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type mountInspect struct {
	Exists       bool
	IsLink       bool
	MountKind    string
	RawTarget    string
	RealTarget   string
	TargetBroken bool
}

func defaultMountKind() string {
	return MountKindSymlink
}

func inspectMount(linkPath string) (mountInspect, error) {
	info, err := os.Lstat(linkPath)
	if errors.Is(err, os.ErrNotExist) {
		return mountInspect{}, nil
	}
	if err != nil {
		return mountInspect{}, err
	}
	res := mountInspect{Exists: true}
	if info.Mode()&os.ModeSymlink == 0 {
		return res, nil
	}
	res.IsLink = true
	res.MountKind = MountKindSymlink
	raw, err := os.Readlink(linkPath)
	if err != nil {
		return res, err
	}
	res.RawTarget = raw
	resolved := raw
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(linkPath), resolved)
	}
	if realTarget, evalErr := filepath.EvalSymlinks(resolved); evalErr != nil {
		res.TargetBroken = true
	} else {
		res.RealTarget = filepath.Clean(realTarget)
	}
	return res, nil
}

func createMount(linkPath, targetRealPath string) (string, error) {
	if err := os.Symlink(targetRealPath, linkPath); err != nil {
		return "", fmt.Errorf("create symlink %s -> %s: %w", linkPath, targetRealPath, err)
	}
	return MountKindSymlink, nil
}

func removeMount(linkPath string) error {
	info, err := os.Lstat(linkPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("refusing to remove %s: not a symlink", linkPath)
	}
	return os.Remove(linkPath)
}

func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
