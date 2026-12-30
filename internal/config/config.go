package config

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

const (
	keyViewBase    = "view.baseDir"
	keyViewMode    = "view.parentMode"
	keyViewBranch  = "view.branchTemplate"
	keyConcurrency = "exec.concurrency"
	// LocalName is the untracked workspace-local configuration filename.
	LocalName                     = "agent-repos.local.yaml"
	keyLogsKeep                   = "logs.keep"
	keyLogsMaxAge                 = "logs.maxAge"
	keyScanTimeout                = "scan.timeout"
	keyScanConcurrency            = "scan.concurrency"
	keyScanCacheTTL               = "scan.cacheTTL"
	keyTelemetryEnabled           = "telemetry.enabled"
	keyTelemetryDir               = "telemetry.dir"
	keyCloneRecursive             = "clone.recursive"
	keyMaxTokens                  = "ui.maxTokens"
	keyContextMaxInstructionChars = "context.maxInstructionChars"
	keyContextMaxSkills           = "context.maxSkills"
	keyContextMaxSkillDescChars   = "context.maxSkillDescChars"
	prefAuto                      = "auto"
	// DefaultContextMaxInstructionChars is the default character cap for instruction docs in `agent-repos context`.
	DefaultContextMaxInstructionChars = 6000
	// DefaultContextMaxSkills is the default max project-level skills listed per repo in `agent-repos context`.
	DefaultContextMaxSkills = 20
	// DefaultContextMaxSkillDescChars is the default character cap for each skill description in `agent-repos context`.
	DefaultContextMaxSkillDescChars = 160
	// EnvContextMaxInstructionChars overrides context.maxInstructionChars.
	EnvContextMaxInstructionChars = "AGENT_REPOS_CONTEXT_MAX_INSTRUCTION_CHARS"
	// EnvContextMaxSkills overrides context.maxSkills.
	EnvContextMaxSkills = "AGENT_REPOS_CONTEXT_MAX_SKILLS"
	// EnvContextMaxSkillDescChars overrides context.maxSkillDescChars.
	EnvContextMaxSkillDescChars = "AGENT_REPOS_CONTEXT_MAX_SKILL_DESC_CHARS"
	// DefaultScanTimeout is the default per-repository Git inspection timeout.
	DefaultScanTimeout = 15 * time.Second
	// EnvScanTimeout is the environment variable overriding scan.timeout.
	EnvScanTimeout = "AGENT_REPOS_SCAN_TIMEOUT"
	// EnvScanConcurrency is the environment variable overriding scan.concurrency.
	EnvScanConcurrency = "AGENT_REPOS_SCAN_CONCURRENCY"
	// EnvScanCacheTTL is the environment variable overriding scan.cacheTTL.
	EnvScanCacheTTL = "AGENT_REPOS_SCAN_CACHE_TTL"
	// EnvCloneRecursive is the environment variable overriding clone.recursive.
	EnvCloneRecursive = "AGENT_REPOS_CLONE_RECURSIVE"
)

//go:embed agent-repos.local.example.yaml
var localTemplate []byte

// Keys lists all supported configuration keys for config get/set/unset.
var Keys = []string{
	"model", "commitCommand", "resolveCommand", "commitPrompt", "resolvePrompt", "syncPrompt",
	"sync.fetchOnStart", "sync.mode", "sync.missing", "sync.push", keyCloneRecursive, keyScanTimeout, keyScanConcurrency, keyScanCacheTTL, keyConcurrency, keyLogsKeep, keyLogsMaxAge,
	"ui.language", "ui.style", "ui.theme", "ui.icons", "ui.columns", "ui.showMissing", "ui.showClean", "ui.progress", keyMaxTokens,
	keyContextMaxInstructionChars, keyContextMaxSkills, keyContextMaxSkillDescChars,
	keyTelemetryEnabled, keyTelemetryDir,
	keyViewBase, keyViewMode, keyViewBranch,
}

// ParseScanCacheTTL parses an optional read-only scan cache TTL duration (e.g. "2m", "5m",
// or "0" to disable). Empty string or "0" resolves to 0 (disabled by default).
func ParseScanCacheTTL(raw string) (time.Duration, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q (expected non-negative duration like 2m, 5m, or 0 to disable)", raw)
	}
	return d, nil
}

