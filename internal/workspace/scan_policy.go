package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

const scanPolicyStateVersion = 1

type scanPolicyEntry struct {
	Stamp      gitx.GitStateStamp `json:"stamp"`
	KeepAwake  bool               `json:"keepAwake,omitempty"`
	RecordedAt time.Time          `json:"recordedAt,omitzero"`
}

type scanPolicyStateFile struct {
	Version   int                        `json:"version"`
	Workspace string                     `json:"workspace"`
	UpdatedAt time.Time                  `json:"updatedAt,omitzero"`
	Entries   map[string]scanPolicyEntry `json:"entries"`
}

// IsScanExplicit reports whether r uses the explicit/on-demand scan policy.
func (r Repository) IsScanExplicit() bool {
	return r.ScanPolicy == manifest.ScanPolicyExplicit
}

// IsScanDeferred reports whether r intentionally skipped git status during this scan
// under the explicit scan policy. Deferred repositories are never treated as clean.
func (r Repository) IsScanDeferred() bool {
	return r.ScanDeferred
}

func scanPolicyStatePath(root string) (string, error) {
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
	return filepath.Join(base, "scan-policy", hex.EncodeToString(sum[:8])+".json"), nil
}

func loadScanPolicyState(root string) *scanPolicyStateFile {
	st := &scanPolicyStateFile{
		Version:   scanPolicyStateVersion,
		Workspace: root,
		Entries:   map[string]scanPolicyEntry{},
	}
	p, err := scanPolicyStatePath(root)
	if err != nil {
		return st
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return st
	}
	var decoded scanPolicyStateFile
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Version != scanPolicyStateVersion {
		return st
	}
	if decoded.Entries == nil {
		decoded.Entries = map[string]scanPolicyEntry{}
	}
	return &decoded
}

func saveScanPolicyState(root string, st *scanPolicyStateFile) {
	if st == nil {
		return
	}
	p, err := scanPolicyStatePath(root)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return
	}
	st.Version = scanPolicyStateVersion
	st.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = gitx.AtomicWriteFile(p, append(data, '\n'), 0o600)
}

// applyExplicitScanPolicies marks repositories matching root or nested manifest scanExplicit,
// or local agent-repos.local.yaml scan.explicit patterns with ScanPolicy="explicit".
func (w *Workspace) applyExplicitScanPolicies(ctx context.Context, root string, rootManifest manifest.Manifest) error {
	localPatterns, err := config.LoadLocalScanExplicitContext(ctx, root)
	if err != nil {
		return err
	}
	if len(rootManifest.ScanExplicit) == 0 && len(w.nestedScanExplicit) == 0 && len(localPatterns) == 0 {
		return nil
	}
	for i := range w.Repos {
		r := &w.Repos[i]
		if r.Path == "." || r.ScanPolicy != "" {
			continue
		}
		if manifest.MatchesPathPatterns(localPatterns, r.Path) ||
			(!r.scanDefault && (manifest.MatchesPathPatterns(rootManifest.ScanExplicit, r.Path) || matchesScopedPolicyRules(w.nestedScanExplicit, r.Path))) {
			r.ScanPolicy = manifest.ScanPolicyExplicit
		}
	}
	return nil
}

// applyExplicitSyncPolicies marks repositories matching root or nested manifest syncExplicit,
// or local agent-repos.local.yaml sync.explicit patterns with SyncPolicy="explicit".
// Per-repository manifest `sync: default` opts out of shared syncExplicit patterns,
// while machine-local sync.explicit overrides can still opt any repository out of default sync.
func (w *Workspace) applyExplicitSyncPolicies(ctx context.Context, root string, rootManifest manifest.Manifest) error {
	localPatterns, err := config.LoadLocalSyncExplicitContext(ctx, root)
	if err != nil {
		return err
	}
	if len(rootManifest.SyncExplicit) == 0 && len(w.nestedSyncExplicit) == 0 && len(localPatterns) == 0 {
		return nil
	}
	for i := range w.Repos {
		r := &w.Repos[i]
		if r.Path == "." || r.SyncPolicy != "" {
			continue
		}
		if manifest.MatchesPathPatterns(localPatterns, r.Path) ||
			(!r.syncDefault && (manifest.MatchesPathPatterns(rootManifest.SyncExplicit, r.Path) || matchesScopedPolicyRules(w.nestedSyncExplicit, r.Path))) {
			r.SyncPolicy = manifest.SyncPolicyExplicit
		}
	}
	return nil
}

