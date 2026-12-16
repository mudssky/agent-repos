package cli

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestOverviewAndStatusHeadersPrioritySortCleanDividerAndColors(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	l := i18n.Language("zh-CN")
	repos := []workspace.Repository{
		{Path: "apps/clean-a", Kind: "clone", Branch: "main", Upstream: "origin/main"},
		{Path: "apps/missing-m", Kind: "clone", Missing: true},
		{Path: "apps/ahead-b", Kind: "clone", Branch: "main", Upstream: "origin/main", Ahead: 2},
		{Path: "apps/dirty-c", Kind: "clone", Branch: "main", Upstream: "origin/main", Changes: 3},
		{Path: "apps/conflict-d", Kind: "clone", Branch: "main", Upstream: "origin/main", Conflicts: 1},
		{Path: "apps/clean-e", Kind: "clone", Branch: "main", Upstream: "origin/main"},
	}
	w := &workspace.Workspace{Repos: repos}

	// 1. Default OverviewWithOptions: includes table header, priority ordering (conflict > dirty > ahead),
	//    clean count line, and hint; zero ANSI on non-TTY buffer.
	var ovBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &ovBuf, w, false, ui.DisplayOptions{
		ShowHint: true,
		Width:    100,
	}); err != nil {
		t.Fatal(err)
	}
	ov := ovBuf.String()
	if strings.Contains(ov, "\x1b") {
		t.Fatalf("expected zero ANSI escapes on non-TTY buffer:\n%s", ov)
	}
	for _, want := range []string{"路径", "分支", "状态", "其余 2 个仓库", "repos menu"} {
		if !strings.Contains(ov, want) {
			t.Fatalf("missing %q in overview:\n%s", want, ov)
		}
	}
	idxConflict := strings.Index(ov, "apps/conflict-d")
	idxDirty := strings.Index(ov, "apps/dirty-c")
	idxAhead := strings.Index(ov, "apps/ahead-b")
	idxMissing := strings.Index(ov, "apps/missing-m")
	if idxConflict < 0 || idxDirty < 0 || idxAhead < 0 || idxMissing < 0 || idxConflict >= idxDirty || idxDirty >= idxAhead || idxAhead >= idxMissing {
		t.Fatalf("expected priority order conflict < dirty < ahead < missing in overview:\n%s", ov)
	}

	// 2. --plain hides bottom hint; ForceColor emits ANSI when non-plain and non-mono.
	var plainBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &plainBuf, w, false, ui.DisplayOptions{
		Plain:      true,
		ShowHint:   true,
		ForceColor: true,
		Width:      100,
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainBuf.String(), "repos menu") || strings.Contains(plainBuf.String(), "\x1b") {
		t.Fatalf("plain mode must hide hint and strip ANSI:\n%s", plainBuf.String())
	}

	var colorBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &colorBuf, w, false, ui.DisplayOptions{
		ForceColor: true,
		Theme:      "dark",
		Width:      100,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colorBuf.String(), "\x1b[") {
		t.Fatalf("expected semantic ANSI coloring with ForceColor + dark theme:\n%s", colorBuf.String())
	}

	// 3. All-clean workspace shows positive confirmation message.
	cleanW := &workspace.Workspace{Repos: []workspace.Repository{
		{Path: ".", Kind: "root", Branch: "main", Upstream: "origin/main"},
		{Path: "apps/ok", Kind: "clone", Branch: "main", Upstream: "origin/main"},
	}}
	var cleanBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &cleanBuf, cleanW, false, ui.DisplayOptions{Width: 100}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cleanBuf.String(), "全部 2 个仓库工作树干净") {
		t.Fatalf("expected all-clean banner:\n%s", cleanBuf.String())
	}

	// 4. DisplayWithOptions default priority sort puts noteworthy repos first + clean section divider;
	//    Sort="path" restores original path order without clean divider.
	var stPriBuf bytes.Buffer
	if err := ui.DisplayWithOptions(l, &stPriBuf, repos, false, false, ui.DisplayOptions{
		Sort:  ui.SortPriority,
		Width: 100,
	}); err != nil {
		t.Fatal(err)
	}
	stPri := stPriBuf.String()
	idxDiv := strings.Index(stPri, "以下 2 个仓库干净")
	if idxDiv < 0 || strings.Index(stPri, "apps/conflict-d") >= idxDiv || strings.Index(stPri, "apps/clean-a") <= idxDiv {
		t.Fatalf("expected clean section divider between noteworthy and clean repos:\n%s", stPri)
	}

	var stPathBuf bytes.Buffer
	if err := ui.DisplayWithOptions(l, &stPathBuf, repos, false, false, ui.DisplayOptions{
		Sort:  ui.SortPath,
		Width: 100,
	}); err != nil {
		t.Fatal(err)
	}
	stPath := stPathBuf.String()
	if strings.Contains(stPath, "以下 2 个仓库干净") {
		t.Fatalf("did not expect clean divider in --sort path mode:\n%s", stPath)
	}
	if strings.Index(stPath, "apps/clean-a") >= strings.Index(stPath, "apps/conflict-d") {
		t.Fatalf("expected path order preserved in --sort path mode:\n%s", stPath)
	}
}