// ParseScanConcurrency parses a per-machine local scan concurrency value ("auto" or 1-32).
// Empty string or "auto" resolves to gitx.DefaultLocalConcurrency().
func ParseScanConcurrency(raw string) (int, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == prefAuto {
		return gitx.DefaultLocalConcurrency(), nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 32 {
		return 0, fmt.Errorf("expected auto or integer between 1 and 32 (got %q)", raw)
	}
	return n, nil
}

// ParseScanTimeout parses a per-repository scan timeout value (Go duration such as "15s",
// "500ms", or "0" to disable timeouts). Empty string resolves to DefaultScanTimeout.
func ParseScanTimeout(raw string) (time.Duration, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return DefaultScanTimeout, nil
	}
	if v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q (expected non-negative duration like 15s, 500ms, or 0 to disable)", raw)
	}
	return d, nil
}

// Preferences lists enum choices used by the settings UI.
var Preferences = manifest.Preferences

// ValidatePref checks both shared and trusted-only preferences.
func ValidatePref(key, value string) error {
	switch key {
	case keyMaxTokens:
		return validateNonNegativeInt(key, value, "expected non-negative integer (e.g. 2000, or 0 to disable)")
	case keyScanTimeout:
		return wrapPrefErr(key, func() error { _, err := ParseScanTimeout(value); return err })
	case keyScanConcurrency:
		return wrapPrefErr(key, func() error { _, err := ParseScanConcurrency(value); return err })
	case keyScanCacheTTL:
		return wrapPrefErr(key, func() error { _, err := ParseScanCacheTTL(value); return err })
	case keyLogsKeep:
		return validateBoundedInt(key, value, 1, 500)
	case keyLogsMaxAge:
		return wrapPrefErr(key, func() error { _, err := runstate.ParseMaxAge(value); return err })
	case keyTelemetryEnabled:
		v := strings.ToLower(strings.TrimSpace(value))
		if v != "" && v != "true" && v != "false" {
			return fmt.Errorf("%s: expected true or false", key)
		}
		return nil
	case keyTelemetryDir:
		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return fmt.Errorf("%s: invalid control character in directory path", key)
		}
		return nil
	}
	if strings.HasPrefix(key, "view.") || strings.HasPrefix(key, "ui.") || strings.HasPrefix(key, "exec.") || strings.HasPrefix(key, "context.") {
		return manifest.ValidateSharedPreference(key, value)
	}
	if allowed, ok := Preferences[key]; ok && value != "" && !slices.Contains(allowed, value) {
		return fmt.Errorf("%s: expected %s", key, strings.Join(allowed, ", "))
	}
	return nil
}

func wrapPrefErr(key string, fn func() error) error {
	if err := fn(); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func validateNonNegativeInt(key, value, hint string) error {
	v := strings.TrimSpace(value)
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fmt.Errorf("%s: %s", key, hint)
	}
	return nil
}

func validateBoundedInt(key, value string, minVal, maxVal int) error {
	v := strings.TrimSpace(value)
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minVal || n > maxVal {
		return fmt.Errorf("%s: expected integer between %d and %d", key, minVal, maxVal)
	}
	return nil
}

// GlobalConfigPath resolves the user-level global configuration file path.
func GlobalConfigPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGENT_REPOS_CONFIG")); override != "" {
		return filepath.Abs(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "agent-repos", "config.yaml"), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "agent-repos", "config.yaml"), nil
}

// GlobalConfig reads and validates the user-level global configuration file.
func GlobalConfig() (*yaml.Node, map[string]string, string, error) {
	return GlobalConfigContext(context.Background())
}

// GlobalConfigContext is the context-aware variant of GlobalConfig.
func GlobalConfigContext(ctx context.Context) (*yaml.Node, map[string]string, string, error) {
	file, err := GlobalConfigPath()
	if err != nil {
		return nil, map[string]string{}, "", err
	}
	doc, values, err := readConfigFileContext(ctx, file, "", false)
	return doc, values, file, err
}

// GlobalTelemetryEnabled returns an explicit global telemetry.enabled preference,
// or nil when unset (allowing default local-only telemetry or env overrides).
func GlobalTelemetryEnabled() *bool {
	_, values, _, err := GlobalConfig()
	if err != nil {
		return nil
	}
	raw, ok := values[keyTelemetryEnabled]
	if !ok {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		b := true
		return &b
	case "false", "0", "no", "off":
		b := false
		return &b
	default:
		return nil
	}
}

