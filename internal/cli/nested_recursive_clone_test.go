package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestNestedCloneRecursiveDefaultAndFlags(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	careerRemote := seed(t, remotes, "career")
	journalRemote := seed(t, remotes, "journal")
	archiveChildRemote := seed(t, remotes, "archive-child")
	submodRemote := seed(t, remotes, "submod-lib")
	hubRemote := seed(t, remotes, "eternity-kingdom")

	write(t, hubRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
lazy:
  - "old/*"
repos:
  career:
    url: %q
  journal:
    url: %q
  old/item:
    url: %q
`, careerRemote, journalRemote, archiveChildRemote))
	mustGit(t, hubRemote, "submodule", "add", "-b", "main", submodRemote, "vendor/lib")
	mustGit(t, hubRemote, "add", "agent-repos.yaml", ".gitmodules")
	mustGit(t, hubRemote, "commit", "-qm", "hub nested manifest and submodule")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  hubs/ek:
    url: %q
`, hubRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "root manifest")

	// 1. Default zero-config `clone hubs/ek` clones only the hub itself, not nested children or submodules,
	//    and prints an actionable skip hint.
	out := run(t, root, "clone", "hubs/ek")
	hubDir := filepath.Join(root, "hubs", "ek")
	if !gitx.Exists(filepath.Join(hubDir, ".git")) {
		t.Fatal("expected hubs/ek to be cloned")
	}
	if gitx.Exists(filepath.Join(hubDir, "career", ".git")) || gitx.Exists(filepath.Join(hubDir, "vendor", "lib", ".git")) {
		t.Fatal("default clone without --recursive must not clone nested children or submodules")
	}
	if !strings.Contains(out, "agent-repos get --recursive hubs/ek") {
		t.Fatalf("expected skip hint with follow-up command, got:\n%s", out)
	}

	// JSON output carries structured skippedNested metadata on the parent node.
	jsonOut := run(t, root, "get", "hubs/ek", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(jsonOut), &repos); err != nil {
		t.Fatalf("unmarshal get --json: %v\n%s", err, jsonOut)
	}
	foundSkipped := false
	for _, r := range repos {
		if r.Path == "hubs/ek" && r.SkippedNested != nil && r.SkippedNested.NestedRepos == 2 && r.SkippedNested.Submodules == 1 && r.SkippedNested.Reason == "default" {
			foundSkipped = true
		}
	}
	if !foundSkipped {
		t.Fatalf("expected hubs/ek skippedNested {nestedRepos:2, submodules:1, reason:default}, got: %+v", repos)
	}

	// 2. Idempotent fill on already-cloned parent with -r and !exclude skips excluded child and lazy child.
	run(t, root, "clone", "-r", "hubs/ek", "!hubs/ek/journal")
	if !gitx.Exists(filepath.Join(hubDir, "career", ".git")) {
		t.Fatal("expected career to be cloned with -r")
	}
	if !gitx.Exists(filepath.Join(hubDir, "vendor", "lib", ".git")) {
		t.Fatal("expected vendor/lib submodule to be initialized with -r")
	}
	if gitx.Exists(filepath.Join(hubDir, "journal", ".git")) {
		t.Fatal("expected !hubs/ek/journal exclusion to prevent cloning journal")
	}
	if gitx.Exists(filepath.Join(hubDir, "old", "item", ".git")) {
		t.Fatal("expected nested lazy child old/item to stay uncloned without --include-lazy")
	}

	// 3. Re-running with --recursive --include-lazy fills remaining journal + lazy child.
	run(t, root, "get", "--recursive", "--include-lazy", "hubs/ek")
	if !gitx.Exists(filepath.Join(hubDir, "journal", ".git")) || !gitx.Exists(filepath.Join(hubDir, "old", "item", ".git")) {
		t.Fatal("expected journal and lazy old/item to be cloned with --recursive --include-lazy")
	}

	// 4. --recursive and --no-recursive are mutually exclusive.
	if _, err := runWithErr(root, "clone", "--recursive", "--no-recursive", "hubs/ek"); err == nil {
		t.Fatal("expected error when combining --recursive and --no-recursive")
	}
}

