package manifest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
)

var validatedBranchCache sync.Map

const (
	// ManifestName is the primary shared workspace manifest filename.
	ManifestName = "agent-repos.yaml"
	// HiddenManifestName is the optional hidden manifest filename for leaf repositories
	// that declare metadata (desc, tags, scripts) without cluttering the project root.
	HiddenManifestName = ".agent-repos.yaml"
	yamlTagStr         = "!!str"
)

// ResolvePath returns the existing manifest path in dir, preferring agent-repos.yaml
// over .agent-repos.yaml. Returns an empty string when neither file exists.
func ResolvePath(dir string) string {
	for _, name := range []string{ManifestName, HiddenManifestName} {
		p := filepath.Join(dir, name)
		if gitx.Exists(p) {
			return p
		}
	}
	return ""
}

// DefaultPath returns the existing manifest path in dir if present, otherwise the
// canonical path for creating a new agent-repos.yaml file.
func DefaultPath(dir string) string {
	if existing := ResolvePath(dir); existing != "" {
		return existing
	}
	return filepath.Join(dir, ManifestName)
}

// Defaults declares default remote alias and branch for child clones in a manifest.
type Defaults struct {
	Remote string `yaml:"remote"`
	Branch string `yaml:"branch"`
}

// ScanPolicyDefault scans the repository during normal workspace discovery.
const (
	ScanPolicyDefault  = "default"
	ScanPolicyExplicit = "explicit"
	// SyncPolicyDefault includes the repository in normal unscoped sync/pull/fetch runs.
	SyncPolicyDefault = "default"
	// SyncPolicyExplicit skips the repository in unscoped sync/pull/fetch runs unless explicitly selected or --all is passed.
	SyncPolicyExplicit = "explicit"
)

// Declaration declares a single direct child clone repository under repos.
type Declaration struct {
	Defaults `yaml:",inline"`
	Repo     string   `yaml:"repo"`
	URL      string   `yaml:"url"`
	Lazy     *bool    `yaml:"lazy,omitempty"`
	Scan     string   `yaml:"scan,omitempty"`
	Sync     string   `yaml:"sync,omitempty"`
	Desc     string   `yaml:"desc,omitempty"`
	Tags     []string `yaml:"tags,omitempty"`
}

// ValidateScanPolicy checks that a repository scan policy is empty, "default", or "explicit".
func ValidateScanPolicy(policy string) error {
	switch strings.TrimSpace(policy) {
	case "", ScanPolicyDefault, ScanPolicyExplicit:
		return nil
	default:
		return fmt.Errorf("invalid scan policy %q (expected default or explicit)", policy)
	}
}

// ValidateSyncPolicy checks that a repository sync policy is empty, "default", or "explicit".
func ValidateSyncPolicy(policy string) error {
	switch strings.TrimSpace(policy) {
	case "", SyncPolicyDefault, SyncPolicyExplicit:
		return nil
	default:
		return fmt.Errorf("invalid sync policy %q (expected default or explicit)", policy)
	}
}

// ScriptSpec describes a named script declared under scripts in agent-repos.yaml.
type ScriptSpec struct {
	Desc        string
	Shell       string
	Args        []string
	Scope       []string
	Timeout     time.Duration
	FailFast    bool
	Concurrency int
}

// HookStep describes a single command step executed for a Git hook stage (e.g. pre-commit, pre-push).
type HookStep struct {
	Name    string
	Shell   string
	Args    []string
	Globs   []string
	Staged  bool
	Timeout time.Duration
}

// HookPolicyMatch defines which workspace repositories a workspace-level HookPolicy applies to.
// When multiple positive dimensions (Tags, Groups, Paths) are specified, a repository must satisfy
// every non-empty dimension (OR within each list, AND across dimensions). Exclude always wins.
type HookPolicyMatch struct {
	All     bool     `yaml:"all,omitempty"`
	Tags    []string `yaml:"tags,omitempty"`
	Groups  []string `yaml:"groups,omitempty"`
	Paths   []string `yaml:"paths,omitempty"`
	Exclude []string `yaml:"exclude,omitempty"`
}

// HookPolicy binds a workspace-level native lefthook YAML fragment to matching repositories.
type HookPolicy struct {
	Name     string          `yaml:"name"`
	Match    HookPolicyMatch `yaml:"match"`
	Lefthook string          `yaml:"lefthook"`
}

// UnmarshalYAML parses string, argv array, or structured mapping forms of a hook step.
func (h *HookStep) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != yamlTagStr || strings.TrimSpace(value.Value) == "" {
			return errors.New("hook step must be a non-empty string, string array, or mapping")
		}
		h.Shell = value.Value
		return nil
	case yaml.SequenceNode:
		args, err := decodeStringSeq(value, "hook command array")
		if err != nil {
			return err
		}
		h.Args = args
		return nil
	case yaml.MappingNode:
		return h.unmarshalMapping(value)
	default:
		return errors.New("hook step must be a string, string array, or mapping")
	}
}