// shouldDeferExplicitRepo decides whether an explicit-scan repository can safely skip
// git status on this unscoped run. It wakes automatically when:
//   - the caller explicitly requested all repositories (IncludeDeferred) or targeted paths,
//   - a submodule's local HEAD OID differs from its parent index gitlink pin,
//   - the previous scan observed dirty/ahead/behind/conflict state (KeepAwake), or
//   - lightweight .git HEAD/ref/index metadata changed since the recorded baseline stamp.
func shouldDeferExplicitRepo(r Repository, st *scanPolicyStateFile, now time.Time) (bool, bool) {
	if !r.IsScanExplicit() || r.Missing || r.Dir == "" {
		return false, false
	}
	stamp, ok := gitx.ReadGitStateStamp(r.Dir)
	if !ok {
		// Unreadable .git metadata: do not defer so real inspection surfaces any issue.
		return false, false
	}
	if r.Kind == kindSubmodule && r.pin != "" && stamp.HeadOID != "" && stamp.HeadOID != r.pin {
		return false, false
	}
	entry, exists := st.Entries[r.Path]
	if !exists {
		// First time seeing this explicit-scan repository: record baseline stamp and stay deferred
		// so cold startup avoids scanning untouched reference repositories.
		st.Entries[r.Path] = scanPolicyEntry{
			Stamp:      stamp,
			RecordedAt: now,
		}
		return true, true
	}
	if entry.KeepAwake {
		return false, false
	}
	if !entry.Stamp.Equal(stamp) {
		return false, false
	}
	return true, false
}

func repoHasNoteworthyScanState(r Repository) bool {
	return r.HasInspectProblem() ||
		r.HasLinkProblem() ||
		r.Conflicts > 0 ||
		r.Operation != "" ||
		r.Staged ||
		r.Changes > 0 ||
		r.Ahead > 0 ||
		r.Behind > 0 ||
		r.PointerChanged
}

// updateScanPolicyBaselines updates persisted lightweight stamps for inspected explicit-scan
// repositories: clean repositories record the new quiet baseline, while dirty/ahead/behind/
// pointer-changed repositories set KeepAwake=true so unscoped scans stay awake until resolved.
func (w *Workspace) updateScanPolicyBaselines(root string, inspectedIndices []int) {
	hasExplicit := false
	for _, idx := range inspectedIndices {
		if w.Repos[idx].IsScanExplicit() {
			hasExplicit = true
			break
		}
	}
	if !hasExplicit {
		return
	}
	st := loadScanPolicyState(root)
	changed := false
	now := time.Now().UTC()
	for _, idx := range inspectedIndices {
		r := w.Repos[idx]
		if !r.IsScanExplicit() || !r.inspected || r.Missing || r.Dir == "" {
			continue
		}
		stamp, ok := gitx.ReadGitStateStamp(r.Dir)
		if !ok {
			continue
		}
		next := scanPolicyEntry{
			Stamp:      stamp,
			KeepAwake:  repoHasNoteworthyScanState(r),
			RecordedAt: now,
		}
		prev, exists := st.Entries[r.Path]
		if !exists || prev.KeepAwake != next.KeepAwake || !prev.Stamp.Equal(next.Stamp) {
			st.Entries[r.Path] = next
			changed = true
		}
	}
	if changed {
		saveScanPolicyState(root, st)
	}
}

// DeferredRepos returns all repositories whose scan was deferred under scan: explicit.
func DeferredRepos(repos []Repository) []Repository {
	var out []Repository
	for _, r := range repos {
		if r.IsScanDeferred() {
			out = append(out, r)
		}
	}
	return out
}

// DeferredRepos returns all repositories in w whose scan was deferred in this run.
func (w *Workspace) DeferredRepos() []Repository {
	if w == nil {
		return nil
	}
	return DeferredRepos(w.Repos)
}

// CheckOperationalDeferredHealth ensures write/planning commands never operate on a
// repository whose Git status was deferred without real inspection.
func CheckOperationalDeferredHealth(repos []Repository) error {
	for _, r := range repos {
		if r.IsScanDeferred() {
			return errors.New(r.Path + ": scan deferred (scan: explicit); pass the path explicitly or --all to inspect real Git state before running write commands")
		}
	}
	return nil
}
