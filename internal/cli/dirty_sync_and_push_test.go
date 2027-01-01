package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestSyncDirtyWorktreeNonOverlappingFastForwardsAndOverlappingBlocks(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	rootBare, _ := seedBareRemote(t, remotes, "ws")
	untrackedBare, untrackedSrc := seedBareRemote(t, remotes, "dirty-untracked")
	unstagedBare, unstagedSrc := seedBareRemote(t, remotes, "dirty-unstaged")
	stagedBare, stagedSrc := seedBareRemote(t, remotes, "dirty-staged")
	upToDateBare, _ := seedBareRemote(t, remotes, "dirty-uptodate")
	overlapBare, overlapSrc := seedBareRemote(t, remotes, "dirty-overlap")
	untrackedOverlapBare, untrackedOverlapSrc := seedBareRemote(t, remotes, "dirty-untracked-overlap")

	// Seed an extra tracked file in unstagedSrc and stagedSrc so local edits can stay disjoint from remote edits to "data".
	for _, src := range []string{unstagedSrc, stagedSrc} {
		write(t, src, "local.txt", "base\n")
		mustGit(t, src, "add", "local.txt")
		mustGit(t, src, "commit", "-qm", "add local.txt")
		mustGit(t, src, "push", "-q", "origin", "main")
	}

	root := filepath.Join(base, "ws")
	mustGit(t, base, "clone", "-q", rootBare, root)
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/untracked: {url: %q}
  apps/unstaged: {url: %q}
  apps/staged: {url: %q}
  apps/uptodate: {url: %q}
  apps/overlap: {url: %q}
  apps/untracked-overlap: {url: %q}
`, remotes, untrackedBare, unstagedBare, stagedBare, upToDateBare, overlapBare, untrackedOverlapBare))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")
	mustGit(t, root, "push", "-q", "origin", "main")

	// 1. Untracked file (plus untracked nested dir with disjoint file) + remote updates "data" and "notes/remote.txt".
	untrackedDir := filepath.Join(root, "apps", "untracked")
	write(t, untrackedDir, "wip.txt", "keep untracked\n")
	if err := os.MkdirAll(filepath.Join(untrackedDir, "notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, untrackedDir, filepath.Join("notes", "local-note.txt"), "keep local note\n")
	if err := os.MkdirAll(filepath.Join(untrackedSrc, "notes"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, untrackedSrc, filepath.Join("notes", "remote-note.txt"), "from remote\n")
	mustGit(t, untrackedSrc, "add", "notes/remote-note.txt")
	untrackedV2 := advance(t, untrackedSrc, "untracked-remote-v2")
	mustGit(t, untrackedSrc, "push", "-q", "origin", "main")

	// 2. Unstaged edit to local.txt + remote updates data.
	unstagedDir := filepath.Join(root, "apps", "unstaged")
	write(t, unstagedDir, "local.txt", "unstaged local edit\n")
	unstagedV2 := advance(t, unstagedSrc, "unstaged-remote-v2")
	mustGit(t, unstagedSrc, "push", "-q", "origin", "main")

	// 3. Staged edit to local.txt + remote updates data.
	stagedDir := filepath.Join(root, "apps", "staged")
	stage(t, stagedDir, "local.txt", "staged local edit\n")
	stagedV2 := advance(t, stagedSrc, "staged-remote-v2")
	mustGit(t, stagedSrc, "push", "-q", "origin", "main")

	// 4. Dirty repo with NO remote updates: should be reported as up-to-date, not blocked.
	upToDateDir := filepath.Join(root, "apps", "uptodate")
	write(t, upToDateDir, "wip.txt", "still working\n")

	// 5. Dirty edit overlapping remote update on "data": must be blocked without touching local edit.
	overlapDir := filepath.Join(root, "apps", "overlap")
	overlapBefore := mustGit(t, overlapDir, "rev-parse", "HEAD")
	write(t, overlapDir, "data", "local conflicting edit\n")
	_ = advance(t, overlapSrc, "overlap-remote-v2")
	mustGit(t, overlapSrc, "push", "-q", "origin", "main")

	// 6. Untracked file with the same name as a new remote file: must be blocked without overwriting.
	untrackedOverlapDir := filepath.Join(root, "apps", "untracked-overlap")
	untrackedOverlapBefore := mustGit(t, untrackedOverlapDir, "rev-parse", "HEAD")
	write(t, untrackedOverlapDir, "incoming.txt", "local untracked copy\n")
	write(t, untrackedOverlapSrc, "incoming.txt", "remote tracked copy\n")
	mustGit(t, untrackedOverlapSrc, "add", "incoming.txt")
	mustGit(t, untrackedOverlapSrc, "commit", "-qm", "add incoming.txt")
	mustGit(t, untrackedOverlapSrc, "push", "-q", "origin", "main")

	// Run default `sync --json`: 3 non-overlapping dirty repos fast-forward cleanly,
	// 2 up-to-date repos (root + apps/uptodate) are not blocked, and only the 2 overlapping repos are blocked.
	raw := run(t, root, "sync", "--json")
	var rep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("unmarshal sync report: %v\n%s", err, raw)
	}
	if !rep.Success || rep.Summary == nil {
		t.Fatalf("expected successful sync report, got: %+v", rep)
	}
	if rep.Summary.Updated != 3 || rep.Summary.UpToDate != 2 || rep.Summary.Blocked != 2 || rep.Summary.Failed != 0 {
		t.Fatalf("unexpected sync summary: %+v\nresults=%+v\nattention=%+v", rep.Summary, rep.Results, rep.Attention)
	}

	// Verify fast-forwarded HEADs and completely preserved local edits.
	if got := mustGit(t, untrackedDir, "rev-parse", "HEAD"); got != untrackedV2 {
		t.Fatalf("apps/untracked HEAD = %s, want %s", got, untrackedV2)
	}
	if data, err := os.ReadFile(filepath.Join(untrackedDir, "wip.txt")); err != nil || string(data) != "keep untracked\n" {
		t.Fatalf("apps/untracked lost wip.txt: %q err=%v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(untrackedDir, "notes", "local-note.txt")); err != nil || string(data) != "keep local note\n" {
		t.Fatalf("apps/untracked lost notes/local-note.txt: %q err=%v", string(data), err)
	}

	if got := mustGit(t, unstagedDir, "rev-parse", "HEAD"); got != unstagedV2 {
		t.Fatalf("apps/unstaged HEAD = %s, want %s", got, unstagedV2)
	}
	if data, err := os.ReadFile(filepath.Join(unstagedDir, "local.txt")); err != nil || string(data) != "unstaged local edit\n" {
		t.Fatalf("apps/unstaged lost local.txt: %q err=%v", string(data), err)
	}

	if got := mustGit(t, stagedDir, "rev-parse", "HEAD"); got != stagedV2 {
		t.Fatalf("apps/staged HEAD = %s, want %s", got, stagedV2)
	}
	if got := mustGit(t, stagedDir, "diff", "--cached", "--name-only"); got != "local.txt" {
		t.Fatalf("apps/staged lost staged index: got %q", got)
	}

	// Verify overlapping repos stayed at original HEAD and preserved their local content, with OverlapFiles populated.
	if got := mustGit(t, overlapDir, "rev-parse", "HEAD"); got != overlapBefore {
		t.Fatalf("apps/overlap must not move HEAD: got %s want %s", got, overlapBefore)
	}
	if data, err := os.ReadFile(filepath.Join(overlapDir, "data")); err != nil || string(data) != "local conflicting edit\n" {
		t.Fatalf("apps/overlap edit altered: %q err=%v", string(data), err)
	}
	if got := mustGit(t, untrackedOverlapDir, "rev-parse", "HEAD"); got != untrackedOverlapBefore {
		t.Fatalf("apps/untracked-overlap must not move HEAD: got %s want %s", got, untrackedOverlapBefore)
	}
	if data, err := os.ReadFile(filepath.Join(untrackedOverlapDir, "incoming.txt")); err != nil || string(data) != "local untracked copy\n" {
		t.Fatalf("apps/untracked-overlap edit altered: %q err=%v", string(data), err)
	}

	attByPath := map[string]workspace.AttentionItem{}
	for _, item := range rep.Attention {
		attByPath[item.Path] = item
	}
	if item, ok := attByPath["apps/overlap"]; !ok || item.Category != workspace.AttentionLocalChanges || len(item.OverlapFiles) != 1 || item.OverlapFiles[0] != "data" {
		t.Fatalf("unexpected attention for apps/overlap: %+v", item)
	}
	if item, ok := attByPath["apps/untracked-overlap"]; !ok || item.Category != workspace.AttentionLocalChanges || len(item.OverlapFiles) != 1 || item.OverlapFiles[0] != "incoming.txt" {
		t.Fatalf("unexpected attention for apps/untracked-overlap: %+v", item)
	}
	if _, blocked := attByPath["apps/uptodate"]; blocked {
		t.Fatalf("up-to-date dirty repo apps/uptodate should not be in attention: %+v", attByPath["apps/uptodate"])
	}

	// Verify Chinese text output shows overlapping file names clearly.
	zhOut := run(t, root, "--lang", "zh-CN", "pull")
	if !strings.Contains(zhOut, "本地有改动与远端更新冲突") || !strings.Contains(zhOut, "data") || !strings.Contains(zhOut, "incoming.txt") {
		t.Fatalf("expected overlap details in zh-CN pull output, got:\n%s", zhOut)
	}
}

func TestPushPreflightSkipBlockedDirtyAndSyncFirst(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	rootBare, _ := seedBareRemote(t, remotes, "ws")
	cleanAheadBare, _ := seedBareRemote(t, remotes, "clean-ahead")
	dirtyAheadBare, _ := seedBareRemote(t, remotes, "dirty-ahead")
	divAheadBare, divAheadSrc := seedBareRemote(t, remotes, "diverged-ahead")
	branchAheadBare, _ := seedBareRemote(t, remotes, "branch-ahead")
	behindDirtyBare, behindDirtySrc := seedBareRemote(t, remotes, "behind-dirty")
	missingBare, _ := seedBareRemote(t, remotes, "missing")

	// Seed an extra file in behindDirtySrc so we can make a disjoint dirty edit locally.
	write(t, behindDirtySrc, "local.txt", "base\n")
	mustGit(t, behindDirtySrc, "add", "local.txt")
	mustGit(t, behindDirtySrc, "commit", "-qm", "add local.txt")
	mustGit(t, behindDirtySrc, "push", "-q", "origin", "main")

	root := filepath.Join(base, "ws")
	mustGit(t, base, "clone", "-q", rootBare, root)
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/clean-ahead: {url: %q}
  apps/dirty-ahead: {url: %q}
  apps/diverged-ahead: {url: %q}
  apps/branch-ahead: {url: %q}
  apps/behind-dirty: {url: %q}
  apps/missing: {url: %q}
`, remotes, cleanAheadBare, dirtyAheadBare, divAheadBare, branchAheadBare, behindDirtyBare, missingBare))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init", "apps/clean-ahead", "apps/dirty-ahead", "apps/diverged-ahead", "apps/branch-ahead", "apps/behind-dirty")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")
	mustGit(t, root, "push", "-q", "origin", "main")

	// 1. Clean ahead repo.
	cleanAheadDir := filepath.Join(root, "apps", "clean-ahead")
	cleanAheadV2 := advance(t, cleanAheadDir, "clean-ahead-v2")
	cleanAheadRemoteBefore := mustGit(t, cleanAheadBare, "rev-parse", "refs/heads/main")

	// 2. Dirty ahead repo (both staged and unstaged uncommitted edits alongside committed ahead history).
	dirtyAheadDir := filepath.Join(root, "apps", "dirty-ahead")
	dirtyAheadV2 := advance(t, dirtyAheadDir, "dirty-ahead-v2")
	stage(t, dirtyAheadDir, "staged.txt", "staged content\n")
	write(t, dirtyAheadDir, "wip.txt", "unstaged wip\n")

	// 3. Diverged ahead repo where remote moved AFTER local clone (local tracking ref still thinks Behind==0).
	divAheadDir := filepath.Join(root, "apps", "diverged-ahead")
	_ = advance(t, divAheadDir, "div-local")
	_ = advance(t, divAheadSrc, "div-remote")
	mustGit(t, divAheadSrc, "push", "-q", "origin", "main")
	divRemoteBefore := mustGit(t, divAheadBare, "rev-parse", "refs/heads/main")

	// 4. Ahead repo on a non-expected branch (should be blocked, not abort healthy pushes).
	branchAheadDir := filepath.Join(root, "apps", "branch-ahead")
	mustGit(t, branchAheadDir, "checkout", "-qb", "feat/other")
	_ = advance(t, branchAheadDir, "feat-commit")
	mustGit(t, branchAheadDir, "push", "-qu", "origin", "feat/other")
	_ = advance(t, branchAheadDir, "feat-commit-2")

	// 5. Behind repo with non-overlapping dirty edit (for testing push --sync-first).
	behindDirtyDir := filepath.Join(root, "apps", "behind-dirty")
	write(t, behindDirtyDir, "local.txt", "keep dirty behind edit\n")
	behindV2 := advance(t, behindDirtySrc, "behind-remote-v2")
	mustGit(t, behindDirtySrc, "push", "-q", "origin", "main")

	// Step A: `push --strict` must fail fast before pushing anything because of diverged/branch-blocked ahead repos.
	if _, err := runWithErr(root, "push", "--strict"); err == nil {
		t.Fatalf("expected push --strict to fail when ahead repos are blocked")
	}
	if got := mustGit(t, cleanAheadBare, "rev-parse", "refs/heads/main"); got != cleanAheadRemoteBefore {
		t.Fatalf("push --strict must not push apps/clean-ahead before failing")
	}

	// Step B: `push --dry-run --json` previews planned pushes and blocked repos without mutating remotes.
	dryRaw := run(t, root, "push", "--dry-run", "--json")
	var dryRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(dryRaw), &dryRep); err != nil {
		t.Fatalf("unmarshal push dry-run: %v\n%s", err, dryRaw)
	}
	if !dryRep.DryRun || !dryRep.Success || dryRep.Summary == nil || dryRep.Summary.PlannedPush < 2 || dryRep.Summary.Blocked < 1 {
		t.Fatalf("unexpected push --dry-run summary: %+v\nresults=%+v\nattention=%+v", dryRep.Summary, dryRep.Results, dryRep.Attention)
	}
	if got := mustGit(t, cleanAheadBare, "rev-parse", "refs/heads/main"); got != cleanAheadRemoteBefore {
		t.Fatalf("push --dry-run must not push apps/clean-ahead")
	}

	// Step C: `push --sync-first --json` fast-forwards dirty-but-non-overlapping behind repo, pushes both healthy ahead repos
	// (clean + dirty), and skips diverged/wrong-branch repos with structured Attention instead of failing.
	pushRaw := run(t, root, "push", "--sync-first", "--json")
	var pushRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(pushRaw), &pushRep); err != nil {
		t.Fatalf("unmarshal push report: %v\n%s", err, pushRaw)
	}
	if !pushRep.Success || pushRep.Summary == nil {
		t.Fatalf("expected push --sync-first success=true, got: %+v", pushRep)
	}
	if pushRep.Summary.Updated != 1 || pushRep.Summary.Pushed != 2 || pushRep.Summary.Blocked != 2 || pushRep.Summary.Failed != 0 {
		t.Fatalf("unexpected push --sync-first summary: %+v\nresults=%+v\nattention=%+v", pushRep.Summary, pushRep.Results, pushRep.Attention)
	}

	if got := mustGit(t, behindDirtyDir, "rev-parse", "HEAD"); got != behindV2 {
		t.Fatalf("push --sync-first did not fast-forward non-overlapping dirty behind repo: got %s want %s", got, behindV2)
	}
	if data, err := os.ReadFile(filepath.Join(behindDirtyDir, "local.txt")); err != nil || string(data) != "keep dirty behind edit\n" {
		t.Fatalf("push --sync-first altered dirty behind edit: %q err=%v", string(data), err)
	}
	if got := mustGit(t, cleanAheadBare, "rev-parse", "refs/heads/main"); got != cleanAheadV2 {
		t.Fatalf("apps/clean-ahead not pushed: got %s want %s", got, cleanAheadV2)
	}
	if got := mustGit(t, dirtyAheadBare, "rev-parse", "refs/heads/main"); got != dirtyAheadV2 {
		t.Fatalf("apps/dirty-ahead not pushed: got %s want %s", got, dirtyAheadV2)
	}
	if got := mustGit(t, dirtyAheadDir, "diff", "--cached", "--name-only"); got != "staged.txt" {
		t.Fatalf("apps/dirty-ahead lost staged file after push: %q", got)
	}
	if data, err := os.ReadFile(filepath.Join(dirtyAheadDir, "wip.txt")); err != nil || string(data) != "unstaged wip\n" {
		t.Fatalf("apps/dirty-ahead lost unstaged wip.txt: %q err=%v", string(data), err)
	}
	if got := mustGit(t, divAheadBare, "rev-parse", "refs/heads/main"); got != divRemoteBefore {
		t.Fatalf("diverged repo must not have been pushed")
	}

	attByPath := map[string]workspace.AttentionItem{}
	for _, item := range pushRep.Attention {
		attByPath[item.Path] = item
	}
	if attByPath["apps/diverged-ahead"].Category != workspace.AttentionDiverged {
		t.Fatalf("expected apps/diverged-ahead to be AttentionDiverged, got %+v", attByPath["apps/diverged-ahead"])
	}
	if attByPath["apps/branch-ahead"].Category != workspace.AttentionBranchOrUpstream {
		t.Fatalf("expected apps/branch-ahead to be AttentionBranchOrUpstream, got %+v", attByPath["apps/branch-ahead"])
	}

	// Step D: Chinese text output for standalone `push` renders localized summary cleanly.
	zhPush := run(t, root, "--lang", "zh-CN", "push")
	if !strings.Contains(zhPush, "推送汇总：") || !strings.Contains(zhPush, "已跳过受阻仓库：") {
		t.Fatalf("expected localized Chinese push summary, got:\n%s", zhPush)
	}
}