func decodeStringSeq(node *yaml.Node, label string) ([]string, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s must be a string array", label)
	}
	args := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr || strings.TrimSpace(item.Value) == "" {
			return nil, fmt.Errorf("%s entries must be non-empty strings", label)
		}
		args = append(args, item.Value)
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%s cannot be empty", label)
	}
	return args, nil
}

func (h *HookStep) unmarshalMapping(value *yaml.Node) error {
	seen := map[string]bool{}
	for i := 0; i < len(value.Content); i += 2 {
		k, v := value.Content[i].Value, value.Content[i+1]
		if seen[k] {
			return fmt.Errorf("duplicate hook field %q", k)
		}
		seen[k] = true
		if err := h.unmarshalField(k, v); err != nil {
			return err
		}
	}
	if h.Shell == "" && len(h.Args) == 0 {
		return errors.New("hook mapping requires cmd")
	}
	return nil
}

func (h *HookStep) unmarshalField(k string, v *yaml.Node) error {
	switch k {
	case "name":
		if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr {
			return errors.New("hook name must be a string")
		}
		h.Name = strings.TrimSpace(v.Value)
	case "cmd":
		return h.unmarshalCmd(v)
	case "glob":
		if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr || strings.TrimSpace(v.Value) == "" {
			return errors.New("hook glob must be a non-empty string")
		}
		h.Globs = append(h.Globs, strings.TrimSpace(v.Value))
	case "globs":
		globs, err := decodeStringSeq(v, "hook globs")
		if err != nil {
			return err
		}
		h.Globs = append(h.Globs, globs...)
	case "staged":
		if v.Kind != yaml.ScalarNode || v.Tag != "!!bool" {
			return errors.New("hook staged must be a boolean")
		}
		h.Staged = v.Value == "true"
	case "timeout":
		if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr {
			return errors.New("hook timeout must be a duration string")
		}
		d, err := time.ParseDuration(v.Value)
		if err != nil || d < 0 {
			return fmt.Errorf("invalid hook timeout %q", v.Value)
		}
		h.Timeout = d
	default:
		return fmt.Errorf("unknown hook field %q", k)
	}
	return nil
}

func (h *HookStep) unmarshalCmd(v *yaml.Node) error {
	switch v.Kind {
	case yaml.ScalarNode:
		if v.Tag != yamlTagStr || strings.TrimSpace(v.Value) == "" {
			return errors.New("hook cmd must be a non-empty string or string array")
		}
		h.Shell = v.Value
	case yaml.SequenceNode:
		args, err := decodeStringSeq(v, "hook cmd array")
		if err != nil {
			return err
		}
		h.Args = args
	default:
		return errors.New("hook cmd must be a string or string array")
	}
	return nil
}

func parseYAMLStringSlice(node *yaml.Node, nonEmptyErr, typeErr string) ([]string, error) {
	var out []string
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
			return nil, errors.New(typeErr)
		}
		out = append(out, item.Value)
	}
	if len(out) == 0 || strings.TrimSpace(out[0]) == "" {
		return nil, errors.New(nonEmptyErr)
	}
	return out, nil
}

func (s *ScriptSpec) unmarshalYAMLMappingField(k string, v *yaml.Node) error {
	switch k {
	case "desc":
		if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr {
			return errors.New("script desc must be a string")
		}
		s.Desc = v.Value
	case "cmd":
		return s.unmarshalYAMLCmd(v)
	case "scope":
		return s.unmarshalYAMLScope(v)
	case "timeout":
		if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr {
			return errors.New("script timeout must be a duration string")
		}
		d, err := time.ParseDuration(v.Value)
		if err != nil || d < 0 {
			return fmt.Errorf("invalid script timeout %q", v.Value)
		}
		s.Timeout = d
	case "failFast":
		if v.Kind != yaml.ScalarNode || v.Tag != "!!bool" {
			return errors.New("script failFast must be a boolean")
		}
		s.FailFast = v.Value == "true"
	case "concurrency":
		if v.Kind != yaml.ScalarNode || v.Tag != "!!int" {
			return errors.New("script concurrency must be an integer between 1 and 32")
		}
		n, err := strconv.Atoi(v.Value)
		if err != nil || n < 1 || n > 32 {
			return fmt.Errorf("invalid script concurrency %q (expected 1-32)", v.Value)
		}
		s.Concurrency = n
	default:
		return fmt.Errorf("unknown script field %q", k)
	}
	return nil
}

