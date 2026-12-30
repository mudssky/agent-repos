package config

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	contextKeyExcludeSkills = "excludeSkills"
	contextKeyByPath        = "byPath"
)

// SkillExcludeRule records one ordered skill exclusion or "!" re-inclusion rule with its source.
type SkillExcludeRule struct {
	Pattern string
	Source  string
}

// ContextInjectionSpec describes one parent-injected inline snippet or workspace-relative file.
type ContextInjectionSpec struct {
	Source string
	Text   string
	File   string
}

// ResolvedRepoContextPolicy holds the effective filtering and parent-injection policy for one repo.
type ResolvedRepoContextPolicy struct {
	InstructionsEnabled bool
	InstructionsSource  string
	SkillsEnabled       bool
	SkillsSource        string
	ExcludeRules        []SkillExcludeRule
	Injections          []ContextInjectionSpec
}

// ShouldExcludeSkill evaluates ordered ExcludeRules against a skill name (last matching rule wins).
func (r ResolvedRepoContextPolicy) ShouldExcludeSkill(name string) (excluded bool, source string) {
	for _, rule := range r.ExcludeRules {
		negated := false
		pat := rule.Pattern
		if after, ok := strings.CutPrefix(pat, "!"); ok {
			negated = true
			pat = after
		}
		if hit, err := path.Match(pat, name); err == nil && hit {
			excluded = !negated
			source = rule.Source
		}
	}
	return excluded, source
}

// ContextPolicy holds layered global, shared workspace, and local context filtering/injection rules.
// Only the active workspace root manifest participates in the shared layer so nested child manifests
// cannot override parent workspace context policies.
type ContextPolicy struct {
	GlobalExcludeSkills []string
	SharedExcludeSkills []string
	SharedByPath        map[string]manifest.ContextPathRule
	LocalExcludeSkills  []string
	LocalByPath         map[string]manifest.ContextPathRule
}

// IsEmpty reports whether no ignore or injection rules are configured at any layer.
func (p ContextPolicy) IsEmpty() bool {
	return len(p.GlobalExcludeSkills) == 0 &&
		len(p.SharedExcludeSkills) == 0 &&
		len(p.SharedByPath) == 0 &&
		len(p.LocalExcludeSkills) == 0 &&
		len(p.LocalByPath) == 0
}

// ResolveRepo computes the effective context policy for repoPath.
func (p ContextPolicy) ResolveRepo(repoPath string) ResolvedRepoContextPolicy {
	res := ResolvedRepoContextPolicy{
		InstructionsEnabled: true,
		SkillsEnabled:       true,
	}

	appendExcludes := func(patterns []string, source string) {
		for _, pat := range patterns {
			res.ExcludeRules = append(res.ExcludeRules, SkillExcludeRule{
				Pattern: pat,
				Source:  source,
			})
		}
	}

	appendExcludes(p.GlobalExcludeSkills, "global.excludeSkills")
	appendExcludes(p.SharedExcludeSkills, "project.excludeSkills")

	seenFiles := map[string]bool{}
	applyLayer := func(rules map[string]manifest.ContextPathRule, prefix string) {
		hits := matchContextPathRules(rules, repoPath)
		for _, pat := range hits {
			rule := rules[pat]
			src := prefix + pat
			if rule.Instructions != nil {
				res.InstructionsEnabled = *rule.Instructions
				res.InstructionsSource = src
			}
			if rule.Skills != nil {
				res.SkillsEnabled = *rule.Skills
				res.SkillsSource = src
			}
			appendExcludes(rule.ExcludeSkills, src)
			if strings.TrimSpace(rule.Inject) != "" {
				res.Injections = append(res.Injections, ContextInjectionSpec{
					Source: src,
					Text:   rule.Inject,
				})
			}
			for _, f := range rule.InjectFiles {
				if seenFiles[f] {
					continue
				}
				seenFiles[f] = true
				res.Injections = append(res.Injections, ContextInjectionSpec{
					Source: src,
					File:   f,
				})
			}
		}
	}

	applyLayer(p.SharedByPath, "project.path:")
	appendExcludes(p.LocalExcludeSkills, "local.excludeSkills")
	applyLayer(p.LocalByPath, "local.path:")

	return res
}

// LoadContextPolicy loads the layered context policy for root.
func LoadContextPolicy(root string) (ContextPolicy, error) {
	return LoadContextPolicyContext(context.Background(), root)
}

