package config

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	// DefaultTUIGitTool is the default external Git TUI launched by the TUI openGitTool shortcut.
	DefaultTUIGitTool = "lazygit"
	// TUIStartDashboard opens the interactive menu on the summary/action dashboard (default).
	TUIStartDashboard = "dashboard"
	// TUIStartBrowser opens the interactive menu directly in the two-pane control tower browser.
	TUIStartBrowser = "browser"
)

// TUIKeyActionNames lists every customizable TUI action key name accepted under `tui.keys`.
var TUIKeyActionNames = []string{
	"up",
	"down",
	"top",
	"bottom",
	"halfPageDown",
	"halfPageUp",
	"expand",
	"collapse",
	"toggleFold",
	"openAllFolds",
	"closeAllFolds",
	"switchPane",
	"toggleSelect",
	"selectGroup",
	"search",
	"liveGrep",
	"toggleDirty",
	"toggleMissing",
	"openGitTool",
	"openActions",
	"runScript",
	"runScriptAll",
	"syncRepo",
	"syncAll",
	"initRepo",
	"rescanRepo",
	"rescanAll",
	"fetchRepo",
	"fetchAll",
	"cancelTask",
	"help",
	"back",
	"quit",
}

// TUIConfig holds machine-local / user-global TUI preferences (git tool command, initial view, mouse toggle, and custom key overrides).
type TUIConfig struct {
	GitTool   []string            `json:"gitTool,omitempty"`
	StartView string              `json:"startView,omitempty"`
	Mouse     *bool               `json:"mouse,omitempty"`
	Keys      map[string][]string `json:"keys,omitempty"`
}

// MouseEnabled reports whether TUI mouse support is enabled (defaults to true).
func (c TUIConfig) MouseEnabled() bool {
	if c.Mouse == nil {
		return true
	}
	return *c.Mouse
}

// DefaultTUIConfig returns the default TUI settings before applying global or workspace-local overrides.
func DefaultTUIConfig() TUIConfig {
	enabled := true
	return TUIConfig{
		GitTool:   []string{DefaultTUIGitTool},
		StartView: TUIStartDashboard,
		Mouse:     &enabled,
		Keys:      map[string][]string{},
	}
}

// LoadTUIConfig loads merged TUI configuration (defaults -> global config -> workspace agent-repos.local.yaml).
func LoadTUIConfig(root string) (TUIConfig, error) {
	return LoadTUIConfigContext(context.Background(), root)
}

// LoadTUIConfigContext is the context-aware variant of LoadTUIConfig.
func LoadTUIConfigContext(ctx context.Context, root string) (TUIConfig, error) {
	cfg := DefaultTUIConfig()
	globalPath, err := GlobalConfigPath()
	if err != nil {
		return TUIConfig{}, err
	}
	if err := loadTUIConfigLayer(ctx, globalPath, "", false, &cfg); err != nil {
		return TUIConfig{}, err
	}
	if root != "" {
		localPath := filepath.Join(root, LocalName)
		if err := loadTUIConfigLayer(ctx, localPath, root, true, &cfg); err != nil {
			return TUIConfig{}, err
		}
	}
	return cfg, nil
}

func loadTUIConfigLayer(ctx context.Context, file, gitRoot string, requireUntracked bool, dst *TUIConfig) error {
	if !gitx.Exists(file) {
		return nil
	}
	doc, _, err := readConfigFileContext(ctx, file, gitRoot, requireUntracked)
	if err != nil {
		return err
	}
	node := manifest.FindMappingNode(doc.Content[0], "tui")
	if node == nil {
		return nil
	}
	layer, err := parseTUINode(file, node)
	if err != nil {
		return err
	}
	mergeTUIConfig(dst, layer)
	return nil
}

func mergeTUIConfig(dst *TUIConfig, src TUIConfig) {
	if len(src.GitTool) > 0 {
		dst.GitTool = append([]string(nil), src.GitTool...)
	}
	if src.StartView != "" {
		dst.StartView = src.StartView
	}
	if src.Mouse != nil {
		v := *src.Mouse
		dst.Mouse = &v
	}
	if dst.Keys == nil {
		dst.Keys = map[string][]string{}
	}
	for action, keys := range src.Keys {
		dst.Keys[action] = append([]string(nil), keys...)
	}
}

