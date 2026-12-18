package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"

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
	Search        key.Binding
	ToggleDirty   key.Binding
	ToggleMissing key.Binding
	OpenGitTool   key.Binding
	SyncRepo      key.Binding
	SyncAll       key.Binding
	InitRepo      key.Binding
	RescanRepo    key.Binding
	FetchAll      key.Binding
	Help          key.Binding
	Back          key.Binding
	Quit          key.Binding
}

// DefaultTUIKeyMap returns Neovim / LazyVim-aligned default bindings.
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
		ToggleFold:    key.NewBinding(key.WithKeys("enter", " ", "za")),
		OpenAllFolds:  key.NewBinding(key.WithKeys("zR")),
		CloseAllFolds: key.NewBinding(key.WithKeys("zM")),
		SwitchPane:    key.NewBinding(key.WithKeys("tab", "ctrl+l", "ctrl+h")),
		Search:        key.NewBinding(key.WithKeys("/")),
		ToggleDirty:   key.NewBinding(key.WithKeys("d")),
		ToggleMissing: key.NewBinding(key.WithKeys("m")),
		OpenGitTool:   key.NewBinding(key.WithKeys("g")),
		SyncRepo:      key.NewBinding(key.WithKeys("s")),
		SyncAll:       key.NewBinding(key.WithKeys("S")),
		InitRepo:      key.NewBinding(key.WithKeys("i")),
		RescanRepo:    key.NewBinding(key.WithKeys("r")),
		FetchAll:      key.NewBinding(key.WithKeys("f")),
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
		"search":        &km.Search,
		"toggleDirty":   &km.ToggleDirty,
		"toggleMissing": &km.ToggleMissing,
		"openGitTool":   &km.OpenGitTool,
		"syncRepo":      &km.SyncRepo,
		"syncAll":       &km.SyncAll,
		"initRepo":      &km.InitRepo,
		"rescanRepo":    &km.RescanRepo,
		"fetchAll":      &km.FetchAll,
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
	if gitTool == "" {
		gitTool = config.DefaultTUIGitTool
	}
	isZH := l == i18n.Language("zh-CN")
	title := "Control Tower Keybindings (active)"
	closeHint := "Press ? / Esc / q to close · customize via tui.keys in agent-repos.local.yaml"
	if isZH {
		title = "控制塔快捷键速查（当前生效）"
		closeHint = "按 ? / Esc / q 关闭 · 可在 agent-repos.local.yaml 的 tui.keys 中自定义"
	}

	sections := buildKeyHelpSections(isZH, km, gitTool)
	lines := []string{
		pal.render(pal.title, title),
		pal.render(pal.dim, strings.Repeat("─", min(max(20, width), 76))),
	}
	for _, sec := range sections {
		lines = append(lines, "", pal.render(pal.header, sec.heading))
		for _, item := range sec.entries {
			lines = append(lines, fmt.Sprintf("  %-18s %s", item.keys, item.desc))
		}
	}
	lines = append(lines, "", pal.render(pal.dim, closeHint))
	return strings.Join(lines, "\n")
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
				heading: "搜索、筛选与多仓操作",
				entries: []keyHelpEntry{
					{formatBindingKeys(km.Search), "实时搜索路径、描述、标签或远端（自动展开命中组）"},
					{formatBindingKeys(km.ToggleDirty), "仅看有改动/待处理仓库"},
					{formatBindingKeys(km.ToggleMissing), "显示或隐藏未克隆（missing）分组"},
					{formatBindingKeys(km.OpenGitTool), fmt.Sprintf("用外部工具（%s）打开当前仓库，退出后单仓秒刷", gitTool)},
					{formatBindingKeys(km.SyncRepo) + " · " + formatBindingKeys(km.SyncAll), "安全快进当前仓 / 全量 sync --skip-blocked"},
					{formatBindingKeys(km.InitRepo), "按需克隆（init）当前未检出仓库"},
					{formatBindingKeys(km.RescanRepo) + " · " + formatBindingKeys(km.FetchAll), "重扫当前仓 / 刷新全部远端跟踪分支"},
					{formatBindingKeys(km.Back) + " · " + formatBindingKeys(km.Quit), "返回概览菜单 / 退出"},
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
			heading: "Search, Filter & Actions",
			entries: []keyHelpEntry{
				{formatBindingKeys(km.Search), "Live search path, description, tags, or remote"},
				{formatBindingKeys(km.ToggleDirty), "Toggle attention/dirty repositories only"},
				{formatBindingKeys(km.ToggleMissing), "Toggle missing/uncloned repositories group"},
				{formatBindingKeys(km.OpenGitTool), fmt.Sprintf("Open repository in %s (single-repo rescan on return)", gitTool)},
				{formatBindingKeys(km.SyncRepo) + " · " + formatBindingKeys(km.SyncAll), "Fast-forward current repo / workspace sync --skip-blocked"},
				{formatBindingKeys(km.InitRepo), "Initialize/clone selected missing repository"},
				{formatBindingKeys(km.RescanRepo) + " · " + formatBindingKeys(km.FetchAll), "Rescan current repo / fetch all remotes"},
				{formatBindingKeys(km.Back) + " · " + formatBindingKeys(km.Quit), "Return to dashboard / quit"},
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
