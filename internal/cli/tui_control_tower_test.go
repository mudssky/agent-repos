package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestResolveTUIKeyMapCustomAndConflictDetection(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestTUIBatchSelectionSearchableScriptsAndAsyncFetchConfirm(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	alphaRemote := seed(t, remotes, "alpha")
	betaRemote := seed(t, remotes, "beta")
	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
scripts:
  check:
    desc: "Run workspace read-only diagnostics"
    cmd: ["agent-repos", "doctor"]
  catalog:
    desc: "Refresh workspace README repository table"
    cmd: "echo catalog"
repos:
  apps/alpha:
    url: %s
  apps/beta:
    url: %s
`, alphaRemote, betaRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init", "apps/alpha", "apps/beta")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	// Declare repo-level scripts with descriptions inside apps/alpha and apps/beta.
	write(t, filepath.Join(root, "apps", "alpha"), ".agent-repos.yaml", "version: 1\nscripts:\n  lint:\n    desc: \"Run golangci-lint static analysis\"\n    cmd: \"echo lint-alpha\"\n  unit:\n    desc: \"Run alpha unit tests\"\n    cmd: \"echo unit-alpha\"\n")
	write(t, filepath.Join(root, "apps", "beta"), ".agent-repos.yaml", "version: 1\nscripts:\n  lint:\n    desc: \"Run golangci-lint static analysis\"\n    cmd: \"echo lint-beta\"\n")

	// Advance alphaRemote so async fetch updates apps/alpha behind count live.
	advance(t, alphaRemote, "upstream-v2")

	allRepos := mustDiscover(t, root)
	allRepos = append(allRepos, workspace.Repository{
		Path:       "live/agent-config/pi-config",
		Kind:       "linked",
		LinkPolicy: "explicit",
		Branch:     "main",
	})

	m := ui.Dashboard{
		Root:          root,
		W:             &workspace.Workspace{Repos: workspace.FilterOperationalRepos(allRepos)},
		AllRepos:      allRepos,
		L:             i18n.Language("zh-CN"),
		StandaloneTUI: true,
		Page:          "repos",
		Prefs:         map[string]string{"ui.theme": "mono"},
		Width:         116,
		Height:        30,
	}

	sendRune := func(r string) tea.Cmd {
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
		return cmd
	}
	sendSpace := func() {
		m.Update(tea.KeyMsg{Type: tea.KeySpace})
	}

	// 1. Expand all groups, select apps/alpha and apps/beta using Space, verify header badge & batch modal.
	sendRune("z")
	sendRune("R")
	// Select apps/alpha and apps/beta via Space after moving down.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // first child
	sendSpace()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}) // second child
	sendSpace()
	selView := m.View()
	if !strings.Contains(selView, "✓2") || !strings.Contains(selView, "批量操作(2)") {
		t.Fatalf("expected selection count badge and batch footer, got:\n%s", selView)
	}

	// Pressing 'a' opens batch modal rather than single-repo modal.
	sendRune("a")
	batchModal := m.View()
	if !strings.Contains(batchModal, "批量操作（已选 2 仓）") || !strings.Contains(batchModal, "后台异步拉取") {
		t.Fatalf("expected batch actions modal, got:\n%s", batchModal)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 2. Press 'x' to open searchable script picker, type 'golangci' (matches ScriptSpec.Desc, not name!).
	sendRune("x")
	for _, ch := range "golangci" {
		sendRune(string(ch))
	}
	pickerView := m.View()
	if !strings.Contains(pickerView, "当前范围") || !strings.Contains(pickerView, "lint") || !strings.Contains(pickerView, "Run golangci-lint static analysis") {
		t.Fatalf("expected script picker to filter by description 'golangci' and show lint script:\n%s", pickerView)
	}
	if strings.Contains(pickerView, "catalog") {
		t.Fatalf("script picker should filter out non-matching 'catalog' script:\n%s", pickerView)
	}
	// Press Tab inside picker to toggle to workspace-wide script search while preserving query.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	allTabView := m.View()
	if !strings.Contains(allTabView, "全工作区") || !strings.Contains(allTabView, "[apps/alpha]") || !strings.Contains(allTabView, "[apps/beta]") {
		t.Fatalf("expected Tab inside script picker to switch to workspace-wide scope showing per-repo scripts:\n%s", allTabView)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Esc clears multi-selection before quitting standalone TUI.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(m.View(), "✓2") {
		t.Fatalf("expected Esc to clear multi-selection:\n%s", m.View())
	}

	// 2b. Press 'X' (while cursor is on apps/beta) to open workspace-wide script search directly and find apps/alpha's 'unit' script.
	sendRune("X")
	for _, ch := range "alpha" {
		sendRune(string(ch))
	}
	allPickerView := m.View()
	if !strings.Contains(allPickerView, "全工作区") || !strings.Contains(allPickerView, "unit") || !strings.Contains(allPickerView, "Run alpha unit tests") {
		t.Fatalf("expected 'X' workspace-wide script picker to locate apps/alpha's unit script:\n%s", allPickerView)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 3. Pressing 'F' opens confirmation modal; confirming starts non-blocking async fetch stream.
	sendRune("F")
	confirmView := m.View()
	if !strings.Contains(confirmView, "确认全工作区联网拉取") || !strings.Contains(confirmView, "Ctrl+x") {
		t.Fatalf("expected workspace fetch confirmation modal, got:\n%s", confirmView)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected confirming 'F' to start async fetch stream")
	}
	// Drain stream events until fetch completes and verify apps/alpha updated to ↓1 live.
	for step := 0; step < 20 && cmd != nil; step++ {
		msg := cmd()
		_, cmd = m.Update(msg)
	}
	afterFetch := m.View()
	if !strings.Contains(afterFetch, "↓1") || !strings.Contains(afterFetch, "后台拉取完成") {
		t.Fatalf("expected live async fetch to update apps/alpha to ↓1 and report summary:\n%s", afterFetch)
	}

	// 4. Pressing 'R' triggers full local rescan without network fetch.
	rescanCmd := sendRune("R")
	if rescanCmd == nil {
		t.Fatal("expected 'R' to trigger full local rescan command")
	}
	m.Update(rescanCmd())
	if !strings.Contains(m.View(), "本地重扫") {
		t.Fatalf("expected full local rescan completion notice:\n%s", m.View())
	}
}

func TestTUIControlTowerMouseInteractions(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repos := []workspace.Repository{
		{Path: "apps/alpha", Dir: filepath.Join(root, "apps", "alpha"), Branch: "main", Changes: 2, Desc: strings.Repeat("alpha detail line ", 30)},
		{Path: "apps/beta", Dir: filepath.Join(root, "apps", "beta"), Branch: "main", Ahead: 1, Desc: "beta service"},
		{Path: "libs/clean", Dir: filepath.Join(root, "libs", "clean"), Branch: "main"},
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
	m.Update(tea.WindowSizeMsg{Width: 112, Height: 24})
	_ = m.View()

	// Layout at width=111 (112-1), topCount=1:
	// treeRect = (x:0..49, y:1..22), rows start at y=2 (row 0 = Attention group, row 1 = apps/alpha, row 2 = apps/beta)
	// previewRect = (x:50..110, y:1..22), footerY = 22.

	// 1. Click on apps/beta (row index 2 -> y = 4) selects it.
	m.Update(tea.MouseMsg{X: 8, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.RepoCursor != 2 {
		t.Fatalf("expected clicking row 2 (apps/beta) to move cursor to 2, got %d", m.RepoCursor)
	}
	if !strings.Contains(m.View(), "beta service") {
		t.Fatalf("expected preview to show clicked repo apps/beta:\n%s", m.View())
	}

	// 2. Click on right preview pane focuses [2] Preview (marked with ● in mono mode).
	m.Update(tea.MouseMsg{X: 70, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !strings.Contains(m.View(), "● [2]") {
		t.Fatalf("expected clicking preview pane to focus [2]:\n%s", m.View())
	}

	// 3. Wheel down inside tree pane scrolls tree cursor without requiring focus switch first;
	// wheel down inside preview pane does NOT move tree cursor.
	prevCursor := m.RepoCursor
	m.Update(tea.MouseMsg{X: 70, Y: 6, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if m.RepoCursor != prevCursor {
		t.Fatalf("expected preview wheel not to move tree cursor (was %d, now %d)", prevCursor, m.RepoCursor)
	}
	m.Update(tea.MouseMsg{X: 10, Y: 6, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if m.RepoCursor != 1 {
		t.Fatalf("expected tree wheel up to move cursor from 2 to 1, got %d", m.RepoCursor)
	}

	// 4. Click on Attention group header (row 0 -> y = 2) collapses Attention group.
	m.Update(tea.MouseMsg{X: 8, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	collapsedView := m.View()
	if strings.Contains(collapsedView, "apps/beta") {
		t.Fatalf("expected clicking Attention group row to collapse it:\n%s", collapsedView)
	}
	// Click again expands it back.
	m.Update(tea.MouseMsg{X: 8, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !strings.Contains(m.View(), "apps/beta") {
		t.Fatalf("expected second click on Attention group row to expand it:\n%s", m.View())
	}

	// 5. Open '?' help modal, then click outside (top-left corner 0,0) closes modal.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if !strings.Contains(m.View(), "控制塔快捷键速查") {
		t.Fatalf("expected help modal open")
	}
	m.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if strings.Contains(m.View(), "控制塔快捷键速查") {
		t.Fatalf("expected clicking outside help modal to close it:\n%s", m.View())
	}

	// 6. Click footer '?' keycap opens help modal.
	// Find exact X of '?' on the footer line from the rendered view.
	viewLines := strings.Split(m.View(), "\n")
	footerLine := viewLines[len(viewLines)-1]
	helpRuneCol := strings.Index(footerLine, "?")
	if helpRuneCol < 0 {
		t.Fatalf("expected '?' in footer line: %q", footerLine)
	}
	// Measure display width before '?' in footerLine.
	helpX := 0
	for _, r := range footerLine[:helpRuneCol] {
		if r > 0x7f {
			helpX += 2
		} else {
			helpX++
		}
	}
	m.Update(tea.MouseMsg{X: helpX, Y: len(viewLines) - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !strings.Contains(m.View(), "控制塔快捷键速查") {
		t.Fatalf("expected clicking '?' on footer (x=%d, y=%d) to open help modal:\n%s", helpX, len(viewLines)-1, m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 7. When tui.mouse is explicitly disabled, mouse clicks are ignored.
	disabled := false
	m.TUIConfig.Mouse = &disabled
	m.RepoCursor = 0
	m.Update(tea.MouseMsg{X: 8, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.RepoCursor != 0 {
		t.Fatalf("expected mouse click to be ignored when tui.mouse=false, cursor moved to %d", m.RepoCursor)
	}
}

func TestTUIControlTowerLiveGrepAndEditorArgs(t *testing.T) {
	t.Parallel()
	// 1. Unit-test BuildEditorArgs across common terminal and GUI editors.
	editorCases := []struct {
		spec     string
		file     string
		line     int
		wantBin  string
		wantArgs []string
	}{
		{"nvim", "/tmp/a.go", 42, "nvim", []string{"+42", "/tmp/a.go"}},
		{"/usr/bin/vim -u NONE", "/tmp/a.go", 7, "/usr/bin/vim", []string{"-u", "NONE", "+7", "/tmp/a.go"}},
		{"code --wait", "/tmp/a.go", 19, "code", []string{"--wait", "-g", "/tmp/a.go:19"}},
		{"hx", "/tmp/a.go", 3, "hx", []string{"/tmp/a.go:3"}},
		{"nano", "/tmp/a.go", 5, "nano", []string{"+5", "/tmp/a.go"}},
		{"myeditor", "/tmp/a.go", 8, "myeditor", []string{"/tmp/a.go"}},
	}
	for _, tc := range editorCases {
		bin, args := ui.BuildEditorArgs(tc.spec, tc.file, tc.line)
		if bin != tc.wantBin || !slices.Equal(args, tc.wantArgs) {
			t.Fatalf("BuildEditorArgs(%q, %q, %d) = (%q, %v), want (%q, %v)", tc.spec, tc.file, tc.line, bin, args, tc.wantBin, tc.wantArgs)
		}
	}

	// 2. Verify custom liveGrep keybinding resolution & conflict detection.
	cfg := config.DefaultTUIConfig()
	cfg.Keys["liveGrep"] = []string{"sg"}
	km, err := ui.ResolveTUIKeyMap(cfg)
	if err != nil {
		t.Fatalf("ResolveTUIKeyMap liveGrep failed: %v", err)
	}
	if !ui.MatchKey("sg", km.LiveGrep) {
		t.Fatalf("expected custom liveGrep chord 'sg' to match")
	}

	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("ripgrep (rg) not installed on PATH; skipping live grep execution subtest")
	}

	// 3. Seed two repos: apps/alpha (attention) and libs/beta (clean, collapsed by default).
	root := t.TempDir()
	alphaDir := filepath.Join(root, "apps", "alpha")
	betaDir := filepath.Join(root, "libs", "beta")
	if err := os.MkdirAll(alphaDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(betaDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alphaDir, "alpha.go"), []byte("package alpha\n// hello alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	betaSrc := "package beta\n\nfunc MagicBeacon() string {\n\treturn \"unique_cross_repo_token\"\n}\n"
	if err := os.WriteFile(filepath.Join(betaDir, "beacon.go"), []byte(betaSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	repos := []workspace.Repository{
		{Path: "apps/alpha", Dir: alphaDir, Branch: "main", Changes: 1},
		{Path: "libs/beta", Dir: betaDir, Branch: "main"},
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
	m.Update(tea.WindowSizeMsg{Width: 112, Height: 28})
	// Move cursor onto apps/alpha (index 1, under Attention).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})

	// Helper to run returned commands synchronously (unwrapping tea.BatchMsg).
	var drainCmd func(cmd tea.Cmd)
	drainCmd = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				drainCmd(sub)
			}
			return
		}
		_, next := m.Update(msg)
		if next != nil {
			drainCmd(next)
		}
	}

	// Open Live Grep via Ctrl+f -> defaults to current repo (apps/alpha) with Telescope-scale footprint.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	openView := m.View()
	if !strings.Contains(openView, "跨仓代码搜索") || !strings.Contains(openView, "apps/alpha") {
		t.Fatalf("expected Live Grep modal scoped to apps/alpha:\n%s", openView)
	}
	// Verify large Telescope-like modal height & width fit within 112x28 without overflow.
	openLines := strings.Split(openView, "\n")
	if len(openLines) != 28 {
		t.Fatalf("expected full 28-row composited modal view, got %d lines", len(openLines))
	}
	borderRows := 0
	for _, ln := range openLines {
		if strings.Contains(ln, "│") || strings.Contains(ln, "╭") || strings.Contains(ln, "╰") {
			borderRows++
		}
	}
	if borderRows < 22 {
		t.Fatalf("expected Telescope-scale modal height >= 22 rows on 28-row terminal, got %d:\n%s", borderRows, openView)
	}

	// Switch to All Repos and type only 1 char -> should show 2-char guard hint without spawning rg.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	minCharView := m.View()
	if !strings.Contains(minCharView, "至少输入 2 个字符") {
		t.Fatalf("expected 2-character minimum hint in workspace-wide scope:\n%s", minCharView)
	}
	// Switch back to current repo (apps/alpha) and finish typing the rest of the token.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})

	// Type token only present in libs/beta -> 0 hits in apps/alpha scope.
	var lastCmd tea.Cmd
	for _, ch := range "nique_cross_repo_token" {
		_, lastCmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
	}
	drainCmd(lastCmd)
	if !strings.Contains(m.View(), "未找到匹配结果") {
		t.Fatalf("expected no matches when scoped only to apps/alpha:\n%s", m.View())
	}

	// Press Tab to switch to All Repos -> streams per-repo results (1/2 progress) then finds libs/beta/beacon.go!
	_, tabCmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if tabCmd == nil {
		t.Fatal("expected Tab to schedule streaming workspace Live Grep")
	}
	// Step 1: debounce tick -> starts stream.
	_, streamCmd := m.Update(tabCmd())
	if streamCmd == nil {
		t.Fatal("expected debounce handler to return stream reader cmd")
	}
	// Step 2: first repo result arrives -> mid-stream progress should show 1/2!
	_, nextCmd := m.Update(streamCmd())
	midView := m.View()
	if !strings.Contains(midView, "搜索中 1/2") {
		t.Fatalf("expected streaming mid-progress '搜索中 1/2', got:\n%s", midView)
	}
	// Drain remaining stream events until completion.
	drainCmd(nextCmd)
	allView := m.View()
	for _, want := range []string{"全工作区:2", "libs/beta", "beacon.go:4", "MagicBeacon", "▶"} {
		if !strings.Contains(allView, want) {
			t.Fatalf("expected %q in Live Grep workspace results and context preview:\n%s", want, allView)
		}
	}

	// Press Enter -> closes modal, expands Clean group, and jumps cursor onto libs/beta!
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	afterJump := m.View()
	if strings.Contains(afterJump, "跨仓代码搜索") {
		t.Fatalf("expected Enter to close Live Grep modal:\n%s", afterJump)
	}
	if !strings.Contains(afterJump, "已定位至 libs/beta") || !strings.Contains(afterJump, "libs/beta") {
		t.Fatalf("expected Enter to jump tree cursor onto libs/beta:\n%s", afterJump)
	}

	// Re-open with Ctrl+f and close in a single Esc press.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	if !strings.Contains(m.View(), "跨仓代码搜索") {
		t.Fatal("expected Live Grep modal reopened")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if strings.Contains(m.View(), "跨仓代码搜索") {
		t.Fatalf("expected single Esc to close Live Grep modal immediately:\n%s", m.View())
	}
}

func TestTUIDirLinkPreviewFooterActionsAndLiveGrep(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	agentsDir := filepath.Join(t.TempDir(), "dot_agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "skills", "alpha-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "skills", "alpha-skill", "SKILL.md"), []byte("dir_link_grep_beacon_42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, ".skill-lock.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repos := []workspace.Repository{
		{Path: ".", Kind: "root", Branch: "main", Upstream: "origin/main", Dir: root},
		{
			Path:       "live/dot_agents",
			Kind:       "linked",
			LinkKind:   "dir",
			LinkPolicy: "explicit",
			LinkStatus: "active",
			Desc:       "Shared global skills directory",
			Tags:       []string{"runtime", "skills"},
			Dir:        agentsDir,
		},
	}
	m := ui.Dashboard{
		Root:          root,
		W:             &workspace.Workspace{Repos: workspace.FilterOperationalRepos(repos)},
		AllRepos:      repos,
		L:             i18n.Language("zh-CN"),
		StandaloneTUI: true,
		Page:          "repos",
		Prefs:         map[string]string{"ui.theme": "mono"},
	}
	m.Update(tea.WindowSizeMsg{Width: 112, Height: 28})

	var drainCmd func(cmd tea.Cmd)
	drainCmd = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				drainCmd(sub)
			}
			return
		}
		_, next := m.Update(msg)
		if next != nil {
			drainCmd(next)
		}
	}

	// Expand all groups and move cursor to live/dot_agents (last row).
	_, openCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z")})
	drainCmd(openCmd)
	_, openAllCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("R")})
	drainCmd(openAllCmd)
	_, botCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	drainCmd(botCmd)

	dirView := m.View()
	for _, want := range []string{"live/dot_agents", "linked:dir", "skills/ (1)", ".skill-lock.json", "搜代码", "操作"} {
		if !strings.Contains(dirView, want) {
			t.Fatalf("expected %q in TUI dir link view:\n%s", want, dirView)
		}
	}
	if strings.Contains(dirView, "lazygit") {
		t.Fatalf("expected footer to hide lazygit on dir link:\n%s", dirView)
	}

	// Pressing g on a dir link (after chord timeout) shows a non-Git hint instead of failing or launching lazygit.
	_, gCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("g")})
	drainCmd(gCmd)
	if !strings.Contains(m.View(), "非 Git 目录链接") {
		t.Fatalf("expected non-Git hint when pressing g on dir link:\n%s", m.View())
	}

	// Action menu hides Git-only actions and shows Live Grep + subshell.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	actionView := m.View()
	if !strings.Contains(actionView, "Live Grep") || !strings.Contains(actionView, "子 Shell") {
		t.Fatalf("expected dir action menu to show Live Grep and subshell:\n%s", actionView)
	}
	if strings.Contains(actionView, "git fetch") || strings.Contains(actionView, "lazygit") {
		t.Fatalf("expected dir action menu to omit Git-only actions:\n%s", actionView)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Ctrl+f Live Grep targets live/dot_agents and finds SKILL.md!
	if _, err := exec.LookPath("rg"); err == nil {
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
		var lastCmd tea.Cmd
		for _, ch := range "dir_link_grep_beacon_42" {
			_, lastCmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		}
		drainCmd(lastCmd)
		grepView := m.View()
		if !strings.Contains(grepView, "SKILL.md") || !strings.Contains(grepView, "dir_link_grep_beacon_42") {
			t.Fatalf("expected Live Grep inside dir link to find SKILL.md:\n%s", grepView)
		}
	}
}
