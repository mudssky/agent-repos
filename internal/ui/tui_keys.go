package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/lipgloss"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
)

// TUIKeyMap defines the single source of truth for interactive control-tower key bindings,
// supporting both single keys and two-key Neovim chords (e.g. "gg", "za", "zR", "zM").
type TUIKeyMap struct {
	Up            key.Binding
	Down          key.Binding
	Top           key.Binding
	Bottom        key.Binding
	HalfPageDown  key.Binding
	HalfPageUp    key.Binding
	Expand        key.Binding
	Collapse      key.Binding
	ToggleFold    key.Binding
	OpenAllFolds  key.Binding
	CloseAllFolds key.Binding
	SwitchPane    key.Binding
	ToggleSelect  key.Binding
	SelectGroup   key.Binding
	Search        key.Binding
	LiveGrep      key.Binding
	ToggleDirty   key.Binding
	ToggleMissing key.Binding
	OpenGitTool   key.Binding
	OpenActions   key.Binding
	RunScript     key.Binding
	RunScriptAll  key.Binding
	SyncRepo      key.Binding
	SyncAll       key.Binding
	InitRepo      key.Binding
	RescanRepo    key.Binding
	RescanAll     key.Binding
	FetchRepo     key.Binding
	FetchAll      key.Binding
	CancelTask    key.Binding
	Help          key.Binding
	Back          key.Binding
	Quit          key.Binding
}

// DefaultTUIKeyMap returns Neovim / LazyVim-aligned default bindings.
// Single-repo actions use lowercase (r/f/s) while workspace-wide actions use uppercase (R/F/S).
func DefaultTUIKeyMap() TUIKeyMap {
	return TUIKeyMap{
		Up:            key.NewBinding(key.WithKeys("k", "up")),
		Down:          key.NewBinding(key.WithKeys("j", "down")),
		Top:           key.NewBinding(key.WithKeys("gg", "home")),
		Bottom:        key.NewBinding(key.WithKeys("G", "end")),
		HalfPageDown:  key.NewBinding(key.WithKeys("ctrl+d", "pgdown")),
		HalfPageUp:    key.NewBinding(key.WithKeys("ctrl+u", "pgup")),
		Expand:        key.NewBinding(key.WithKeys("l", "right")),
		Collapse:      key.NewBinding(key.WithKeys("h", "left")),
		ToggleFold:    key.NewBinding(key.WithKeys("enter", "za")),
		OpenAllFolds:  key.NewBinding(key.WithKeys("zR")),
		CloseAllFolds: key.NewBinding(key.WithKeys("zM")),
		SwitchPane:    key.NewBinding(key.WithKeys("tab", "ctrl+l", "ctrl+h")),
		ToggleSelect:  key.NewBinding(key.WithKeys(" ")),
		SelectGroup:   key.NewBinding(key.WithKeys("V")),
		Search:        key.NewBinding(key.WithKeys("/")),
		LiveGrep:      key.NewBinding(key.WithKeys("ctrl+f")),
		ToggleDirty:   key.NewBinding(key.WithKeys("d")),
		ToggleMissing: key.NewBinding(key.WithKeys("m")),
		OpenGitTool:   key.NewBinding(key.WithKeys("g")),
		OpenActions:   key.NewBinding(key.WithKeys("a")),
		RunScript:     key.NewBinding(key.WithKeys("x")),
		RunScriptAll:  key.NewBinding(key.WithKeys("X")),
		SyncRepo:      key.NewBinding(key.WithKeys("s")),
		SyncAll:       key.NewBinding(key.WithKeys("S")),
		InitRepo:      key.NewBinding(key.WithKeys("i")),
		RescanRepo:    key.NewBinding(key.WithKeys("r")),
		RescanAll:     key.NewBinding(key.WithKeys("R")),
		FetchRepo:     key.NewBinding(key.WithKeys("f")),
		FetchAll:      key.NewBinding(key.WithKeys("F")),
		CancelTask:    key.NewBinding(key.WithKeys("ctrl+x")),
		Help:          key.NewBinding(key.WithKeys("?")),
		Back:          key.NewBinding(key.WithKeys("b")),
		Quit:          key.NewBinding(key.WithKeys("q")),
	}
}

