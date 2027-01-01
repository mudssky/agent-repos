package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestMetadataChildOverrideTagsFilterAndAddMove(t *testing.T) {
	t.Parallel()
	d := setup(t)
	appRemote := seed(t, d, "app-remote")
	libRemote := seed(t, d, "lib-remote")
	lazyRemote := seed(t, d, "lazy-remote")
	addRemote := seed(t, d, "extra-remote")
	root := seed(t, d, "workspace")

	// Seed child .agent-repos.yaml inside appRemote so child desc overrides parent desc
	// and child tags merge + deduplicate with parent tags.
	write(t, appRemote, ".agent-repos.yaml", "version: 1\ndesc: Child override description\ntags: [go, Core, cli]\n")
	mustGit(t, appRemote, "add", ".agent-repos.yaml")
	mustGit(t, appRemote, "commit", "-m", "add child metadata")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
desc: Top-level personal workspace
tags: [workspace]
defaults:
  branch: main
lazy:
  - "archive/*"
repos:
  apps/demo:
    url: %q
    desc: Parent fallback description
    tags: [core, backend]
  libs/shared:
    url: %q
    desc: Shared utility library
    tags: [ts, lib]
  archive/old:
    url: %q
    desc: Archived legacy service
    tags: [legacy]
`, appRemote, libRemote, lazyRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add manifest")
	run(t, root, "init")

	// Verify status --json exposes merged metadata and child overrides.
	out := run(t, root, "status", "--all", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(out), &repos); err != nil {
		t.Fatalf("decode status json: %v\n%s", err, out)
	}
	byPath := map[string]workspace.Repository{}
	for _, r := range repos {
		byPath[r.Path] = r
	}
	if byPath["."].Desc != "Top-level personal workspace" || !slices.Equal(byPath["."].Tags, []string{"workspace"}) {
		t.Fatalf("unexpected root metadata: %+v", byPath["."])
	}
	if byPath["apps/demo"].Desc != "Child override description" {
		t.Fatalf("expected child .agent-repos.yaml desc to override parent, got %q", byPath["apps/demo"].Desc)
	}
	if !slices.Equal(byPath["apps/demo"].Tags, []string{"core", "backend", "go", "cli"}) {
		t.Fatalf("expected merged deduplicated tags, got %v", byPath["apps/demo"].Tags)
	}
	if byPath["archive/old"].Desc != "Archived legacy service" || !byPath["archive/old"].IsLazyUncloned() {
		t.Fatalf("expected lazy uncloned repo to retain parent desc, got %+v", byPath["archive/old"])
	}

	// Verify --tag filter (exact and glob) works on both manifest-only list and status.
	listGo := strings.Fields(run(t, root, "list", "--tag", "go"))
	if !slices.Equal(listGo, []string{"apps/demo"}) {
		t.Fatalf("list --tag go = %v, want [apps/demo]", listGo)
	}
	listGlob := strings.Fields(run(t, root, "list", "--tag", "b*"))
	if !slices.Equal(listGlob, []string{"apps/demo"}) {
		t.Fatalf("list --tag b* = %v, want [apps/demo]", listGlob)
	}
	statusTS := run(t, root, "status", "--tag", "ts", "--json")
	var tsRepos []workspace.Repository
	if err := json.Unmarshal([]byte(statusTS), &tsRepos); err != nil {
		t.Fatal(err)
	}
	if len(tsRepos) != 1 || tsRepos[0].Path != "libs/shared" {
		t.Fatalf("status --tag ts = %+v, want [libs/shared]", tsRepos)
	}

	// Verify `add --desc --tag` records metadata and `mv` preserves it.
	run(t, root, "add", addRemote, "tools/extra", "--desc", "Extra CLI helper", "--tag", "go,helper")
	addedOut := run(t, root, "status", "tools/extra", "--json")
	var addedRepos []workspace.Repository
	if err := json.Unmarshal([]byte(addedOut), &addedRepos); err != nil || len(addedRepos) != 1 {
		t.Fatalf("unexpected added status: %v %s", err, addedOut)
	}
	if addedRepos[0].Desc != "Extra CLI helper" || !slices.Equal(addedRepos[0].Tags, []string{"go", "helper"}) {
		t.Fatalf("add metadata mismatch: %+v", addedRepos[0])
	}

	run(t, root, "mv", "tools/extra", "archive/extra")
	movedOut := run(t, root, "status", "archive/extra", "--json")
	var movedRepos []workspace.Repository
	if err := json.Unmarshal([]byte(movedOut), &movedRepos); err != nil || len(movedRepos) != 1 {
		t.Fatalf("unexpected moved status: %v %s", err, movedOut)
	}
	if movedRepos[0].Desc != "Extra CLI helper" || !slices.Equal(movedRepos[0].Tags, []string{"go", "helper"}) {
		t.Fatalf("mv did not preserve desc/tags: %+v", movedRepos[0])
	}
}

func TestDiscoverGlobsExcludeAndDoctorUnmanaged(t *testing.T) {
	t.Parallel()
	d := setup(t)
	rootSeed := seed(t, d, "workspace-seed")
	rootRemote := filepath.Join(d, "workspace-remote.git")
	mustGit(t, d, "clone", "--bare", rootSeed, rootRemote)
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootRemote, root)

	explicitRemote := seed(t, d, "explicit-remote")
	lab1Remote := seed(t, d, "lab1-remote")
	labIgnoredRemote := seed(t, d, "lab-ignored-remote")
	strayRemote := seed(t, d, "stray-remote")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
discover:
  - "labs/*"
  - "!labs/ignored"
repos:
  labs/explicit:
    url: %q
    desc: Explicitly declared lab
`, explicitRemote))
	write(t, root, ".gitignore", "/labs/\n/stray/\n")
	mustGit(t, root, "add", "agent-repos.yaml", ".gitignore")
	mustGit(t, root, "commit", "-m", "configure discover")
	mustGit(t, root, "push", "origin", "main")
	run(t, root, "init")

	// Clone two extra repos under labs/ and one outside discover under stray/.
	mustGit(t, d, "clone", lab1Remote, filepath.Join(root, "labs", "exp1"))
	write(t, filepath.Join(root, "labs", "exp1"), ".agent-repos.yaml", "version: 1\ndesc: Discovered experiment\ntags: [lab]\n")
	mustGit(t, d, "clone", labIgnoredRemote, filepath.Join(root, "labs", "ignored"))
	mustGit(t, d, "clone", strayRemote, filepath.Join(root, "stray", "unmanaged"))

	out := run(t, root, "status", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(out), &repos); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	byPath := map[string]workspace.Repository{}
	for _, r := range repos {
		byPath[r.Path] = r
	}
	if byPath["labs/explicit"].Kind != "clone" {
		t.Fatalf("explicit repo should keep kind=clone, got %+v", byPath["labs/explicit"])
	}
	if byPath["labs/exp1"].Kind != "discovered" || byPath["labs/exp1"].Desc != "Discovered experiment" {
		t.Fatalf("expected discovered repo with metadata, got %+v", byPath["labs/exp1"])
	}
	if _, exists := byPath["labs/ignored"]; exists {
		t.Fatalf("excluded discover path labs/ignored should not be included")
	}
	if _, exists := byPath["stray/unmanaged"]; exists {
		t.Fatalf("non-matching stray/unmanaged should not be discovered")
	}

	// Verify --kind discovered filter.
	discPaths := strings.Fields(run(t, root, "list", "--kind", "discovered"))
	if !slices.Equal(discPaths, []string{"labs/exp1"}) {
		t.Fatalf("list --kind discovered = %v, want [labs/exp1]", discPaths)
	}

	// Verify doctor does NOT report labs/exp1 as unmanaged, but DOES report labs/ignored and stray/unmanaged.
	docOut := run(t, root, "doctor", "--json")
	var doc ops.DoctorReport
	if err := json.Unmarshal([]byte(docOut), &doc); err != nil {
		t.Fatal(err)
	}
	var unmanagedPaths []string
	for _, c := range doc.Checks {
		if c.Category == "unmanaged" {
			unmanagedPaths = append(unmanagedPaths, c.Path)
		}
	}
	if slices.Contains(unmanagedPaths, "labs/exp1") {
		t.Fatalf("discovered repo labs/exp1 should not trigger unmanaged warning: %v", unmanagedPaths)
	}
	if !slices.Contains(unmanagedPaths, "labs/ignored") || !slices.Contains(unmanagedPaths, "stray/unmanaged") {
		t.Fatalf("expected unmanaged warnings for labs/ignored and stray/unmanaged, got %v", unmanagedPaths)
	}
}

