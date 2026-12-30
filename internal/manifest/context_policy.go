package manifest

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// ContextInt is a non-negative integer field that accepts either YAML integer or numeric string
// scalars so manifests remain compatible with both `6000` and `"6000"`.
type ContextInt struct {
	Value int
	Set   bool
}

// UnmarshalYAML decodes an integer or numeric string scalar into ContextInt.
func (c *ContextInt) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return errors.New("expected non-negative integer")
	}
	if value.Tag == "!!null" {
		c.Set = false
		c.Value = 0
		return nil
	}
	raw := strings.TrimSpace(value.Value)
	if raw == "" {
		c.Set = false
		c.Value = 0
		return nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fmt.Errorf("expected non-negative integer (got %q)", value.Value)
	}
	c.Value = n
	c.Set = true
	return nil
}

// ContextPathRule declares per-path context filtering and workspace-level injection rules.
type ContextPathRule struct {
	Instructions  *bool    `yaml:"instructions,omitempty"`
	Skills        *bool    `yaml:"skills,omitempty"`
	ExcludeSkills []string `yaml:"excludeSkills,omitempty"`
	Inject        string   `yaml:"inject,omitempty"`
	InjectFiles   []string `yaml:"injectFiles,omitempty"`
}

// ContextPolicy declares workspace-shared context truncation bounds, skill exclusions,
// and per-path filtering/injection rules in root agent-repos.yaml.
// Only the active workspace root manifest participates in context policy resolution;
// nested or external child manifests never override parent context rules.
type ContextPolicy struct {
	MaxInstructionChars ContextInt                 `yaml:"maxInstructionChars,omitempty"`
	MaxSkills           ContextInt                 `yaml:"maxSkills,omitempty"`
	MaxSkillDescChars   ContextInt                 `yaml:"maxSkillDescChars,omitempty"`
	ExcludeSkills       []string                   `yaml:"excludeSkills,omitempty"`
	ByPath              map[string]ContextPathRule `yaml:"byPath,omitempty"`
}

// ValidateSkillExcludePattern validates and normalizes one skill exclude pattern
// (exact name, path.Match glob such as "ui-ux-*", or "!" negation prefix).
func ValidateSkillExcludePattern(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.IndexFunc(trimmed, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("invalid excludeSkills pattern %q", raw)
	}
	body := strings.TrimPrefix(trimmed, "!")
	if body == "" || strings.ContainsAny(body, "/\\") {
		return "", fmt.Errorf("invalid excludeSkills pattern %q", raw)
	}
	if _, err := path.Match(body, ""); err != nil {
		return "", fmt.Errorf("invalid excludeSkills pattern %q: %w", raw, err)
	}
	return trimmed, nil
}

// ValidateContextInjectFile validates and normalizes one workspace-relative inject file path.
func ValidateContextInjectFile(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.IndexFunc(trimmed, unicode.IsControl) >= 0 || strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("unsafe injectFiles path %q (must be a local relative path)", raw)
	}
	cleaned := path.Clean(filepath.ToSlash(trimmed))
	if !filepath.IsLocal(cleaned) || cleaned == "." || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("unsafe injectFiles path %q (must be a local relative path)", raw)
	}
	return cleaned, nil
}

// ValidateContextPathRule validates and normalizes a ContextPathRule in place.
func ValidateContextPathRule(rule *ContextPathRule) error {
	if len(rule.ExcludeSkills) > 0 {
		norm := make([]string, 0, len(rule.ExcludeSkills))
		for _, raw := range rule.ExcludeSkills {
			pat, err := ValidateSkillExcludePattern(raw)
			if err != nil {
				return err
			}
			norm = append(norm, pat)
		}
		rule.ExcludeSkills = norm
	}
	if strings.ContainsRune(rule.Inject, '\x00') {
		return errors.New("inject text cannot contain NUL byte")
	}
	if len(rule.InjectFiles) > 0 {
		norm := make([]string, 0, len(rule.InjectFiles))
		for _, raw := range rule.InjectFiles {
			rel, err := ValidateContextInjectFile(raw)
			if err != nil {
				return err
			}
			norm = append(norm, rel)
		}
		rule.InjectFiles = norm
	}
	return nil
}

func validateManifestContextPolicy(file string, pol *ContextPolicy) error {
	if len(pol.ExcludeSkills) > 0 {
		norm := make([]string, 0, len(pol.ExcludeSkills))
		for _, raw := range pol.ExcludeSkills {
			pat, err := ValidateSkillExcludePattern(raw)
			if err != nil {
				return fmt.Errorf("%s: context.excludeSkills: %w", file, err)
			}
			norm = append(norm, pat)
		}
		pol.ExcludeSkills = norm
	}
	if len(pol.ByPath) > 0 {
		norm := make(map[string]ContextPathRule, len(pol.ByPath))
		for rawPat, rule := range pol.ByPath {
			p := strings.TrimSpace(rawPat)
			if err := ValidateLazyPattern(p); err != nil {
				return fmt.Errorf("%s: context.byPath: %w", file, err)
			}
			if _, dup := norm[p]; dup {
				return fmt.Errorf("%s: duplicate key %q in context.byPath", file, p)
			}
			if err := ValidateContextPathRule(&rule); err != nil {
				return fmt.Errorf("%s: context.byPath[%q]: %w", file, p, err)
			}
			norm[p] = rule
		}
		pol.ByPath = norm
	}
	return nil
}
