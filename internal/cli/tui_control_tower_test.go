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

	// 1. Tab enters two-pane control tower: rounded panels, Attention expanded, Clean/Missing/Deferred/Runtime folded by default.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.Page != "repos" {
		t.Fatalf("expected repos page, got %q", m.Page)
	}
	view := m.View()
	for _, want := range []string{"╭─", "[1] 仓库路径", "[2] 实时预览", "待处理 (1)", "干净 (1)", "未克隆 / missing (1)", "归档 / 延迟参考 (1)", "运行仓 / @runtime (1)", "父仓"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in two-pane control tower:\n%s", want, view)
		}
	}
	assertLinesFitWidth(t, "wide two-pane control tower", view, 112)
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
	for _, want := range []string{"apps/clean-svc", "apps/missing-svc", "org/big", "pi-config"} {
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

	// 6. '?' opens centered rounded which-key modal reflecting custom gitTool ('gitui') and custom key ('o').
	sendRune("?")
	helpView := m.View()
	for _, want := range []string{"╭─", "控制塔快捷键速查", "gitui", "o "} {
		if !strings.Contains(helpView, want) {
			t.Fatalf("expected %q in dynamic help overlay:\n%s", want, helpView)
		}
	}
	sendRune("?")

	// 7. Narrow terminal gracefully degrades to stacked rounded panels without horizontal side-by-side border.
	m.Update(tea.WindowSizeMsg{Width: 68, Height: 24})
	narrowView := m.View()
	if strings.Contains(narrowView, "│ │") {
		t.Fatalf("narrow layout should stack panels vertically instead of side-by-side:\n%s", narrowView)
	}
	if !strings.Contains(narrowView, "╭─") || !strings.Contains(narrowView, "[1] 仓库路径") || !strings.Contains(narrowView, "[2] 实时预览") {
		t.Fatalf("expected stacked rounded panels in narrow layout:\n%s", narrowView)
	}
	assertLinesFitWidth(t, "narrow control tower", narrowView, 68)
}