// GlobalTelemetryDir returns an explicit global telemetry.dir preference, or empty when unset.
func GlobalTelemetryDir() string {
	_, values, _, err := GlobalConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(values[keyTelemetryDir])
}

// LocalConfig reads and validates the untracked workspace-local configuration file.
// Commands and model selection must not come from a tracked checkout.
func LocalConfig(root string) (*yaml.Node, map[string]string, error) {
	return LocalConfigContext(context.Background(), root)
}

// LocalConfigContext is the context-aware variant of LocalConfig.
func LocalConfigContext(ctx context.Context, root string) (*yaml.Node, map[string]string, error) {
	file := filepath.Join(root, LocalName)
	return readConfigFileContext(ctx, file, root, true)
}

// LocalLink describes an external local repository mounted via untracked agent-repos.local.yaml.
// Links are strictly local and never written to shared agent-repos.yaml or .gitignore.
type LocalLink struct {
	Key    string   // Virtual workspace-relative display/selector path (e.g. "external/other-repo")
	Dir    string   // Resolved absolute filesystem path on this machine
	Branch string   // Optional expected branch
	Remote string   // Optional remote alias/label override
	Desc   string   // Optional description
	Tags   []string // Optional tags
}

func expandHomePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, filepath.FromSlash(p[2:])), nil
	}
	return p, nil
}

func validateLinkKey(key string) error {
	if strings.IndexFunc(key, unicode.IsControl) >= 0 || !filepath.IsLocal(key) || path.Clean(key) != key || key == "." || strings.ContainsAny(key, "\\:*?[]\x00\r\n\t") || strings.HasPrefix(key, "@") || strings.HasPrefix(key, "!") {
		return fmt.Errorf("unsafe link key %q", key)
	}
	for part := range strings.SplitSeq(key, "/") {
		if strings.EqualFold(part, ".git") || strings.TrimSpace(part) != part {
			return fmt.Errorf("unsafe link key segment %q", part)
		}
	}
	return nil
}

func parseLinkTags(file, key string, fv *yaml.Node) ([]string, error) {
	if fv.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: link %q field %q must be a string list", file, key, "tags")
	}
	var tags []string
	for _, item := range fv.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return nil, fmt.Errorf("%s: link %q tags must contain strings", file, key)
		}
		if err := manifest.ValidateTag(item.Value); err != nil {
			return nil, fmt.Errorf("%s: link %q: %w", file, key, err)
		}
		tags = append(tags, item.Value)
	}
	return tags, nil
}

type parsedLinkSpec struct {
	rawPath string
	branch  string
	remote  string
	desc    string
	tags    []string
}

func parseLinkMapping(file, key string, vNode *yaml.Node) (parsedLinkSpec, error) {
	var spec parsedLinkSpec
	fieldSeen := map[string]bool{}
	for j := 0; j < len(vNode.Content); j += 2 {
		fk, fv := vNode.Content[j].Value, vNode.Content[j+1]
		if fieldSeen[fk] {
			return spec, fmt.Errorf("%s: link %q duplicate field %q", file, key, fk)
		}
		fieldSeen[fk] = true
		if fk == "tags" {
			parsedTags, err := parseLinkTags(file, key, fv)
			if err != nil {
				return spec, err
			}
			spec.tags = append(spec.tags, parsedTags...)
			continue
		}
		if fv.Kind != yaml.ScalarNode || fv.Tag != "!!str" {
			return spec, fmt.Errorf("%s: link %q field %q must be a string", file, key, fk)
		}
		switch fk {
		case "path":
			spec.rawPath = fv.Value
		case "branch":
			spec.branch = strings.TrimSpace(fv.Value)
		case "remote":
			spec.remote = strings.TrimSpace(fv.Value)
		case "desc":
			spec.desc = strings.TrimSpace(fv.Value)
		default:
			return spec, fmt.Errorf("%s: link %q unknown field %q", file, key, fk)
		}
	}
	return spec, nil
}

