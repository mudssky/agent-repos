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
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestInitTemplatesAndGitInit(t *testing.T) {
	t.Parallel()
	d := setup(t)

	// 1. --git-init + --template workspace creates Git repo and structured manifest.
	ws := filepath.Join(d, "new-ws")
	run(t, ws, "init", "--git-init", "--template", "workspace")
	if !gitx.Exists(filepath.Join(ws, ".git")) {
		t.Fatal("expected --git-init to initialize .git")
	}
	data, err := os.ReadFile(filepath.Join(ws, "agent-repos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"version: 1",
		"remotes:",
		"lazy:",
		"scanExplicit:",
		"syncExplicit:",
		"archive/**",
		"reference/**",
		"discover:",
		"reference/*/*/*",
		"forks/*",
		"linkTemplates:",
		"kind: dir",
		"sync-active:",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("workspace template missing %q:\n%s", want, text)
		}
	}
	// Verify generated manifest parses cleanly.
	if _, err := manifest.Load(ws); err != nil {
		t.Fatalf("generated workspace template failed to load: %v", err)
	}
	// Verify minimal companion AGENTS.md is generated for workspace template.
	agentsData, err := os.ReadFile(filepath.Join(ws, "AGENTS.md"))
	if err != nil {
		t.Fatalf("expected companion AGENTS.md for workspace template: %v", err)
	}
	if !strings.Contains(string(agentsData), "agent-repos context") {
		t.Fatalf("companion AGENTS.md missing agent-repos context guidance:\n%s", string(agentsData))
	}

	// Existing AGENTS.md must never be overwritten when scaffolding a workspace.
	keepDir := filepath.Join(d, "keep-agents")
	if err := os.MkdirAll(keepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keepDir, "AGENTS.md"), []byte("# Custom Guide\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, keepDir, "init", "--git-init", "--template", "workspace")
	if got, err := os.ReadFile(filepath.Join(keepDir, "AGENTS.md")); err != nil || string(got) != "# Custom Guide\n" {
		t.Fatalf("existing AGENTS.md was overwritten: %q (err=%v)", string(got), err)
	}

	// Refuses to overwrite existing agent-repos.yaml when --template is explicitly passed.
	if _, err := runWithErr(ws, "init", "--template", "minimal"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected error overwriting existing agent-repos.yaml with --template, got %v", err)
	}

	// 2. Verify remaining templates (hybrid-submodules, monorepo-hub, minimal) all parse cleanly.
	for _, tmpl := range []string{"minimal", "hybrid-submodules", "monorepo-hub"} {
		dir := filepath.Join(d, "tmpl-"+tmpl)
		run(t, dir, "init", "--git-init", "--template", tmpl)
		if _, err := manifest.Load(dir); err != nil {
			t.Fatalf("template %s failed to load: %v", tmpl, err)
		}
		agentsExists := gitx.Exists(filepath.Join(dir, "AGENTS.md"))
		if tmpl == "minimal" && agentsExists {
			t.Fatalf("minimal template should not scaffold AGENTS.md")
		}
		if tmpl != "minimal" && !agentsExists {
			t.Fatalf("template %s should scaffold companion AGENTS.md", tmpl)
		}
	}

	// 3. Unknown template returns an error.
	if _, err := runWithErr(filepath.Join(d, "bad-tmpl"), "init", "--git-init", "--template", "does-not-exist"); err == nil {
		t.Fatal("expected unknown template to fail")
	}
}

func TestAdoptAndDoctorUnmanaged(t *testing.T) {
	t.Parallel()
	d := setup(t)
	wsRemote := seed(t, d, "workspace-remote.git")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", "-q", wsRemote, root)

	// Prepare two upstream directories to trigger remote prefix clustering.
	giteaDir := filepath.Join(d, "gitea-org")
	githubDir := filepath.Join(d, "github-org")
	if err := os.MkdirAll(giteaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(githubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	app1Src := seed(t, giteaDir, "app1.git")
	app2Src := seed(t, giteaDir, "backend.git")
	toolSrc := seed(t, githubDir, "cli.git")
	nestedSrc := seed(t, giteaDir, "nested-child.git")

	// Clone unmanaged repos into subdirectories (including one with a nested child repo).
	mustGit(t, root, "clone", "-q", app1Src, filepath.Join(root, "apps", "app1"))
	mustGit(t, root, "clone", "-q", app2Src, filepath.Join(root, "apps", "api"))
	mustGit(t, root, "clone", "-q", toolSrc, filepath.Join(root, "tools", "cli"))
	// Nested child inside apps/app1 must NOT be adopted by root (direct parent ownership).
	mustGit(t, root, "clone", "-q", nestedSrc, filepath.Join(root, "apps", "app1", "sub"))
	// Repo without origin should be skipped gracefully.
	seed(t, root, "scratch-no-origin")

	// Doctor warns about unmanaged local Git repos before adopt.
	var docBefore ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &docBefore); err != nil {
		t.Fatal(err)
	}
	unmanagedCount := 0
	for _, c := range docBefore.Checks {
		if c.Category == "unmanaged" && c.Status == "warn" {
			unmanagedCount++
			if c.Path == "apps/app1/sub" {
				t.Fatalf("doctor should not penetrate nested child repo: %+v", c)
			}
		}
	}
	if unmanagedCount != 4 {
		t.Fatalf("expected 4 unmanaged warnings (apps/app1, apps/api, tools/cli, scratch-no-origin), got %d: %+v", unmanagedCount, docBefore.Checks)
	}

	// Dry-run adopt previews remotes clustering, repo rename preservation, groups, and .gitignore without writing.
	var dry ops.AdoptReport
	if err := json.Unmarshal([]byte(run(t, root, "adopt", "--dry-run", "--json")), &dry); err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || !dry.ManifestCreated || len(dry.Adopted) != 3 || len(dry.Skipped) != 1 {
		t.Fatalf("unexpected dry-run adopt report: %+v", dry)
	}
	if gitx.Exists(filepath.Join(root, "agent-repos.yaml")) {
		t.Fatal("adopt --dry-run must not write agent-repos.yaml")
	}

	// Execute adopt via `init --scan` alias and verify files and manifest.
	var adopted ops.AdoptReport
	if err := json.Unmarshal([]byte(run(t, root, "init", "--scan", "--json")), &adopted); err != nil {
		t.Fatal(err)
	}
	if adopted.DryRun || len(adopted.Adopted) != 3 || len(adopted.AddedRemotes) < 1 || len(adopted.AddedGroups) != 2 {
		t.Fatalf("unexpected adopt report: %+v", adopted)
	}
	// Verify apps/api preserved repo: backend because basename differs from remote name.
	m, err := manifest.Load(root)
	if err != nil {
		t.Fatalf("adopted agent-repos.yaml invalid: %v", err)
	}
	if m.Repos["apps/api"].Repo != "backend" {
		t.Fatalf("expected apps/api to preserve repo=backend, got %+v", m.Repos["apps/api"])
	}
	if _, ok := m.Repos["apps/app1/sub"]; ok {
		t.Fatal("root adopt should never include nested child apps/app1/sub")
	}
	// Verify .gitignore rules were written.
	ignoreData, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"/apps/app1/", "/apps/api/", "/tools/cli/"} {
		if !strings.Contains(string(ignoreData), rule) {
			t.Fatalf(".gitignore missing %s:\n%s", rule, ignoreData)
		}
	}

	// Clean up scratch-no-origin and verify status & doctor are healthy.
	if err := os.RemoveAll(filepath.Join(root, "scratch-no-origin")); err != nil {
		t.Fatal(err)
	}
	var docAfter ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &docAfter); err != nil {
		t.Fatal(err)
	}
	if !docAfter.OK || docAfter.Warnings != 0 || docAfter.Errors != 0 {
		t.Fatalf("expected clean doctor after adopt, got %+v", docAfter)
	}
}

