package workspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
)

const (
	reasonLocalChanges    = "local changes"
	reasonDivergedHistory = "diverged history"
)

// localChangesOverlapError reports that incoming fast-forward changes touch one or more
// locally modified, staged, or untracked paths.
type localChangesOverlapError struct {
	Files  []string
	Behind int
}

func (e *localChangesOverlapError) Error() string {
	if len(e.Files) == 0 {
		return reasonLocalChanges
	}
	return "local changes overlap with incoming updates (" + formatOverlapSample(e.Files) + ")"
}

// divergedHistoryError reports that local and remote branches diverged after fetch,
// carrying refreshed ahead/behind commit counts when available.
type divergedHistoryError struct {
	Ahead  int
	Behind int
}

func (e *divergedHistoryError) Error() string {
	return reasonDivergedHistory
}

// syncHardBlocker returns a structural blocker that prevents safe fetch/fast-forward/push
// regardless of whether uncommitted worktree edits overlap with incoming updates.
// Regular uncommitted edits on a normal tracking branch are intentionally allowed to enter
// preflight so non-overlapping updates can fast-forward cleanly and up-to-date repos are not
// falsely reported as blocked.
func (r Repository) syncHardBlocker() string {
	switch {
	case r.IsScanDeferred():
		return "scan deferred (scan: explicit)"
	case r.HasInspectProblem():
		if r.InspectError != "" {
			return r.InspectError
		}
		return "scan " + r.InspectStatus
	case r.HasLinkProblem():
		if r.LinkError != "" {
			return r.LinkError
		}
		return "linked repository is " + r.LinkStatus + "; run 'agent-repos links apply'"
	case r.IsLazyUncloned():
		return ""
	case r.Missing && r.IsDirLink():
		return "linked directory path not found"
	case r.Missing && r.Kind == kindLinked:
		return "linked repository path not found"
	case r.IsDirLink():
		return ""
	case r.Missing:
		return "missing checkout; run init"
	case r.Conflicts > 0:
		return "unresolved conflicts"
	case r.Operation != "":
		return "finish " + r.Operation + " first"
	case r.Target == ".":
		return "cannot inherit a detached parent branch"
	case r.DetachedModule():
		// Attaching a detached submodule requires git checkout, which is unsafe with a dirty tree.
		if r.Staged || r.Changes > 0 {
			return reasonLocalChanges
		}
		return ""
	case r.Kind == kindSubmodule && r.Target == "":
		return ""
	case r.Branch == "" || r.Branch == branchDetached:
		return "detached HEAD; switch to a tracking branch"
	case r.Target != "" && r.Target != r.Branch:
		return "expected branch " + r.Target
	case r.Upstream != "origin/"+r.Branch:
		return "expected origin tracking branch"
	case r.Ahead > 0 && r.Behind > 0:
		return reasonDivergedHistory
	}
	return ""
}

// canPushBranch reports whether r is on its expected branch with a same-name origin upstream,
// independent of stale pre-fetch Behind counts.
func (r Repository) canPushBranch() bool {
	if r.IsDirLink() {
		return false
	}
	return r.Branch != "" && r.Branch != branchDetached &&
		r.Upstream == "origin/"+r.Branch &&
		(r.Target == "" || r.Branch == r.Target)
}

func (r Repository) hasLocalChanges() bool {
	return r.Staged || r.Changes > 0
}

// checkDirtyFastForwardOverlap inspects the file paths modified between r.Head and target
// and returns any sorted paths that overlap with local staged, unstaged, or untracked edits.
func checkDirtyFastForwardOverlap(ctx context.Context, r Repository, target string) ([]string, error) {
	if !r.hasLocalChanges() {
		return nil, nil
	}
	incomingRaw, err := gitx.GitReadContext(ctx, r.Dir, "diff", "--name-only", "-z", r.Head, target)
	if err != nil {
		return nil, err
	}
	incoming := splitNULPaths(incomingRaw)
	if len(incoming) == 0 {
		return nil, nil
	}
	dirty, err := localDirtyPaths(ctx, r)
	if err != nil {
		return nil, err
	}
	if len(dirty) == 0 {
		// Defensive fallback: repository reported local changes without enumerated paths.
		return []string{incoming[0]}, nil
	}
	var overlaps []string
	seen := make(map[string]bool)
	for _, inc := range incoming {
		for _, loc := range dirty {
			if dirtyEntryOverlapsIncoming(r.Dir, inc, loc) {
				if !seen[inc] {
					seen[inc] = true
					overlaps = append(overlaps, inc)
				}
				break
			}
		}
	}
	slices.Sort(overlaps)
	return overlaps, nil
}

func localDirtyPaths(ctx context.Context, r Repository) ([]string, error) {
	paths := collectKnownDirtyPaths(r)
	if len(paths) > 0 || !r.hasLocalChanges() {
		return paths, nil
	}
	// If r was constructed without running Inspect (or with stale empty slices), re-inspect once.
	fresh := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, URL: r.URL, Target: r.Target}
	if err := fresh.InspectContext(ctx); err != nil {
		return nil, err
	}
	return collectKnownDirtyPaths(fresh), nil
}

func collectKnownDirtyPaths(r Repository) []string {
	total := len(r.StagedFiles) + len(r.unstaged) + len(r.untracked) + len(r.UnstagedFiles) + len(r.UntrackedFiles)
	if total == 0 {
		return nil
	}
	out := make([]string, 0, total)
	out = append(out, r.StagedFiles...)
	out = append(out, r.unstaged...)
	out = append(out, r.untracked...)
	out = append(out, r.UnstagedFiles...)
	out = append(out, r.UntrackedFiles...)
	return out
}

func splitNULPaths(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// dirtyEntryOverlapsIncoming reports whether a local dirty entry conflicts with an incoming
// repo-relative path. When git status collapses an untracked directory as "dir/", an incoming
// file under "dir/" only conflicts if that exact path (or a conflicting file prefix) exists on disk.
func dirtyEntryOverlapsIncoming(repoDir, incoming, dirty string) bool {
	if dirNoSlash, ok := strings.CutSuffix(dirty, "/"); ok {
		if incoming == dirNoSlash {
			return true
		}
		if strings.HasPrefix(incoming, dirty) {
			return gitx.Exists(filepath.Join(repoDir, filepath.FromSlash(incoming)))
		}
		return false
	}
	return pathsOverlap(incoming, dirty)
}

// pathsOverlap reports whether two slash-separated repo-relative paths are identical or
// have a file/directory ancestor-descendant conflict (e.g. file "dir" vs incoming "dir/a.go").
func pathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(a, "/")
	b = strings.TrimSuffix(b, "/")
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func formatOverlapSample(files []string) string {
	const maxShown = 3
	if len(files) <= maxShown {
		return strings.Join(files, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(files[:maxShown], ", "), len(files)-maxShown)
}

func aheadBehindCount(ctx context.Context, dir, head, target string) (int, int) {
	out, err := gitx.GitReadContext(ctx, dir, "rev-list", "--left-right", "--count", head+"..."+target)
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, 0
	}
	ahead, err1 := strconv.Atoi(fields[0])
	behind, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return ahead, behind
}

// isWorktreeOverwriteError reports whether git merge --ff-only refused execution because
// local modified or untracked/ignored files would be overwritten.
func isWorktreeOverwriteError(err error) bool {
	if err == nil {
		return false
	}
	var overlapErr *localChangesOverlapError
	if errors.As(err, &overlapErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "would be overwritten by merge") ||
		strings.Contains(msg, "would be overwritten by checkout")
}
