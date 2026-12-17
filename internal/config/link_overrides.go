package config

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	yamlTagNull = "!!null"
	yamlTagStr  = "!!str"
)

// LinkOverride describes a machine-local override for a shared linkTemplate key in
// untracked agent-repos.local.yaml. Overrides never depend on hostname and stay isolated
// per local workspace checkout.
type LinkOverride struct {
	Key     string
	Enabled *bool
	Path    string // Raw path string (expanded later during resolution, never via shell)
	Mount   *bool
	Policy  string
	Branch  string
	Remote  string
	Desc    string
	Tags    []string
}

func parseLinkOverridesNode(file string, node *yaml.Node) ([]LinkOverride, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == yamlTagNull {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: linkOverrides must be a mapping", file)
	}
	seen := map[string]bool{}
	var overrides []LinkOverride
	for i := 0; i < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		key := strings.TrimSpace(kNode.Value)
		if err := manifest.ValidateLinkKey(key); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s: duplicate linkOverride %q", file, key)
		}
		seen[key] = true

		ov, err := decodeLinkOverrideValue(file, key, vNode)
		if err != nil {
			return nil, err
		}
		overrides = append(overrides, ov)
	}
	sort.Slice(overrides, func(i, j int) bool { return overrides[i].Key < overrides[j].Key })
	return overrides, nil
}

func decodeLinkOverrideValue(file, key string, vNode *yaml.Node) (LinkOverride, error) {
	ov := LinkOverride{Key: key}
	switch vNode.Kind {
	case yaml.ScalarNode:
		if vNode.Tag != yamlTagStr || strings.TrimSpace(vNode.Value) == "" {
			return ov, fmt.Errorf("%s: linkOverride %q must specify a non-empty path string or mapping", file, key)
		}
		ov.Path = strings.TrimSpace(vNode.Value)
		return ov, nil
	case yaml.MappingNode:
		if err := decodeLinkOverrideMapping(file, key, vNode, &ov); err != nil {
			return ov, err
		}
		return ov, nil
	default:
		return ov, fmt.Errorf("%s: linkOverride %q must be a path string or mapping", file, key)
	}
}

func decodeLinkOverrideMapping(file, key string, vNode *yaml.Node, ov *LinkOverride) error {
	fieldSeen := map[string]bool{}
	for j := 0; j < len(vNode.Content); j += 2 {
		fk, fv := vNode.Content[j].Value, vNode.Content[j+1]
		if fieldSeen[fk] {
			return fmt.Errorf("%s: linkOverride %q duplicate field %q", file, key, fk)
		}
		fieldSeen[fk] = true
		if err := assignLinkOverrideField(file, key, fk, fv, ov); err != nil {
			return err
		}
	}
	ov.Tags = manifest.MergeTags(ov.Tags)
	return nil
}

func assignLinkOverrideField(file, key, fk string, fv *yaml.Node, ov *LinkOverride) error {
	switch fk {
	case "enabled", "mount":
		if fv.Kind != yaml.ScalarNode || fv.Tag != "!!bool" {
			return fmt.Errorf("%s: linkOverride %q field %q must be a boolean", file, key, fk)
		}
		b := fv.Value == "true"
		if fk == "enabled" {
			ov.Enabled = &b
		} else {
			ov.Mount = &b
		}
		return nil
	case "tags":
		if fv.Kind != yaml.SequenceNode {
			return fmt.Errorf("%s: linkOverride %q field %q must be a string list", file, key, fk)
		}
		for _, item := range fv.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != yamlTagStr {
				return fmt.Errorf("%s: linkOverride %q tags must contain strings", file, key)
			}
			if err := manifest.ValidateTag(item.Value); err != nil {
				return fmt.Errorf("%s: linkOverride %q: %w", file, key, err)
			}
			ov.Tags = append(ov.Tags, item.Value)
		}
		return nil
	case "path", "policy", "branch", "remote", "desc":
		if fv.Kind != yaml.ScalarNode || fv.Tag != yamlTagStr {
			return fmt.Errorf("%s: linkOverride %q field %q must be a string", file, key, fk)
		}
		val := strings.TrimSpace(fv.Value)
		switch fk {
		case "path":
			ov.Path = val
		case "policy":
			if err := manifest.ValidateLinkPolicy(val); err != nil {
				return fmt.Errorf("%s: linkOverride %q: %w", file, key, err)
			}
			ov.Policy = val
		case "branch":
			ov.Branch = val
		case "remote":
			ov.Remote = val
		case "desc":
			ov.Desc = val
		}
		return nil
	default:
		return fmt.Errorf("%s: linkOverride %q unknown field %q", file, key, fk)
	}
}

func validateLocalLinkSection(file, key string, value *yaml.Node, requireUntracked bool, sections map[string]bool) error {
	if !requireUntracked {
		return fmt.Errorf("%s: %s is only supported in workspace %s", file, key, LocalName)
	}
	if sections[key] {
		return fmt.Errorf("%s: duplicate key %q", file, key)
	}
	sections[key] = true
	if key == "links" {
		_, err := parseLinksNode(file, value)
		return err
	}
	_, err := parseLinkOverridesNode(file, value)
	return err
}

// LoadLocalLinkOverrides reads validated machine-local linkOverrides from the workspace's
// untracked agent-repos.local.yaml. Returns nil when agent-repos.local.yaml does not exist.
func LoadLocalLinkOverrides(root string) ([]LinkOverride, error) {
	return LoadLocalLinkOverridesContext(context.Background(), root)
}

// LoadLocalLinkOverridesContext is the context-aware variant of LoadLocalLinkOverrides.
func LoadLocalLinkOverridesContext(ctx context.Context, root string) ([]LinkOverride, error) {
	file := filepath.Join(root, LocalName)
	if !gitx.Exists(file) {
		return nil, nil
	}
	doc, _, err := readConfigFileContext(ctx, file, root, true)
	if err != nil {
		return nil, err
	}
	node := manifest.FindMappingNode(doc.Content[0], "linkOverrides")
	if node == nil {
		return nil, nil
	}
	return parseLinkOverridesNode(file, node)
}
