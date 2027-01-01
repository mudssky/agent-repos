package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestStructuredPlanMixedWorkspaceComparison(t *testing.T) {
	t.Parallel()
	d := setup(t)
	rootRemote := seed(t, d, "root-remote")
	midRemote := seed(t, d, "mid-remote")
	leafRemote := seed(t, d, "leaf-remote")
	skip1Remote := seed(t, d, "skip1-remote")
	skip2Remote := seed(t, d, "skip2-remote")

	// Nested submodule: mid -> leaf (mid tracks main, leaf tracks main).
	mustGit(t, midRemote, "submodule", "add", "-b", "main", leafRemote, "leaf")
	mustGit(t, midRemote, "commit", "-qm", "add leaf")

	// Root has nested submodule mid, plus two update=none skipped submodules.
	mustGit(t, rootRemote, "submodule", "add", "-b", "main", midRemote, "sub/mid")
	mustGit(t, rootRemote, "submodule", "add", skip1Remote, "vendor/skip1")
	mustGit(t, rootRemote, "submodule", "add", skip2Remote, "vendor/skip2")
	mustGit(t, rootRemote, "config", "--file", ".gitmodules", "submodule.vendor/skip1.update", "none")
	mustGit(t, rootRemote, "config", "--file", ".gitmodules", "submodule.vendor/skip2.update", "none")
	mustGit(t, rootRemote, "add", ".gitmodules")
	mustGit(t, rootRemote, "commit", "-qm", "setup submodules")

	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootRemote, root)
	run(t, root, "init", "--recursive")

	mid := filepath.Join(root, "sub", "mid")
	leaf := filepath.Join(root, "sub", "mid", "leaf")
	mustGit(t, mid, "switch", "main")
	mustGit(t, leaf, "switch", "main")

	// Advance mid once and fast-forward into mid so root's index pin differs (existing pointer diff).
	advance(t, midRemote, "mid-step-1")
	mustGit(t, mid, "fetch", "origin")
	mustGit(t, mid, "merge", "--ff-only", "origin/main")
	// Advance midRemote and leafRemote again and fetch only -> both submodules are behind locally.
	advance(t, midRemote, "mid-upstream-new")
	advance(t, leafRemote, "leaf-upstream-new")
	mustGit(t, mid, "fetch", "origin")
	mustGit(t, leaf, "fetch", "origin")

	// Root has an unstaged edit -> blocks full sync, but behind-only sync should remain available.
	write(t, root, "data", "root dirty edit")

	// Add a further un-fetched upstream commit to verify plan never fetches.
	advance(t, leafRemote, "leaf-unfetched")

	midHeadBefore := mustGit(t, mid, "rev-parse", "HEAD")
	leafHeadBefore := mustGit(t, leaf, "rev-parse", "HEAD")
	leafOriginBefore := mustGit(t, leaf, "rev-parse", "origin/main")
	rootCachedBefore := mustGit(t, root, "diff", "--cached")

	// JSON output must be language-independent.
	rawEn := run(t, root, "plan", "--json", "--lang", "en")
	rawZh := run(t, root, "plan", "--json", "--lang", "zh-CN")
	if rawEn != rawZh {
		t.Fatalf("plan --json differed by language:\nen=%s\nzh=%s", rawEn, rawZh)
	}

	var doc workspace.PlanDocument
	if err := json.Unmarshal([]byte(rawEn), &doc); err != nil {
		t.Fatalf("unmarshal workspace.PlanDocument: %v\n%s", err, rawEn)
	}

	// Backward-compatible top-level fields.
	if doc.Source != "local" || doc.Recommended != "behind" || len(doc.Actions) == 0 || doc.Actions[0] != "behind" {
		t.Fatalf("unexpected top-level plan summary: source=%q recommended=%q actions=%v", doc.Source, doc.Recommended, doc.Actions)
	}
	if doc.SourceNote == "" || doc.SyncBlockers["."] != "local changes" {
		t.Fatalf("missing sourceNote or root blocker: %+v", doc)
	}
	if len(doc.Skipped) != 2 {
		t.Fatalf("expected 2 skipped paths, got %v", doc.Skipped)
	}

	byAction := map[string]workspace.ActionPlan{}
	for _, p := range doc.Plans {
		byAction[p.Action] = p
	}
	behindPlan, ok := byAction["behind"]
	if !ok {
		t.Fatalf("missing behind plan in %+v", doc.Plans)
	}
	syncPlan, ok := byAction["sync"]
	if !ok {
		t.Fatalf("missing sync comparison plan in %+v", doc.Plans)
	}

	// Compare behind (available) vs full sync (blocked by dirty root).
	if !behindPlan.Available || !behindPlan.Recommended {
		t.Fatalf("behind should be available and recommended: %+v", behindPlan)
	}
	if syncPlan.Available {
		t.Fatalf("full sync should be blocked by dirty root: %+v", syncPlan)
	}
	if len(syncPlan.Blocked) != 1 || syncPlan.Blocked[0].Path != "." || syncPlan.Blocked[0].Reason != "local changes" {
		t.Fatalf("expected root blocked in sync plan: %+v", syncPlan.Blocked)
	}

	// Verify children-first order: sub/mid/leaf (order 1) before sub/mid (order 2).
	if len(behindPlan.Targets) != 2 || behindPlan.Targets[0].Path != "sub/mid/leaf" || behindPlan.Targets[0].Order != 1 || behindPlan.Targets[1].Path != "sub/mid" || behindPlan.Targets[1].Order != 2 {
		t.Fatalf("expected children-first targets [sub/mid/leaf, sub/mid], got %+v", behindPlan.Targets)
	}
	if behindPlan.Order != "children-first" || behindPlan.OrderReason == "" {
		t.Fatalf("missing children-first order metadata: %+v", behindPlan)
	}

	// Verify CLI mapping and side-effect flags.
	if !behindPlan.CLISupported || strings.Join(behindPlan.CLI, " ") != "agent-repos sync --behind" {
		t.Fatalf("unexpected behind CLI: %+v", behindPlan)
	}
	if !syncPlan.CLISupported || strings.Join(syncPlan.CLI, " ") != "agent-repos sync" {
		t.Fatalf("unexpected sync CLI: %+v", syncPlan)
	}
	if !behindPlan.SideEffects.Network || !behindPlan.SideEffects.WritesWorktree || !behindPlan.SideEffects.WritesRefs || behindPlan.SideEffects.Pushes || behindPlan.SideEffects.UpdatesSnapshots || behindPlan.SideEffects.InvokesCommand {
		t.Fatalf("unexpected behind side effects: %+v", behindPlan.SideEffects)
	}

	// Verify pointer differences: sub/mid is existing, sub/mid/leaf is predicted new.
	if behindPlan.PointerDifferences == nil {
		t.Fatal("expected pointerDifferences on behind plan")
	}
	if len(behindPlan.PointerDifferences.Existing) != 1 || behindPlan.PointerDifferences.Existing[0] != "sub/mid" {
		t.Fatalf("expected existing pointer diff [sub/mid], got %+v", behindPlan.PointerDifferences.Existing)
	}
	if len(behindPlan.PointerDifferences.Predicted) != 1 || behindPlan.PointerDifferences.Predicted[0] != "sub/mid/leaf" {
		t.Fatalf("expected predicted pointer diff [sub/mid/leaf], got %+v", behindPlan.PointerDifferences.Predicted)
	}

	// Verify skipped paths appear in both plans.
	var skipCount int
	for _, sk := range behindPlan.Skipped {
		if sk.Reason == "update=none" {
			skipCount++
		}
	}
	if skipCount != 2 {
		t.Fatalf("expected 2 update=none skipped entries in behind plan, got %+v", behindPlan.Skipped)
	}

	// Text output must also clearly show targets, children-first, blocked root, CLI, and predicted snapshot diff.
	textZh := run(t, root, "plan", "--lang", "zh-CN")
	for _, want := range []string{
		"仅依据本地跟踪记录",
		"agent-repos sync --behind",
		"先子后父",
		"1.sub/mid/leaf(fast-forward) -> 2.sub/mid(fast-forward)",
		"预计新增快照差异",
		"[sync]",
		"受阻",
		"本地有改动",
	} {
		if !strings.Contains(textZh, want) {
			t.Fatalf("missing %q in plan text output:\n%s", want, textZh)
		}
	}

	// Strictly read-only: no fetch, no ref move, no staging.
	if mustGit(t, mid, "rev-parse", "HEAD") != midHeadBefore ||
		mustGit(t, leaf, "rev-parse", "HEAD") != leafHeadBefore ||
		mustGit(t, leaf, "rev-parse", "origin/main") != leafOriginBefore ||
		mustGit(t, root, "diff", "--cached") != rootCachedBefore {
		t.Fatal("plan modified workspace.Repository state or fetched remote")
	}
}