func (km *TUIKeyMap) bindingMap() map[string]*key.Binding {
	return map[string]*key.Binding{
		"up":            &km.Up,
		"down":          &km.Down,
		"top":           &km.Top,
		"bottom":        &km.Bottom,
		"halfPageDown":  &km.HalfPageDown,
		"halfPageUp":    &km.HalfPageUp,
		"expand":        &km.Expand,
		"collapse":      &km.Collapse,
		"toggleFold":    &km.ToggleFold,
		"openAllFolds":  &km.OpenAllFolds,
		"closeAllFolds": &km.CloseAllFolds,
		"switchPane":    &km.SwitchPane,
		"toggleSelect":  &km.ToggleSelect,
		"selectGroup":   &km.SelectGroup,
		"search":        &km.Search,
		"liveGrep":      &km.LiveGrep,
		"toggleDirty":   &km.ToggleDirty,
		"toggleMissing": &km.ToggleMissing,
		"openGitTool":   &km.OpenGitTool,
		"openActions":   &km.OpenActions,
		"runScript":     &km.RunScript,
		"runScriptAll":  &km.RunScriptAll,
		"syncRepo":      &km.SyncRepo,
		"syncAll":       &km.SyncAll,
		"initRepo":      &km.InitRepo,
		"rescanRepo":    &km.RescanRepo,
		"rescanAll":     &km.RescanAll,
		"fetchRepo":     &km.FetchRepo,
		"fetchAll":      &km.FetchAll,
		"cancelTask":    &km.CancelTask,
		"help":          &km.Help,
		"back":          &km.Back,
		"quit":          &km.Quit,
	}
}

// ResolveTUIKeyMap merges custom overrides from cfg.Keys onto DefaultTUIKeyMap and
// validates that no two actions claim the same key sequence.
func ResolveTUIKeyMap(cfg config.TUIConfig) (TUIKeyMap, error) {
	km := DefaultTUIKeyMap()
	bindings := km.bindingMap()
	for action, keys := range cfg.Keys {
		ptr := bindings[action]
		if ptr == nil {
			return TUIKeyMap{}, fmt.Errorf("unknown tui.keys action %q", action)
		}
		if len(keys) == 0 {
			continue
		}
		*ptr = key.NewBinding(key.WithKeys(keys...))
	}
	if err := km.Validate(); err != nil {
		return TUIKeyMap{}, err
	}
	return km, nil
}

// Validate checks that no key sequence is assigned to more than one action in km.
func (km *TUIKeyMap) Validate() error {
	owner := make(map[string]string, 48)
	bindings := km.bindingMap()
	for _, action := range config.TUIKeyActionNames {
		ptr := bindings[action]
		if ptr == nil {
			continue
		}
		for _, k := range ptr.Keys() {
			if prev, exists := owner[k]; exists && prev != action {
				return fmt.Errorf("tui.keys conflict: key %q is bound to both %q and %q", displayKeyToken(k), prev, action)
			}
			owner[k] = action
		}
	}
	return nil
}

// MatchKey reports whether seq matches binding b.
func MatchKey(seq string, b key.Binding) bool {
	return slices.Contains(b.Keys(), seq)
}

// IsChordPrefix reports whether keyStr is the first key of any multi-key chord (e.g. "g" for "gg", "z" for "za"/"zR"/"zM").
func (km *TUIKeyMap) IsChordPrefix(keyStr string) bool {
	if len(keyStr) != 1 {
		return false
	}
	bindings := km.bindingMap()
	for _, action := range config.TUIKeyActionNames {
		ptr := bindings[action]
		if ptr == nil {
			continue
		}
		for _, k := range ptr.Keys() {
			if len(k) == 2 && !strings.Contains(k, "+") && strings.HasPrefix(k, keyStr) {
				return true
			}
		}
	}
	return false
}