func (s *ScriptSpec) unmarshalYAMLCmd(v *yaml.Node) error {
	switch v.Kind {
	case yaml.ScalarNode:
		if v.Tag != yamlTagStr || strings.TrimSpace(v.Value) == "" {
			return errors.New("script cmd must be a non-empty string or string array")
		}
		s.Shell = v.Value
		return nil
	case yaml.SequenceNode:
		args, err := parseYAMLStringSlice(v, "script cmd array cannot be empty", "script cmd array must contain strings")
		if err != nil {
			return err
		}
		s.Args = args
		return nil
	default:
		return errors.New("script cmd must be a string or string array")
	}
}

func (s *ScriptSpec) unmarshalYAMLScope(v *yaml.Node) error {
	if v.Kind != yaml.SequenceNode {
		return errors.New("script scope must be a string array")
	}
	for _, item := range v.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr || strings.TrimSpace(item.Value) == "" {
			return errors.New("script scope entries must be non-empty strings")
		}
		s.Scope = append(s.Scope, item.Value)
	}
	return nil
}

// UnmarshalYAML parses string, argv array, or structured mapping forms of a script declaration.
func (s *ScriptSpec) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != yamlTagStr || strings.TrimSpace(value.Value) == "" {
			return errors.New("script must be a non-empty string, string array, or mapping")
		}
		s.Shell = value.Value
		return nil
	case yaml.SequenceNode:
		args, err := parseYAMLStringSlice(value, "script command array cannot be empty", "script command array must contain strings")
		if err != nil {
			return err
		}
		s.Args = args
		return nil
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i < len(value.Content); i += 2 {
			k, v := value.Content[i].Value, value.Content[i+1]
			if seen[k] {
				return fmt.Errorf("duplicate script field %q", k)
			}
			seen[k] = true
			if err := s.unmarshalYAMLMappingField(k, v); err != nil {
				return err
			}
		}
		if s.Shell == "" && len(s.Args) == 0 {
			return errors.New("script mapping requires cmd")
		}
		return nil
	default:
		return errors.New("script must be a string, string array, or mapping")
	}
}

// ClonePolicy declares workspace-shared clone recursion defaults in root agent-repos.yaml.
// Only the active workspace root manifest participates in recursion policy resolution;
// nested or external cloned child manifests never escalate recursion defaults.
type ClonePolicy struct {
	Recursive           *bool           `yaml:"recursive,omitempty"`
	RecursiveByPlatform map[string]bool `yaml:"recursiveByPlatform,omitempty"`
	RecursiveByPath     map[string]bool `yaml:"recursiveByPath,omitempty"`
}

// Manifest represents a parsed agent-repos.yaml or .agent-repos.yaml file.
type Manifest struct {
	View          map[string]string       `yaml:"view,omitempty"`
	UI            map[string]string       `yaml:"ui,omitempty"`
	Exec          map[string]string       `yaml:"exec,omitempty"`
	Context       ContextPolicy           `yaml:"context,omitempty"`
	Agent         map[string]string       `yaml:"agent"`
	Version       int                     `yaml:"version"`
	Desc          string                  `yaml:"desc,omitempty"`
	Tags          []string                `yaml:"tags,omitempty"`
	Defaults      Defaults                `yaml:"defaults"`
	Remotes       map[string]string       `yaml:"remotes"`
	Lazy          []string                `yaml:"lazy"`
	ScanExplicit  []string                `yaml:"scanExplicit,omitempty"`
	SyncExplicit  []string                `yaml:"syncExplicit,omitempty"`
	Clone         ClonePolicy             `yaml:"clone,omitempty"`
	Discover      []string                `yaml:"discover,omitempty"`
	Repos         map[string]Declaration  `yaml:"repos"`
	LinkTemplates map[string]LinkTemplate `yaml:"linkTemplates,omitempty"`
	Groups        map[string][]string     `yaml:"groups"`
	Scripts       map[string]ScriptSpec   `yaml:"scripts"`
	Hooks         map[string][]HookStep   `yaml:"hooks,omitempty"`
	HookPolicies  []HookPolicy            `yaml:"hookPolicies,omitempty"`
}

// Child represents a resolved direct child repository (from manifest repos, .gitmodules, or discover).
type Child struct {
	Path         string
	URL          string
	Branch       string
	Module       string
	Remote       string
	Desc         string
	Tags         []string
	Skip         bool
	Lazy         bool
	ScanExplicit bool
	ScanDefault  bool
	SyncExplicit bool
	SyncDefault  bool
	Discovered   bool
}

// ValidateTag checks that a repository tag is non-empty and free of whitespace or control characters.
func ValidateTag(tag string) error {
	if strings.TrimSpace(tag) == "" || strings.IndexFunc(tag, unicode.IsSpace) >= 0 || strings.IndexFunc(tag, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid tag %q", tag)
	}
	return nil
}

// MergeTags combines parent and child tag slices in order while removing case-insensitive duplicates.
func MergeTags(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, raw := range list {
			tag := strings.TrimSpace(raw)
			if tag == "" {
				continue
			}
			key := strings.ToLower(tag)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, tag)
		}
	}
	return out
}