func TestNestedCloneURLAddAndConfigPolicies(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	remotes := filepath.Join(base, "remotes")
	giteaRemotes := filepath.Join(remotes, "gitea")
	githubRemotes := filepath.Join(remotes, "github")
	if err := os.MkdirAll(giteaRemotes, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(githubRemotes, 0o750); err != nil {
		t.Fatal(err)
	}

	grandChild := seed(t, githubRemotes, "grandchild.git")
	ghChild := seed(t, githubRemotes, "gh-child.git")
	mustGit(t, ghChild, "submodule", "add", "-b", "main", grandChild, "deep/sub")
	mustGit(t, ghChild, "commit", "-qm", "add deep submodule")

	_ = seed(t, giteaRemotes, "gitea-leaf.git")
	giteaParent := seed(t, giteaRemotes, "gitea-parent.git")
	write(t, giteaParent, "agent-repos.yaml", fmt.Sprintf(`version: 1
remotes:
  gitea: %q
  github: %q
repos:
  leaf:
    remote: gitea
    repo: gitea-leaf
  ext:
    remote: github
    repo: gh-child
`, giteaRemotes, githubRemotes))
	write(t, giteaParent, ".gitignore", "/leaf/\n/ext/\n")
	mustGit(t, giteaParent, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, giteaParent, "commit", "-qm", "gitea parent manifest")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
remotes:
  gitea: %q
  github: %q
repos:
  hubs/gitea-parent:
    remote: gitea
    repo: gitea-parent
`, giteaRemotes, githubRemotes))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "root manifest")

	// 1. `clone <url>` defaults to non-recursive and reports skippedNested in JSON.
	rawClone := run(t, root, "clone", ghChild, "--path", "reference/gh-one", "--json")
	var cloneRep ops.CloneReport
	if err := json.Unmarshal([]byte(rawClone), &cloneRep); err != nil {
		t.Fatalf("unmarshal clone report: %v\n%s", err, rawClone)
	}
	if len(cloneRep.SkippedNested) != 1 || cloneRep.SkippedNested[0].Submodules != 1 || cloneRep.SkippedNested[0].Reason != "default" {
		t.Fatalf("expected clone <url> skippedNested submodule, got: %+v", cloneRep.SkippedNested)
	}
	if gitx.Exists(filepath.Join(root, "reference", "gh-one", "deep", "sub", ".git")) {
		t.Fatal("default clone <url> must not initialize submodule")
	}

	// 2. `clone <url> --recursive` initializes submodule inside cloned URL repo.
	run(t, root, "clone", ghChild, "--path", "reference/gh-two", "--recursive")
	if !gitx.Exists(filepath.Join(root, "reference", "gh-two", "deep", "sub", ".git")) {
		t.Fatal("expected clone <url> --recursive to initialize submodule")
	}

	// 3. `add <url>` defaults to non-recursive and reports skippedNested; --recursive populates it.
	rawAdd := run(t, root, "add", ghChild, "apps/added-one", "--json")
	var addRep ops.AddRepoReport
	if err := json.Unmarshal([]byte(rawAdd), &addRep); err != nil {
		t.Fatalf("unmarshal add report: %v\n%s", err, rawAdd)
	}
	if len(addRep.SkippedNested) != 1 || addRep.SkippedNested[0].Submodules != 1 {
		t.Fatalf("expected add skippedNested submodule, got: %+v", addRep.SkippedNested)
	}
	if gitx.Exists(filepath.Join(root, "apps", "added-one", "deep", "sub", ".git")) {
		t.Fatal("default add must not initialize submodule")
	}
	run(t, root, "add", ghChild, "apps/added-two", "--recursive")
	if !gitx.Exists(filepath.Join(root, "apps", "added-two", "deep", "sub", ".git")) {
		t.Fatal("expected add --recursive to initialize submodule")
	}

	// 4. Global config `clone.recursive: true` + `clone.recursiveByPlatform.github: false`:
	//    gitea parent recurses into its direct children (including `ext` from github),
	//    but stops when entering `ext` so `ext/deep/sub` is NOT initialized.
	globalCfg := os.Getenv("AGENT_REPOS_CONFIG")
	write(t, filepath.Dir(globalCfg), filepath.Base(globalCfg), `clone:
  recursive: true
  recursiveByPlatform:
    github: false
`)
	// Verify `config get` / `explain` works for clone.recursive.
	if got := strings.TrimSpace(run(t, root, "config", "get", "clone.recursive")); got != "true" {
		t.Fatalf("config get clone.recursive = %q, want true", got)
	}
	if got := run(t, root, "config", "explain", "clone.recursive"); !strings.Contains(got, "global") {
		t.Fatalf("expected config explain to mention global layer, got:\n%s", got)
	}

	out := run(t, root, "clone", "hubs/gitea-parent")
	parentDir := filepath.Join(root, "hubs", "gitea-parent")
	if !gitx.Exists(filepath.Join(parentDir, "leaf", ".git")) {
		t.Fatal("expected gitea-parent to recurse and clone leaf")
	}
	if !gitx.Exists(filepath.Join(parentDir, "ext", ".git")) {
		t.Fatal("expected gitea-parent to clone direct child ext")
	}
	if gitx.Exists(filepath.Join(parentDir, "ext", "deep", "sub", ".git")) {
		t.Fatal("expected github child ext NOT to recurse into deep/sub due to recursiveByPlatform.github=false")
	}
	if !strings.Contains(out, "global.platform:github") {
		t.Fatalf("expected skip hint to report policy reason global.platform:github, got:\n%s", out)
	}

	// 5. `--no-recursive` overrides global `clone.recursive: true`.
	run(t, root, "clone", ghChild, "--path", "reference/gh-no-rec", "--no-recursive")
	if gitx.Exists(filepath.Join(root, "reference", "gh-no-rec", "deep", "sub", ".git")) {
		t.Fatal("expected --no-recursive to prevent recursion")
	}

	// 6. Workspace-local `clone.recursiveByPath` overrides global platform policy.
	write(t, root, config.LocalName, `clone:
  recursiveByPath:
    "hubs/gitea-parent/ext": true
`)
	run(t, root, "get", "hubs/gitea-parent/ext")
	if !gitx.Exists(filepath.Join(parentDir, "ext", "deep", "sub", ".git")) {
		t.Fatal("expected local recursiveByPath override to recurse into hubs/gitea-parent/ext")
	}

	// 7. `sync --init --no-recursive` respects CLI override even when global clone.recursive=true,
	//    and `sync --init --recursive` populates nested children.
	syncRemote := seed(t, base, "sync-ws-remote")
	write(t, syncRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
remotes:
  gitea: %q
repos:
  hubs/gitea-parent:
    remote: gitea
    repo: gitea-parent
`, giteaRemotes))
	write(t, syncRemote, ".gitignore", "/hubs/gitea-parent/\n")
	mustGit(t, syncRemote, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, syncRemote, "commit", "-qm", "sync root manifest")

	syncRoot := filepath.Join(base, "sync-ws")
	mustGit(t, base, "clone", syncRemote, syncRoot)
	syncParentDir := filepath.Join(syncRoot, "hubs", "gitea-parent")

	syncOut := run(t, syncRoot, "sync", "--init", "--no-recursive")
	if !gitx.Exists(filepath.Join(syncParentDir, ".git")) {
		t.Fatal("expected sync --init --no-recursive to clone top-level hubs/gitea-parent")
	}
	if gitx.Exists(filepath.Join(syncParentDir, "leaf", ".git")) {
		t.Fatal("expected sync --init --no-recursive NOT to clone nested leaf")
	}
	if !strings.Contains(syncOut, "flag:--no-recursive") {
		t.Fatalf("expected sync --init --no-recursive to report skipped nested reason, got:\n%s", syncOut)
	}
	run(t, syncRoot, "sync", "--init", "--recursive")
	if !gitx.Exists(filepath.Join(syncParentDir, "leaf", ".git")) {
		t.Fatal("expected sync --init --recursive to clone nested leaf")
	}
	if !gitx.Exists(filepath.Join(syncParentDir, "ext", "deep", "sub", ".git")) {
		t.Fatal("expected sync --init --recursive to override global github:false and initialize deep/sub")
	}
}