// HasSingleKeyAction reports whether keyStr directly matches any single-key action.
func (km *TUIKeyMap) HasSingleKeyAction(keyStr string) bool {
	bindings := km.bindingMap()
	for _, action := range config.TUIKeyActionNames {
		ptr := bindings[action]
		if ptr != nil && slices.Contains(ptr.Keys(), keyStr) {
			return true
		}
	}
	return false
}

func displayKeyToken(k string) string {
	switch k {
	case " ":
		return "Space"
	case keyEnter:
		return "Enter"
	case "tab":
		return "Tab"
	case "esc":
		return "Esc"
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "left":
		return "←"
	case "right":
		return "→"
	case "pgup":
		return "PgUp"
	case "pgdown":
		return "PgDn"
	default:
		return k
	}
}

func formatBindingKeys(b key.Binding) string {
	keys := b.Keys()
	if len(keys) == 0 {
		return "-"
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = displayKeyToken(k)
	}
	return strings.Join(out, " / ")
}

func primaryKey(b key.Binding) string {
	keys := b.Keys()
	if len(keys) == 0 {
		return "-"
	}
	return displayKeyToken(keys[0])
}

type keyHelpEntry struct {
	keys string
	desc string
}

// RenderKeyHelpOverlay renders a dynamic LazyVim which-key style help screen reflecting active custom bindings.
func RenderKeyHelpOverlay(l i18n.Language, km TUIKeyMap, gitTool string, pal uiPalette, width int) string {
	th := tuiTheme{enabled: pal.enabled, pal: pal}
	return RenderKeyHelpModal("", l, km, gitTool, th, width, 28)
}

func buildKeyHelpModalParts(l i18n.Language, km TUIKeyMap, gitTool string, th tuiTheme) (title, closeHint string, lines []string) {
	if gitTool == "" {
		gitTool = config.DefaultTUIGitTool
	}
	isZH := l == i18n.Language("zh-CN")
	title = "Keybindings · which-key"
	closeHint = "? / Esc / q close · customize via tui.keys in agent-repos.local.yaml"
	if isZH {
		title = "控制塔快捷键速查 · which-key"
		closeHint = "按 ? / Esc / q 关闭 · 可在 agent-repos.local.yaml 的 tui.keys 中自定义"
	}

	sections := buildKeyHelpSections(isZH, km, gitTool)
	lines = make([]string, 0, 24)
	for i, sec := range sections {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, th.style(th.groupHeader, sec.heading))
		for _, item := range sec.entries {
			keyCol := fmt.Sprintf("%-16s", item.keys)
			lines = append(lines, "  "+th.style(th.keyCap, keyCol)+" "+item.desc)
		}
	}
	return title, closeHint, lines
}

// RenderKeyHelpModal renders a centered rounded lazygit/which-key popup overlaid on dimmed baseView.
func RenderKeyHelpModal(baseView string, l i18n.Language, km TUIKeyMap, gitTool string, th tuiTheme, termW, termH int) string {
	title, closeHint, lines := buildKeyHelpModalParts(l, km, gitTool, th)
	return compositeCenteredModal(baseView, title, closeHint, lines, termW, termH, th)
}

type keyHelpSection struct {
	heading string
	entries []keyHelpEntry
}

