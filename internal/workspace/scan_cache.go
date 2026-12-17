package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

const scanCacheVersion = 1

type scanCacheEntry struct {
	Dir            string             `json:"dir"`
	Pin            string             `json:"pin,omitempty"`
	Stamp          gitx.GitStateStamp `json:"stamp"`
	CachedAt       time.Time          `json:"cachedAt"`
	Operation      string             `json:"operation,omitempty"`
	Branch         string             `json:"branch,omitempty"`
	Head           string             `json:"head,omitempty"`
	Upstream       string             `json:"upstream,omitempty"`
	Ahead          int                `json:"ahead"`
	Behind         int                `json:"behind"`
	Changes        int                `json:"changes"`
	Staged         bool               `json:"staged"`
	Conflicts      int                `json:"conflicts"`
	PointerChanged bool               `json:"pointerChanged,omitempty"`
	OriginURL      string             `json:"originUrl,omitempty"`
	Remote         string             `json:"remote,omitempty"`
	StagedFiles    []string           `json:"stagedFiles,omitempty"`
	UnstagedFiles  []string           `json:"unstagedFiles,omitempty"`
	UntrackedFiles []string           `json:"untrackedFiles,omitempty"`
	ConflictFiles  []string           `json:"conflictFiles,omitempty"`
	IndexRaw       string             `json:"indexRaw,omitempty"`
}

type scanCacheFile struct {
	Version   int                       `json:"version"`
	Workspace string                    `json:"workspace"`
	UpdatedAt time.Time                 `json:"updatedAt,omitzero"`
	Entries   map[string]scanCacheEntry `json:"entries"`
}

func scanCachePath(root string) (string, error) {
	base, err := runstate.StateDir()
	if err != nil {
		return "", err
	}
	canon := root
	if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
		canon = filepath.Clean(realRoot)
	} else if abs, aerr := filepath.Abs(root); aerr == nil {
		canon = filepath.Clean(abs)
	}
	sum := sha256.Sum256([]byte(canon))
	return filepath.Join(base, "scan-cache", hex.EncodeToString(sum[:8])+".json"), nil
}

func loadScanCache(root string) *scanCacheFile {
	cf := &scanCacheFile{
		Version:   scanCacheVersion,
		Workspace: root,
		Entries:   map[string]scanCacheEntry{},
	}
	p, err := scanCachePath(root)
	if err != nil {
		return cf
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return cf
	}
	var decoded scanCacheFile
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != scanCacheVersion {
		return cf
	}
	if decoded.Entries == nil {
		decoded.Entries = map[string]scanCacheEntry{}
	}
	return &decoded
}

func saveScanCache(root string, cf *scanCacheFile) {
	if cf == nil {
		return
	}
	p, err := scanCachePath(root)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return
	}
	cf.Version = scanCacheVersion
	cf.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return
	}
	_ = gitx.AtomicWriteFile(p, append(data, '\n'), 0o600)
}

// applyScanCache populates matching repositories from the workspace scan cache when
// opts.CacheTTL > 0 and !opts.Fresh, returning the remaining repository indices that still
// require live Git inspection. Never touches disk when opts.CacheTTL <= 0.
func (w *Workspace) applyScanCache(root string, indices []int, opts InspectOptions, rootManifest manifest.Manifest) ([]int, *scanCacheFile) {
	if opts.CacheTTL <= 0 {
		return indices, nil
	}
	cf := loadScanCache(root)
	if opts.Fresh || len(cf.Entries) == 0 {
		return indices, cf
	}
	now := time.Now().UTC()
	remaining := make([]int, 0, len(indices))
	for _, idx := range indices {
		r := &w.Repos[idx]
		entry, ok := cf.Entries[r.Path]
		if !ok || !canUseCachedRepo(*r, entry, opts.CacheTTL, now) {
			remaining = append(remaining, idx)
			continue
		}
		restoreRepoFromCache(r, entry, rootManifest)
	}
	return remaining, cf
}

