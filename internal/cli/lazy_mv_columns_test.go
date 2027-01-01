package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"

	tea "github.com/charmbracelet/bubbletea"
)

func TestLazyReposAndArchivePaths(t *testing.T) {
	t.Parallel()
	d := setup(t)
	wsRemote := seed(t, d, "workspace-remote.git")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", "-q", wsRemote, root)
	active := seed(t, d, "active.git")
	archived := seed(t, d, "old.git")
	pinned := seed(t, d, "pinned.git")
	rare := seed(t, d, "rare.git")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults: {remote: local, branch: main}
remotes: {local: %q}
lazy:
  - "archive/*"
repos:
  apps/active: {}
  archive/old: {}
  archive/pinned: {lazy: false}
  tools/rare: {lazy: true}
groups:
  archive: ["archive/*"]
`, d))

	// Default init clones non-lazy repos (including explicit lazy: false inside archive/) and skips lazy ones.
	run(t, root, "init")
	mustGit(t, root, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, root, "commit", "-qm", "add manifest")
	if !gitx.Exists(filepath.Join(root, "apps", "active", ".git")) {
		t.Fatal("expected apps/active to be cloned")
	}
	if !gitx.Exists(filepath.Join(root, "archive", "pinned", ".git")) {
		t.Fatal("expected archive/pinned (lazy: false) to be cloned")
	}
	if gitx.Exists(filepath.Join(root, "archive", "old", ".git")) {
		t.Fatal("expected archive/old to stay uncloned")
	}
	if gitx.Exists(filepath.Join(root, "tools", "rare", ".git")) {
		t.Fatal("expected tools/rare to stay uncloned")
	}

	// Status hides uncloned lazy repos by default and prints folded hint.
	got := run(t, root, "status")
	if strings.Contains(got, "archive/old") || strings.Contains(got, "tools/rare") {
		t.Fatalf("expected uncloned lazy repos to be hidden in default status:\n%s", got)
	}
	if !strings.Contains(got, "2 lazy uncloned") {
		t.Fatalf("expected folded lazy count hint, got:\n%s", got)
	}

	// --all shows uncloned lazy repos as lazy (not cloned), not missing.
	gotAll := run(t, root, "status", "--all")
	if !strings.Contains(gotAll, "archive/old") || !strings.Contains(gotAll, "tools/rare") || !strings.Contains(gotAll, "lazy (not cloned)") {
		t.Fatalf("expected --all to show lazy repos, got:\n%s", gotAll)
	}

	// Explicit selector also shows uncloned lazy repo.
	gotSel := run(t, root, "status", "archive/old")
	if !strings.Contains(gotSel, "archive/old") || !strings.Contains(gotSel, "lazy (not cloned)") {
		t.Fatalf("expected explicit selector to show lazy repo, got:\n%s", gotSel)
	}

	// JSON output preserves deterministic fields.
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(run(t, root, "status", "--json")), &repos); err != nil {
		t.Fatal(err)
	}
	foundLazy := 0
	for _, r := range repos {
		if r.Path == "archive/old" || r.Path == "tools/rare" {
			if !r.Lazy || !r.Missing {
				t.Fatalf("expected lazy+missing for %s, got %+v", r.Path, r)
			}
			foundLazy++
		}
	}
	if foundLazy != 2 {
		t.Fatalf("expected 2 lazy repos in JSON, found %d", foundLazy)
	}

	// Doctor does not warn on uncloned lazy repos or missing gitignore for them.
	var doc ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.OK || doc.Warnings != 0 || doc.Errors != 0 {
		t.Fatalf("expected clean doctor report with lazy repos, got: %+v", doc)
	}

	// Plan does not recommend init or report sync blockers for lazy uncloned repos.
	var pl workspace.PlanDocument
	if err := json.Unmarshal([]byte(run(t, root, "plan", "--json")), &pl); err != nil {
		t.Fatal(err)
	}
	if pl.Recommended == "init" || pl.Recommended == "init-sync" {
		t.Fatalf("plan should not recommend init for lazy repos: %+v", pl)
	}
	if len(pl.SyncBlockers) != 0 {
		t.Fatalf("lazy repos should not block sync: %+v", pl.SyncBlockers)
	}

	// Sync fast-forwards active repos while skipping uncloned lazy ones cleanly.
	wantActive := advance(t, active, "active v2")
	_ = pinned
	run(t, root, "sync", "apps/active")
	if mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "HEAD") != wantActive {
		t.Fatal("failed to sync apps/active")
	}

	// On-demand init by explicit path clones only the requested lazy repo.
	run(t, root, "init", "archive/old")
	if !gitx.Exists(filepath.Join(root, "archive", "old", ".git")) {
		t.Fatal("expected archive/old to be cloned via explicit init")
	}
	if gitx.Exists(filepath.Join(root, "tools", "rare", ".git")) {
		t.Fatal("tools/rare should still be uncloned")
	}
	_ = archived

	// init --include-lazy clones remaining lazy repos.
	run(t, root, "init", "--include-lazy")
	if !gitx.Exists(filepath.Join(root, "tools", "rare", ".git")) {
		t.Fatal("expected tools/rare to be cloned via init --include-lazy")
	}
	_ = rare
}

func TestMoveRepoAndDropArchive(t *testing.T) {
	t.Parallel()
	d := setup(t)
	wsRemote := seed(t, d, "workspace-remote.git")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", "-q", wsRemote, root)
	appRemote := seed(t, d, "app.git")
	_ = appRemote

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
# keep top comment
defaults: {remote: local, branch: main}
remotes: {local: %q}
lazy:
  - "archive/*"
repos:
  apps/app: {}
groups:
  featured:
    - apps/app
  archive:
    - "archive/*"
`, d))
	run(t, root, "init")

	// Dry-run mv reports planned updates without touching disk or manifest.
	var dry ops.MoveReport
	if err := json.Unmarshal([]byte(run(t, root, "mv", "apps/app", "archive/app", "--dry-run", "--json")), &dry); err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || !dry.MovedDir || !dry.GitignoreUpdated || !dry.LazyAfterMove || len(dry.UpdatedGroups) != 1 || dry.UpdatedGroups[0] != "featured" {
		t.Fatalf("unexpected dry-run report: %+v", dry)
	}
	if !gitx.Exists(filepath.Join(root, "apps", "app", ".git")) || gitx.Exists(filepath.Join(root, "archive", "app")) {
		t.Fatal("dry-run modified directories on disk")
	}

	// Real mv moves dir, rewrites agent-repos.yaml, preserves comments, updates group & .gitignore.
	var moved ops.MoveReport
	if err := json.Unmarshal([]byte(run(t, root, "mv", "apps/app", "archive/app", "--json")), &moved); err != nil {
		t.Fatal(err)
	}
	if moved.DryRun || !moved.MovedDir || !moved.LazyAfterMove || !moved.GitignoreUpdated {
		t.Fatalf("unexpected move report: %+v", moved)
	}
	if gitx.Exists(filepath.Join(root, "apps", "app")) || !gitx.Exists(filepath.Join(root, "archive", "app", ".git")) {
		t.Fatal("directory not moved as expected")
	}
	yamlData, err := os.ReadFile(filepath.Join(root, "agent-repos.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(yamlData), "# keep top comment") || !strings.Contains(string(yamlData), "archive/app") {
		t.Fatalf("unexpected agent-repos.yaml:\n%s", yamlData)
	}
	ignoreData, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ignoreData), "/apps/app/") || !strings.Contains(string(ignoreData), "/archive/app/") {
		t.Fatalf("unexpected .gitignore:\n%s", ignoreData)
	}

	// Renaming basename preserves original remote repo name ("app").
	var renamed ops.MoveReport
	if err := json.Unmarshal([]byte(run(t, root, "mv", "archive/app", "tools/renamed-app", "--json")), &renamed); err != nil {
		t.Fatal(err)
	}
	if renamed.PreservedRepoName != "app" || renamed.LazyAfterMove {
		t.Fatalf("expected preserved repo name 'app' and lazy=false, got: %+v", renamed)
	}
	// Verify workspace discovery still validates origin cleanly after rename.
	if got := run(t, root, "status"); !strings.Contains(got, "tools/renamed-app") {
		t.Fatalf("renamed repo not discovered cleanly:\n%s", got)
	}

	// --drop refuses when local repo has uncommitted changes.
	write(t, filepath.Join(root, "tools", "renamed-app"), "dirty.txt", "unsaved")
	cmd := NewCommand()
	cmd.SetArgs([]string{"-C", root, "mv", "tools/renamed-app", "archive/dropped", "--drop"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "local changes") {
		t.Fatalf("expected --drop to refuse dirty checkout, got: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "tools", "renamed-app", "dirty.txt")); err != nil {
		t.Fatal(err)
	}

	// --drop refuses when local repo has unpushed commits.
	advance(t, filepath.Join(root, "tools", "renamed-app"), "unpushed local commit")
	cmd = NewCommand()
	cmd.SetArgs([]string{"-C", root, "mv", "tools/renamed-app", "archive/dropped", "--drop"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unpushed") {
		t.Fatalf("expected --drop to refuse unpushed commits, got: %v", err)
	}

	// Push commit (reset back to origin/main cleanly so local matches remote), then --drop succeeds.
	mustGit(t, filepath.Join(root, "tools", "renamed-app"), "reset", "--hard", "origin/main")
	var dropped ops.MoveReport
	if err := json.Unmarshal([]byte(run(t, root, "mv", "tools/renamed-app", "archive/dropped", "--drop", "--json")), &dropped); err != nil {
		t.Fatal(err)
	}
	if !dropped.DroppedLocal || dropped.MovedDir || !dropped.LazyAfterMove {
		t.Fatalf("unexpected drop report: %+v", dropped)
	}
	if gitx.Exists(filepath.Join(root, "tools", "renamed-app")) || gitx.Exists(filepath.Join(root, "archive", "dropped")) {
		t.Fatal("expected local checkout to be removed after --drop")
	}
	// After dropping into archive/, doctor stays clean and status hides it as lazy.
	var doc ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.OK || doc.Warnings != 0 {
		t.Fatalf("expected clean doctor after archive --drop, got: %+v", doc)
	}
}

func TestRemoteColumnsIconsAndFilter(t *testing.T) {
	// Unit checks for platform detection and Nerd Font / Unicode / ASCII rendering.
	cases := []struct {
		repo     workspace.Repository
		platform string
		nf       string
		uni      string
		ascii    string
	}{
		{workspace.Repository{Remote: "github", URL: "https://github.com/mudssky/agent-repos.git"}, "github", "", "◆GH", "github"},
		{workspace.Repository{Remote: "gitea", URL: "ssh://git@git.internal:32222/mudssky/sitehub.git"}, "gitea", "", "◈GT", "gitea"},
		{workspace.Repository{URL: "git@gitlab.com:org/proj.git"}, "gitlab", "", "▲GL", "gitlab"},
		{workspace.Repository{URL: "https://bitbucket.org/org/proj.git"}, "bitbucket", "", "■BB", "bitbucket"},
		{workspace.Repository{URL: "/tmp/local-repo.git"}, "local", "", "○loc", "local"},
		{workspace.Repository{URL: "ssh://git@example.com/team/repo.git"}, "git", "", "●git", "git"},
		{workspace.Repository{}, "", "-", "-", "-"},
	}
	for _, tc := range cases {
		if got := manifest.DetectRemotePlatform(tc.repo.Remote, tc.repo.EffectiveURL()); got != tc.platform {
			t.Errorf("detectRemotePlatform(%+v) = %q, want %q", tc.repo, got, tc.platform)
		}
		if got := ui.FormatRemoteCell(tc.repo, "nerdfont"); got != tc.nf {
			t.Errorf("nerdfont(%s) = %q, want %q", tc.platform, got, tc.nf)
		}
		if got := ui.FormatRemoteCell(tc.repo, "unicode"); got != tc.uni {
			t.Errorf("unicode(%s) = %q, want %q", tc.platform, got, tc.uni)
		}
		if got := ui.FormatRemoteCell(tc.repo, "ascii"); got != tc.ascii {
			t.Errorf("ascii(%s) = %q, want %q", tc.platform, got, tc.ascii)
		}
	}

	// Icon mode fallback: NO_COLOR -> ascii, NERD_FONT=0 -> unicode, NERD_FONT=1 -> nerdfont.
	var buf bytes.Buffer
	t.Setenv("AGENT_REPOS_ICONS", "")
	t.Setenv("NO_COLOR", "1")
	if got := ui.ResolveIconMode("auto", &buf, false); got != "ascii" {
		t.Fatalf("NO_COLOR should degrade to ascii, got %q", got)
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("NERD_FONT", "0")
	if got := ui.ResolveIconMode("auto", &buf, false); got != "unicode" {
		t.Fatalf("NERD_FONT=0 should degrade to unicode, got %q", got)
	}
	t.Setenv("NERD_FONT", "1")
	if got := ui.ResolveIconMode("auto", &buf, false); got != "nerdfont" {
		t.Fatalf("NERD_FONT=1 should select nerdfont, got %q", got)
	}

	// End-to-end config, status column customization, and --remote filter.
	d := setup(t)
	t.Setenv("NERD_FONT", "")
	t.Setenv("AGENT_REPOS_ICONS", "")
	root := seed(t, d, "workspace")
	ghDir := filepath.Join(d, "github")
	gtDir := filepath.Join(d, "gitea")
	if err := os.MkdirAll(ghDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seed(t, ghDir, "cli.git")
	seed(t, gtDir, "app.git")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults: {remote: gitea, branch: main}
remotes:
  gitea: %q
  github: %q
repos:
  tools/cli: {remote: github}
  apps/app: {}
`, gtDir, ghDir))
	run(t, root, "init")

	// Default auto columns show REMOTE column because remotes are declared; non-TTY auto uses unicode.
	gotUni := run(t, root, "status")
	if !strings.Contains(gotUni, "REMOTE") || !strings.Contains(gotUni, "◆GH") || !strings.Contains(gotUni, "◈GT") {
		t.Fatalf("expected unicode remote column in auto status:\n%s", gotUni)
	}

	// Switch to Nerd Font icons via config.
	run(t, root, "config", "set", "ui.icons", "nerdfont")
	gotNF := run(t, root, "status")
	if !strings.Contains(gotNF, "") || !strings.Contains(gotNF, "") {
		t.Fatalf("expected nerdfont icons in status:\n%s", gotNF)
	}

	// Hide remote and source columns via ui.columns.
	run(t, root, "config", "set", "ui.columns", "path,branch,status")
	gotMinimal := run(t, root, "status")
	if strings.Contains(gotMinimal, "REMOTE") || strings.Contains(gotMinimal, "SOURCE") || strings.Contains(gotMinimal, "") {
		t.Fatalf("expected remote and source columns hidden:\n%s", gotMinimal)
	}

	// Invalid ui.columns is rejected.
	if err := config.EditConfig(root, []string{"set", "ui.columns", "path,nonexistent"}); err == nil {
		t.Fatal("expected invalid ui.columns to fail")
	}

	// --remote filter works on list and status.
	gotGH := strings.TrimSpace(run(t, root, "list", "--remote", "github"))
	if gotGH != "tools/cli" {
		t.Fatalf("list --remote github = %q, want tools/cli", gotGH)
	}
	gotGT := strings.TrimSpace(run(t, root, "list", "--remote", "gitea"))
	if gotGT != "apps/app" {
		t.Fatalf("list --remote gitea = %q, want apps/app", gotGT)
	}

	// TUI ui.Dashboard renders remote icons when enabled and respects ui.columns hiding remote.
	w := &workspace.Workspace{Repos: []workspace.Repository{
		{Path: "tools/cli", Remote: "github", URL: "https://github.com/mudssky/cli.git", Branch: "main", Changes: 1},
	}}
	m := ui.Dashboard{
		W: w, L: i18n.Language("en"), Choices: workspace.Options(i18n.Language("en"), w.Repos),
		Prefs: map[string]string{"ui.theme": "mono", "ui.icons": "nerdfont", "ui.columns": "path,remote,branch,status"},
		Width: 80, Height: 24,
	}
	if view := m.View(); !strings.Contains(view, "") {
		t.Fatalf("expected nerdfont icon in ui.Dashboard view:\n%s", view)
	}
	m.Prefs["ui.columns"] = "path,branch,status"
	if view := m.View(); strings.Contains(view, "") {
		t.Fatalf("expected remote icon hidden in ui.Dashboard view:\n%s", view)
	}
	// Settings screen exposes ui.icons and ui.columns.
	m.Page = "settings"
	m.SelectSetting(3)
	if sv := m.SettingsView(); !strings.Contains(sv, "Remote icons") || !strings.Contains(sv, "Columns") {
		t.Fatalf("expected icons & columns in settingsView:\n%s", sv)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
}
