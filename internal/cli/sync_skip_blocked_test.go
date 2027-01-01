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

func TestSyncSkipBlockedFastForwardsCleanReposAndReportsOptions(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	cleanRemote := seed(t, remotes, "clean")
	dirtyRemote := seed(t, remotes, "dirty")
	divRemote := seed(t, remotes, "diverged")
	branchRemote := seed(t, remotes, "custombranch")
	missingRemote := seed(t, remotes, "uncloned")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/clean:
    url: %s
  apps/dirty:
    url: %s
  apps/diverged:
    url: %s
  apps/custombranch:
    url: %s
  apps/uncloned:
    url: %s
`, remotes, cleanRemote, dirtyRemote, divRemote, branchRemote, missingRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")

	// Clone only the first 4 repos; leave apps/uncloned missing intentionally.
	run(t, root, "init", "apps/clean", "apps/dirty", "apps/diverged", "apps/custombranch")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	// Push root to a remote so root itself is clean and tracking origin/main.
	rootRemote := filepath.Join(remotes, "ws.git")
	mustGit(t, base, "init", "-q", "--bare", rootRemote)
	mustGit(t, root, "remote", "add", "origin", rootRemote)
	mustGit(t, root, "push", "-qu", "origin", "main")

	// 1. Advance cleanRemote so apps/clean is cleanly fast-forwardable.
	wantCleanHead := advance(t, cleanRemote, "upstream-clean-v2")

	// 2. Dirty apps/dirty on the SAME file modified upstream (conflicts with incoming fast-forward).
	_ = advance(t, dirtyRemote, "upstream-dirty-v2")
	write(t, filepath.Join(root, "apps", "dirty"), "data", "local conflicting edit\n")

	// 3. Diverge apps/diverged locally and remotely.
	_ = advance(t, divRemote, "upstream-div-v2")
	_ = advance(t, filepath.Join(root, "apps", "diverged"), "local-div-v2")

	// 4. Switch apps/custombranch to a custom branch so it has branch_or_upstream blocker.
	mustGit(t, filepath.Join(root, "apps", "custombranch"), "checkout", "-qb", "custom/feat")

	// Strict `sync --strict` must fail-fast before mutating apps/clean when checked-out repos are blocked.
	beforeCleanHead := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD")
	if _, err := runWithErr(root, "sync", "--strict"); err == nil {
		t.Fatalf("expected sync --strict to fail when workspace has blocked repos")
	}
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != beforeCleanHead {
		t.Fatalf("strict sync should not have moved apps/clean before failing")
	}

	// Dry-run --skip-blocked --json must preview without mutating anything.
	dryOut := run(t, root, "sync", "--skip-blocked", "--dry-run", "--json")
	var dryRep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(dryOut), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v\n%s", err, dryOut)
	}
	if !dryRep.DryRun || !dryRep.Success || dryRep.Summary == nil || dryRep.Summary.Planned < 1 || dryRep.Summary.Missing != 1 {
		t.Fatalf("unexpected dry-run summary: %+v", dryRep.Summary)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != beforeCleanHead {
		t.Fatalf("dry-run must not mutate apps/clean")
	}

	// Real `sync --skip-blocked --json`: fast-forwards apps/clean, skips blocked/missing, exits 0, and emits options + recommended.
	out := run(t, root, "sync", "--skip-blocked", "--json")
	var rep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal sync --skip-blocked report: %v\n%s", err, out)
	}
	if !rep.Success || rep.Summary == nil {
		t.Fatalf("expected success=true with summary, got %+v", rep)
	}
	if rep.Summary.Updated != 1 || rep.Summary.Missing != 1 || rep.Summary.Blocked != 3 || rep.Summary.Failed != 0 {
		t.Fatalf("unexpected sync summary: %+v", rep.Summary)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != wantCleanHead {
		t.Fatalf("expected apps/clean to fast-forward to %s, got %s", wantCleanHead, got)
	}
	if _, err := os.Stat(filepath.Join(root, "apps", "uncloned", ".git")); !os.IsNotExist(err) {
		t.Fatalf("sync --skip-blocked must never clone missing repo apps/uncloned")
	}

	// Verify structured attention categories, options, and recommendations.
	attByPath := map[string]workspace.AttentionItem{}
	for _, item := range rep.Attention {
		attByPath[item.Path] = item
	}
	wantCats := map[string]string{
		"apps/diverged":     workspace.AttentionDiverged,
		"apps/dirty":        workspace.AttentionLocalChanges,
		"apps/custombranch": workspace.AttentionBranchOrUpstream,
		"apps/uncloned":     workspace.AttentionMissing,
	}
	for p, wantCat := range wantCats {
		item, ok := attByPath[p]
		if !ok {
			t.Fatalf("missing attention item for %s in %+v", p, rep.Attention)
		}
		if item.Category != wantCat {
			t.Fatalf("%s category = %q, want %q", p, item.Category, wantCat)
		}
		if len(item.Options) == 0 || item.Recommended == "" {
			t.Fatalf("%s attention item missing options or recommended: %+v", p, item)
		}
	}
	if len(rep.NextSteps) == 0 {
		t.Fatalf("expected non-empty NextSteps guidance")
	}

	// Default text rendering is compact (1 line per blocked repo) and collapses missing into a single line;
	// -v expands per-repo localized recommendations.
	textOut := run(t, root, "--lang", "en", "sync", "--skip-blocked")
	if !strings.Contains(textOut, "Sync summary:") || !strings.Contains(textOut, "Needs attention:") || !strings.Contains(textOut, "pass -v") {
		t.Fatalf("expected compact human-readable summary and blocked list, got:\n%s", textOut)
	}
	if strings.Contains(textOut, "Present options and recommended actions") {
		t.Fatalf("agent-oriented NextSteps prose should stay in --json, not spam human text:\n%s", textOut)
	}
	if !strings.Contains(textOut, "1 uncloned repo(s) ignored") {
		t.Fatalf("expected collapsed missing line in text output, got:\n%s", textOut)
	}
	verboseText := run(t, root, "--lang", "en", "sync", "--skip-blocked", "-v")
	if !strings.Contains(verboseText, "recommended:") {
		t.Fatalf("expected per-repo recommendations under -v, got:\n%s", verboseText)
	}
	zhText := run(t, root, "--lang", "zh-CN", "sync")
	if !strings.Contains(zhText, "同步汇总：") || !strings.Contains(zhText, "已跳过受阻仓库：") || !strings.Contains(zhText, "本地有改动") || !strings.Contains(zhText, "分支已分叉") {
		t.Fatalf("expected fully localized Chinese sync output, got:\n%s", zhText)
	}
	if strings.Contains(zhText, "Review local changes") || strings.Contains(zhText, "Present options") {
		t.Fatalf("Chinese sync output must not leak untranslated English agent prompts:\n%s", zhText)
	}
}

func TestSyncSkipBlockedReturnsErrorOnRealFetchFailure(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	okRemote := seed(t, remotes, "ok")
	brokenRemote := seed(t, remotes, "broken")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/ok:
    url: %s
  apps/broken:
    url: %s
`, remotes, okRemote, brokenRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	wantHead := advance(t, okRemote, "ok-v2")
	// Remove brokenRemote directory so fetching apps/broken fails with a real fetch error.
	if err := os.RemoveAll(brokenRemote); err != nil {
		t.Fatal(err)
	}

	out, err := runWithErr(root, "sync", "--skip-blocked", "--json")
	if err == nil {
		t.Fatalf("expected non-zero error when fetch fails on an eligible repo, got success:\n%s", out)
	}
	// Healthy apps/ok should still have been fast-forwarded despite apps/broken fetch failing.
	if got := mustGit(t, filepath.Join(root, "apps", "ok"), "rev-parse", "HEAD"); got != wantHead {
		t.Fatalf("expected healthy apps/ok to fast-forward to %s even when apps/broken failed fetch, got %s", wantHead, got)
	}
}