func parseTUINode(file string, node *yaml.Node) (TUIConfig, error) {
	var out TUIConfig
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return out, nil
	}
	if node.Kind != yaml.MappingNode {
		return out, fmt.Errorf("%s: tui must be a mapping", file)
	}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		k, v := node.Content[i].Value, node.Content[i+1]
		if seen[k] {
			return out, fmt.Errorf("%s: duplicate tui field %q", file, k)
		}
		seen[k] = true
		switch k {
		case "gitTool":
			args, err := parseTUIGitToolNode(file, v)
			if err != nil {
				return out, err
			}
			out.GitTool = args
		case "startView":
			sv, err := parseTUIStartViewNode(file, v)
			if err != nil {
				return out, err
			}
			out.StartView = sv
		case "mouse":
			mv, err := parseTUIMouseNode(file, v)
			if err != nil {
				return out, err
			}
			out.Mouse = mv
		case "keys":
			keys, err := parseTUIKeysNode(file, v)
			if err != nil {
				return out, err
			}
			out.Keys = keys
		default:
			return out, fmt.Errorf("%s: unknown tui field %q", file, k)
		}
	}
	return out, nil
}

func parseTUIGitToolNode(file string, node *yaml.Node) ([]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: tui.gitTool must be a string or string list", file)
		}
		v := strings.TrimSpace(node.Value)
		if v == "" {
			return nil, nil
		}
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("%s: tui.gitTool contains control characters", file)
		}
		return []string{v}, nil
	case yaml.SequenceNode:
		args := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
				return nil, fmt.Errorf("%s: tui.gitTool entries must be strings", file)
			}
			v := strings.TrimSpace(item.Value)
			if v == "" || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("%s: tui.gitTool entries must be non-empty safe strings", file)
			}
			args = append(args, v)
		}
		if len(args) == 0 {
			return nil, fmt.Errorf("%s: tui.gitTool list cannot be empty", file)
		}
		return args, nil
	default:
		return nil, fmt.Errorf("%s: tui.gitTool must be a string or string list", file)
	}
}

func parseTUIStartViewNode(file string, node *yaml.Node) (string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return "", nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != yamlTagStr {
		return "", fmt.Errorf("%s: tui.startView must be %q or %q", file, TUIStartDashboard, TUIStartBrowser)
	}
	v := strings.TrimSpace(strings.ToLower(node.Value))
	if v == "" {
		return "", nil
	}
	if v != TUIStartDashboard && v != TUIStartBrowser {
		return "", fmt.Errorf("%s: invalid tui.startView %q (expected %q or %q)", file, node.Value, TUIStartDashboard, TUIStartBrowser)
	}
	return v, nil
}

func parseTUIMouseNode(file string, node *yaml.Node) (*bool, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return nil, fmt.Errorf("%s: tui.mouse must be a boolean (true or false)", file)
	}
	v := strings.EqualFold(strings.TrimSpace(node.Value), "true")
	return &v, nil
}

func parseTUIKeysNode(file string, node *yaml.Node) (map[string][]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: tui.keys must be a mapping", file)
	}
	out := make(map[string][]string, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		action, v := node.Content[i].Value, node.Content[i+1]
		if !slices.Contains(TUIKeyActionNames, action) {
			return nil, fmt.Errorf("%s: unknown tui.keys action %q", file, action)
		}
		if _, dup := out[action]; dup {
			return nil, fmt.Errorf("%s: duplicate tui.keys action %q", file, action)
		}
		keys, err := parseTUIKeyBindingList(file, action, v)
		if err != nil {
			return nil, err
		}
		out[action] = keys
	}
	return out, nil
}

func parseTUIKeyBindingList(file, action string, node *yaml.Node) ([]string, error) {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag == yamlTagNull {
			return nil, nil
		}
		if node.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: tui.keys.%s must be a key string or list of key strings", file, action)
		}
		k := normalizeTUIKeySpec(node.Value)
		if k == "" {
			return nil, fmt.Errorf("%s: tui.keys.%s cannot be empty", file, action)
		}
		return []string{k}, nil
	case yaml.SequenceNode:
		keys := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
				return nil, fmt.Errorf("%s: tui.keys.%s entries must be strings", file, action)
			}
			k := normalizeTUIKeySpec(item.Value)
			if k == "" {
				return nil, fmt.Errorf("%s: tui.keys.%s entries cannot be empty", file, action)
			}
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			return nil, fmt.Errorf("%s: tui.keys.%s cannot be empty", file, action)
		}
		return keys, nil
	default:
		return nil, fmt.Errorf("%s: tui.keys.%s must be a string or string list", file, action)
	}
}

func normalizeTUIKeySpec(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	if strings.EqualFold(s, "space") {
		return " "
	}
	// Preserve case for single letters or multi-key chords like "S", "G", "zR", "zM",
	// while normalizing modifier/special key names such as "Ctrl+D" or "Enter".
	lower := strings.ToLower(s)
	switch lower {
	case "enter", "esc", "tab", "shift+tab", "up", "down", "left", "right", "pgup", "pgdown", "home", "end", "backspace":
		return lower
	}
	if strings.HasPrefix(lower, "ctrl+") || strings.HasPrefix(lower, "alt+") {
		return lower
	}
	return s
}
