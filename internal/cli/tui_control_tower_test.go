package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestResolveTUIKeyMapCustomAndConflictDetection(t *testing.T) {
	cfg := config.DefaultTUIConfig()
	cfg.Keys["openGitTool"] = []string{"o"}
	cfg.Keys["expand"] = []string{"L", "right"}
	km, err := ui.ResolveTUIKeyMap(cfg)
	if err != nil {
		t.Fatalf("ResolveTUIKeyMap failed: %v", err)
	}
	if !ui.MatchKey("o", km.OpenGitTool) || ui.MatchKey("g", km.OpenGitTool) {
		t.Fatalf("expected custom openGitTool binding 'o', got %v", km.OpenGitTool.Keys())
	}

	// Conflicting assignment must return a clear error.
	badCfg := config.DefaultTUIConfig()
	badCfg.Keys["openGitTool"] = []string{"j"} // collides with Down
	if _, err := ui.ResolveTUIKeyMap(badCfg); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected key conflict error, got %v", err)
	}
}

func TestTUIControlTowerNeovimFoldsSearchCustomHelpAndLayouts(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	write(t, root, "wip.txt", "local change\n")

	allRepos := []workspace.Repository{
		{Path: ".", Dir: root, Kind: "root", Branch: "main", Upstream: "origin/main", Changes: 1, Desc: "Workspace root"},
		{Path: "apps/clean-svc", Kind: "clone", Branch: "main", Upstream: "origin/main", Desc: "Clean service"},
		{Path: "apps/missing-svc", Kind: "clone", Missing: true, Desc: "Uncloned app"},
		{Path: "reference/github/org/big", Kind: "clone", ScanDeferred: true, Desc: "Deferred ref"},
		{Path: "live/agent-config/pi-config", Kind: "linked", LinkPolicy: "explicit", Branch: "main", Desc: "Runtime config"},
	}

	customCfg := config.DefaultTUIConfig()
	customCfg.GitTool = []string{"gitui"}
	customCfg.Keys["openGitTool"] = []string{"o"}

	m := ui.Dashboard{
		Root:      root,
		W:         &workspace.Workspace{Repos: workspace.FilterOperationalRepos(allRepos)},
		AllRepos:  allRepos,
		TUIConfig: customCfg,
		L:         i18n.Language("zh-CN"),
		Choices:   []workspace.Choice{{Action: "quit", Label: "退出"}},
		Prefs:     map[string]string{"ui.theme": "mono", "ui.icons": "unicode"},
		Width:     112,
		Height:    28,
	}

	sendRune := func(r string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
		return cmd
	}

	// 1. Tab enters two-pane control tower: Attention expanded, Clean/Missing/Deferred/Runtime folded by default.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.Page != "repos" {
		t.Fatalf("expected repos page, got %q", m.Page)
	}
	view := m.View()
	for _, want := range []string{"│", "待处理 (1)", "干净 (1)", "未克隆 / missing (1)", "归档 / 延迟参考 (1)", "运行仓 / @runtime (1)", "父仓"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in two-pane control tower:\n%s", want, view)
		}
	}
	if strings.Contains(view, "apps/clean-svc") || strings.Contains(view, "apps/missing-svc") {
		t.Fatalf("expected clean and missing groups to be folded by default:\n%s", view)
	}

	// 2. Neovim 'h' on child jumps to parent group; second 'h' collapses Attention group; 'l' expands it again.
	sendRune("h")
	if m.RepoCursor != 0 {
		t.Fatalf("expected 'h' on child repo to jump to parent group row 0, got %d", m.RepoCursor)
	}
	sendRune("h")
	if strings.Contains(m.View(), "父仓") {
		t.Fatalf("expected second 'h' on group header to collapse Attention group:\n%s", m.View())
	}
	sendRune("l")
	if !strings.Contains(m.View(), "父仓") {
		t.Fatalf("expected 'l' on collapsed group header to expand Attention group:\n%s", m.View())
	}

	// 3. zR opens all folds; zM collapses all folds; G jumps bottom; gg jumps top.
	sendRune("z")
	sendRune("R")
	expandedView := m.View()
	for _, want := range []string{"apps/clean-svc", "apps/missing-svc", "reference/github/org/big", "live/agent-config/pi-config"} {
		if !strings.Contains(expandedView, want) {
			t.Fatalf("expected zR to reveal %q:\n%s", want, expandedView)
		}
	}
	sendRune("G")
	if m.RepoCursor == 0 {
		t.Fatalf("expected G to jump to bottom row")
	}
	sendRune("g")
	sendRune("g")
	if m.RepoCursor != 0 {
		t.Fatalf("expected gg to jump to top row 0, got %d", m.RepoCursor)
	}
	sendRune("z")
	sendRune("M")
	if strings.Contains(m.View(), "apps/clean-svc") {
		t.Fatalf("expected zM to collapse all groups:\n%s", m.View())
	}

	// 4. 'm' expands missing group directly.
	sendRune("m")
	if !strings.Contains(m.View(), "apps/missing-svc") {
		t.Fatalf("expected 'm' to expand missing group:\n%s", m.View())
	}

	// 5. '/' search auto-expands matching groups even when collapsed.
	sendRune("z")
	sendRune("M")
	sendRune("/")
	for _, ch := range "clean-svc" {
		sendRune(string(ch))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "apps/clean-svc") {
		t.Fatalf("expected search to auto-expand matching group:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // clear query

	// 6. '?' opens dynamic which-key help reflecting custom gitTool ('gitui') and custom key ('o').
	sendRune("?")
	helpView := m.View()
	for _, want := range []string{"控制塔快捷键速查", "gitui", "  o "} {
		if !strings.Contains(helpView, want) {
			t.Fatalf("expected %q in dynamic help overlay:\n%s", want, helpView)
		}
	}
	sendRune("?")

	// 7. Narrow terminal gracefully degrades to stacked layout without vertical pane divider.
	m.Update(tea.WindowSizeMsg{Width: 68, Height: 24})
	narrowView := m.View()
	if strings.Contains(narrowView, " │ ") {
		t.Fatalf("narrow layout should stack panes instead of side-by-side:\n%s", narrowView)
	}
	assertLinesFitWidth(t, "narrow control tower", narrowView, 68)
}

func TestTUIControlTowerInitMissingRepo(t *testing.T) {
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	missingRemote := seed(t, remotes, "addon")
	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/addon:
    url: %s
`, missingRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")

	allRepos := []workspace.Repository{
		{Path: ".", Dir: root, Kind: "root", Branch: "main", Upstream: "origin/main"},
		{Path: "apps/addon", Dir: filepath.Join(root, "apps", "addon"), Kind: "clone", URL: missingRemote, Target: "main", Missing: true},
	}
	m := ui.Dashboard{
		Root:     root,
		W:        &workspace.Workspace{Repos: allRepos},
		AllRepos: allRepos,
		L:        i18n.Language("en"),
		Choices:  []workspace.Choice{{Action: "quit", Label: "Quit"}},
		Prefs:    map[string]string{"ui.theme": "mono"},
		Width:    100,
		Height:   24,
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")}) // expand missing group and jump to its header
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // select apps/addon
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if cmd == nil {
		t.Fatalf("expected 'i' on missing repo to return init command")
	}
	msg := cmd()
	_, rescanCmd := m.Update(msg)
	if rescanCmd == nil {
		t.Fatalf("expected rescan command after init completion")
	}
	m.Update(rescanCmd())
	if _, err := os.Stat(filepath.Join(root, "apps", "addon", ".git")); err != nil {
		t.Fatalf("expected apps/addon to be cloned on disk: %v", err)
	}
}

func TestStandaloneTUICommandAndNonGitWorkspaceDiagnostic(t *testing.T) {
	base := setup(t)
	plainDir := filepath.Join(base, "not-a-repo")
	if err := os.MkdirAll(plainDir, 0o750); err != nil {
		t.Fatal(err)
	}

	// 1. Running outside a Git workspace returns a clean semantic error without raw `git rev-parse` exit noise.
	_, err := runWithErr(plainDir)
	if err == nil {
		t.Fatal("expected error outside Git workspace")
	}
	errStr := err.Error()
	if !strings.Contains(errStr, "not a git repository") {
		t.Fatalf("expected clean 'not a git repository' message, got %q", errStr)
	}
	if strings.Contains(errStr, "git rev-parse") || strings.Contains(errStr, "exit status 128") {
		t.Fatalf("raw git rev-parse error should not leak to user: %q", errStr)
	}
	enDiag := i18n.Language("en").Diagnostic(err)
	if !strings.Contains(enDiag, "init --git-init --scan") {
		t.Fatalf("expected actionable English diagnostic hint, got:\n%s", enDiag)
	}
	zhDiag := i18n.Language("zh-CN").Diagnostic(err)
	if !strings.Contains(zhDiag, "当前目录不是 Git 工作区") || !strings.Contains(zhDiag, "init --git-init --scan") {
		t.Fatalf("expected actionable Chinese diagnostic hint, got:\n%s", zhDiag)
	}

	// 2. Standalone `tui` command works independently from `menu` and exits directly on Esc when StandaloneTUI=true.
	root := seed(t, base, "ws")
	tuiOut := run(t, root, "--lang", "zh-CN", "tui")
	if strings.Contains(tuiOut, "只读预览") || !strings.Contains(tuiOut, "路径") {
		t.Fatalf("expected standalone tui non-TTY fallback table (distinct from menu preview), got:\n%s", tuiOut)
	}
	m := ui.Dashboard{
		Root:          root,
		W:             &workspace.Workspace{Repos: mustDiscover(t, root)},
		AllRepos:      mustDiscover(t, root),
		L:             i18n.Language("en"),
		StandaloneTUI: true,
		Page:          "repos",
		Prefs:         map[string]string{"ui.theme": "mono"},
		Width:         100,
		Height:        24,
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("expected Esc at top level of standalone TUI to quit directly")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Fatalf("expected tea.QuitMsg from standalone TUI Esc, got %T", cmd())
	}
}