func TestCrossLevelGroupAndDeepPathBootstrapAncestors(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	careerRemote := seed(t, base, "career")
	journalRemote := seed(t, base, "journal")
	extraRemote := seed(t, base, "extra")
	hubRemote := seed(t, base, "hub")

	write(t, hubRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  career: {url: %q}
  journal: {url: %q}
  extra: {url: %q}
`, careerRemote, journalRemote, extraRemote))
	mustGit(t, hubRemote, "add", "agent-repos.yaml")
	mustGit(t, hubRemote, "commit", "-qm", "hub manifest")

	// Also build a 2-level nested chain: tier1 -> tier2 -> leaf + sibling.
	leafRemote := seed(t, base, "deep-leaf")
	siblingRemote := seed(t, base, "deep-sibling")
	tier2Remote := seed(t, base, "tier2")
	write(t, tier2Remote, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  leaf: {url: %q}
  sibling: {url: %q}
`, leafRemote, siblingRemote))
	mustGit(t, tier2Remote, "add", "agent-repos.yaml")
	mustGit(t, tier2Remote, "commit", "-qm", "tier2 manifest")

	tier1Remote := seed(t, base, "tier1")
	tier1SibRemote := seed(t, base, "tier1-sib")
	write(t, tier1Remote, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  tier2: {url: %q}
  other: {url: %q}
`, tier2Remote, tier1SibRemote))
	mustGit(t, tier1Remote, "add", "agent-repos.yaml")
	mustGit(t, tier1Remote, "commit", "-qm", "tier1 manifest")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  hubs/ek: {url: %q}
  chain/t1: {url: %q}
groups:
  vaults:
    - hubs/ek/career
    - hubs/ek/journal
`, hubRemote, tier1Remote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "root manifest")

	// 1. Clone a single deep path when ancestor hubs/ek is not yet cloned.
	run(t, root, "clone", "hubs/ek/career")
	if !gitx.Exists(filepath.Join(root, "hubs", "ek", ".git")) {
		t.Fatal("expected ancestor hubs/ek to be bootstrapped")
	}
	if !gitx.Exists(filepath.Join(root, "hubs", "ek", "career", ".git")) {
		t.Fatal("expected target hubs/ek/career to be cloned")
	}
	if gitx.Exists(filepath.Join(root, "hubs", "ek", "journal", ".git")) || gitx.Exists(filepath.Join(root, "hubs", "ek", "extra", ".git")) {
		t.Fatal("bootstrapping ancestor must NOT clone unselected sibling repositories")
	}

	// 2. Remove hubs/ek and clone via cross-level @vaults group: only career & journal should be cloned (not extra).
	if err := os.RemoveAll(filepath.Join(root, "hubs", "ek")); err != nil {
		t.Fatal(err)
	}
	run(t, root, "clone", "@vaults")
	if !gitx.Exists(filepath.Join(root, "hubs", "ek", "career", ".git")) || !gitx.Exists(filepath.Join(root, "hubs", "ek", "journal", ".git")) {
		t.Fatal("expected @vaults to bootstrap hubs/ek and clone career and journal")
	}
	if gitx.Exists(filepath.Join(root, "hubs", "ek", "extra", ".git")) {
		t.Fatal("expected @vaults NOT to clone unselected sibling extra")
	}

	// 3. Multi-level uncloned ancestor chain: chain/t1/tier2/leaf bootstraps t1 and tier2 only.
	run(t, root, "clone", "chain/t1/tier2/leaf")
	if !gitx.Exists(filepath.Join(root, "chain", "t1", "tier2", "leaf", ".git")) {
		t.Fatal("expected multi-level deep target chain/t1/tier2/leaf to be cloned")
	}
	if gitx.Exists(filepath.Join(root, "chain", "t1", "other", ".git")) || gitx.Exists(filepath.Join(root, "chain", "t1", "tier2", "sibling", ".git")) {
		t.Fatal("multi-level ancestor bootstrap must not clone unselected siblings")
	}
}