func canUseCachedRepo(r Repository, entry scanCacheEntry, ttl time.Duration, now time.Time) bool {
	if r.Missing || r.Dir == "" || entry.Dir != r.Dir {
		return false
	}
	if entry.CachedAt.IsZero() {
		return false
	}
	age := now.Sub(entry.CachedAt)
	if age < 0 || age > ttl {
		return false
	}
	if r.Kind == kindSubmodule && r.pin != entry.Pin {
		return false
	}
	stamp, ok := gitx.ReadGitStateStamp(r.Dir)
	if !ok {
		return false
	}
	return stamp.Equal(entry.Stamp)
}

func restoreRepoFromCache(r *Repository, entry scanCacheEntry, rootManifest manifest.Manifest) {
	r.Operation = entry.Operation
	r.Branch = entry.Branch
	r.Head = entry.Head
	r.Upstream = entry.Upstream
	r.Ahead = entry.Ahead
	r.Behind = entry.Behind
	r.Changes = entry.Changes
	r.Staged = entry.Staged
	r.Conflicts = entry.Conflicts
	r.PointerChanged = entry.PointerChanged
	r.originURL = entry.OriginURL
	r.StagedFiles = append([]string(nil), entry.StagedFiles...)
	r.unstaged = append([]string(nil), entry.UnstagedFiles...)
	r.untracked = append([]string(nil), entry.UntrackedFiles...)
	r.ConflictFiles = append([]string(nil), entry.ConflictFiles...)
	r.index = entry.IndexRaw
	if r.Remote == "" {
		if entry.Remote != "" {
			r.Remote = entry.Remote
		} else {
			r.Remote = rootManifest.MatchRemoteAlias(r.EffectiveURL())
		}
	}
	r.ScanCached = true
	r.ScanCachedAt = entry.CachedAt
	r.inspected = true
}

func (w *Workspace) persistScanCache(root string, cf *scanCacheFile, inspectedIndices []int) {
	if cf == nil || len(inspectedIndices) == 0 {
		return
	}
	now := time.Now().UTC()
	updated := false
	for _, idx := range inspectedIndices {
		r := w.Repos[idx]
		if !r.inspected || r.Missing || r.HasInspectProblem() || r.HasLinkProblem() || r.Dir == "" {
			continue
		}
		stamp, ok := gitx.ReadGitStateStamp(r.Dir)
		if !ok {
			continue
		}
		cf.Entries[r.Path] = scanCacheEntry{
			Dir:            r.Dir,
			Pin:            r.pin,
			Stamp:          stamp,
			CachedAt:       now,
			Operation:      r.Operation,
			Branch:         r.Branch,
			Head:           r.Head,
			Upstream:       r.Upstream,
			Ahead:          r.Ahead,
			Behind:         r.Behind,
			Changes:        r.Changes,
			Staged:         r.Staged,
			Conflicts:      r.Conflicts,
			PointerChanged: r.PointerChanged,
			OriginURL:      r.originURL,
			Remote:         r.Remote,
			StagedFiles:    append([]string(nil), r.StagedFiles...),
			UnstagedFiles:  append([]string(nil), r.unstaged...),
			UntrackedFiles: append([]string(nil), r.untracked...),
			ConflictFiles:  append([]string(nil), r.ConflictFiles...),
			IndexRaw:       r.index,
		}
		updated = true
	}
	if updated {
		saveScanCache(root, cf)
	}
}

// CheckOperationalCachedHealth ensures write, execution, and planning commands never
// proceed on cached repository state without performing a fresh live Git inspection.
func CheckOperationalCachedHealth(repos []Repository) error {
	for _, r := range repos {
		if r.ScanCached {
			return errors.New(r.Path + ": cached scan state cannot be used for write or planning operations; re-run with --fresh")
		}
	}
	return nil
}
