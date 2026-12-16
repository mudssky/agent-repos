package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
)

type defaults struct {
	Remote string `yaml:"remote"`
	Branch string `yaml:"branch"`
}

type declaration struct {
	defaults `yaml:",inline"`
	Repo     string `yaml:"repo"`
	URL      string `yaml:"url"`
	Lazy     *bool  `yaml:"lazy,omitempty"`
}

type scriptSpec struct {
	Desc     string
	Shell    string
	Args     []string
	Scope    []string
	Timeout  time.Duration
	FailFast bool
}

func (s *scriptSpec) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Tag != "!!str" || strings.TrimSpace(value.Value) == "" {
			return errors.New("script must be a non-empty string, string array, or mapping")
		}
		s.Shell = value.Value
		return nil
	case yaml.SequenceNode:
		var args []string
		for _, item := range value.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				return errors.New("script command array must contain strings")
			}
			args = append(args, item.Value)
		}
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return errors.New("script command array cannot be empty")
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
			switch k {
			case "desc":
				if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
					return errors.New("script desc must be a string")
				}
				s.Desc = v.Value
			case "cmd":
				switch v.Kind {
				case yaml.ScalarNode:
					if v.Tag != "!!str" || strings.TrimSpace(v.Value) == "" {
						return errors.New("script cmd must be a non-empty string or string array")
					}
					s.Shell = v.Value
				case yaml.SequenceNode:
					for _, item := range v.Content {
						if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
							return errors.New("script cmd array must contain strings")
						}
						s.Args = append(s.Args, item.Value)
					}
					if len(s.Args) == 0 || strings.TrimSpace(s.Args[0]) == "" {
						return errors.New("script cmd array cannot be empty")
					}
				default:
					return errors.New("script cmd must be a string or string array")
				}
			case "scope":
				if v.Kind != yaml.SequenceNode {
					return errors.New("script scope must be a string array")
				}
				for _, item := range v.Content {
					if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || strings.TrimSpace(item.Value) == "" {
						return errors.New("script scope entries must be non-empty strings")
					}
					s.Scope = append(s.Scope, item.Value)
				}
			case "timeout":
				if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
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
			default:
				return fmt.Errorf("unknown script field %q", k)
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

type manifest struct {
	Agent    map[string]string      `yaml:"agent"`
	Version  int                    `yaml:"version"`
	Defaults defaults               `yaml:"defaults"`
	Remotes  map[string]string      `yaml:"remotes"`
	Lazy     []string               `yaml:"lazy"`
	Repos    map[string]declaration `yaml:"repos"`
	Groups   map[string][]string    `yaml:"groups"`
	Scripts  map[string]scriptSpec  `yaml:"scripts"`
}

type child struct {
	path, url, branch, module, remote string
	skip, lazy                        bool
}

func validateLazyPattern(pattern string) error {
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

func matchLazyPattern(pattern, rel string) bool {
	if strings.HasSuffix(pattern, "/**") {
		base := strings.TrimSuffix(pattern, "/**")
		return rel == base || strings.HasPrefix(rel, base+"/")
	}
	if hit, err := path.Match(pattern, rel); err == nil && hit {
		return true
	}
	return rel == pattern || strings.HasPrefix(rel, pattern+"/")
}

func (m manifest) isLazyPath(rel string) bool {
	for _, pattern := range m.Lazy {
		if matchLazyPattern(pattern, rel) {
			return true
		}
	}
	return false
}

// matchRemoteAlias resolves the longest matching remote alias for a Git URL.
func (m manifest) matchRemoteAlias(rawURL string) string {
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

func loadManifest(dir string) (manifest, error) {
	var m manifest
	file := filepath.Join(dir, "repos.yaml")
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
	if m.Version != 1 || dec.Decode(new(any)) != io.EOF {
		return m, fmt.Errorf("%s: expected one version: 1 manifest", file)
	}
	for key := range m.Agent {
		if key != "commitPrompt" && key != "resolvePrompt" && key != "syncPrompt" {
			return m, fmt.Errorf("%s: %s is not a shared prompt, use repos.local.yaml for commands and model", file, key)
		}
	}
	for _, pattern := range m.Lazy {
		if err := validateLazyPattern(pattern); err != nil {
			return m, fmt.Errorf("%s: %w", file, err)
		}
	}
	for name := range m.Scripts {
		if strings.TrimSpace(name) == "" || strings.IndexFunc(name, unicode.IsSpace) >= 0 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return m, fmt.Errorf("%s: invalid script name %q", file, name)
		}
	}
	return m, nil
}

// Checkout paths are also Git pathspecs and anchored .gitignore entries.
// Reject ambiguous paths before any network or write operation.
func checkPath(dir, rel string) error {
	if strings.IndexFunc(rel, unicode.IsControl) >= 0 || !filepath.IsLocal(rel) || path.Clean(rel) != rel || rel == "." || strings.ContainsAny(rel, "\\:*?[]\x00\r\n\t") {
		return fmt.Errorf("unsafe checkout path %q", rel)
	}
	for _, part := range strings.Split(rel, "/") {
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

func (m manifest) children(dir string) ([]child, error) {
	subs, err := submodules(dir)
	if err != nil {
		return nil, err
	}
	for rel, decl := range m.Repos {
		if _, ok := subs[rel]; ok {
			return nil, fmt.Errorf("%q already belongs to .gitmodules; remove its repos.yaml entry", rel)
		}
		url := decl.URL
		remoteAlias := ""
		if url != "" && (decl.Remote != "" || decl.Repo != "") {
			return nil, fmt.Errorf("%s: use url or remote/repo, not both", rel)
		}
		if url == "" {
			alias := decl.Remote
			if alias == "" {
				alias = m.Defaults.Remote
			}
			base := strings.TrimRight(m.Remotes[alias], "/")
			if base == "" {
				return nil, fmt.Errorf("%s: unknown remote %q", rel, alias)
			}
			name := decl.Repo
			if name == "" {
				name = path.Base(rel)
			}
			if !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, "\\") {
				return nil, fmt.Errorf("%s: invalid repo name", rel)
			}
			url = base + "/" + strings.TrimSuffix(name, ".git") + ".git"
			remoteAlias = alias
		} else {
			remoteAlias = m.matchRemoteAlias(url)
		}
		branch := decl.Branch
		if branch == "" {
			branch = m.Defaults.Branch
		}
		isLazy := m.isLazyPath(rel)
		if decl.Lazy != nil {
			isLazy = *decl.Lazy
		}
		subs[rel] = child{path: rel, branch: branch, url: url, remote: remoteAlias, lazy: isLazy}
	}
	list := make([]child, 0, len(subs))
	for _, c := range subs {
		if c.skip {
			list = append(list, c)
			continue
		}
		if err := checkPath(dir, c.path); err != nil {
			return nil, err
		}
		// A nested repository owns its own children, even if absent from our manifest.
		for p := path.Dir(c.path); p != "."; p = path.Dir(p) {
			if _, ok := subs[p]; ok || exists(filepath.Join(dir, p, ".git")) {
				return nil, fmt.Errorf("declare %q in its direct parent %q", c.path, p)
			}
		}
		if c.branch == "." && c.module == "" {
			return nil, fmt.Errorf("%s: branch=. requires a submodule", c.path)
		}
		if c.branch != "" && c.branch != "." {
			if validated, err := git(dir, "check-ref-format", "--branch", c.branch); err != nil || validated != c.branch {
				return nil, fmt.Errorf("%s: invalid branch %q", c.path, c.branch)
			}
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].path < list[j].path })
	return list, nil
}
