package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	cloneKeyByPlatform = "recursiveByPlatform"
	cloneKeyByPath     = "recursiveByPath"
	yamlTagBool        = "!!bool"
)

// CloneRecursiveTarget describes a repository being evaluated for recursive nested/submodule initialization.
type CloneRecursiveTarget struct {
	Path   string
	Remote string
	URL    string
}

// CloneRecursivePolicy resolves whether clone/get/init/add should recursively initialize
// nested manifests and Git submodules inside a checked-out repository.
//
// Precedence (highest to lowest):
//  1. CLI flags (--recursive / -r or --no-recursive)
//  2. Workspace agent-repos.local.yaml clone.recursiveByPath (most specific pattern wins)
//  3. Workspace agent-repos.local.yaml clone.recursiveByPlatform (host > remote alias > platform)
//  4. AGENT_REPOS_CLONE_RECURSIVE environment variable
//  5. Workspace agent-repos.local.yaml clone.recursive
//  6. Root workspace agent-repos.yaml clone.recursiveByPath (most specific pattern wins)
//  7. Root workspace agent-repos.yaml clone.recursiveByPlatform (host > remote alias > platform)
//  8. Root workspace agent-repos.yaml clone.recursive
//  9. Global config.yaml clone.recursiveByPlatform (host > remote alias > platform)
//  10. Global config.yaml clone.recursive
//  11. Built-in default: false (aligned with `git clone` not recursing submodules by default)
type CloneRecursivePolicy struct {
	CLIOverride      *bool
	CLISource        string
	EnvDefault       *bool
	LocalByPath      map[string]bool
	LocalByPlatform  map[string]bool
	LocalDefault     *bool
	SharedByPath     map[string]bool
	SharedByPlatform map[string]bool
	SharedDefault    *bool
	GlobalByPlatform map[string]bool
	GlobalDefault    *bool
}

// WithCLIOverride returns a copy of p with explicit CLI --recursive / --no-recursive overrides applied.
func (p CloneRecursivePolicy) WithCLIOverride(recursive, noRecursive bool) CloneRecursivePolicy {
	if recursive {
		v := true
		p.CLIOverride = &v
		p.CLISource = "flag:--recursive"
	} else if noRecursive {
		v := false
		p.CLIOverride = &v
		p.CLISource = "flag:--no-recursive"
	}
	return p
}

// Resolve evaluates whether recursive initialization should descend into target and returns
// the winning policy source label for diagnostics and user-facing skip hints.
func (p CloneRecursivePolicy) Resolve(target CloneRecursiveTarget) (enabled bool, source string) {
	if p.CLIOverride != nil {
		if p.CLISource != "" {
			return *p.CLIOverride, p.CLISource
		}
		return *p.CLIOverride, "flag"
	}
	if v, pat, ok := matchClonePathRule(p.LocalByPath, target.Path); ok {
		return v, "local.path:" + pat
	}
	if v, key, ok := matchClonePlatformRule(p.LocalByPlatform, target.Remote, target.URL); ok {
		return v, "local.platform:" + key
	}
	if p.EnvDefault != nil {
		return *p.EnvDefault, "env:" + EnvCloneRecursive
	}
	if p.LocalDefault != nil {
		return *p.LocalDefault, "local.default"
	}
	if v, pat, ok := matchClonePathRule(p.SharedByPath, target.Path); ok {
		return v, "project.path:" + pat
	}
	if v, key, ok := matchClonePlatformRule(p.SharedByPlatform, target.Remote, target.URL); ok {
		return v, "project.platform:" + key
	}
	if p.SharedDefault != nil {
		return *p.SharedDefault, "project.default"
	}
	if v, key, ok := matchClonePlatformRule(p.GlobalByPlatform, target.Remote, target.URL); ok {
		return v, "global.platform:" + key
	}
	if p.GlobalDefault != nil {
		return *p.GlobalDefault, "global.default"
	}
	return false, "default"
}

// LoadCloneRecursivePolicy loads the layered clone recursive policy for root.
func LoadCloneRecursivePolicy(root string) (CloneRecursivePolicy, error) {
	return LoadCloneRecursivePolicyContext(context.Background(), root)
}