// LoadContextPolicyContext loads the layered context policy for root honoring ctx.
func LoadContextPolicyContext(ctx context.Context, root string) (ContextPolicy, error) {
	var pol ContextPolicy
	if err := loadGlobalContextPolicy(ctx, &pol); err != nil {
		return pol, err
	}
	if err := loadSharedContextPolicy(root, &pol); err != nil {
		return pol, err
	}
	if err := loadLocalContextPolicy(ctx, root, &pol); err != nil {
		return pol, err
	}
	return pol, nil
}

func loadGlobalContextPolicy(ctx context.Context, pol *ContextPolicy) error {
	globalDoc, _, globalFile, err := GlobalConfigContext(ctx)
	if err != nil {
		return err
	}
	if globalDoc == nil || len(globalDoc.Content) != 1 {
		return nil
	}
	excludes, err := extractContextExcludeSkills(globalFile, globalDoc.Content[0])
	if err != nil {
		return err
	}
	if len(excludes) > 0 {
		pol.GlobalExcludeSkills = excludes
	}
	return nil
}

func loadSharedContextPolicy(root string, pol *ContextPolicy) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	m, err := manifest.Load(root)
	if err != nil {
		return err
	}
	if len(m.Context.ExcludeSkills) > 0 {
		pol.SharedExcludeSkills = m.Context.ExcludeSkills
	}
	if len(m.Context.ByPath) > 0 {
		pol.SharedByPath = m.Context.ByPath
	}
	return nil
}

func loadLocalContextPolicy(ctx context.Context, root string, pol *ContextPolicy) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	localFile := filepath.Join(root, LocalName)
	if !gitx.Exists(localFile) {
		return nil
	}
	localDoc, _, err := LocalConfigContext(ctx, root)
	if err != nil {
		return err
	}
	if localDoc == nil || len(localDoc.Content) != 1 {
		return nil
	}
	excludes, err := extractContextExcludeSkills(localFile, localDoc.Content[0])
	if err != nil {
		return err
	}
	if len(excludes) > 0 {
		pol.LocalExcludeSkills = excludes
	}
	byPath, err := extractContextByPath(localFile, localDoc.Content[0])
	if err != nil {
		return err
	}
	if len(byPath) > 0 {
		pol.LocalByPath = byPath
	}
	return nil
}

func validateContextPolicyEntry(file, subKey string, v *yaml.Node, requireUntracked bool, seenSpecial map[string]bool) error {
	fullKey := "context." + subKey
	if subKey == contextKeyByPath && !requireUntracked {
		return fmt.Errorf("%s: %s is only supported in workspace %s", file, fullKey, LocalName)
	}
	if seenSpecial[subKey] {
		return fmt.Errorf("%s: duplicate preference %q", file, fullKey)
	}
	seenSpecial[subKey] = true
	if subKey == contextKeyExcludeSkills {
		_, err := parseSkillExcludeListNode(file, fullKey, v)
		return err
	}
	_, err := parseContextByPathNode(file, fullKey, v)
	return err
}

func extractContextExcludeSkills(file string, rootMapping *yaml.Node) ([]string, error) {
	ctxNode := manifest.FindMappingNode(rootMapping, "context")
	if ctxNode == nil {
		return nil, nil
	}
	listNode := manifest.FindMappingNode(ctxNode, contextKeyExcludeSkills)
	if listNode == nil {
		return nil, nil
	}
	return parseSkillExcludeListNode(file, "context."+contextKeyExcludeSkills, listNode)
}

func extractContextByPath(file string, rootMapping *yaml.Node) (map[string]manifest.ContextPathRule, error) {
	ctxNode := manifest.FindMappingNode(rootMapping, "context")
	if ctxNode == nil {
		return nil, nil
	}
	mapNode := manifest.FindMappingNode(ctxNode, contextKeyByPath)
	if mapNode == nil {
		return nil, nil
	}
	return parseContextByPathNode(file, "context."+contextKeyByPath, mapNode)
}

func parseSkillExcludeListNode(file, fieldName string, node *yaml.Node) ([]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: %s must be a string list", file, fieldName)
	}
	out := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: %s entries must be strings", file, fieldName)
		}
		pat, err := manifest.ValidateSkillExcludePattern(item.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, fieldName, err)
		}
		out = append(out, pat)
	}
	return out, nil
}