// ValidateDiscoverPattern checks that a discover pattern (optional '!' exclusion prefix
// plus a local glob/prefix pattern) is syntactically valid.
func ValidateDiscoverPattern(pattern string) error {
	raw := strings.TrimSpace(pattern)
	if raw == "" {
		return errors.New("discover pattern cannot be empty")
	}
	raw = strings.TrimPrefix(raw, "!")
	if raw == "" {
		return fmt.Errorf("invalid discover pattern %q", pattern)
	}
	if err := ValidateLazyPattern(raw); err != nil {
		return fmt.Errorf("invalid discover pattern %q", pattern)
	}
	return nil
}

// MatchesDiscover reports whether rel matches m.Discover include rules without being excluded.
func (m Manifest) MatchesDiscover(rel string) bool {
	if len(m.Discover) == 0 {
		return false
	}
	matched := false
	for _, raw := range m.Discover {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if after, ok := strings.CutPrefix(p, "!"); ok {
			if MatchLazyPattern(after, rel) {
				matched = false
			}
			continue
		}
		if MatchLazyPattern(p, rel) {
			matched = true
		}
	}
	return matched
}

var discoverSkipDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
}

// DiscoverChildren walks dir for local Git repositories matching m.Discover that are
// not already declared in existing (repos or .gitmodules). It never follows symlinks
// and stops descending at any repository boundary to preserve direct-parent ownership.
func (m Manifest) discoverStep(absDir, relDir string, depth int, existing map[string]bool, found *[]Child) error {
	const maxDiscoverDepth = 8
	if depth > maxDiscoverDepth {
		return nil
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || discoverSkipDirs[name] || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		childRel := name
		if relDir != "" {
			childRel = relDir + "/" + name
		}
		if existing[childRel] {
			continue
		}
		if _, isLinkTpl := m.LinkTemplates[childRel]; isLinkTpl {
			continue
		}
		childAbs := filepath.Join(absDir, name)
		if gitx.Exists(filepath.Join(childAbs, ".git")) {
			// Respect repository boundary regardless of whether this repo matches discover.
			if m.MatchesDiscover(childRel) {
				*found = append(*found, Child{
					Path:       childRel,
					Lazy:       m.IsLazyPath(childRel),
					Discovered: true,
				})
			}
			continue
		}
		if err := m.discoverStep(childAbs, childRel, depth+1, existing, found); err != nil {
			return err
		}
	}
	return nil
}

func (m Manifest) DiscoverChildren(dir string, existing map[string]bool) ([]Child, error) {
	if len(m.Discover) == 0 {
		return nil, nil
	}
	var found []Child
	if err := m.discoverStep(dir, "", 0, existing, &found); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Path < found[j].Path })
	return found, nil
}

// ValidateLazyPattern checks that a lazy path pattern is local and syntactically valid.
func ValidateLazyPattern(pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return errors.New("lazy pattern cannot be empty")
	}
	base := strings.TrimSuffix(pattern, "/**")
	if base == "" || !filepath.IsLocal(base) || path.Clean(base) != base || strings.Contains(pattern, "\\") {
		return fmt.Errorf("invalid lazy pattern %q", pattern)
	}
	if _, err := path.Match(base, ""); err != nil {
		return fmt.Errorf("invalid lazy pattern %q: %w", pattern, err)
	}
	return nil
}

// MatchLazyPattern reports whether rel matches a manifest lazy pattern.
func MatchLazyPattern(pattern, rel string) bool {
	if before, ok := strings.CutSuffix(pattern, "/**"); ok {
		base := before
		return rel == base || strings.HasPrefix(rel, base+"/")
	}
	if hit, err := path.Match(pattern, rel); err == nil && hit {
		return true
	}
	return rel == pattern || strings.HasPrefix(rel, pattern+"/")
}

// IsLazyPath reports whether rel matches any manifest-level lazy rule.
func (m Manifest) IsLazyPath(rel string) bool {
	for _, pattern := range m.Lazy {
		if MatchLazyPattern(pattern, rel) {
			return true
		}
	}
	return false
}

// MatchRemoteAlias resolves the longest matching remote alias for a Git URL.
func (m Manifest) MatchRemoteAlias(rawURL string) string {
	norm := strings.TrimRight(strings.TrimSuffix(strings.TrimSpace(rawURL), ".git"), "/")
	if norm == "" {
		return ""
	}
	bestAlias := ""
	bestLen := 0
	for alias, base := range m.Remotes {
		prefix := strings.TrimRight(strings.TrimSpace(base), "/")
		if prefix == "" {
			continue
		}
		if strings.HasPrefix(norm, prefix+"/") || norm == prefix {
			if len(prefix) > bestLen || (len(prefix) == bestLen && alias < bestAlias) {
				bestAlias = alias
				bestLen = len(prefix)
			}
		}
	}
	return bestAlias
}