func TestCatalogGenerationAndMarkdownWrite(t *testing.T) {
	t.Parallel()
	d := setup(t)
	hubRemote := seed(t, d, "hub-remote")
	childRemote := seed(t, d, "child-remote")
	appRemote := seed(t, d, "app-remote")
	root := seed(t, d, "workspace")

	write(t, hubRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
desc: Personal agent config hub
repos:
  configs/claude:
    url: %q
    desc: Claude Code configuration
    tags: [agent, cli]
`, childRemote))
	mustGit(t, hubRemote, "add", "agent-repos.yaml")
	mustGit(t, hubRemote, "commit", "-m", "add hub manifest")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
desc: Main personal workspace
defaults:
  branch: main
repos:
  apps/web:
    url: %q
    desc: Main web application
    tags: [ts, web]
  hubs/agent-hub:
    url: %q
`, appRemote, hubRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add root manifest")
	run(t, root, "init")

	// Markdown stdout output groups nested hub children under hubs/agent-hub/.
	md := run(t, root, "catalog", "--lang", "en")
	for _, want := range []string{"Main personal workspace", "### `apps/`", "`apps/web`", "### `hubs/agent-hub/`", "Personal agent config hub", "`hubs/agent-hub/configs/claude`", "Claude Code configuration"} {
		if !strings.Contains(md, want) {
			t.Fatalf("catalog markdown missing %q:\n%s", want, md)
		}
	}

	// JSON output returns structured sections.
	jsonOut := run(t, root, "catalog", "--json")
	var catDoc ops.CatalogDocument
	if err := json.Unmarshal([]byte(jsonOut), &catDoc); err != nil {
		t.Fatalf("decode catalog json: %v\n%s", err, jsonOut)
	}
	if catDoc.Total != 3 || catDoc.Desc != "Main personal workspace" {
		t.Fatalf("unexpected catalog json: %+v", catDoc)
	}

	// --write replaces only the delimited block and preserves surrounding README content.
	readme := filepath.Join(root, "README.md")
	write(t, root, "README.md", "# My Workspace\n\nIntro line.\n\n"+ops.CatalogStartMarker+"\nold content\n"+ops.CatalogEndMarker+"\n\nFooter note.\n")
	writeOut := run(t, root, "catalog", "--write", readme, "--lang", "en")
	if !strings.Contains(writeOut, "Updated catalog") {
		t.Fatalf("unexpected write output: %s", writeOut)
	}
	raw, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, "Intro line.") || !strings.Contains(content, "Footer note.") || strings.Contains(content, "old content") || !strings.Contains(content, "`apps/web`") {
		t.Fatalf("unexpected README after catalog --write:\n%s", content)
	}

	// Second run is idempotent.
	secondOut := run(t, root, "catalog", "--write", readme, "--lang", "en")
	if !strings.Contains(secondOut, "already up to date") {
		t.Fatalf("expected idempotent catalog message, got: %s", secondOut)
	}
}