func buildKeyHelpSections(isZH bool, km TUIKeyMap, gitTool string) []keyHelpSection {
	if isZH {
		return []keyHelpSection{
			{
				heading: "导航与双栏焦点",
				entries: []keyHelpEntry{
					{formatBindingKeys(km.Down) + " · " + formatBindingKeys(km.Up), "上下移动 / 滚动预览"},
					{formatBindingKeys(km.Top) + " · " + formatBindingKeys(km.Bottom), "跳转到顶部 / 底部"},
					{formatBindingKeys(km.HalfPageDown) + " · " + formatBindingKeys(km.HalfPageUp), "向下 / 向上翻半页"},
					{formatBindingKeys(km.SwitchPane), "在左栏分组树与右栏预览之间切换焦点"},
				},
			},
			{
				heading: "分组树折叠（Neovim 风格）",
				entries: []keyHelpEntry{
					{formatBindingKeys(km.Expand), "展开分组 / 进入子项 / 切到右栏预览"},
					{formatBindingKeys(km.Collapse), "折叠分组 / 子项跳回父分组 / 返回左栏"},
					{formatBindingKeys(km.ToggleFold), "切换分组折叠或展开仓库详情"},
					{formatBindingKeys(km.OpenAllFolds) + " · " + formatBindingKeys(km.CloseAllFolds), "全部展开 / 全部折叠分组"},
				},
			},
			{
				heading: "搜索、多选、脚本与刷新",
				entries: []keyHelpEntry{
					{formatBindingKeys(km.Search), "实时搜索路径、描述、标签或远端（自动展开命中组）"},
					{formatBindingKeys(km.LiveGrep), "跨仓实时代码搜索（rg · Tab 切当前仓/全工作区 · Ctrl+e 跳转 $EDITOR）"},
					{formatBindingKeys(km.ToggleSelect) + " · " + formatBindingKeys(km.SelectGroup), "勾选/取消当前仓或分组 · 整组全选（Esc 清空）"},
					{formatBindingKeys(km.RunScript) + " · " + formatBindingKeys(km.RunScriptAll), "脚本选择器：当前仓(多选) / 全工作区所有仓（弹窗内 Tab 切范围）"},
					{formatBindingKeys(km.OpenActions), "打开单仓 / 批量操作菜单弹窗"},
					{formatBindingKeys(km.OpenGitTool), fmt.Sprintf("用外部工具（%s，未装则自动降级 gitui/tig/shell）打开仓库", gitTool)},
					{formatBindingKeys(km.SyncRepo) + " · " + formatBindingKeys(km.SyncAll), "快进当前仓 / 全工作区安全同步（需确认）"},
					{formatBindingKeys(km.RescanRepo) + " · " + formatBindingKeys(km.RescanAll), "重扫当前仓 / 全工作区本地重扫（绕过缓存、不联网）"},
					{formatBindingKeys(km.FetchRepo) + " · " + formatBindingKeys(km.FetchAll), "拉取当前仓 / 全工作区后台异步 fetch（需确认，Ctrl+x 取消）"},
					{formatBindingKeys(km.InitRepo) + " · " + formatBindingKeys(km.ToggleMissing), "按需克隆当前仓 / 显隐未克隆分组"},
					{formatBindingKeys(km.ToggleDirty) + " · " + formatBindingKeys(km.Quit), "仅看有改动 / 退出"},
				},
			},
		}
	}
	return []keyHelpSection{
		{
			heading: "Navigation & Panes",
			entries: []keyHelpEntry{
				{formatBindingKeys(km.Down) + " · " + formatBindingKeys(km.Up), "Move cursor / scroll preview"},
				{formatBindingKeys(km.Top) + " · " + formatBindingKeys(km.Bottom), "Jump to top / bottom"},
				{formatBindingKeys(km.HalfPageDown) + " · " + formatBindingKeys(km.HalfPageUp), "Scroll half-page down / up"},
				{formatBindingKeys(km.SwitchPane), "Switch focus between tree pane and preview pane"},
			},
		},
		{
			heading: "Tree Folding (Neovim-style)",
			entries: []keyHelpEntry{
				{formatBindingKeys(km.Expand), "Expand group / enter first repo / focus preview"},
				{formatBindingKeys(km.Collapse), "Collapse group / jump to parent group / focus tree"},
				{formatBindingKeys(km.ToggleFold), "Toggle group fold or repository details"},
				{formatBindingKeys(km.OpenAllFolds) + " · " + formatBindingKeys(km.CloseAllFolds), "Expand all / collapse all groups"},
			},
		},
		{
			heading: "Search, Batch, Scripts & Refresh",
			entries: []keyHelpEntry{
				{formatBindingKeys(km.Search), "Live search path, description, tags, or remote"},
				{formatBindingKeys(km.LiveGrep), "Cross-repo live code grep (rg · Tab scope · Ctrl+e $EDITOR)"},
				{formatBindingKeys(km.ToggleSelect) + " · " + formatBindingKeys(km.SelectGroup), "Toggle selection / select whole group (Esc clears)"},
				{formatBindingKeys(km.RunScript) + " · " + formatBindingKeys(km.RunScriptAll), "Script picker: current/selected vs all workspace repos (Tab toggles)"},
				{formatBindingKeys(km.OpenActions), "Open single-repo or batch actions modal"},
				{formatBindingKeys(km.OpenGitTool), fmt.Sprintf("Open repo in %s (auto-falls back to gitui/tig/shell)", gitTool)},
				{formatBindingKeys(km.SyncRepo) + " · " + formatBindingKeys(km.SyncAll), "Fast-forward repo / workspace sync --skip-blocked (confirm)"},
				{formatBindingKeys(km.RescanRepo) + " · " + formatBindingKeys(km.RescanAll), "Rescan repo / full local rescan (bypass cache, offline)"},
				{formatBindingKeys(km.FetchRepo) + " · " + formatBindingKeys(km.FetchAll), "Fetch repo / async workspace fetch (confirm, Ctrl+x cancel)"},
				{formatBindingKeys(km.InitRepo) + " · " + formatBindingKeys(km.ToggleMissing), "Clone missing repo / toggle missing group"},
				{formatBindingKeys(km.ToggleDirty) + " · " + formatBindingKeys(km.Quit), "Toggle dirty-only / quit"},
			},
		},
	}
}

