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
}

type manifest struct {
	Agent    map[string]string      `yaml:"agent"`
	Version  int                    `yaml:"version"`
	Defaults defaults               `yaml:"defaults"`
	Remotes  map[string]string      `yaml:"remotes"`
	Repos    map[string]declaration `yaml:"repos"`
	Groups   map[string][]string    `yaml:"groups"`
}

type child struct {
	path, url, branch, module string
	skip                      bool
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
		}
		branch := decl.Branch
		if branch == "" {
			branch = m.Defaults.Branch
		}
		subs[rel] = child{path: rel, branch: branch, url: url}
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