func parseSingleLinkEntry(file, key string, vNode *yaml.Node) (LocalLink, error) {
	var spec parsedLinkSpec
	var err error
	switch vNode.Kind {
	case yaml.ScalarNode:
		if vNode.Tag != "!!str" || strings.TrimSpace(vNode.Value) == "" {
			return LocalLink{}, fmt.Errorf("%s: link %q must specify an absolute path", file, key)
		}
		spec.rawPath = vNode.Value
	case yaml.MappingNode:
		spec, err = parseLinkMapping(file, key, vNode)
		if err != nil {
			return LocalLink{}, err
		}
	default:
		return LocalLink{}, fmt.Errorf("%s: link %q must be a path string or mapping", file, key)
	}

	expanded, err := expandHomePath(spec.rawPath)
	if err != nil {
		return LocalLink{}, fmt.Errorf("%s: link %q: %w", file, key, err)
	}
	if !filepath.IsAbs(expanded) {
		return LocalLink{}, fmt.Errorf("%s: link %q path %q must be an absolute path", file, key, spec.rawPath)
	}
	return LocalLink{
		Key:    key,
		Dir:    filepath.Clean(expanded),
		Branch: spec.branch,
		Remote: spec.remote,
		Desc:   spec.desc,
		Tags:   manifest.MergeTags(spec.tags),
	}, nil
}

func parseLinksNode(file string, node *yaml.Node) ([]LocalLink, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: links must be a mapping", file)
	}
	seen := map[string]bool{}
	var links []LocalLink
	for i := 0; i < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		key := strings.TrimSpace(kNode.Value)
		if err := validateLinkKey(key); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s: duplicate link %q", file, key)
		}
		seen[key] = true
		link, err := parseSingleLinkEntry(file, key, vNode)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].Key < links[j].Key })
	return links, nil
}

// LoadLocalLinks reads validated cross-directory external links from the workspace's
// untracked repos.local.yaml. Returns nil when repos.local.yaml does not exist.
func LoadLocalLinks(root string) ([]LocalLink, error) {
	return LoadLocalLinksContext(context.Background(), root)
}

// LoadLocalLinksContext is the context-aware variant of LoadLocalLinks.
func LoadLocalLinksContext(ctx context.Context, root string) ([]LocalLink, error) {
	file := filepath.Join(root, LocalName)
	if !gitx.Exists(file) {
		return nil, nil
	}
	doc, _, err := readConfigFileContext(ctx, file, root, true)
	if err != nil {
		return nil, err
	}
	node := manifest.FindMappingNode(doc.Content[0], "links")
	if node == nil {
		return nil, nil
	}
	return parseLinksNode(file, node)
}

func readConfigFile(file, gitRoot string, requireUntracked bool) (*yaml.Node, map[string]string, error) {
	return readConfigFileContext(context.Background(), file, gitRoot, requireUntracked)
}

func readConfigBytes(ctx context.Context, file, gitRoot string, requireUntracked bool) ([]byte, error) {
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return []byte("{}"), nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("unsafe %s", file)
	}
	if requireUntracked && gitRoot != "" {
		tracked, err := gitx.GitReadContext(ctx, gitRoot, "ls-files", "--stage", "--", LocalName)
		if err != nil {
			return nil, err
		}
		if tracked != "" {
			return nil, fmt.Errorf("%s must be untracked", file)
		}
	}
	return os.ReadFile(file)
}

func readConfigFileContext(ctx context.Context, file, gitRoot string, requireUntracked bool) (*yaml.Node, map[string]string, error) {
	data, err := readConfigBytes(ctx, file, gitRoot, requireUntracked)
	if err != nil {
		return nil, nil, err
	}
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s: expected one mapping", file)
	}
	values, err := parseConfigMapping(file, doc.Content[0], requireUntracked)
	if err != nil {
		return nil, nil, err
	}
	return &doc, values, nil
}

func parseConfigMapping(file string, mapping *yaml.Node, requireUntracked bool) (map[string]string, error) {
	values := map[string]string{}
	fields := mapping.Content
	sections := map[string]bool{}
	for i := 0; i < len(fields); i += 2 {
		key, value := fields[i].Value, fields[i+1]
		switch key {
		case "sync", "scan", "clone", "exec", "logs", "telemetry", "ui", "view", "context":
			if err := parseConfigSection(file, key, value, requireUntracked, sections, values); err != nil {
				return nil, err
			}
		case "links", "linkOverrides":
			if err := validateLocalLinkSection(file, key, value, requireUntracked, sections); err != nil {
				return nil, err
			}
		case "tui":
			if sections[key] {
				return nil, fmt.Errorf("%s: duplicate tui section", file)
			}
			sections[key] = true
			if _, err := parseTUINode(file, value); err != nil {
				return nil, err
			}
		default:
			if err := parseConfigTopLevelKey(file, key, value, values); err != nil {
				return nil, err
			}
		}
	}
	return values, nil
}