func TestDisplayDescTruncationAndTUI1RepoBrowser(t *testing.T) {
	t.Parallel()
	longCJK := "这是一个非常长的中文仓库说明用于验证终端显示宽度截断逻辑不会把宽字符截断乱码并且能够在窄屏下自动折叠"
	repos := []workspace.Repository{
		{Path: ".", Kind: "root", Branch: "main", Upstream: "origin/main", Desc: "根工作区"},
		{Path: "apps/demo", Kind: "clone", Remote: "gitea", URL: "ssh://git@git.internal:32222/mudssky/demo.git", Branch: "main", Upstream: "origin/main", Tags: []string{"go", "core"}, Desc: longCJK},
		{Path: "tools/cli", Kind: "clone", Remote: "github", URL: "https://github.com/mudssky/cli.git", Branch: "main", Upstream: "origin/main", Tags: []string{"cli"}, Desc: "Short CLI tool"},
	}

	// 1. Wide terminal: desc column is included and long CJK description is truncated with ellipsis on a single line.
	var wideBuf bytes.Buffer
	if err := ui.DisplayWithOptions(i18n.Language("zh-CN"), &wideBuf, repos, false, false, ui.DisplayOptions{
		Columns: "auto",
		Icons:   "unicode",
		Width:   72,
	}); err != nil {
		t.Fatal(err)
	}
	wideOut := wideBuf.String()
	if !strings.Contains(wideOut, "说明") || !strings.Contains(wideOut, "…") || strings.Contains(wideOut, "自动折叠") {
		t.Fatalf("expected truncated desc column in wide output:\n%s", wideOut)
	}

	// 2. Narrow terminal in auto mode: desc column is automatically hidden to keep table readable.
	var narrowBuf bytes.Buffer
	if err := ui.DisplayWithOptions(i18n.Language("zh-CN"), &narrowBuf, repos, false, false, ui.DisplayOptions{
		Columns: "auto",
		Icons:   "unicode",
		Width:   40,
	}); err != nil {
		t.Fatal(err)
	}
	narrowOut := narrowBuf.String()
	if strings.Contains(narrowOut, "说明") || strings.Contains(narrowOut, "这是一个") {
		t.Fatalf("expected desc column auto-hidden on narrow terminal:\n%s", narrowOut)
	}

	// 3. TUI-1 repository browser: Tab opens browser, j selects apps/demo, bottom detail panel shows full unwrapped CJK desc,
	//    and / instant search filters by tag or description.
	w := &workspace.Workspace{Repos: repos}
	l := i18n.Language("zh-CN")
	m := ui.Dashboard{
		Root:    "/tmp/dev-workspace",
		W:       w,
		L:       l,
		Choices: workspace.Options(l, w.Repos),
		Prefs:   map[string]string{"ui.theme": "mono", "ui.columns": "auto", "ui.icons": "unicode"},
		Width:   76,
		Height:  24,
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.Page != "repos" {
		t.Fatalf("expected Tab to open repos browser, got page=%q", m.Page)
	}
	// Move cursor to apps/demo (index 1).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	view := m.View()
	if !strings.Contains(view, "apps/demo") || !strings.Contains(view, "tags: go, core") {
		t.Fatalf("expected selected repo metadata in detail panel:\n%s", view)
	}
	// Bottom panel wraps longCJK across lines without truncating its ending.
	var textOnly strings.Builder
	for line := range strings.SplitSeq(view, "\n") {
		textOnly.WriteString(strings.TrimSpace(strings.Trim(line, "│╭╮╰╯─")))
	}
	if !strings.Contains(textOnly.String(), "不会把宽字符截断乱码并且能够在窄屏下自动折叠") {
		t.Fatalf("expected complete wrapped description in bottom detail panel:\n%s", view)
	}

	// Instant search via '/' matching tag 'cli' should narrow to tools/cli.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, r := range "cli" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	filtered := m.FilteredRepos()
	if len(filtered) != 1 || filtered[0].Path != "tools/cli" {
		t.Fatalf("expected search 'cli' to match tools/cli only, got %+v", filtered)
	}
	// First Esc clears search query; second Esc returns to main dashboard.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.Page != "repos" || m.RepoQuery != "" {
		t.Fatalf("expected first Esc to clear search, got page=%q query=%q", m.Page, m.RepoQuery)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.Page != "" {
		t.Fatalf("expected second Esc to return to dashboard, got page=%q", m.Page)
	}
}