func TestPlanCLIMappingWithScopeAndUnsupportedAction(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	app := seed(t, d, "app")
	write(t, root, "agent-repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  app: {url: %q, branch: main}\n", app))
	run(t, root, "init")
	stage(t, root, "data", "staged")

	// Scoped exact plan carries --exact and selector in generated CLI command.
	raw := run(t, root, "plan", "--exact", ".", "--json")
	var doc workspace.PlanDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Scope.Exact || doc.Scope.WholeWorkspace || len(doc.Scope.Selectors) != 1 || doc.Scope.Selectors[0] != "." {
		t.Fatalf("unexpected plan scope: %+v", doc.Scope)
	}
	foundCommit := false
	for _, p := range doc.Plans {
		if p.Action == "commit" {
			foundCommit = true
			if !p.CLISupported || strings.Join(p.CLI, " ") != "agent-repos commit -m <message> --exact ." {
				t.Fatalf("unexpected scoped commit CLI: %+v", p.CLI)
			}
		}
	}
	if !foundCommit {
		t.Fatalf("missing commit plan in %+v", doc.Plans)
	}

	// Menu-only action without a direct CLI equivalent is explicitly flagged.
	w := &workspace.Workspace{Repos: []workspace.Repository{{Path: ".", Conflicts: 1, ConflictFiles: []string{"data"}}}}
	resolvePlan := workspace.BuildActionPlan("resolve", w, workspace.PlanScope{WholeWorkspace: true}, false)
	if resolvePlan.CLISupported || resolvePlan.CLIGap == "" || !resolvePlan.SideEffects.InvokesCommand {
		t.Fatalf("expected resolve to flag no direct CLI equivalent: %+v", resolvePlan)
	}
}

