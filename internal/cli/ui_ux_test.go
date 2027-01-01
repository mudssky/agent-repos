package cli

import (
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	//    folded missing summary line, clean count line, and hint; zero ANSI on non-TTY buffer.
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
	for _, want := range []string{"路径", "分支", "状态", "其余 2 个仓库", "未检出 (1)", "repos menu"} {
		if !strings.Contains(ov, want) {
			t.Fatalf("missing %q in overview:\n%s", want, ov)
		}
	}
	if strings.Contains(ov, "apps/missing-m") {
		t.Fatalf("expected missing repo to be folded by default in overview:\n%s", ov)
	}
	idxConflict := strings.Index(ov, "apps/conflict-d")
	idxDirty := strings.Index(ov, "apps/dirty-c")
	idxAhead := strings.Index(ov, "apps/ahead-b")
	if idxConflict < 0 || idxDirty < 0 || idxAhead < 0 || idxConflict >= idxDirty || idxDirty >= idxAhead {
		t.Fatalf("expected priority order conflict < dirty < ahead in overview:\n%s", ov)
	}

	// 1b. With ShowMissing="all", missing repo is expanded and placed after ahead.
	var ovAllBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &ovAllBuf, w, false, ui.DisplayOptions{
		ShowMissing: "all",
		Width:       100,
	}); err != nil {
		t.Fatal(err)
	}
	ovAll := ovAllBuf.String()
	idxMissing := strings.Index(ovAll, "apps/missing-m")
	if idxMissing < 0 || strings.Index(ovAll, "apps/ahead-b") >= idxMissing {
		t.Fatalf("expected priority order conflict < dirty < ahead < missing when ShowMissing=all:\n%s", ovAll)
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
	t.Parallel()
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
	t.Parallel()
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

func assertLinesFitWidth(t *testing.T, label, rendered string, maxWidth int) {
	t.Helper()
	for idx, line := range strings.Split(rendered, "\n") {
		if w := lipgloss.Width(line); w > maxWidth {
			t.Fatalf("%s: line %d exceeds width %d (got %d): %q\nfull output:\n%s", label, idx+1, maxWidth, w, line, rendered)
		}
	}
}

func TestTruncatePathDisplay(t *testing.T) {
	t.Parallel()
	if got := ui.TruncatePathDisplay("apps/sitehub", 20); got != "apps/sitehub" {
		t.Fatalf("expected short path unchanged, got %q", got)
	}
	got := ui.TruncatePathDisplay("very/deep/nested/group/self-hosted-compose", 24)
	if lipgloss.Width(got) > 24 || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "self-hosted-compose") {
		t.Fatalf("expected leading-ellipsis path preserving repo name within 24 cells, got %q (w=%d)", got, lipgloss.Width(got))
	}
	// Tree-indented names keep leading indentation rather than replacing it with leading ellipsis.
	treeGot := ui.TruncatePathDisplay("    very-long-tree-leaf-repository", 16)
	if !strings.HasPrefix(treeGot, "    ") || !strings.HasSuffix(treeGot, "…") || lipgloss.Width(treeGot) > 16 {
		t.Fatalf("expected tree-indented path to keep indentation and trailing ellipsis, got %q", treeGot)
	}
	// CJK multi-segment path respects display width without splitting wide runes.
	cjkGot := ui.TruncatePathDisplay("项目/子目录/核心服务仓库", 12)
	if lipgloss.Width(cjkGot) > 12 || !strings.HasPrefix(cjkGot, "…") {
		t.Fatalf("expected CJK path within 12 cells, got %q (w=%d)", cjkGot, lipgloss.Width(cjkGot))
	}
}