// LoadCloneRecursivePolicyContext loads the layered clone recursive policy for root honoring ctx.
// Only the active workspace root manifest participates in the project layer; nested or external
// cloned child manifests never participate so untrusted repositories cannot escalate recursion.
func LoadCloneRecursivePolicyContext(ctx context.Context, root string) (CloneRecursivePolicy, error) {
	var pol CloneRecursivePolicy
	if err := loadGlobalClonePolicy(ctx, &pol); err != nil {
		return pol, err
	}
	if err := loadSharedClonePolicy(root, &pol); err != nil {
		return pol, err
	}
	if err := loadLocalClonePolicy(ctx, root, &pol); err != nil {
		return pol, err
	}
	if err := loadEnvClonePolicy(&pol); err != nil {
		return pol, err
	}
	return pol, nil
}

func loadSharedClonePolicy(root string, pol *CloneRecursivePolicy) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	m, err := manifest.Load(root)
	if err != nil {
		return err
	}
	if m.Clone.Recursive != nil {
		b := *m.Clone.Recursive
		pol.SharedDefault = &b
	}
	if len(m.Clone.RecursiveByPlatform) > 0 {
		pol.SharedByPlatform = m.Clone.RecursiveByPlatform
	}
	if len(m.Clone.RecursiveByPath) > 0 {
		pol.SharedByPath = m.Clone.RecursiveByPath
	}
	return nil
}

func loadGlobalClonePolicy(ctx context.Context, pol *CloneRecursivePolicy) error {
	globalDoc, globalVals, globalFile, err := GlobalConfigContext(ctx)
	if err != nil {
		return err
	}
	if raw := strings.TrimSpace(globalVals[keyCloneRecursive]); raw != "" {
		b := raw == "true"
		pol.GlobalDefault = &b
	}
	if globalDoc == nil || len(globalDoc.Content) != 1 {
		return nil
	}
	byPlatform, err := extractCloneBoolMap(globalFile, globalDoc.Content[0], cloneKeyByPlatform, false)
	if err != nil {
		return err
	}
	if len(byPlatform) > 0 {
		pol.GlobalByPlatform = byPlatform
	}
	return nil
}

func loadLocalClonePolicy(ctx context.Context, root string, pol *CloneRecursivePolicy) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	localFile := filepath.Join(root, LocalName)
	if !gitx.Exists(localFile) {
		return nil
	}
	localDoc, localVals, err := LocalConfigContext(ctx, root)
	if err != nil {
		return err
	}
	if raw := strings.TrimSpace(localVals[keyCloneRecursive]); raw != "" {
		b := raw == "true"
		pol.LocalDefault = &b
	}
	if localDoc == nil || len(localDoc.Content) != 1 {
		return nil
	}
	byPlatform, err := extractCloneBoolMap(localFile, localDoc.Content[0], cloneKeyByPlatform, false)
	if err != nil {
		return err
	}
	if len(byPlatform) > 0 {
		pol.LocalByPlatform = byPlatform
	}
	byPath, err := extractCloneBoolMap(localFile, localDoc.Content[0], cloneKeyByPath, true)
	if err != nil {
		return err
	}
	if len(byPath) > 0 {
		pol.LocalByPath = byPath
	}
	return nil
}

func loadEnvClonePolicy(pol *CloneRecursivePolicy) error {
	envVal := strings.TrimSpace(os.Getenv(EnvCloneRecursive))
	if envVal == "" {
		return nil
	}
	if err := ValidatePref(keyCloneRecursive, envVal); err != nil {
		return fmt.Errorf("%s: %w", EnvCloneRecursive, err)
	}
	b := envVal == "true"
	pol.EnvDefault = &b
	return nil
}

func validateClonePolicyMapEntry(file, subKey string, v *yaml.Node, requireUntracked bool, seenSpecial map[string]bool) error {
	fullKey := "clone." + subKey
	if subKey == cloneKeyByPath && !requireUntracked {
		return fmt.Errorf("%s: %s is only supported in workspace %s", file, fullKey, LocalName)
	}
	if seenSpecial[subKey] {
		return fmt.Errorf("%s: duplicate preference %q", file, fullKey)
	}
	seenSpecial[subKey] = true
	_, err := parseCloneBoolMapNode(file, fullKey, v, subKey == cloneKeyByPath)
	return err
}

