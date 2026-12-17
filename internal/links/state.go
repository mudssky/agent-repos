package links

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mudssky/agent-repos/internal/runstate"
)

func canonicalWorkspaceRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return filepath.Clean(root)
	}
	if realRoot, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(realRoot)
	}
	return filepath.Clean(abs)
}

func workspaceDigest(canonicalRoot string) string {
	sum := sha256.Sum256([]byte(canonicalRoot))
	return hex.EncodeToString(sum[:12])
}

// StateFilePath returns the per-workspace state cache file under runstate.StateDir().
func StateFilePath(root string) (string, error) {
	base, err := runstate.StateDir()
	if err != nil {
		return "", err
	}
	canon := canonicalWorkspaceRoot(root)
	return filepath.Join(base, "links", workspaceDigest(canon)+".json"), nil
}

// LoadState reads the cached discovery and active binding state for root.
// Returns an initialized empty StateFile when no cache exists yet.
func LoadState(root string) (*StateFile, error) {
	canon := canonicalWorkspaceRoot(root)
	file, err := StateFilePath(canon)
	if err != nil {
		return nil, err
	}
	st := &StateFile{
		Version:   StateVersion,
		Workspace: canon,
		Entries:   map[string]EntryState{},
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parse links state %s: %w", file, err)
	}
	if st.Entries == nil {
		st.Entries = map[string]EntryState{}
	}
	if st.Workspace == "" {
		st.Workspace = canon
	}
	st.Version = StateVersion
	return st, nil
}

// SaveState atomically persists st to runstate.StateDir()/links/<digest>.json.
func SaveState(root string, st *StateFile) error {
	canon := canonicalWorkspaceRoot(root)
	file, err := StateFilePath(canon)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	st.Version = StateVersion
	st.Workspace = canon
	st.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(file), "links-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, file); err != nil {
		return err
	}
	cleanup = false
	return nil
}