// RenderBrowserFooter builds a concise dynamic shortcut hint bar from the active KeyMap.
func RenderBrowserFooter(l i18n.Language, km TUIKeyMap, gitTool string) string {
	if gitTool == "" {
		gitTool = config.DefaultTUIGitTool
	}
	if l == i18n.Language("zh-CN") {
		return fmt.Sprintf("[%s/%s]移动 [%s/%s]折叠展开 [%s]切栏 [%s]%s [%s]同步 [%s]全量同步 [%s]克隆 [%s]搜索 [%s]未克隆 [%s]速查 [%s]退出",
			primaryKey(km.Down), primaryKey(km.Up),
			primaryKey(km.Collapse), primaryKey(km.Expand),
			primaryKey(km.SwitchPane),
			primaryKey(km.OpenGitTool), gitTool,
			primaryKey(km.SyncRepo), primaryKey(km.SyncAll),
			primaryKey(km.InitRepo), primaryKey(km.Search),
			primaryKey(km.ToggleMissing), primaryKey(km.Help), primaryKey(km.Quit),
		)
	}
	return fmt.Sprintf("[%s/%s]move [%s/%s]fold [%s]pane [%s]%s [%s]sync [%s]sync-all [%s]init [%s]search [%s]missing [%s]help [%s]quit",
		primaryKey(km.Down), primaryKey(km.Up),
		primaryKey(km.Collapse), primaryKey(km.Expand),
		primaryKey(km.SwitchPane),
		primaryKey(km.OpenGitTool), gitTool,
		primaryKey(km.SyncRepo), primaryKey(km.SyncAll),
		primaryKey(km.InitRepo), primaryKey(km.Search),
		primaryKey(km.ToggleMissing), primaryKey(km.Help), primaryKey(km.Quit),
	)
}

type browserFooterContext struct {
	inPreview     bool
	onGroup       bool
	onMissing     bool
	onDirLink     bool
	onRuntime     bool
	onRepo        bool
	selectedCount int
	bgRunning     bool
}

type footerAction uint8

const (
	footerActionNone footerAction = iota
	footerActionOpenActions
	footerActionRunScript
	footerActionToggleSelect
	footerActionClearSelect
	footerActionRescanAll
	footerActionFocusTree
	footerActionOpenGitTool
	footerActionToggleFold
	footerActionCollapse
	footerActionSearch
	footerActionLiveGrep
	footerActionInitRepo
	footerActionRescanRepo
	footerActionCancelTask
	footerActionHelp
	footerActionQuit
)