func extractCloneBoolMap(file string, rootMapping *yaml.Node, subKey string, isPath bool) (map[string]bool, error) {
	cloneNode := manifest.FindMappingNode(rootMapping, "clone")
	if cloneNode == nil {
		return nil, nil
	}
	mapNode := manifest.FindMappingNode(cloneNode, subKey)
	if mapNode == nil {
		return nil, nil
	}
	return parseCloneBoolMapNode(file, "clone."+subKey, mapNode, isPath)
}

func parseCloneBoolMapNode(file, fieldName string, node *yaml.Node, isPath bool) (map[string]bool, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: %s must be a boolean mapping", file, fieldName)
	}
	out := make(map[string]bool, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		if kNode.Kind != yaml.ScalarNode || kNode.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: %s keys must be strings", file, fieldName)
		}
		key := strings.TrimSpace(kNode.Value)
		if isPath {
			if err := manifest.ValidateLazyPattern(key); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", file, fieldName, err)
			}
		} else {
			key = strings.ToLower(key)
			if key == "" || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.IndexFunc(key, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("%s: %s contains invalid platform/host key %q", file, fieldName, kNode.Value)
			}
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s: duplicate key %q in %s", file, key, fieldName)
		}
		boolVal, err := parseStrictBoolNode(file, fieldName, key, vNode)
		if err != nil {
			return nil, err
		}
		out[key] = boolVal
	}
	return out, nil
}

func parseStrictBoolNode(file, fieldName, key string, vNode *yaml.Node) (bool, error) {
	if vNode.Kind != yaml.ScalarNode {
		return false, fmt.Errorf("%s: %s[%q] must be true or false", file, fieldName, key)
	}
	if vNode.Tag == yamlTagBool {
		return vNode.Value == "true", nil
	}
	if vNode.Tag == yamlTagStr {
		switch strings.TrimSpace(vNode.Value) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return false, fmt.Errorf("%s: %s[%q] must be true or false", file, fieldName, key)
}

func matchClonePlatformRule(rules map[string]bool, remoteAlias, rawURL string) (val bool, matchedKey string, ok bool) {
	if len(rules) == 0 {
		return false, "", false
	}
	candidates := make([]string, 0, 4)
	appendUnique := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slices.Contains(candidates, s) {
			return
		}
		candidates = append(candidates, s)
	}
	host := manifest.ExtractRemoteHost(rawURL)
	appendUnique(host)
	appendUnique(remoteAlias)
	// Preserve explicit codeberg matching before DetectRemotePlatform folds codeberg into gitea.
	if strings.Contains(host, "codeberg") {
		appendUnique("codeberg")
	}
	appendUnique(manifest.DetectRemotePlatform(remoteAlias, rawURL))

	for _, cand := range candidates {
		if v, found := rules[cand]; found {
			return v, cand, true
		}
	}
	return false, "", false
}

func matchClonePathRule(rules map[string]bool, relPath string) (val bool, matchedPattern string, ok bool) {
	rel := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(relPath), "/"), "./")
	if len(rules) == 0 || rel == "" || rel == "." {
		return false, "", false
	}
	var hits []string
	for pat := range rules {
		if manifest.MatchesPathPatterns([]string{pat}, rel) {
			hits = append(hits, pat)
		}
	}
	if len(hits) == 0 {
		return false, "", false
	}
	sort.Slice(hits, func(i, j int) bool {
		return clonePatternMoreSpecific(hits[i], hits[j])
	})
	best := hits[0]
	return rules[best], best, true
}

func clonePatternMoreSpecific(a, b string) bool {
	aHasWild := strings.ContainsAny(a, "*?[")
	bHasWild := strings.ContainsAny(b, "*?[")
	if aHasWild != bHasWild {
		return !aHasWild
	}
	aLit := countLiteralChars(a)
	bLit := countLiteralChars(b)
	if aLit != bLit {
		return aLit > bLit
	}
	aSegs := strings.Count(a, "/")
	bSegs := strings.Count(b, "/")
	if aSegs != bSegs {
		return aSegs > bSegs
	}
	return a < b
}

func countLiteralChars(pat string) int {
	n := 0
	for _, r := range pat {
		if r != '*' && r != '?' && r != '[' && r != ']' {
			n++
		}
	}
	return n
}