func TestSyncLockedRestoresSubmodulesInsideManifestClone(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	libRemote := seed(t, base, "lib")
	pinnedSHA := mustGit(t, libRemote, "rev-parse", "HEAD")

	appRemote := seed(t, base, "app")
	mustGit(t, appRemote, "submodule", "add", "-b", "main", libRemote, "vendor/lib")
	mustGit(t, appRemote, "commit", "-qm", "pin vendor/lib")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/app: {url: %q}
`, appRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "root manifest")

	run(t, root, "init", "--recursive")

	// Advance libRemote and move the submodule inside manifest clone apps/app ahead of the pinned SHA.
	newerSHA := advance(t, libRemote, "newer-lib")
	subDir := filepath.Join(root, "apps", "app", "vendor", "lib")
	mustGit(t, subDir, "switch", "main")
	mustGit(t, subDir, "pull", "--ff-only", "origin", "main")
	if got := mustGit(t, subDir, "rev-parse", "HEAD"); got != newerSHA {
		t.Fatalf("expected submodule at newer SHA %s, got %s", newerSHA, got)
	}

	// Dirty worktree inside submodule must block sync --locked.
	write(t, subDir, "dirty.txt", "unsaved")
	if _, err := runWithErr(root, "sync", "--locked"); err == nil || !strings.Contains(err.Error(), "refusing to replace local changes") {
		t.Fatalf("expected dirty submodule to block sync --locked, got err=%v", err)
	}
	if err := os.Remove(filepath.Join(subDir, "dirty.txt")); err != nil {
		t.Fatal(err)
	}

	// Clean worktree: `sync --locked` must descend through manifest clone apps/app and restore pin.
	run(t, root, "sync", "--locked")
	if got := mustGit(t, subDir, "rev-parse", "HEAD"); got != pinnedSHA {
		t.Fatalf("expected sync --locked to restore pin %s inside manifest clone, got %s", pinnedSHA, got)
	}
}

func TestNestedManifestScanAndSyncExplicitScoping(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	slowRemote := seed(t, base, "slow")
	activeRemote := seed(t, base, "active")
	normalRemote := seed(t, base, "normal")
	rootRefRemote := seed(t, base, "root-ref")

	hubRemote := seed(t, base, "hub")
	write(t, hubRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
scanExplicit:
  - "refs/**"
syncExplicit:
  - "refs/**"
repos:
  refs/slow: {url: %q}
  refs/active:
    url: %q
    scan: default
    sync: default
  normal: {url: %q}
`, slowRemote, activeRemote, normalRemote))
	mustGit(t, hubRemote, "add", "agent-repos.yaml")
	mustGit(t, hubRemote, "commit", "-qm", "nested policies")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  hubs/ek: {url: %q}
  refs/root-ref: {url: %q}