func TestDashboardShortcutsHeaderDirtyFilterAndExpandedDetails(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	write(t, root, ".agent-repos.yaml", "version: 1\nscripts:\n  qa: \"echo ok\"\n  build: \"echo build\"\n")
	write(t, root, "dirty.txt", "untracked\n")

	repos := []workspace.Repository{
		{Path: "apps/clean", Kind: "clone", Branch: "main", Upstream: "origin/main", Desc: "Clean service"},
		{Path: ".", Dir: root, Kind: "root", Branch: "main", Upstream: "origin/main", Changes: 2, Desc: "Workspace root"},
	}
	w := &workspace.Workspace{Repos: repos}
	l := i18n.Language("zh-CN")
	m := ui.Dashboard{
		Root: root,
		W:    w,
		L:    l,
		Choices: []workspace.Choice{
			{Action: "details", Label: "查看完整状态"},
			{Action: "quit", Label: "退出"},
		},
		Prefs:  map[string]string{"ui.theme": "mono", "ui.columns": "auto", "ui.icons": "unicode"},
		Width:  90,
		Height: 28,
	}

	// 1. Main view renders table header and numbered choices.
	mainView := m.View()
	if !strings.Contains(mainView, "路径") || !strings.Contains(mainView, "1. 查看完整状态") || !strings.Contains(mainView, "2. 退出") {
		t.Fatalf("expected table header and numbered actions in main dashboard:\n%s", mainView)
	}

	// 2. Tab opens repo browser with frozen header and priority order (dirty root first).
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.Page != "repos" {
		t.Fatalf("expected repos page, got %q", m.Page)
	}
	filteredAll := m.FilteredRepos()
	if len(filteredAll) != 2 || filteredAll[0].Path != "." {
		t.Fatalf("expected priority-sorted browser list with dirty root first, got %+v", filteredAll)
	}

	// 3. 'd' toggles dirty-only filter; Enter expands live changed files and declared scripts.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if !m.RepoDirtyOnly || len(m.FilteredRepos()) != 1 {
		t.Fatalf("expected d to enable dirty-only filter with 1 repo, got dirty=%v len=%d", m.RepoDirtyOnly, len(m.FilteredRepos()))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.RepoExpanded {
		t.Fatal("expected Enter to expand selected repository details")
	}
	browserView := m.View()
	for _, want := range []string{"[仅看有改动]", "路径", "dirty.txt", "scripts: build, qa"} {
		if !strings.Contains(browserView, want) {
			t.Fatalf("expected %q in expanded repo browser view:\n%s", want, browserView)
		}
	}

	// 4. First Esc clears dirty-only filter; second Esc returns to main dashboard; pressing '2' triggers quit.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.Page != "repos" || m.RepoDirtyOnly {
		t.Fatalf("expected first Esc to clear dirty-only filter, got page=%q dirty=%v", m.Page, m.RepoDirtyOnly)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.Page != "" {
		t.Fatalf("expected second Esc to return to main page, got %q", m.Page)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if m.Action != "quit" {
		t.Fatalf("expected pressing '2' to select and trigger quit action, got %q", m.Action)
	}
}

func TestCLISortFlagValidation(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	if _, err := runWithErr(root, "status", "--sort", "bogus"); err == nil || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("expected invalid --sort error, got %v", err)
	}
	out := run(t, root, "status", "--sort", "path")
	if !strings.Contains(out, "PATH") {
		t.Fatalf("expected status table with --sort path, got:\n%s", out)
	}
}