func TestNarrowTerminalOverviewAndStatusTables(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	l := i18n.Language("en")
	longPath := "infra/self-hosted-compose/services/observability/prometheus-alertmanager-stack"
	repos := []workspace.Repository{
		{Path: ".", Kind: "root", Remote: "gitea", URL: "ssh://git@git.internal:32222/mudssky/dev-workspace.git", Branch: "main", Upstream: "origin/main", Changes: 2, UnstagedFiles: []string{"README.md", "docs/notes.md"}},
		{Path: "agents/fern-flow", Kind: "clone", Remote: "github", URL: "https://github.com/mudssky/fern-flow.git", Branch: "main", Upstream: "origin/main", Changes: 1, UnstagedFiles: []string{"main.go"}},
		{Path: "apps/sitehub", Kind: "clone", Remote: "gitea", URL: "ssh://git@git.internal:32222/mudssky/sitehub.git", Branch: "main", Upstream: "origin/main", Changes: 2, Ahead: 1, UnstagedFiles: []string{"web/app.tsx", "api/server.go"}},
		{Path: longPath, Kind: "submodule", Remote: "gitea", URL: "ssh://git@git.internal:32222/mudssky/stack.git", Branch: "feature/narrow-terminal-fit", Upstream: "origin/main", Changes: 31, Ahead: 2, Desc: "Long description that should gracefully hide or truncate"},
		{Path: "apps/clean-ok", Kind: "clone", Remote: "github", URL: "https://github.com/mudssky/clean-ok.git", Branch: "main", Upstream: "origin/main"},
	}
	w := &workspace.Workspace{Repos: repos}

	// 1. Overview across narrow widths (78, 60, 44, 36): zero lines may exceed terminal width.
	for _, width := range []int{78, 60, 44, 36} {
		var buf bytes.Buffer
		if err := ui.OverviewWithOptions(l, &buf, w, false, ui.DisplayOptions{
			Columns:    "auto",
			Icons:      "unicode",
			ShowHint:   true,
			ForceColor: true,
			Theme:      "dark",
			Width:      width,
		}); err != nil {
			t.Fatalf("OverviewWithOptions(width=%d): %v", width, err)
		}
		out := buf.String()
		assertLinesFitWidth(t, "overview width="+string(rune('0'+width/10))+string(rune('0'+width%10)), out, width)

		switch width {
		case 78:
			for _, want := range []string{"PATH", "REMOTE", "BRANCH", "STATUS", "apps/sitehub", "alertmanager-stack"} {
				if !strings.Contains(out, want) {
					t.Fatalf("width=78 overview missing %q:\n%s", want, out)
				}
			}
		case 44:
			if strings.Contains(out, "REMOTE") {
				t.Fatalf("width=44 auto overview should hide REMOTE column:\n%s", out)
			}
			for _, want := range []string{"PATH", "BRANCH", "STATUS"} {
				if !strings.Contains(out, want) {
					t.Fatalf("width=44 overview missing %q:\n%s", want, out)
				}
			}
		case 36:
			if strings.Contains(out, "REMOTE") || strings.Contains(out, "BRANCH") {
				t.Fatalf("width=36 auto overview should hide REMOTE and BRANCH columns:\n%s", out)
			}
			for _, want := range []string{"PATH", "STATUS"} {
				if !strings.Contains(out, want) {
					t.Fatalf("width=36 overview missing %q:\n%s", want, out)
				}
			}
		}
	}

	// 2. Explicit --columns on narrow width keeps requested columns and still fits strictly within width.
	var explicitBuf bytes.Buffer
	if err := ui.OverviewWithOptions(l, &explicitBuf, w, false, ui.DisplayOptions{
		Columns: "path,remote,branch,status",
		Icons:   "unicode",
		Width:   44,
	}); err != nil {
		t.Fatal(err)
	}
	assertLinesFitWidth(t, "overview explicit width=44", explicitBuf.String(), 44)
	if !strings.Contains(explicitBuf.String(), "REMOTE") {
		t.Fatalf("explicit columns should preserve REMOTE column on narrow width:\n%s", explicitBuf.String())
	}

	// 3. DisplayWithOptions (status & tree) strictly fit within narrow terminal widths.
	for _, width := range []int{78, 56, 40} {
		var stBuf bytes.Buffer
		if err := ui.DisplayWithOptions(l, &stBuf, repos, false, false, ui.DisplayOptions{
			Columns:    "auto",
			Icons:      "unicode",
			ForceColor: true,
			Theme:      "dark",
			Width:      width,
		}); err != nil {
			t.Fatalf("DisplayWithOptions status width=%d: %v", width, err)
		}
		assertLinesFitWidth(t, "status narrow", stBuf.String(), width)

		var treeBuf bytes.Buffer
		if err := ui.DisplayWithOptions(l, &treeBuf, repos, true, false, ui.DisplayOptions{
			Columns: "auto",
			Icons:   "unicode",
			Width:   width,
		}); err != nil {
			t.Fatalf("DisplayWithOptions tree width=%d: %v", width, err)
		}
		assertLinesFitWidth(t, "tree narrow", treeBuf.String(), width)
	}

	// 4. Non-TTY pipe mode (Width=0) preserves complete untruncated repository paths.
	var pipeBuf bytes.Buffer
	if err := ui.DisplayWithOptions(l, &pipeBuf, repos, false, false, ui.DisplayOptions{
		Columns: "auto",
		Icons:   "unicode",
		Width:   0,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pipeBuf.String(), longPath) {
		t.Fatalf("non-TTY pipe output must keep full path untruncated:\n%s", pipeBuf.String())
	}
}
