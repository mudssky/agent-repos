// Package view manages independent Git worktrees under a bounded workspace root.
package view

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mudssky/agent-repos/internal/filelock"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

const (
	// Directory uses a synthetic root with no Git checkout.
	Directory = "directory"
	// Worktree checks out the source parent alongside selected children.
	Worktree = "worktree"
	// Ready is the only state accepted by discovery and execution.
	Ready    = "ready"
	creating = "creating"
	removing = "removing"
)

// The reserved directory component marks the boundary even if the registry
// was lost. A tracked parent manifest must never be used as a fallback.
var (
	bucketPattern = regexp.MustCompile(`^arv\d+-([0-9a-f]{24})$`)
	validName     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)
)

// Member records the worktree's starting commit and the Git identities needed for cleanup.
type Member struct {
	Path    string   `json:"path"`
	Kind    string   `json:"kind"`
	Tags    []string `json:"tags,omitempty"`
	Desc    string   `json:"desc,omitempty"`
	Remote  string   `json:"remote,omitempty"`
	Head    string   `json:"head"`
	Common  string   `json:"commonDir"`
	GitDir  string   `json:"gitDir,omitempty"`
	Removed bool     `json:"removed,omitempty"`
}

// View is the private registry entry and creation/removal preview.
type View struct {
	Name       string   `json:"name"`
	Source     string   `json:"source"`
	Root       string   `json:"root"`
	ParentMode string   `json:"parentMode"`
	Branch     string   `json:"branch"`
	Status     string   `json:"status"`
	Members    []Member `json:"members"`
}

func key(source string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(source)))[:24] }

func registry(id string) (string, error) {
	dir, err := runstate.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "views", id), nil
}

func checkName(name string) error {
	if !validName.MatchString(name) || strings.HasSuffix(name, ".") || strings.Contains(name, "..") || !filepath.IsLocal(name) {
		return fmt.Errorf("invalid view name %q", name)
	}
	return nil
}

func record(id, name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	dir, err := registry(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func (v *View) save() error {
	file, err := record(key(v.Source), v.Name)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return gitx.AtomicWriteFile(file, data, 0o600)
}

// Lock serializes create, run and remove across processes without touching the checkout.
func Lock(source, name string) (func(), error) {
	file, err := record(key(source), name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	// Keep the same inode for all contenders. OS locks are released on crash.
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := filelock.TryLockFile(lock); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("view %s is busy or cannot be locked: %w", name, err)
	}
	return func() { _ = lock.Close() }, nil
}

func load(id, name string) (*View, error) {
	file, err := record(id, name)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return nil, fmt.Errorf("invalid view record: %s", file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var v View
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	if key(v.Source) != id || v.Name != name || filepath.Base(v.Root) != name || filepath.Base(filepath.Dir(v.Root)) != "arv1-"+id ||
		!filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root || !filepath.IsAbs(v.Source) || within(v.Source, v.Root) || within(v.Root, v.Source) ||
		(v.ParentMode != Directory && v.ParentMode != Worktree) || len(v.Members) == 0 || v.Branch == "" {
		return nil, fmt.Errorf("inconsistent view record: %s", file)
	}
	if err := v.validateMembers(); err != nil {
		return nil, err
	}
	return &v, nil
}

func (v *View) validateMembers() error {
	switch v.Status {
	case Ready, creating, removing:
	default:
		return errors.New("unknown view state")
	}
	for i, m := range v.Members {
		if v.Status == Ready && (m.Removed || m.GitDir == "") {
			return errors.New("incomplete ready view")
		}
		if m.Path == "." {
			if i != 0 || v.ParentMode != Worktree {
				return errors.New("unexpected parent worktree")
			}
		} else if err := manifest.CheckPath(v.Root, m.Path); err != nil {
			return err
		}
	}
	if (v.Members[0].Path == ".") != (v.ParentMode == Worktree) {
		return errors.New("parent mode mismatch")
	}
	return nil
}

// Lookup resolves the stored path, never the current creation defaults.
func Lookup(source, name string) (*View, error) { return load(key(source), name) }

// List returns registrations belonging to this source, including interrupted operations.
func List(source string) ([]*View, error) {
	dir, err := registry(key(source))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	result := []*View{}
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			v, err := Lookup(source, name)
			if err != nil {
				return nil, err
			}
			result = append(result, v)
		}
	}
	return result, nil
}

func within(base, dir string) bool {
	rel, err := filepath.Rel(base, dir)
	return err == nil && filepath.IsLocal(rel)
}

// Boundary recognizes a view without reading any project manifest.
func Boundary(dir string) (string, error) {
	for cur := filepath.Clean(dir); ; cur = filepath.Dir(cur) {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil
		}
		if match := bucketPattern.FindStringSubmatch(filepath.Base(parent)); match != nil {
			v, err := load(match[1], filepath.Base(cur))
			if err != nil {
				return "", fmt.Errorf("cannot verify view boundary: %w", err)
			}
			if v.Root != cur || v.Status != Ready {
				return "", fmt.Errorf("view is not ready or has moved: %s", cur)
			}
			return cur, nil
		}
	}
}

// Open verifies a ready view's identities before discovery or command execution.
func Open(root string) (*View, error) {
	match := bucketPattern.FindStringSubmatch(filepath.Base(filepath.Dir(root)))
	if match == nil {
		return nil, nil
	}
	v, err := load(match[1], filepath.Base(root))
	if err != nil {
		return nil, err
	}
	if v.Root != root || v.Status != Ready {
		return nil, errors.New("invalid or incomplete view")
	}
	if err := v.checkRoot(); err != nil {
		return nil, err
	}
	for _, m := range v.Members {
		if err := v.identity(m); err != nil {
			return nil, err
		}
	}
	return v, nil
}