func parseContextByPathNode(file, fieldName string, node *yaml.Node) (map[string]manifest.ContextPathRule, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: %s must be a mapping", file, fieldName)
	}
	out := make(map[string]manifest.ContextPathRule, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		if kNode.Kind != yaml.ScalarNode || kNode.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: %s keys must be strings", file, fieldName)
		}
		key := strings.TrimSpace(kNode.Value)
		if err := manifest.ValidateLazyPattern(key); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, fieldName, err)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s: duplicate key %q in %s", file, key, fieldName)
		}
		rule, err := parseContextPathRuleNode(file, fmt.Sprintf("%s[%q]", fieldName, key), vNode)
		if err != nil {
			return nil, err
		}
		out[key] = rule
	}
	return out, nil
}

func parseContextPathRuleNode(file, label string, node *yaml.Node) (manifest.ContextPathRule, error) {
	var rule manifest.ContextPathRule
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return rule, nil
	}
	if node.Kind != yaml.MappingNode {
		return rule, fmt.Errorf("%s: %s must be a mapping", file, label)
	}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		fk, fv := node.Content[i].Value, node.Content[i+1]
		if seen[fk] {
			return rule, fmt.Errorf("%s: %s duplicate field %q", file, label, fk)
		}
		seen[fk] = true
		if err := parseContextPathRuleField(file, label, fk, fv, &rule); err != nil {
			return rule, err
		}
	}
	if err := manifest.ValidateContextPathRule(&rule); err != nil {
		return rule, fmt.Errorf("%s: %s: %w", file, label, err)
	}
	return rule, nil
}

func parseContextPathRuleField(file, label, fk string, fv *yaml.Node, rule *manifest.ContextPathRule) error {
	switch fk {
	case "instructions", "skills":
		b, err := parseStrictBoolNode(file, label, fk, fv)
		if err != nil {
			return err
		}
		if fk == "instructions" {
			rule.Instructions = &b
		} else {
			rule.Skills = &b
		}
	case contextKeyExcludeSkills:
		list, err := parseSkillExcludeListNode(file, label+"."+fk, fv)
		if err != nil {
			return err
		}
		rule.ExcludeSkills = list
	case "inject":
		if fv.Kind == yaml.ScalarNode && fv.Tag == yamlTagNull {
			return nil
		}
		if fv.Kind != yaml.ScalarNode || fv.Tag != yamlTagStr {
			return fmt.Errorf("%s: %s.inject must be a string", file, label)
		}
		rule.Inject = fv.Value
	case "injectFiles":
		list, err := parseContextInjectFilesNode(file, label+".injectFiles", fv)
		if err != nil {
			return err
		}
		rule.InjectFiles = list
	default:
		return fmt.Errorf("%s: %s unknown field %q", file, label, fk)
	}
	return nil
}

func parseContextInjectFilesNode(file, fieldName string, node *yaml.Node) ([]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: %s must be a string list", file, fieldName)
	}
	out := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
			return nil, fmt.Errorf("%s: %s entries must be strings", file, fieldName)
		}
		rel, err := manifest.ValidateContextInjectFile(item.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", file, fieldName, err)
		}
		out = append(out, rel)
	}
	return out, nil
}

// matchContextPathRules returns matching patterns sorted from broadest to most specific
// (breaking specificity ties lexicographically for deterministic stacking).
func matchContextPathRules(rules map[string]manifest.ContextPathRule, repoPath string) []string {
	if len(rules) == 0 {
		return nil
	}
	rel := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(repoPath), "/"), "./")
	if rel == "" {
		return nil
	}
	var hits []string
	for pat := range rules {
		if rel == "." {
			if pat == "." {
				hits = append(hits, pat)
			}
			continue
		}
		if manifest.MatchesPathPatterns([]string{pat}, rel) {
			hits = append(hits, pat)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		return contextPatternBroader(hits[i], hits[j])
	})
	return hits
}

func contextPatternBroader(a, b string) bool {
	aHasWild := strings.ContainsAny(a, "*?[")
	bHasWild := strings.ContainsAny(b, "*?[")
	if aHasWild != bHasWild {
		return aHasWild
	}
	aLit := countLiteralChars(a)
	bLit := countLiteralChars(b)
	if aLit != bLit {
		return aLit < bLit
	}
	aSegs := strings.Count(a, "/")
	bSegs := strings.Count(b, "/")
	if aSegs != bSegs {
		return aSegs < bSegs
	}
	return a < b
}