func parseConfigSection(file, key string, value *yaml.Node, requireUntracked bool, sections map[string]bool, values map[string]string) error {
	if sections[key] || value.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: expected one %s mapping", file, key)
	}
	sections[key] = true
	seenSpecial := map[string]bool{}
	for j := 0; j < len(value.Content); j += 2 {
		subKey, v := value.Content[j].Value, value.Content[j+1]
		handled, err := parseConfigSpecialSectionEntry(file, key, subKey, v, requireUntracked, seenSpecial)
		if err != nil {
			return err
		}
		if handled {
			continue
		}
		k := key + "." + subKey
		if _, seen := values[k]; seen || !slices.Contains(Keys, k) || v.Kind != yaml.ScalarNode {
			return fmt.Errorf("%s: unknown or duplicate preference %q", file, k)
		}
		if v.Tag == yamlTagNull {
			values[k] = ""
			continue
		}
		if err := ValidatePref(k, v.Value); err != nil {
			return err
		}
		values[k] = v.Value
	}
	return nil
}

func parseConfigSpecialSectionEntry(file, key, subKey string, v *yaml.Node, requireUntracked bool, seenSpecial map[string]bool) (bool, error) {
	switch {
	case (key == "scan" || key == "sync") && subKey == "explicit":
		fullKey := key + ".explicit"
		if !requireUntracked {
			return true, fmt.Errorf("%s: %s is only supported in workspace %s", file, fullKey, LocalName)
		}
		if seenSpecial[subKey] {
			return true, fmt.Errorf("%s: duplicate preference %q", file, fullKey)
		}
		seenSpecial[subKey] = true
		_, err := parseExplicitPathListNode(file, fullKey, v)
		return true, err
	case key == "clone" && (subKey == "recursiveByPlatform" || subKey == "recursiveByPath"):
		return true, validateClonePolicyMapEntry(file, subKey, v, requireUntracked, seenSpecial)
	case key == "context" && (subKey == contextKeyExcludeSkills || subKey == contextKeyByPath):
		return true, validateContextPolicyEntry(file, subKey, v, requireUntracked, seenSpecial)
	default:
		return false, nil
	}
}

func parseExplicitPathListNode(file, fieldName string, node *yaml.Node) ([]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: %s must be a string list", file, fieldName)
	}
	patterns := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: %s entries must be strings", file, fieldName)
		}
		p := strings.TrimSpace(item.Value)
		if err := manifest.ValidateLazyPattern(p); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, fieldName, err)
		}
		patterns = append(patterns, p)
	}
	return patterns, nil
}

func loadLocalExplicitPatternsContext(ctx context.Context, root, section string) ([]string, error) {
	file := filepath.Join(root, LocalName)
	if !gitx.Exists(file) {
		return nil, nil
	}
	doc, _, err := readConfigFileContext(ctx, file, root, true)
	if err != nil {
		return nil, err
	}
	sectionNode := manifest.FindMappingNode(doc.Content[0], section)
	if sectionNode == nil {
		return nil, nil
	}
	explicitNode := manifest.FindMappingNode(sectionNode, "explicit")
	if explicitNode == nil {
		return nil, nil
	}
	return parseExplicitPathListNode(file, section+".explicit", explicitNode)
}

// LoadLocalScanExplicitContext reads machine-local scan.explicit path patterns from
// untracked agent-repos.local.yaml. Returns nil when absent.
func LoadLocalScanExplicitContext(ctx context.Context, root string) ([]string, error) {
	return loadLocalExplicitPatternsContext(ctx, root, "scan")
}

// LoadLocalSyncExplicitContext reads machine-local sync.explicit path patterns from
// untracked agent-repos.local.yaml. Returns nil when absent.
func LoadLocalSyncExplicitContext(ctx context.Context, root string) ([]string, error) {
	return loadLocalExplicitPatternsContext(ctx, root, "sync")
}