type footerKeyPair struct {
	k      string
	d      string
	action footerAction
}

func buildFooterContextPairs(km TUIKeyMap, gitTool string, ctx browserFooterContext, lbl func(zh, en string) string) []footerKeyPair {
	switch {
	case ctx.selectedCount > 0:
		return []footerKeyPair{
			{k: primaryKey(km.OpenActions), d: lbl(fmt.Sprintf("批量操作(%d)", ctx.selectedCount), fmt.Sprintf("batch(%d)", ctx.selectedCount)), action: footerActionOpenActions},
			{k: primaryKey(km.RunScript) + "/" + primaryKey(km.RunScriptAll), d: lbl("脚本", "scripts"), action: footerActionRunScript},
			{k: primaryKey(km.ToggleSelect), d: lbl("勾选", "select"), action: footerActionToggleSelect},
			{k: "Esc", d: lbl("清空选择", "clear"), action: footerActionClearSelect},
			{k: primaryKey(km.RescanAll), d: lbl("全量重扫", "rescan-all"), action: footerActionRescanAll},
		}
	case ctx.inPreview:
		items := []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("滚动预览", "scroll")},
			{k: primaryKey(km.Collapse) + "/1", d: lbl("回左栏", "tree"), action: footerActionFocusTree},
		}
		if ctx.onDirLink {
			items = append(items, footerKeyPair{k: primaryKey(km.LiveGrep), d: lbl("搜代码", "grep"), action: footerActionLiveGrep})
		} else if ctx.onRepo && !ctx.onMissing {
			items = append(items, footerKeyPair{k: primaryKey(km.OpenGitTool), d: gitTool, action: footerActionOpenGitTool})
		}
		if ctx.onRepo {
			items = append(items, footerKeyPair{k: primaryKey(km.OpenActions), d: lbl("操作", "actions"), action: footerActionOpenActions})
		}
		return items
	case ctx.onGroup:
		return []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("移动", "move")},
			{k: primaryKey(km.Collapse) + "/" + primaryKey(km.Expand), d: lbl("折叠/展开", "fold"), action: footerActionToggleFold},
			{k: primaryKey(km.ToggleSelect), d: lbl("全选组", "select-group"), action: footerActionToggleSelect},
			{k: primaryKey(km.RunScript) + "/" + primaryKey(km.RunScriptAll), d: lbl("脚本", "scripts"), action: footerActionRunScript},
			{k: primaryKey(km.RescanAll) + "/" + primaryKey(km.FetchAll), d: lbl("重扫/拉取", "rescan/fetch"), action: footerActionRescanAll},
			{k: primaryKey(km.Search), d: lbl("搜索", "search"), action: footerActionSearch},
		}
	case ctx.onMissing:
		return []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("移动", "move")},
			{k: primaryKey(km.InitRepo), d: lbl("克隆", "init"), action: footerActionInitRepo},
			{k: primaryKey(km.ToggleSelect), d: lbl("勾选", "select"), action: footerActionToggleSelect},
			{k: primaryKey(km.OpenActions), d: lbl("操作", "actions"), action: footerActionOpenActions},
			{k: primaryKey(km.Collapse), d: lbl("回父组", "parent"), action: footerActionCollapse},
			{k: primaryKey(km.Search), d: lbl("搜索", "search"), action: footerActionSearch},
		}
	case ctx.onDirLink:
		return []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("移动", "move")},
			{k: primaryKey(km.LiveGrep), d: lbl("搜代码", "grep"), action: footerActionLiveGrep},
			{k: primaryKey(km.OpenActions), d: lbl("操作", "actions"), action: footerActionOpenActions},
			{k: primaryKey(km.RescanRepo), d: lbl("重扫", "rescan"), action: footerActionRescanRepo},
			{k: primaryKey(km.Collapse), d: lbl("回父组", "parent"), action: footerActionCollapse},
			{k: primaryKey(km.Search), d: lbl("搜索", "search"), action: footerActionSearch},
		}
	case ctx.onRuntime:
		return []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("移动", "move")},
			{k: primaryKey(km.OpenGitTool), d: gitTool, action: footerActionOpenGitTool},
			{k: primaryKey(km.OpenActions), d: lbl("操作", "actions"), action: footerActionOpenActions},
			{k: primaryKey(km.RescanRepo) + "/" + primaryKey(km.FetchRepo), d: lbl("重扫/拉取", "rescan/fetch"), action: footerActionRescanRepo},
			{k: primaryKey(km.Search), d: lbl("搜索", "search"), action: footerActionSearch},
		}
	case ctx.onRepo:
		return []footerKeyPair{
			{k: primaryKey(km.Down) + "/" + primaryKey(km.Up), d: lbl("移动", "move")},
			{k: primaryKey(km.OpenGitTool), d: gitTool, action: footerActionOpenGitTool},
			{k: primaryKey(km.OpenActions), d: lbl("操作", "actions"), action: footerActionOpenActions},
			{k: primaryKey(km.RunScript) + "/" + primaryKey(km.RunScriptAll), d: lbl("脚本", "scripts"), action: footerActionRunScript},
			{k: primaryKey(km.ToggleSelect), d: lbl("勾选", "select"), action: footerActionToggleSelect},
			{k: primaryKey(km.RescanRepo) + "/" + primaryKey(km.RescanAll), d: lbl("刷新", "refresh"), action: footerActionRescanRepo},
			{k: primaryKey(km.Search), d: lbl("筛仓", "filter"), action: footerActionSearch},
			{k: primaryKey(km.LiveGrep), d: lbl("搜代码", "grep"), action: footerActionLiveGrep},
		}
	default:
		return []footerKeyPair{
			{k: primaryKey(km.Search), d: lbl("搜索", "search"), action: footerActionSearch},
			{k: primaryKey(km.LiveGrep), d: lbl("搜代码", "grep"), action: footerActionLiveGrep},
		}
	}
}