func TestTUIControlTowerAttentionNeverDisplaysClean(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	repos := []workspace.Repository{
		{Path: "infra/self-hosted-compose/reference/bifrost", Kind: "submodule", Branch: "personal", Upstream: "origin/personal", PointerChanged: true, Desc: "Reference fork with snapshot pointer difference"},
		{Path: "tools/no-upstream", Kind: "clone", Branch: "personal", Upstream: "", Desc: "No origin upstream"},
		{Path: "tools/wrong-branch", Kind: "clone", Branch: "feat/x", Target: "main", Upstream: "origin/feat/x", Desc: "Different from target branch"},
		{Path: "apps/timed-out", Kind: "clone", InspectStatus: workspace.InspectStatusTimedOut, InspectStep: "status", InspectDurationMs: 15000},
	}

	m := ui.Dashboard{
		Root:          root,
		W:             &workspace.Workspace{Repos: repos},
		AllRepos:      repos,
		L:             i18n.Language("zh-CN"),
		StandaloneTUI: true,
		Page:          "repos",
		Prefs:         map[string]string{"ui.theme": "mono"},
		Width:         116,
		Height:        28,
	}
	// Cursor starts on Attention header; timed-out (priorityBlocked) is row 1, bifrost (prioritySync) is row 2.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	view := m.View()
	if !strings.Contains(view, "快照差异") {
		t.Fatalf("expected bifrost with PointerChanged=true to display 快照差异 instead of 干净:\n%s", view)
	}
	if !strings.Contains(view, "⚠ 子模块提交与父仓记录的快照指针不同") {
		t.Fatalf("expected right-pane attention callout for PointerChanged:\n%s", view)
	}
	if !strings.Contains(view, "无上游") {
		t.Fatalf("expected tools/no-upstream to show 无上游 in Attention group:\n%s", view)
	}
	if !strings.Contains(view, "目标 main") {
		t.Fatalf("expected tools/wrong-branch to show 目标 main in Attention group:\n%s", view)
	}
	// Verify none of the left-pane Attention rows show "干净" as their state label.
	for line := range strings.SplitSeq(view, "\n") {
		leftPane, _, _ := strings.Cut(line, "│ │")
		if (strings.Contains(leftPane, "bifrost") || strings.Contains(leftPane, "no-upstream") || strings.Contains(leftPane, "wrong-branch") || strings.Contains(leftPane, "timed-out")) && strings.Contains(leftPane, "干净") {
			t.Fatalf("Attention row must never display 干净: %q\nfull view:\n%s", leftPane, view)
		}
	}
	// Pressing '2' focuses right preview panel, '1' returns to left tree panel.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if !strings.Contains(m.View(), "● [2] 实时预览") {
		t.Fatalf("expected '2' to focus right preview panel:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	if !strings.Contains(m.View(), "● [1] 仓库路径") {
		t.Fatalf("expected '1' to focus left repositories panel:\n%s", m.View())
	}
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

func TestTUISlashSearchAfterResizeContextFooterActionModalAndOverlay(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	repos := []workspace.Repository{
		{Path: "apps/demo", Dir: root, Kind: "clone", Branch: "main", Upstream: "origin/main", Ahead: 2, Desc: "Demo service"},
		{Path: "apps/missing-one", Kind: "clone", URL: "https://example.com/a/b.git", Missing: true, Desc: "Uncloned app"},
	}

	m := ui.Dashboard{
		Root:          root,
		W:             &workspace.Workspace{Repos: repos},
		AllRepos:      repos,
		L:             i18n.Language("zh-CN"),
		StandaloneTUI: true,
		Page:          "repos",
		Prefs:         map[string]string{"ui.theme": "mono"},
	}

	// 1. Reproduce real Bubble Tea startup order: WindowSizeMsg BEFORE first open/search must NOT panic on '/'.
	m.Update(tea.WindowSizeMsg{Width: 112, Height: 28})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, ch := range "demo" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
	}
	searchView := m.View()
	if !strings.Contains(searchView, "apps/demo") {
		t.Fatalf("expected live slash search after resize to render without panic and show apps/demo:\n%s", searchView)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // exit and clear search

	// 2. Context-aware footer: on group header, hide 'lazygit' and 'i 克隆'.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")}) // top group header
	groupView := m.View()
	groupLines := strings.Split(groupView, "\n")
	groupFooter := groupLines[len(groupLines)-1]
	if strings.Contains(groupFooter, "lazygit") || strings.Contains(groupFooter, "克隆") {
		t.Fatalf("group header footer must hide repo-only shortcuts, got: %q", groupFooter)
	}

	// 3. Move to cloned ahead repo -> footer shows lazygit & actions; pressing 'a' overlays action popup on background.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	repoView := m.View()
	repoLines := strings.Split(repoView, "\n")
	repoFooter := repoLines[len(repoLines)-1]
	if !strings.Contains(repoFooter, "lazygit") || !strings.Contains(repoFooter, "操作") || strings.Contains(repoFooter, "克隆") {
		t.Fatalf("cloned repo footer mismatch: %q", repoFooter)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	actionOverlay := m.View()
	for _, want := range []string{"仓库操作 · apps/demo", "推送 2 个领先提交", "在子 Shell 中打开该仓库", "多仓控制塔"} {
		if !strings.Contains(actionOverlay, want) {
			t.Fatalf("expected %q in action modal overlaid on background:\n%s", want, actionOverlay)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 4. '?' help modal overlays on background (retains header '多仓控制塔' instead of blanking the screen).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	helpOverlay := m.View()
	if !strings.Contains(helpOverlay, "控制塔快捷键速查") || !strings.Contains(helpOverlay, "多仓控制塔") {
		t.Fatalf("expected help modal overlaid on background view:\n%s", helpOverlay)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 5. Move to missing repo -> footer shows '克隆' and hides 'lazygit'.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")}) // expand missing group & focus header
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // select apps/missing-one
	missView := m.View()
	missLines := strings.Split(missView, "\n")
	missFooter := missLines[len(missLines)-1]
	if !strings.Contains(missFooter, "克隆") || strings.Contains(missFooter, "lazygit") {
		t.Fatalf("missing repo footer should show init and hide lazygit, got: %q", missFooter)
	}
}