func validateManifestPatterns(file string, m *Manifest) error {
	for _, tag := range m.Tags {
		if err := ValidateTag(tag); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	m.Tags = MergeTags(m.Tags)
	for _, pattern := range m.Lazy {
		if err := ValidateLazyPattern(pattern); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	for _, pattern := range m.ScanExplicit {
		if err := ValidateLazyPattern(pattern); err != nil {
			return fmt.Errorf("%s: scanExplicit: %w", file, err)
		}
	}
	for _, pattern := range m.SyncExplicit {
		if err := ValidateLazyPattern(pattern); err != nil {
			return fmt.Errorf("%s: syncExplicit: %w", file, err)
		}
	}
	for _, pattern := range m.Discover {
		if err := ValidateDiscoverPattern(pattern); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

func validateManifestReposAndHooks(file string, m Manifest) error {
	for rel, decl := range m.Repos {
		if err := ValidateScanPolicy(decl.Scan); err != nil {
			return fmt.Errorf("%s: %s: %w", file, rel, err)
		}
		if err := ValidateSyncPolicy(decl.Sync); err != nil {
			return fmt.Errorf("%s: %s: %w", file, rel, err)
		}
		for _, tag := range decl.Tags {
			if err := ValidateTag(tag); err != nil {
				return fmt.Errorf("%s: %s: %w", file, rel, err)
			}
		}
	}
	for name := range m.Scripts {
		if strings.TrimSpace(name) == "" || strings.IndexFunc(name, unicode.IsSpace) >= 0 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return fmt.Errorf("%s: invalid script name %q", file, name)
		}
	}
	for stage, steps := range m.Hooks {
		if err := validateHookStage(stage, steps); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if err := validateHookPolicies(m.HookPolicies); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if err := validateLinkTemplates(m.LinkTemplates, m.Repos); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// Load reads and validates agent-repos.yaml (or .agent-repos.yaml) in dir, returning a zero Manifest if absent.
func Load(dir string) (Manifest, error) {
	var m Manifest
	file := ResolvePath(dir)
	if file == "" {
		return m, nil
	}
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return m, fmt.Errorf("%s: expected a regular file up to 1 MiB", file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return m, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %w", file, err)
	}
	if m.Version != 1 || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return m, fmt.Errorf("%s: expected one version: 1 manifest", file)
	}
	for key, value := range m.SharedPreferences() {
		if err := ValidateSharedPreference(key, value); err != nil {
			return m, fmt.Errorf("%s: %w", file, err)
		}
	}
	for key := range m.Agent {
		if key != "commitPrompt" && key != "resolvePrompt" && key != "syncPrompt" {
			return m, fmt.Errorf("%s: %s is not a shared prompt, use agent-repos.local.yaml for commands and model", file, key)
		}
	}
	if err := validateManifestPatterns(file, &m); err != nil {
		return m, err
	}
	if err := validateManifestClonePolicy(file, &m.Clone); err != nil {
		return m, err
	}
	if err := validateManifestContextPolicy(file, &m.Context); err != nil {
		return m, err
	}
	if err := validateManifestReposAndHooks(file, m); err != nil {
		return m, err
	}
	return m, nil
}

func validateManifestClonePolicy(file string, pol *ClonePolicy) error {
	if len(pol.RecursiveByPlatform) > 0 {
		norm := make(map[string]bool, len(pol.RecursiveByPlatform))
		for rawKey, val := range pol.RecursiveByPlatform {
			k := strings.ToLower(strings.TrimSpace(rawKey))
			if k == "" || strings.IndexFunc(k, unicode.IsSpace) >= 0 || strings.IndexFunc(k, unicode.IsControl) >= 0 {
				return fmt.Errorf("%s: clone.recursiveByPlatform contains invalid platform/host key %q", file, rawKey)
			}
			if _, dup := norm[k]; dup {
				return fmt.Errorf("%s: duplicate key %q in clone.recursiveByPlatform", file, k)
			}
			norm[k] = val
		}
		pol.RecursiveByPlatform = norm
	}
	if len(pol.RecursiveByPath) > 0 {
		norm := make(map[string]bool, len(pol.RecursiveByPath))
		for rawPat, val := range pol.RecursiveByPath {
			p := strings.TrimSpace(rawPat)
			if err := ValidateLazyPattern(p); err != nil {
				return fmt.Errorf("%s: clone.recursiveByPath: %w", file, err)
			}
			if _, dup := norm[p]; dup {
				return fmt.Errorf("%s: duplicate key %q in clone.recursiveByPath", file, p)
			}
			norm[p] = val
		}
		pol.RecursiveByPath = norm
	}
	return nil
}

func validateHookPolicies(policies []HookPolicy) error {
	seen := make(map[string]bool, len(policies))
	for i := range policies {
		p := &policies[i]
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" || strings.IndexFunc(p.Name, unicode.IsSpace) >= 0 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 {
			return fmt.Errorf("hookPolicies[%d]: invalid policy name %q", i, p.Name)
		}
		if seen[p.Name] {
			return fmt.Errorf("hookPolicies: duplicate policy name %q", p.Name)
		}
		seen[p.Name] = true
		p.Lefthook = strings.TrimSpace(p.Lefthook)
		if err := validateLocalPolicyFile(p.Lefthook); err != nil {
			return fmt.Errorf("hookPolicies[%q]: %w", p.Name, err)
		}
		if err := validateHookPolicyMatch(p.Name, &p.Match); err != nil {
			return err
		}
	}
	return nil
}

func validateLocalPolicyFile(rel string) error {
	if rel == "" {
		return errors.New("lefthook path is required")
	}
	cleaned := path.Clean(filepath.ToSlash(rel))
	if !filepath.IsLocal(cleaned) || cleaned == "." || strings.ContainsAny(cleaned, "\\\x00\r\n\t") {
		return fmt.Errorf("unsafe lefthook path %q (must be a local relative path)", rel)
	}
	return nil
}

func validateHookPolicyMatch(policyName string, match *HookPolicyMatch) error {
	if !match.All && len(match.Tags) == 0 && len(match.Groups) == 0 && len(match.Paths) == 0 {
		return fmt.Errorf("hookPolicies[%q]: match must specify all, tags, groups, or paths", policyName)
	}
	for _, tag := range match.Tags {
		if err := ValidateTag(tag); err != nil {
			return fmt.Errorf("hookPolicies[%q]: match.tags: %w", policyName, err)
		}
		if _, err := path.Match(strings.ToLower(strings.TrimSpace(tag)), ""); err != nil {
			return fmt.Errorf("hookPolicies[%q]: invalid tag pattern %q: %w", policyName, tag, err)
		}
	}
	for i, group := range match.Groups {
		g := strings.TrimPrefix(strings.TrimSpace(group), "@")
		if g == "" || strings.IndexFunc(g, unicode.IsSpace) >= 0 || strings.IndexFunc(g, unicode.IsControl) >= 0 {
			return fmt.Errorf("hookPolicies[%q]: invalid group %q", policyName, group)
		}
		match.Groups[i] = g
	}
	for _, pat := range match.Paths {
		if pat != "." {
			if err := ValidateLazyPattern(pat); err != nil {
				return fmt.Errorf("hookPolicies[%q]: match.paths: %w", policyName, err)
			}
		}
	}
	for _, ex := range match.Exclude {
		trimmed := strings.TrimSpace(ex)
		if trimmed == "" {
			return fmt.Errorf("hookPolicies[%q]: match.exclude entry cannot be empty", policyName)
		}
		if strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "tag:") || trimmed == "." {
			continue
		}
		if err := ValidateLazyPattern(trimmed); err != nil {
			return fmt.Errorf("hookPolicies[%q]: match.exclude: %w", policyName, err)
		}
	}
	return nil
}

func validateHookStage(stage string, steps []HookStep) error {
	if strings.TrimSpace(stage) == "" || strings.ContainsAny(stage, "/\\") || stage == "." || stage == ".." ||
		strings.IndexFunc(stage, unicode.IsSpace) >= 0 || strings.IndexFunc(stage, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid hook stage %q", stage)
	}
	for _, step := range steps {
		for _, g := range step.Globs {
			if _, err := path.Match(g, ""); err != nil {
				return fmt.Errorf("hook %q invalid glob %q: %w", stage, g, err)
			}
		}
	}
	return nil
}

// CheckPath validates that rel is a safe local checkout path under dir.
// Checkout paths are also Git pathspecs and anchored .gitignore entries; reject
// ambiguous or symlink-escaping paths before any network or write operation.
func CheckPath(dir, rel string) error {
	if strings.IndexFunc(rel, unicode.IsControl) >= 0 || !filepath.IsLocal(rel) || path.Clean(rel) != rel || rel == "." || strings.ContainsAny(rel, "\\:*?[]\x00\r\n\t") {
		return fmt.Errorf("unsafe checkout path %q", rel)
	}
	for part := range strings.SplitSeq(rel, "/") {
		if strings.EqualFold(part, ".git") || strings.TrimSpace(part) != part {
			return fmt.Errorf("unsafe directory %q", part)
		}
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a regular directory", dir)
		}
	}
	return nil
}

// Submodules parses direct submodule entries from dir/.gitmodules (and local Git overrides).
func Submodules(dir string) (map[string]Child, error) {
	return SubmodulesContext(context.Background(), dir)
}

// SubmodulesContext parses direct submodule entries from dir/.gitmodules and local Git
// overrides using batched read-only Git queries honoring ctx.
func SubmodulesContext(ctx context.Context, dir string) (map[string]Child, error) {
	result := map[string]Child{}
	file := filepath.Join(dir, ".gitmodules")
	if !gitx.Exists(file) {
		return result, nil
	}
	if stat, err := os.Lstat(file); err != nil || !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid %s", file)
	}
	data, err := gitx.GitReadContext(ctx, dir, "config", "-z", "--file", ".gitmodules", "--get-regexp", `^submodule\..*\.(path|branch|update)$`)
	if gitx.NoMatch(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	byName, err := parseSubmoduleConfigRecords(dir, data)
	if err != nil {
		return nil, err
	}
	localUpdates, localBranches, err := loadLocalSubmoduleOverrides(ctx, dir)
	if err != nil {
		return nil, err
	}
	for key, c := range byName {
		if c.Path == "" {
			return nil, fmt.Errorf("%s: missing path", key)
		}
		if _, ok := result[c.Path]; ok {
			return nil, fmt.Errorf("duplicate submodule %q", c.Path)
		}
		if override, ok := localUpdates[key]; ok {
			c.Skip = override == "none"
		}
		if !c.Skip {
			if branch, ok := localBranches[key]; ok {
				c.Branch = branch
			}
		}
		result[c.Path] = c
	}
	return result, nil
}

func parseSubmoduleConfigRecords(dir, data string) (map[string]Child, error) {
	byName := map[string]Child{}
	for record := range strings.SplitSeq(strings.TrimSuffix(data, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		key, value, ok := strings.Cut(record, "\n")
		if !ok {
			return nil, fmt.Errorf("invalid .gitmodules entry in %s", dir)
		}
		i := strings.LastIndexByte(key, '.')
		name, attr := key[:i], key[i+1:]
		c := byName[name]
		c.Module = name
		switch attr {
		case "path":
			c.Path = value
		case "branch":
			c.Branch = value
		case "update":
			c.Skip = value == "none"
		}
		byName[name] = c
	}
	return byName, nil
}

func loadLocalSubmoduleOverrides(ctx context.Context, dir string) (map[string]string, map[string]string, error) {
	updates := map[string]string{}
	branches := map[string]string{}
	data, err := gitx.GitReadContext(ctx, dir, "config", "--local", "-z", "--get-regexp", `^submodule\..*\.(branch|update)$`)
	if gitx.NoMatch(err) {
		return updates, branches, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for record := range strings.SplitSeq(strings.TrimSuffix(data, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		key, value, ok := strings.Cut(record, "\n")
		if !ok {
			continue
		}
		i := strings.LastIndexByte(key, '.')
		if i <= 0 {
			continue
		}
		name, attr := key[:i], key[i+1:]
		switch attr {
		case "update":
			updates[name] = value
		case "branch":
			branches[name] = value
		}
	}
	return updates, branches, nil
}

// Children combines .gitmodules, agent-repos.yaml declarations, and discover patterns into a deterministically ordered list.
func (m Manifest) Children(dir string) ([]Child, error) {
	return m.ChildrenContext(context.Background(), dir)
}

// ChildrenContext combines .gitmodules, agent-repos.yaml declarations, and discover patterns
// into a deterministically ordered list honoring ctx.
func (m Manifest) ChildrenContext(ctx context.Context, dir string) ([]Child, error) {
	subs, err := SubmodulesContext(ctx, dir)
	if err != nil {
		return nil, err
	}
	for rel, sub := range subs {
		if m.IsScanExplicitPath(rel) {
			sub.ScanExplicit = true
		}
		if m.IsSyncExplicitPath(rel) {
			sub.SyncExplicit = true
		}
		subs[rel] = sub
	}
	for rel, decl := range m.Repos {
		if _, ok := subs[rel]; ok {
			return nil, fmt.Errorf("%q already belongs to .gitmodules; remove its %s entry", rel, ManifestName)
		}
		child, err := m.resolveDeclaredChild(rel, decl)
		if err != nil {
			return nil, err
		}
		subs[rel] = child
	}
	if len(m.Discover) > 0 {
		existing := make(map[string]bool, len(subs))
		for rel := range subs {
			existing[rel] = true
		}
		discovered, err := m.DiscoverChildren(dir, existing)
		if err != nil {
			return nil, err
		}
		for _, c := range discovered {
			if m.IsScanExplicitPath(c.Path) {
				c.ScanExplicit = true
			}
			if m.IsSyncExplicitPath(c.Path) {
				c.SyncExplicit = true
			}
			subs[c.Path] = c
		}
	}
	return validateAndSortChildren(ctx, dir, subs)
}

func (m Manifest) resolveDeclaredChild(rel string, decl Declaration) (Child, error) {
	url := decl.URL
	var remoteAlias string
	if url != "" && (decl.Remote != "" || decl.Repo != "") {
		return Child{}, fmt.Errorf("%s: use url or remote/repo, not both", rel)
	}
	if url == "" {
		alias := decl.Remote
		if alias == "" {
			alias = m.Defaults.Remote
		}
		base := strings.TrimRight(m.Remotes[alias], "/")
		if base == "" {
			return Child{}, fmt.Errorf("%s: unknown remote %q", rel, alias)
		}
		name := decl.Repo
		if name == "" {
			name = path.Base(rel)
		}
		if !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, "\\") {
			return Child{}, fmt.Errorf("%s: invalid repo name", rel)
		}
		url = base + "/" + strings.TrimSuffix(name, ".git") + ".git"
		remoteAlias = alias
	} else {
		remoteAlias = m.MatchRemoteAlias(url)
	}
	branch := decl.Branch
	if branch == "" {
		branch = m.Defaults.Branch
	}
	isLazy := m.IsLazyPath(rel)
	if decl.Lazy != nil {
		isLazy = *decl.Lazy
	}
	scanExplicit := m.IsScanExplicitPath(rel)
	scanDefault := false
	switch strings.TrimSpace(decl.Scan) {
	case ScanPolicyExplicit:
		scanExplicit = true
	case ScanPolicyDefault:
		scanExplicit = false
		scanDefault = true
	}
	syncExplicit := m.IsSyncExplicitPath(rel)
	syncDefault := false
	switch strings.TrimSpace(decl.Sync) {
	case SyncPolicyExplicit:
		syncExplicit = true
	case SyncPolicyDefault:
		syncExplicit = false
		syncDefault = true
	}
	return Child{
		Path:         rel,
		Branch:       branch,
		URL:          url,
		Remote:       remoteAlias,
		Desc:         strings.TrimSpace(decl.Desc),
		Tags:         MergeTags(decl.Tags),
		Lazy:         isLazy,
		ScanExplicit: scanExplicit,
		ScanDefault:  scanDefault,
		SyncExplicit: syncExplicit,
		SyncDefault:  syncDefault,
	}, nil
}

// IsScanExplicitPath reports whether rel matches any declared scanExplicit pattern.
func (m Manifest) IsScanExplicitPath(rel string) bool {
	return MatchesPathPatterns(m.ScanExplicit, rel)
}

// IsSyncExplicitPath reports whether rel matches any declared syncExplicit pattern.
func (m Manifest) IsSyncExplicitPath(rel string) bool {
	return MatchesPathPatterns(m.SyncExplicit, rel)
}

// MatchesPathPatterns reports whether rel (or any of its ancestor prefixes) matches any
// local glob or path pattern in patterns.
func MatchesPathPatterns(patterns []string, rel string) bool {
	for _, pat := range patterns {
		if MatchLazyPattern(pat, rel) {
			return true
		}
		// Match nested children under a matched parent prefix (e.g. submodules under reference/*).
		for p := path.Dir(rel); p != "." && p != ""; p = path.Dir(p) {
			if MatchLazyPattern(pat, p) {
				return true
			}
		}
	}
	return false
}

func validateAndSortChildren(ctx context.Context, dir string, subs map[string]Child) ([]Child, error) {
	list := make([]Child, 0, len(subs))
	for _, c := range subs {
		if c.Skip {
			list = append(list, c)
			continue
		}
		if err := CheckPath(dir, c.Path); err != nil {
			return nil, err
		}
		// A nested repository owns its own children, even if absent from our manifest.
		for p := path.Dir(c.Path); p != "."; p = path.Dir(p) {
			if _, ok := subs[p]; ok || gitx.Exists(filepath.Join(dir, p, ".git")) {
				return nil, fmt.Errorf("declare %q in its direct parent %q", c.Path, p)
			}
		}
		if c.Branch == "." && c.Module == "" {
			return nil, fmt.Errorf("%s: branch=. requires a submodule", c.Path)
		}
		if c.Branch != "" && c.Branch != "." {
			if err := validateBranchName(ctx, dir, c.Path, c.Branch); err != nil {
				return nil, err
			}
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	return list, nil
}

func validateBranchName(ctx context.Context, dir, repoPath, branch string) error {
	if _, ok := validatedBranchCache.Load(branch); ok {
		return nil
	}
	validated, err := gitx.GitReadContext(ctx, dir, "check-ref-format", "--branch", branch)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("%s: invalid branch %q", repoPath, branch)
	}
	if validated != branch {
		return fmt.Errorf("%s: invalid branch %q", repoPath, branch)
	}
	validatedBranchCache.Store(branch, struct{}{})
	return nil
}

// FindMappingNode returns the value node for key in a YAML mapping, or nil if absent.
func FindMappingNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// MappingValue returns the value node for key in a YAML mapping, appending a new entry if absent.
func MappingValue(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	v := new(yaml.Node)
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}