func buildAllFooterItems(l i18n.Language, km TUIKeyMap, gitTool string, ctx browserFooterContext) []footerKeyPair {
	if gitTool == "" {
		gitTool = config.DefaultTUIGitTool
	}
	isZH := l == i18n.Language("zh-CN")
	lbl := func(zh, en string) string {
		if isZH {
			return zh
		}
		return en
	}
	items := buildFooterContextPairs(km, gitTool, ctx, lbl)
	if ctx.bgRunning {
		items = append(items, footerKeyPair{k: primaryKey(km.CancelTask), d: lbl("取消后台任务", "cancel"), action: footerActionCancelTask})
	}
	items = append(items,
		footerKeyPair{k: primaryKey(km.Help), d: lbl("速查", "help"), action: footerActionHelp},
		footerKeyPair{k: primaryKey(km.Quit), d: lbl("退出", "quit"), action: footerActionQuit},
	)
	return items
}

// RenderStyledBrowserFooter builds a context-aware lazygit-style footer bar that hides
// shortcuts inapplicable to the currently focused row, pane, or selection state.
func RenderStyledBrowserFooter(l i18n.Language, km TUIKeyMap, gitTool string, ctx browserFooterContext, th tuiTheme) string {
	items := buildAllFooterItems(l, km, gitTool, ctx)
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = renderKeyCapPair(it.k, it.d, th)
	}
	return " " + strings.Join(parts, "  ")
}

func footerActionAtX(l i18n.Language, km TUIKeyMap, gitTool string, ctx browserFooterContext, maxW, clickX int) footerAction {
	if clickX < 1 || clickX >= maxW {
		return footerActionNone
	}
	items := buildAllFooterItems(l, km, gitTool, ctx)
	col := 1
	for _, it := range items {
		w := lipgloss.Width(it.k) + 1 + lipgloss.Width(it.d)
		if clickX >= col && clickX < col+w {
			return it.action
		}
		col += w + 2
		if col >= maxW {
			break
		}
	}
	return footerActionNone
}
