package manifest

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const (
	// LinkPolicyExplicit restricts a linked repository from unscoped operational commands
	// unless selected by an explicit positive selector (path, glob, @group) or --kind linked.
	LinkPolicyExplicit = "explicit"
	// LinkPolicyDefault lets an active linked repository participate in normal workspace selection.
	LinkPolicyDefault = "default"

	// LinkKindRepo declares a linked external Git repository (default).
	LinkKindRepo = "repo"
	// LinkKindDir declares a linked external non-Git directory (e.g. ~/.agents).
	LinkKindDir = "dir"
)

// LinkPathSpec declares candidate target paths for a shared linkTemplate across platforms.
// In YAML it accepts either a single string (sets Default) or a mapping with keys
// default, linux, darwin, and windows.
type LinkPathSpec struct {
	Default string `yaml:"default,omitempty"`
	Linux   string `yaml:"linux,omitempty"`
	Darwin  string `yaml:"darwin,omitempty"`
	Windows string `yaml:"windows,omitempty"`
}

// UnmarshalYAML parses either a shorthand string scalar or a strict per-platform mapping.
func (p *LinkPathSpec) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != yamlTagStr || strings.TrimSpace(value.Value) == "" {
			return errors.New("linkTemplate path must be a non-empty string or platform mapping")
		}
		p.Default = strings.TrimSpace(value.Value)
		return nil
	case yaml.MappingNode:
		seen := make(map[string]bool, len(value.Content)/2)
		for i := 0; i < len(value.Content); i += 2 {
			k, v := value.Content[i].Value, value.Content[i+1]
			if seen[k] {
				return fmt.Errorf("duplicate linkTemplate path field %q", k)
			}
			seen[k] = true
			if v.Kind != yaml.ScalarNode || v.Tag != yamlTagStr {
				return fmt.Errorf("linkTemplate path.%s must be a string", k)
			}
			trimmed := strings.TrimSpace(v.Value)
			switch k {
			case "default":
				p.Default = trimmed
			case "linux":
				p.Linux = trimmed
			case "darwin":
				p.Darwin = trimmed
			case "windows":
				p.Windows = trimmed
			default:
				return fmt.Errorf("unknown linkTemplate path platform %q (expected default, linux, darwin, or windows)", k)
			}
		}
		return nil
	default:
		return errors.New("linkTemplate path must be a string or platform mapping")
	}
}

// HasAny reports whether at least one candidate path is declared.
func (p LinkPathSpec) HasAny() bool {
	return p.Default != "" || p.Linux != "" || p.Darwin != "" || p.Windows != ""
}

// ForOS returns the platform-specific path for goos ("linux", "darwin", "windows"), if any.
func (p LinkPathSpec) ForOS(goos string) string {
	switch goos {
	case "linux":
		return p.Linux
	case "darwin":
		return p.Darwin
	case "windows":
		return p.Windows
	default:
		return ""
	}
}

// LinkTemplate declares a shared candidate runtime repository link in agent-repos.yaml.
// Candidate templates never grant external directory access automatically; each machine
// must explicitly activate them via `agent-repos links apply`.
type LinkTemplate struct {
	Kind   string       `yaml:"kind,omitempty"`
	Path   LinkPathSpec `yaml:"path"`
	Branch string       `yaml:"branch,omitempty"`
	Remote string       `yaml:"remote,omitempty"`
	Desc   string       `yaml:"desc,omitempty"`
	Tags   []string     `yaml:"tags,omitempty"`
	Mount  *bool        `yaml:"mount,omitempty"`
	Policy string       `yaml:"policy,omitempty"`
}

// EffectiveKind returns the normalized link kind (defaults to "repo").
func (t LinkTemplate) EffectiveKind() string {
	if k := strings.TrimSpace(t.Kind); k != "" {
		return k
	}
	return LinkKindRepo
}

// EffectiveMount reports whether this template mounts a local workspace directory link (default true).
func (t LinkTemplate) EffectiveMount() bool {
	if t.Mount == nil {
		return true
	}
	return *t.Mount
}

// EffectivePolicy returns the normalized selection policy (defaults to "explicit").
func (t LinkTemplate) EffectivePolicy() string {
	if p := strings.TrimSpace(t.Policy); p != "" {
		return p
	}
	return LinkPolicyExplicit
}

// ValidateLinkKey checks that key is a safe workspace-relative path suitable as a link key.
func ValidateLinkKey(key string) error {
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

// ValidateLinkKind checks that kind is empty, "repo", or "dir".
func ValidateLinkKind(kind string) error {
	switch strings.TrimSpace(kind) {
	case "", LinkKindRepo, LinkKindDir:
		return nil
	default:
		return fmt.Errorf("invalid link kind %q (expected repo or dir)", kind)
	}
}

// ValidateLinkPolicy checks that policy is empty, "explicit", or "default".
func ValidateLinkPolicy(policy string) error {
	switch strings.TrimSpace(policy) {
	case "", LinkPolicyExplicit, LinkPolicyDefault:
		return nil
	default:
		return fmt.Errorf("invalid link policy %q (expected explicit or default)", policy)
	}
}

func validateLinkTemplates(templates map[string]LinkTemplate, repos map[string]Declaration) error {
	for key, tpl := range templates {
		if err := ValidateLinkKey(key); err != nil {
			return fmt.Errorf("linkTemplates: %w", err)
		}
		if _, conflict := repos[key]; conflict {
			return fmt.Errorf("linkTemplates: %q conflicts with repos entry", key)
		}
		if err := ValidateLinkKind(tpl.Kind); err != nil {
			return fmt.Errorf("linkTemplates[%q]: %w", key, err)
		}
		if !tpl.Path.HasAny() {
			return fmt.Errorf("linkTemplates[%q]: path must declare at least one platform or default path", key)
		}
		if err := ValidateLinkPolicy(tpl.Policy); err != nil {
			return fmt.Errorf("linkTemplates[%q]: %w", key, err)
		}
		tpl.Kind = strings.TrimSpace(tpl.Kind)
		tpl.Branch = strings.TrimSpace(tpl.Branch)
		tpl.Remote = strings.TrimSpace(tpl.Remote)
		if tpl.EffectiveKind() == LinkKindDir && (tpl.Branch != "" || tpl.Remote != "") {
			return fmt.Errorf("linkTemplates[%q]: branch and remote are not allowed for kind: dir", key)
		}
		for _, tag := range tpl.Tags {
			if err := ValidateTag(tag); err != nil {
				return fmt.Errorf("linkTemplates[%q]: %w", key, err)
			}
		}
		tpl.Tags = MergeTags(tpl.Tags)
		tpl.Desc = strings.TrimSpace(tpl.Desc)
		tpl.Policy = strings.TrimSpace(tpl.Policy)
		templates[key] = tpl
	}
	return nil
}
