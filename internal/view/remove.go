package view

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// checkDirectory permits only generated files, member worktrees and their ancestors.
func (v *View) checkDirectory() error {
	data, err := v.manifestData()
	if err != nil {
		return err
	}
	return filepath.WalkDir(v.Root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == v.Root {
			return nil
		}
		if path == filepath.Join(v.Root, manifest.ManifestName) && d.Type().IsRegular() {
			got, err := os.ReadFile(filepath.Join(v.Root, manifest.ManifestName))
			if err == nil && bytes.Equal(data, got) {
				return nil
			}
		}
		if d.IsDir() {
			for _, m := range v.Members {
				dir := filepath.Join(v.Root, m.Path)
				if dir == path && !m.Removed && m.GitDir != "" {
					return filepath.SkipDir
				}
				if dir != path && within(path, dir) {
					return nil
				}
			}
		}
		return fmt.Errorf("unknown or modified view content: %s", path)
	})
}

func (v *View) safeMember(m Member) error {
	dir := filepath.Join(v.Root, m.Path)
	if err := v.identity(m); err != nil {
		return err
	}
	for _, op := range []string{"locked", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START"} {
		if err := absent(filepath.Join(m.GitDir, op)); err != nil {
			return fmt.Errorf("%s: locked or active Git operation: %s", m.Path, op)
		}
	}
	branch, err := gitx.Git(dir, "branch", "--show-current")
	if err != nil || branch != v.Branch {
		return fmt.Errorf("%s: expected branch %s", m.Path, v.Branch)
	}
	head, err := gitx.Git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != m.Head {
		if _, err := gitx.Git(dir, "merge-base", "--is-ancestor", "HEAD", "@{upstream}"); err != nil {
			return fmt.Errorf("%s: unpushed commits or missing upstream", m.Path)
		}
	}
	status, err := gitx.Git(dir, "--no-optional-locks", "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("%s: tracked changes", m.Path)
	}
	// Without --exclude-standard Git includes ignored files. Nested Git roots
	// are reported as directories; only registered children may be skipped.
	others, err := gitx.Git(dir, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(others, "\x00") {
		if name != "" && (m.Path != "." || !v.ownedChild(name)) {
			return fmt.Errorf("%s: untracked or ignored file %q", m.Path, name)
		}
	}
	return nil
}

func (v *View) ownedChild(name string) bool {
	for _, m := range v.Members {
		if m.Path != "." && m.GitDir != "" && !m.Removed && name == m.Path+"/" {
			return true
		}
	}
	return false
}

func (v *View) preflight() error {
	if err := v.checkRoot(); err != nil {
		return err
	}
	if v.ParentMode == Directory {
		if err := v.checkDirectory(); err != nil {
			return err
		}
	}
	var problems []error
	for _, m := range v.Members {
		if m.Removed || m.GitDir == "" {
			if m.Path != "." {
				if err := absent(filepath.Join(v.Root, m.Path)); err != nil {
					return err
				}
			}
			continue
		}
		if err := v.safeMember(m); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func (v *View) removeDirectory() error {
	if v.ParentMode == Directory {
		if err := v.checkDirectory(); err != nil {
			return err
		}
		file := filepath.Join(v.Root, manifest.ManifestName)
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, m := range v.Members {
			for p := filepath.Dir(filepath.Join(v.Root, m.Path)); p != v.Root; p = filepath.Dir(p) {
				// Shared ancestors may not be empty yet. Never recurse into them.
				_ = os.Remove(p)
			}
		}
	}
	return os.Remove(v.Root)
}

// Remove checks all members before the first mutation. Each successful Git
// removal is checkpointed; retained branches are never reset or deleted.
func (v *View) Remove(dry bool) error {
	file, err := record(key(v.Source), v.Name)
	if err != nil {
		return err
	}
	if v.Status == removing && errors.Is(v.checkRoot(), os.ErrNotExist) {
		if dry {
			return nil
		}
		return os.Remove(file)
	}
	// Recover the narrow window after Git removed a worktree but before
	// its checkpoint was written. Both the directory and Git admin must be gone.
	if v.Status == removing {
		for i, m := range v.Members {
			if m.GitDir != "" && absent(m.GitDir) == nil && absent(filepath.Join(v.Root, m.Path)) == nil {
				v.Members[i].Removed = true
			}
		}
	}
	if err := v.preflight(); err != nil {
		return err
	}
	if dry {
		return nil
	}
	v.Status = removing
	if err := v.save(); err != nil {
		return err
	}
	for i := len(v.Members) - 1; i >= 0; i-- {
		m := &v.Members[i]
		if m.Removed || m.GitDir == "" {
			continue
		}
		if err := v.safeMember(*m); err != nil {
			return err
		}
		if _, err := gitx.Git(m.Common, "worktree", "remove", "--", filepath.Join(v.Root, m.Path)); err != nil {
			return err
		}
		m.Removed = true
		if err := v.save(); err != nil {
			return err
		}
	}
	if v.ParentMode == Directory || v.Members[0].GitDir == "" {
		if err := v.removeDirectory(); err != nil {
			return err
		}
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	v.Status = "removed"
	return nil
}
