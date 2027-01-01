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

func seedBareRemote(t *testing.T, base, name string) (bareDir, workSrc string) {
	t.Helper()
	workSrc = seed(t, base, name+"-src")
	bareDir = filepath.Join(base, name+".git")
	mustGit(t, base, "clone", "-q", "--bare", workSrc, bareDir)
	mustGit(t, workSrc, "remote", "add", "origin", bareDir)
	mustGit(t, workSrc, "push", "-qu", "origin", "main")
	return bareDir, workSrc
}

func TestPullOnlyAndBidirectionalSyncWithDirtyAheadPush(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	rootBare, _ := seedBareRemote(t, remotes, "ws")
	behindBare, behindSrc := seedBareRemote(t, remotes, "behind")
	aheadBare, _ := seedBareRemote(t, remotes, "ahead")
	dirtyAheadBare, _ := seedBareRemote(t, remotes, "dirty-ahead")
	dirtyDivBare, dirtyDivSrc := seedBareRemote(t, remotes, "dirty-div")
	dirtyOnlyBare, dirtyOnlySrc := seedBareRemote(t, remotes, "dirty-only")
	missingBare, _ := seedBareRemote(t, remotes, "missing")

	root := filepath.Join(base, "ws")
	mustGit(t, base, "clone", "-q", rootBare, root)
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/behind: {url: %q}
  apps/ahead: {url: %q}
  apps/dirty-ahead: {url: %q}
  apps/dirty-div: {url: %q}
  apps/dirty-only: {url: %q}
  apps/missing: {url: %q}
`, remotes, behindBare, aheadBare, dirtyAheadBare, dirtyDivBare, dirtyOnlyBare, missingBare))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init", "apps/behind", "apps/ahead", "apps/dirty-ahead", "apps/dirty-div", "apps/dirty-only")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")
	mustGit(t, root, "push", "-q", "origin", "main")

	// 1. apps/behind: remote has new commit.
	behindV2 := advance(t, behindSrc, "behind-v2")
	mustGit(t, behindSrc, "push", "-q", "origin", "main")

	// 2. apps/ahead: clean local commit ahead of origin.
	aheadDir := filepath.Join(root, "apps", "ahead")
	aheadV2 := advance(t, aheadDir, "ahead-local-v2")
	aheadRemoteBefore := mustGit(t, aheadBare, "rev-parse", "refs/heads/main")

	// 3. apps/dirty-ahead: committed local ahead + uncommitted worktree edit (must push safely without losing edit).
	dirtyAheadDir := filepath.Join(root, "apps", "dirty-ahead")
	dirtyAheadV2 := advance(t, dirtyAheadDir, "dirty-ahead-commit")
	write(t, dirtyAheadDir, "wip.txt", "keep my local worktree edit\n")
	dirtyAheadRemoteBefore := mustGit(t, dirtyAheadBare, "rev-parse", "refs/heads/main")

	// 4. apps/dirty-div: committed local ahead + uncommitted edit + remote also moved (must detect diverged and refuse push).
	dirtyDivDir := filepath.Join(root, "apps", "dirty-div")
	_ = advance(t, dirtyDivDir, "dirty-div-local")
	write(t, dirtyDivDir, "wip.txt", "keep diverged edit\n")
	_ = advance(t, dirtyDivSrc, "dirty-div-remote")
	mustGit(t, dirtyDivSrc, "push", "-q", "origin", "main")
	dirtyDivRemoteBefore := mustGit(t, dirtyDivBare, "rev-parse", "refs/heads/main")

	// 5. apps/dirty-only: no ahead commit, dirty edit to the SAME file updated on remote (blocked by overlapping local changes).
	dirtyOnlyDir := filepath.Join(root, "apps", "dirty-only")
	write(t, dirtyOnlyDir, "data", "dirty local conflict\n")
	_ = advance(t, dirtyOnlySrc, "dirty-only-remote")
	mustGit(t, dirtyOnlySrc, "push", "-q", "origin", "main")

	// Step A: `pull --json` fast-forwards apps/behind ONLY and must NEVER push apps/ahead or apps/dirty-ahead.
	pullRaw := run(t, root, "pull", "--json")
	var pullRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(pullRaw), &pullRep); err != nil {
		t.Fatalf("unmarshal pull report: %v\n%s", err, pullRaw)
	}
	if pullRep.Action != "pull" || !pullRep.Success || pullRep.Summary == nil {
		t.Fatalf("unexpected pull report: %+v", pullRep)
	}
	if pullRep.Summary.Updated != 1 || pullRep.Summary.Pushed != 0 || pullRep.Summary.Missing != 1 {
		t.Fatalf("unexpected pull summary: %+v", pullRep.Summary)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "behind"), "rev-parse", "HEAD"); got != behindV2 {
		t.Fatalf("pull did not fast-forward apps/behind: got %s want %s", got, behindV2)
	}
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadRemoteBefore {
		t.Fatalf("pull must never push apps/ahead")
	}
	if got := mustGit(t, dirtyAheadBare, "rev-parse", "refs/heads/main"); got != dirtyAheadRemoteBefore {
		t.Fatalf("pull must never push apps/dirty-ahead")
	}

	// Step B: `sync --no-push` also must not push anything.
	noPushOut := run(t, root, "--lang", "en", "sync", "--no-push")
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadRemoteBefore {
		t.Fatalf("sync --no-push must not push apps/ahead:\n%s", noPushOut)
	}

	// Step C: `sync --dry-run --json` previews planned push for both clean apps/ahead and dirty apps/dirty-ahead.
	dryRaw := run(t, root, "sync", "--dry-run", "--json")
	var dryRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(dryRaw), &dryRep); err != nil {
		t.Fatalf("unmarshal sync dry-run: %v\n%s", err, dryRaw)
	}
	if !dryRep.DryRun || dryRep.Summary == nil || dryRep.Summary.PlannedPush < 2 {
		t.Fatalf("expected plannedPush >= 2 in sync --dry-run, got %+v", dryRep.Summary)
	}
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadRemoteBefore {
		t.Fatalf("sync --dry-run must not push apps/ahead")
	}

	// Step D: Advance apps/behind again so bidirectional `sync` pulls AND pushes in one shot.
	behindV3 := advance(t, behindSrc, "behind-v3")
	mustGit(t, behindSrc, "push", "-q", "origin", "main")

	syncRaw := run(t, root, "sync", "--json")
	var syncRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(syncRaw), &syncRep); err != nil {
		t.Fatalf("unmarshal sync report: %v\n%s", err, syncRaw)
	}
	if syncRep.Action != "sync" || !syncRep.Success || syncRep.Summary == nil {
		t.Fatalf("unexpected sync report: %+v", syncRep)
	}
	if syncRep.Summary.Updated != 1 || syncRep.Summary.Pushed != 2 || syncRep.Summary.Blocked != 2 || syncRep.Summary.Missing != 1 || syncRep.Summary.Failed != 0 {
		t.Fatalf("unexpected bidirectional sync summary: %+v\nresults=%+v\nattention=%+v", syncRep.Summary, syncRep.Results, syncRep.Attention)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "behind"), "rev-parse", "HEAD"); got != behindV3 {
		t.Fatalf("sync did not fast-forward apps/behind to %s, got %s", behindV3, got)
	}
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadV2 {
		t.Fatalf("sync did not push apps/ahead to %s, got %s", aheadV2, got)
	}
	if got := mustGit(t, dirtyAheadBare, "rev-parse", "refs/heads/main"); got != dirtyAheadV2 {
		t.Fatalf("sync did not push apps/dirty-ahead to %s, got %s", dirtyAheadV2, got)
	}
	// Verify dirty worktree edits on apps/dirty-ahead were completely untouched.
	wipBytes, err := os.ReadFile(filepath.Join(dirtyAheadDir, "wip.txt"))
	if err != nil || string(wipBytes) != "keep my local worktree edit\n" {
		t.Fatalf("dirty worktree edit on apps/dirty-ahead was altered: %q err=%v", string(wipBytes), err)
	}
	// Verify diverged dirty-div was NOT pushed and classified as diverged.
	if got := mustGit(t, dirtyDivBare, "rev-parse", "refs/heads/main"); got != dirtyDivRemoteBefore {
		t.Fatalf("diverged apps/dirty-div must not be pushed")
	}
	attByPath := map[string]workspace.AttentionItem{}
	for _, item := range syncRep.Attention {
		attByPath[item.Path] = item
	}
	if attByPath["apps/dirty-div"].Category != workspace.AttentionDiverged {
		t.Fatalf("expected apps/dirty-div to be classified as diverged, got %+v", attByPath["apps/dirty-div"])
	}
	if attByPath["apps/dirty-only"].Category != workspace.AttentionLocalChanges {
		t.Fatalf("expected apps/dirty-only to be classified as local_changes, got %+v", attByPath["apps/dirty-only"])
	}

	// Step E: Chinese text output displays both pulled and pushed counts and localized pull summary.
	zhSync := run(t, root, "--lang", "zh-CN", "sync")
	if !strings.Contains(zhSync, "同步汇总：") || !strings.Contains(zhSync, "已推送") {
		t.Fatalf("expected Chinese bidirectional sync summary, got:\n%s", zhSync)
	}
	zhPull := run(t, root, "--lang", "zh-CN", "pull")
	if !strings.Contains(zhPull, "拉取汇总：") || strings.Contains(zhPull, "已推送") {
		t.Fatalf("expected Chinese pull-only summary, got:\n%s", zhPull)
	}

	// Step F: sync.push=false config turns `sync` into pull-only.
	aheadV3 := advance(t, aheadDir, "ahead-local-v3")
	run(t, root, "config", "set", "sync.push", "false")
	run(t, root, "sync")
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadV2 {
		t.Fatalf("sync.push=false must prevent sync from pushing %s, got remote=%s", aheadV3, got)
	}
	// Re-enable sync.push=true and verify strict bidirectional sync pushes cleanly when scoped to apps/ahead.
	run(t, root, "config", "set", "sync.push", "true")
	run(t, root, "sync", "--strict", "apps/ahead")
	if got := mustGit(t, aheadBare, "rev-parse", "refs/heads/main"); got != aheadV3 {
		t.Fatalf("sync --strict apps/ahead did not push %s, got %s", aheadV3, got)
	}
}