func parseConfigTopLevelKey(file, key string, value *yaml.Node, values map[string]string) error {
	if _, seen := values[key]; seen || strings.Contains(key, ".") || !slices.Contains(Keys, key) {
		return fmt.Errorf("%s: unknown or duplicate key %q", file, key)
	}
	switch {
	case value.Kind == yaml.ScalarNode && value.Tag == yamlTagNull:
		values[key] = ""
	case value.Kind == yaml.ScalarNode && value.Tag == yamlTagStr:
		values[key] = value.Value
	case value.Kind == yaml.SequenceNode && strings.HasSuffix(key, "Command"):
		var args []string
		for _, arg := range value.Content {
			if arg.Kind != yaml.ScalarNode || arg.Tag != yamlTagStr {
				return fmt.Errorf("%s: expected string arguments", key)
			}
			args = append(args, arg.Value)
		}
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		values[key] = string(b)
	default:
		return fmt.Errorf("%s: invalid value for %s", file, key)
	}
	return nil
}

// Settings returns effective values for legacy string-based consumers.
func Settings(root string) (map[string]string, error) {
	return SettingsContext(context.Background(), root)
}

// SettingsContext is the context-aware variant of Settings.
func SettingsContext(ctx context.Context, root string) (map[string]string, error) {
	result, err := ResolveContext(ctx, root, nil)
	return result.values, err
}

func ignoreLocalConfig(root string) error {
	file, err := gitx.Git(root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return errors.New("unsafe Git info/exclude")
	}
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	rule := "/" + LocalName
	if slices.Contains(strings.Split(string(data), "\n"), rule) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, "\n"+rule)
	return errors.Join(err, f.Close())
}

// EditConfig edits workspace-local repos.local.yaml (init, set KEY VALUE, or unset KEY).
func EditConfig(root string, args []string) error {
	return editConfigFile(filepath.Join(root, LocalName), root, true, args)
}

// EditGlobalConfig edits user-level global config.yaml.
func EditGlobalConfig(args []string) error {
	file, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	return editConfigFile(file, "", false, args)
}

func applyConfigMutation(doc *yaml.Node, file string, args []string) error {
	if len(args) == 1 && args[0] == "init" {
		if gitx.Exists(file) {
			return fmt.Errorf("%s already exists", file)
		}
		return yaml.Unmarshal(localTemplate, doc)
	}
	if len(args) < 2 || !slices.Contains(Keys, args[1]) || ((args[0] != "set" || len(args) != 3) && (args[0] != "unset" || len(args) != 2)) {
		return fmt.Errorf("expected config init, set KEY VALUE or unset KEY, keys: %s", strings.Join(Keys, ", "))
	}
	key := args[1]
	mapping := doc.Content[0]
	mapping.Style = 0
	field := key
	if group, name, nested := strings.Cut(key, "."); nested {
		mapping = manifest.MappingValue(mapping, group)
		mapping.Kind, mapping.Tag = yaml.MappingNode, "!!map"
		field = name
	}
	value := manifest.MappingValue(mapping, field)
	*value = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", LineComment: value.LineComment}
	if args[0] != "set" {
		return nil
	}
	return setConfigNodeValue(value, key, args[2])
}

func setConfigNodeValue(value *yaml.Node, key, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("use config unset to clear a setting")
	}
	if strings.HasSuffix(key, "Command") {
		if _, err := MakeAgent(key, text, "", ""); err != nil {
			return err
		}
	}
	if key == "model" {
		if _, err := MakeAgent(key, "pi", text, ""); err != nil {
			return err
		}
	}
	if err := ValidatePref(key, text); err != nil {
		return err
	}
	value.SetString(text)
	if key == "sync.fetchOnStart" || key == "sync.push" || key == keyCloneRecursive {
		value.Tag = "!!bool"
		value.Style = 0
	}
	return nil
}

func editConfigFile(file, gitRoot string, isLocal bool, args []string) error {
	doc, _, err := readConfigFile(file, gitRoot, isLocal)
	if err != nil {
		return err
	}
	if err := applyConfigMutation(doc, file, args); err != nil {
		return err
	}
	if isLocal {
		if err := ignoreLocalConfig(gitRoot); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".agent-repos-cfg-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