`, hubRemote, rootRefRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "root manifest")

	run(t, root, "init", "--recursive")

	// Verify policy scoping via status --json --all.
	raw := run(t, root, "status", "--all", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(raw), &repos); err != nil {
		t.Fatalf("unmarshal status --all --json: %v\n%s", err, raw)
	}
	byPath := map[string]workspace.Repository{}
	for _, r := range repos {
		byPath[r.Path] = r
	}

	if byPath["hubs/ek/refs/slow"].ScanPolicy != "explicit" || byPath["hubs/ek/refs/slow"].SyncPolicy != "explicit" {
		t.Fatalf("expected hubs/ek/refs/slow to inherit nested scanExplicit & syncExplicit, got %+v", byPath["hubs/ek/refs/slow"])
	}
	if byPath["hubs/ek/refs/active"].ScanPolicy != "" || byPath["hubs/ek/refs/active"].SyncPolicy != "" {
		t.Fatalf("expected hubs/ek/refs/active scan/sync:default opt-out, got %+v", byPath["hubs/ek/refs/active"])
	}
	if byPath["hubs/ek/normal"].ScanPolicy != "" || byPath["hubs/ek/normal"].SyncPolicy != "" {
		t.Fatalf("expected hubs/ek/normal not to match refs/**, got %+v", byPath["hubs/ek/normal"])
	}
	if byPath["refs/root-ref"].ScanPolicy != "" || byPath["refs/root-ref"].SyncPolicy != "" {
		t.Fatalf("nested hub policies must NOT leak to root sibling refs/root-ref, got %+v", byPath["refs/root-ref"])
	}

	// Verify unscoped sync updates root-ref, normal, and active, while skipping nested syncExplicit refs/slow.
	slowBefore := mustGit(t, filepath.Join(root, "hubs", "ek", "refs", "slow"), "rev-parse", "HEAD")
	slowNext := advance(t, slowRemote, "slow-next")
	activeNext := advance(t, activeRemote, "active-next")
	rootRefNext := advance(t, rootRefRemote, "root-ref-next")

	run(t, root, "sync")
	if got := mustGit(t, filepath.Join(root, "hubs", "ek", "refs", "slow"), "rev-parse", "HEAD"); got != slowBefore {
		t.Fatalf("expected unscoped sync to skip nested syncExplicit hubs/ek/refs/slow (want %s, got %s)", slowBefore, got)
	}
	if got := mustGit(t, filepath.Join(root, "hubs", "ek", "refs", "active"), "rev-parse", "HEAD"); got != activeNext {
		t.Fatalf("expected hubs/ek/refs/active to sync to %s, got %s", activeNext, got)
	}
	if got := mustGit(t, filepath.Join(root, "refs", "root-ref"), "rev-parse", "HEAD"); got != rootRefNext {
		t.Fatalf("expected refs/root-ref to sync to %s, got %s", rootRefNext, got)
	}

	// Explicit selector syncs hubs/ek/refs/slow on demand.
	run(t, root, "sync", "hubs/ek/refs/slow")
	if got := mustGit(t, filepath.Join(root, "hubs", "ek", "refs", "slow"), "rev-parse", "HEAD"); got != slowNext {
		t.Fatalf("expected explicit sync hubs/ek/refs/slow to update to %s, got %s", slowNext, got)
	}
}

func TestRootManifestSharedClonePolicyTemplatesAndNoChildEscalation(t *testing.T) {
	base := setup(t)
	t.Setenv(config.EnvCloneRecursive, "")

	remotes := filepath.Join(base, "remotes")
	giteaRemotes := filepath.Join(remotes, "gitea")
	githubRemotes := filepath.Join(remotes, "github")
	if err := os.MkdirAll(giteaRemotes, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(githubRemotes, 0o750); err != nil {
		t.Fatal(err)
	}

	leafRemote := seed(t, giteaRemotes, "leaf.git")
	// Child manifest attempts to set clone.recursive: true on its own.
	childWithClone := seed(t, giteaRemotes, "child-hub.git")
	write(t, childWithClone, "agent-repos.yaml", fmt.Sprintf(`version: 1
