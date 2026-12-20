package ops

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// AliasResult describes the short command independently of binary installation.
type AliasResult struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

const (
	windowsOS  = "windows"
	aliasError = "error"
)

const reposShim = "@echo off\r\n\"%~dp0agent-repos.exe\" %*\r\n"

// EnsureReposAlias fills a missing sibling command without replacing existing entries.
// Callers must exclude package-managed installations.
func EnsureReposAlias(target string, preview bool) *AliasResult {
	name, alias := "agent-repos", "repos"
	windows := runtime.GOOS == windowsOS
	if windows {
		name += ".exe"
		alias += ".cmd"
	}
	if filepath.Base(target) != name {
		return nil
	}
	binary, err := os.Stat(target)
	if err != nil || !binary.Mode().IsRegular() {
		return nil
	}
	path := filepath.Join(filepath.Dir(target), alias)
	result := &AliasResult{Path: path, Status: "conflict"}
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if windows && info.Mode().IsRegular() && info.Size() <= int64(len(reposShim)+2) {
			data, e := os.ReadFile(path)
			if e == nil && bytes.Equal(bytes.TrimSpace(data), bytes.TrimSpace([]byte(reposShim))) {
				result.Status = "ok"
			}
		} else if !windows && info.Mode()&os.ModeSymlink != 0 {
			if dest, e := os.Stat(path); e == nil && os.SameFile(dest, binary) {
				result.Status = "ok"
			}
		}
		return result
	case !errors.Is(err, os.ErrNotExist):
		result.Status, result.Detail = aliasError, err.Error()
		return result
	case preview:
		result.Status = "missing"
		return result
	}
	// Exclusive creation also protects a path claimed after the initial lookup.
	if windows {
		err = createReposShim(path)
	} else {
		err = os.Symlink(name, path)
	}
	if err != nil {
		result.Status, result.Detail = aliasError, err.Error()
	} else {
		result.Status = "created"
	}
	return result
}

func createReposShim(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(reposShim)
	return errors.Join(err, f.Close())
}