func TestWriteCommandsDryRun(t *testing.T) {
	t.Parallel()
	d := setup(t)
	rootSrc := seed(t, d, "root-src")
	libSrc := seed(t, d, "lib-src")
	rootRemote := filepath.Join(d, "root-remote.git")
	mustGit(t, d, "clone", "--bare", rootSrc, rootRemote)

	root := filepath.Join(d, "ws")
	mustGit(t, d, "clone", rootRemote, root)
	mustGit(t, root, "submodule", "add", "-b", "main", libSrc, "lib")
	mustGit(t, root, "commit", "-qm", "add lib")
	mustGit(t, root, "push")

	lib := filepath.Join(root, "lib")
	mustGit(t, lib, "switch", "main")
	advance(t, libSrc, "upstream-lib")
	mustGit(t, lib, "fetch", "origin")
	stage(t, root, "data", "staged-root")

	rootHeadBefore := mustGit(t, root, "rev-parse", "HEAD")
	libHeadBefore := mustGit(t, lib, "rev-parse", "HEAD")

	// 1. Default sync --dry-run previews best-effort sync (non-overlapping dirty root is still eligible for fetch preflight).
	var dryBest workspace.ExecutionReport
	if err := json.Unmarshal([]byte(run(t, root, "sync", "--dry-run", "--json")), &dryBest); err != nil {
		t.Fatal(err)
	}
	if !dryBest.DryRun || !dryBest.Success || dryBest.Summary == nil || dryBest.Summary.Planned != 2 || dryBest.Summary.Blocked != 0 {
		t.Fatalf("unexpected default sync --dry-run: %+v", dryBest)
	}

	// 1b. Strict sync --strict --dry-run reports blocked root (available=false) without modifying anything.
	var drySync workspace.DryRunDocument
	if err := json.Unmarshal([]byte(run(t, root, "sync", "--strict", "--dry-run", "--json")), &drySync); err != nil {
		t.Fatal(err)
	}
	if !drySync.DryRun || drySync.Plan.Action != "sync" || drySync.Plan.Available || len(drySync.Plan.Blocked) != 1 || drySync.Plan.Blocked[0].Path != "." {
		t.Fatalf("unexpected sync --strict --dry-run: %+v", drySync)
	}

	// 2. sync --behind --strict --dry-run reports lib as target (available=true).
	var dryBehind workspace.DryRunDocument
	if err := json.Unmarshal([]byte(run(t, root, "sync", "--behind", "--strict", "--dry-run", "--json")), &dryBehind); err != nil {
		t.Fatal(err)
	}
	if !dryBehind.Plan.Available || len(dryBehind.Plan.Targets) != 1 || dryBehind.Plan.Targets[0].Path != "lib" {
		t.Fatalf("unexpected sync --behind --strict --dry-run: %+v", dryBehind)
	}

	// 3. commit --sync-first --push --dry-run previews without requiring -m or pushing.
	var dryCommit workspace.DryRunDocument
	if err := json.Unmarshal([]byte(run(t, root, "commit", "--sync-first", "--push", "--dry-run", "--json")), &dryCommit); err != nil {
		t.Fatal(err)
	}
	if !dryCommit.Plan.Available || dryCommit.Plan.Action != "sync-commit-push" || !dryCommit.Plan.SideEffects.Pushes || dryCommit.StateFingerprint == "" {
		t.Fatalf("unexpected commit --dry-run: %+v", dryCommit)
	}

	// 4. Text mode dry-run works cleanly.
	if text := run(t, root, "push", "--dry-run", "--lang", "zh-CN"); !strings.Contains(text, "预演") {
		t.Fatalf("unexpected push --dry-run text: %s", text)
	}

	// Strictly read-only: neither HEAD nor staged index changed.
	if mustGit(t, root, "rev-parse", "HEAD") != rootHeadBefore || mustGit(t, lib, "rev-parse", "HEAD") != libHeadBefore {
		t.Fatal("dry-run modified workspace.Repository HEAD")
	}
}