clone:
  recursive: true
repos:
  leaf:
    url: %q
`, leafRemote))
	mustGit(t, childWithClone, "add", "agent-repos.yaml")
	mustGit(t, childWithClone, "commit", "-qm", "child manifest with clone.recursive=true")

	// 1. Security guardrail: root has no clone policy (built-in default false);
	//    child manifest's `clone.recursive: true` MUST NOT escalate recursion.
	strictRoot := seed(t, base, "strict-ws")
	write(t, strictRoot, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  hubs/child:
    url: %q
`, childWithClone))
	mustGit(t, strictRoot, "add", "agent-repos.yaml")
	mustGit(t, strictRoot, "commit", "-qm", "strict root")

	run(t, strictRoot, "clone", "hubs/child")
	if gitx.Exists(filepath.Join(strictRoot, "hubs", "child", "leaf", ".git")) {
		t.Fatal("child manifest clone.recursive=true must NOT escalate outer non-recursive default")
	}

	// 2. Root workspace agent-repos.yaml shared `clone:` policy applies to gitea hub
	//    while blocking github and reference/**.
	ghSubRemote := seed(t, githubRemotes, "gh-sub.git")
	ghRepoRemote := seed(t, githubRemotes, "gh-repo.git")
	mustGit(t, ghRepoRemote, "submodule", "add", "-b", "main", ghSubRemote, "sub")
	mustGit(t, ghRepoRemote, "commit", "-qm", "add github submodule")

	sharedRoot := seed(t, base, "shared-ws")
	write(t, sharedRoot, "agent-repos.yaml", fmt.Sprintf(`version: 1
remotes:
  gitea: %q
  github: %q
clone:
  recursive: true
  recursiveByPlatform:
    github: false
  recursiveByPath:
    "reference/**": false
repos:
  hubs/child:
    remote: gitea
    repo: child-hub
  forks/gh-repo:
    remote: github
    repo: gh-repo
  reference/gitea/child:
    remote: gitea
    repo: child-hub
`, giteaRemotes, githubRemotes))
	mustGit(t, sharedRoot, "add", "agent-repos.yaml")
	mustGit(t, sharedRoot, "commit", "-qm", "shared clone policy")

	if got := run(t, sharedRoot, "config", "explain", "clone.recursive"); !strings.Contains(got, "project") || !strings.Contains(got, "true") {
		t.Fatalf("expected config explain clone.recursive to show project=true, got:\n%s", got)
	}

	run(t, sharedRoot, "clone", "hubs/child")
	if !gitx.Exists(filepath.Join(sharedRoot, "hubs", "child", "leaf", ".git")) {
		t.Fatal("expected root shared clone.recursive=true to clone hubs/child/leaf")
	}

	run(t, sharedRoot, "clone", "forks/gh-repo")
	if gitx.Exists(filepath.Join(sharedRoot, "forks", "gh-repo", "sub", ".git")) {
		t.Fatal("expected root shared recursiveByPlatform.github=false to block forks/gh-repo/sub")
	}

	run(t, sharedRoot, "clone", "reference/gitea/child")
	if gitx.Exists(filepath.Join(sharedRoot, "reference", "gitea", "child", "leaf", ".git")) {
		t.Fatal("expected root shared recursiveByPath reference/**=false to block reference/gitea/child/leaf")
	}

	// 3. Verify init templates (workspace, monorepo-hub, hybrid-submodules) ship valid clone policy defaults.
	for _, tmpl := range []string{"workspace", "monorepo-hub", "hybrid-submodules"} {
		dir := filepath.Join(base, "tmpl-"+tmpl)
		run(t, dir, "init", "--git-init", "--template", tmpl)
		pol, err := config.LoadCloneRecursivePolicy(dir)
		if err != nil {
			t.Fatalf("template %q failed LoadCloneRecursivePolicy: %v", tmpl, err)
		}
		if enabled, _ := pol.Resolve(config.CloneRecursiveTarget{Path: "hubs/demo", Remote: "gitea", URL: "ssh://git@git.internal:32222/u/demo.git"}); !enabled {
			t.Fatalf("template %q: expected gitea repo to default recursive=true", tmpl)
		}
		if enabled, _ := pol.Resolve(config.CloneRecursiveTarget{Path: "forks/demo", URL: "https://github.com/u/demo.git"}); enabled {
			t.Fatalf("template %q: expected github repo to default recursive=false", tmpl)
		}
	}
}