func TestAddRepoCommand(t *testing.T) {
	t.Parallel()
	d := setup(t)
	wsRemote := seed(t, d, "workspace-remote.git")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", "-q", wsRemote, root)

	remoteDir := filepath.Join(d, "remotes")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	apiSrc := seed(t, remoteDir, "api.git")
	oldSrc := seed(t, remoteDir, "legacy.git")
	existingSrc := seed(t, remoteDir, "existing.git")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults: {remote: team, branch: main}
remotes:
  team: %q
lazy:
  - "archive/*"
repos: {}
`, remoteDir))

	// 1. Dry-run add previews without cloning or modifying agent-repos.yaml.
	var dry ops.AddRepoReport
	if err := json.Unmarshal([]byte(run(t, root, "add", "api", "apps/api", "--dry-run", "--json")), &dry); err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || !dry.Cloned || dry.Path != "apps/api" || dry.Remote != "team" {
		t.Fatalf("unexpected dry-run add report: %+v", dry)
	}
	if gitx.Exists(filepath.Join(root, "apps", "api")) {
		t.Fatal("add --dry-run must not clone")
	}

	// 2. Real add by short name + default remote clones and writes agent-repos.yaml & .gitignore.
	var added ops.AddRepoReport
	if err := json.Unmarshal([]byte(run(t, root, "add", "api", "apps/api", "--json")), &added); err != nil {
		t.Fatal(err)
	}
	if !added.Cloned || !gitx.Exists(filepath.Join(root, "apps", "api", ".git")) {
		t.Fatalf("expected apps/api cloned, report: %+v", added)
	}
	_ = apiSrc

	// 3. Add with full URL into archive/ automatically respects lazy path (does not clone).
	var lazyAdd ops.AddRepoReport
	if err := json.Unmarshal([]byte(run(t, root, "add", oldSrc, "archive/legacy", "--json")), &lazyAdd); err != nil {
		t.Fatal(err)
	}
	if lazyAdd.Cloned || !lazyAdd.Lazy || gitx.Exists(filepath.Join(root, "archive", "legacy")) {
		t.Fatalf("expected archive/legacy to be added lazily without cloning, got %+v", lazyAdd)
	}

	// 4. Add on an already checked-out directory with matching origin adopts it cleanly.
	mustGit(t, root, "clone", "-q", existingSrc, filepath.Join(root, "tools", "existing"))
	var adoptAdd ops.AddRepoReport
	if err := json.Unmarshal([]byte(run(t, root, "add", "existing", "tools/existing", "--json")), &adoptAdd); err != nil {
		t.Fatal(err)
	}
	if adoptAdd.Cloned || !adoptAdd.AdoptedExisting {
		t.Fatalf("expected existing checkout adoption, got %+v", adoptAdd)
	}

	// 5. Duplicate add fails.
	if _, err := runWithErr(root, "add", "api", "apps/api"); err == nil || !strings.Contains(err.Error(), "already declared") {
		t.Fatalf("expected duplicate add error, got %v", err)
	}
}

func TestLocalLinksInWorkspace(t *testing.T) {
	d := setupIsolated(t)
	wsRemote := seed(t, d, "workspace-remote.git")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", "-q", wsRemote, root)

	// External repo outside the workspace directory tree.
	extRemote := seed(t, d, "external-remote.git")
	extDir := filepath.Join(d, "elsewhere", "external-tool")
	if err := os.MkdirAll(filepath.Dir(extDir), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, d, "clone", "-q", extRemote, extDir)

	write(t, root, "agent-repos.yaml", "version: 1\nrepos: {}\n")
	write(t, root, config.LocalName, fmt.Sprintf(`links:
  external/tool: %q
  external/missing: %q
`, extDir, filepath.Join(d, "does-not-exist")))

	// Discover includes linked repos with kind="linked".
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(run(t, root, "status", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]workspace.Repository{}
	for _, r := range repos {
		byPath[r.Path] = r
	}
	if r, ok := byPath["external/tool"]; !ok || r.Kind != "linked" || r.Missing || r.Branch != "main" {
		t.Fatalf("expected healthy linked repo, got %+v", r)
	}
	if r, ok := byPath["external/missing"]; !ok || r.Kind != "linked" || !r.Missing {
		t.Fatalf("expected missing linked repo, got %+v", r)
	}

	// --kind linked filters only linked repositories.
	gotLinked := strings.TrimSpace(run(t, root, "list", "--kind", "linked"))
	if gotLinked != "external/missing\nexternal/tool" {
		t.Fatalf("list --kind linked = %q", gotLinked)
	}

	// init does NOT touch linked repos or write them into .gitignore.
	run(t, root, "init")
	if gitx.Exists(filepath.Join(root, ".gitignore")) {
		data, _ := os.ReadFile(filepath.Join(root, ".gitignore"))
		if strings.Contains(string(data), "external/tool") {
			t.Fatalf("init must not write linked repos to .gitignore:\n%s", data)
		}
	}

	// Sync works on healthy linked repo.
	want := advance(t, extRemote, "ext v2")
	run(t, root, "sync", "external/tool")
	if mustGit(t, extDir, "rev-parse", "HEAD") != want {
		t.Fatal("failed to sync linked repo")
	}

	// Workspace export emits absolute path for linked repos.
	wsOut := run(t, root, "workspace")
	if !strings.Contains(wsOut, extDir) {
		t.Fatalf("expected absolute path of linked repo in workspace output:\n%s", wsOut)
	}

	// Relative path in links is rejected.
	write(t, root, config.LocalName, "links:\n  bad/rel: ../relative\n")
	if _, err := runWithErr(root, "status"); err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatalf("expected relative link path to fail, got %v", err)
	}

	// Global config must reject links.
	globalCfg := os.Getenv("AGENT_REPOS_CONFIG")
	if err := os.WriteFile(globalCfg, []byte(fmt.Sprintf("links:\n  ext/a: %q\n", extDir)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := config.GlobalConfig(); err == nil || !strings.Contains(err.Error(), "only supported in workspace") {
		t.Fatalf("expected global config links to fail, got %v", err)
	}
}
