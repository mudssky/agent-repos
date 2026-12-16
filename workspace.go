package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type repository struct {
	Operation          string   `json:"operation,omitempty"`
	Path               string   `json:"path"`
	Kind               string   `json:"kind"`
	Remote             string   `json:"remote,omitempty"`
	Lazy               bool     `json:"lazy,omitempty"`
	Missing            bool     `json:"missing,omitempty"`
	Branch             string   `json:"branch,omitempty"`
	Head               string   `json:"head,omitempty"`
	Upstream           string   `json:"upstream,omitempty"`
	Target             string   `json:"target,omitempty"`
	Ahead              int      `json:"ahead"`
	Behind             int      `json:"behind"`
	Changes            int      `json:"changes"`
	StagedFiles        []string `json:"stagedFiles,omitempty"`
	UnstagedFiles      []string `json:"unstagedFiles,omitempty"`
	UntrackedFiles     []string `json:"untrackedFiles,omitempty"`
	ConflictFiles      []string `json:"conflictFiles,omitempty"`
	Staged             bool     `json:"staged"`
	Conflicts          int      `json:"conflicts"`
	PointerChanged     bool     `json:"pointerChanged,omitempty"`
	unstaged           []string
	untracked          []string
	dir, url           string
	originURL          string
	parent, rel, index string
}

func (r repository) isLazyUncloned() bool {
	return r.Lazy && r.Missing
}

func (r repository) effectiveURL() string {
	if r.url != "" {
		return r.url
	}
	return r.originURL
}

type initOptions struct {
	includeLazy bool
	targets     map[string]bool
}

func (o initOptions) shouldInit(repoPath string, lazy bool) bool {
	if len(o.targets) > 0 {
		return o.targets[repoPath]
	}
	return !lazy || o.includeLazy
}

type workspace struct {
	refreshed bool
	repos     []repository
	groups    map[string][]string
	skipped   []string
}

// resolveWorkspaceRoot returns the explicit directory when -C is passed; otherwise
// it walks up from dir to find the outermost managing workspace root (via repos.yaml
// or .gitmodules), falling back to the nearest enclosing Git worktree root.
func resolveWorkspaceRoot(dir string, explicit bool) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if explicit {
		return abs, nil
	}
	var gitRoots []string
	cur := abs
	for {
		if exists(filepath.Join(cur, ".git")) {
			gitRoots = append(gitRoots, cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if len(gitRoots) == 0 {
		return abs, nil
	}
	// Walk from outermost to innermost candidate root and pick the outermost one
	// whose manifest or .gitmodules actually owns a prefix of the current path.
	for i := len(gitRoots) - 1; i >= 1; i-- {
		cand := gitRoots[i]
		rel, err := filepath.Rel(cand, abs)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		if workspaceOwnsPath(cand, relSlash) {
			return cand, nil
		}
	}
	return gitRoots[0], nil
}

func workspaceOwnsPath(root, relSlash string) bool {
	if !exists(filepath.Join(root, "repos.yaml")) && !exists(filepath.Join(root, ".gitmodules")) {
		return false
	}
	m, err := loadManifest(root)
	if err != nil {
		return false
	}
	children, err := m.children(root)
	if err != nil {
		return false
	}
	for _, c := range children {
		if relSlash == c.path || strings.HasPrefix(relSlash, c.path+"/") {
			return true
		}
	}
	return false
}

func discover(root string, init bool) (*workspace, error) {
	return discoverWithOptions(context.Background(), root, init, initOptions{}, defaultLocalConcurrency())
}

func discoverWithConcurrency(ctx context.Context, root string, init bool, limit int) (*workspace, error) {
	return discoverWithOptions(ctx, root, init, initOptions{}, limit)
}

func discoverWithOptions(ctx context.Context, root string, init bool, opts initOptions, limit int) (*workspace, error) {
	w := &workspace{groups: map[string][]string{}}
	var err error
	if init || limit <= 1 {
		if err := ctx.Err(); err != nil {
			return w, err
		}
		err = w.visit(repository{Path: ".", Kind: "root", dir: root}, init, opts, 0)
	} else {
		err = w.discoverConcurrent(ctx, root, limit)
	}
	if err != nil {
		return w, err
	}
	if err := w.appendLocalLinks(root); err != nil {
		return w, err
	}
	return w, nil
}

// appendLocalLinks attaches cross-directory external repositories declared in untracked
// repos.local.yaml. Linked repositories participate in status/sync/commit/push/exec/run
// but never trigger parent init cloning or .gitignore writes.
func (w *workspace) appendLocalLinks(root string) error {
	links, err := loadLocalLinks(root)
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	existing := map[string]bool{}
	for _, r := range w.repos {
		existing[r.Path] = true
	}
	rootManifest, _ := loadManifest(root)
	for _, lk := range links {
		if existing[lk.Key] {
			return fmt.Errorf("%s: link %q conflicts with workspace repository path", localName, lk.Key)
		}
		if len(w.repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		r := repository{
			Path:   lk.Key,
			dir:    lk.Dir,
			Kind:   "linked",
			Remote: lk.Remote,
			Target: lk.Branch,
		}
		if !exists(filepath.Join(lk.Dir, ".git")) {
			r.Missing = true
			w.repos = append(w.repos, r)
			existing[lk.Key] = true
			continue
		}
		if err := r.inspect(); err != nil {
			return fmt.Errorf("%s (%s): %w", lk.Key, lk.Dir, err)
		}
		if r.Remote == "" {
			r.Remote = rootManifest.matchRemoteAlias(r.effectiveURL())
		}
		w.repos = append(w.repos, r)
		existing[lk.Key] = true
	}
	return nil
}

type scanEntry struct {
	skippedPath string
	node        *scanNode
}

type scanNode struct {
	repo     repository
	pin      string
	isSubmod bool
	depth    int
	groups   map[string][]string
	entries  []scanEntry
}

func (w *workspace) discoverConcurrent(ctx context.Context, root string, limit int) error {
	rootNode := &scanNode{
		repo:  repository{Path: ".", Kind: "root", dir: root},
		depth: 0,
	}
	frontier := []*scanNode{rootNode}
	total := 1

	for len(frontier) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, errs := runBounded(ctx, len(frontier), limit, func(ctx context.Context, idx int) (struct{}, error) {
			node := frontier[idx]
			if node.depth > 16 {
				return struct{}{}, errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
			}
			if err := node.repo.inspect(); err != nil {
				return struct{}{}, err
			}
			if node.isSubmod {
				node.repo.PointerChanged = node.pin != node.repo.Head
			}
			m, err := loadManifest(node.repo.dir)
			if err != nil {
				return struct{}{}, err
			}
			if node.repo.Remote == "" {
				node.repo.Remote = m.matchRemoteAlias(node.repo.effectiveURL())
			}
			children, err := m.children(node.repo.dir)
			if err != nil {
				return struct{}{}, fmt.Errorf("%s: %w", node.repo.Path, err)
			}
			groups := map[string][]string{}
			for name, patterns := range m.Groups {
				group := path.Join(node.repo.Path, name)
				if name == "" || path.Base(name) != name || name == ".." || name == "." {
					return struct{}{}, fmt.Errorf("invalid group name %q", name)
				}
				for _, pattern := range patterns {
					if _, err := path.Match(pattern, ""); err != nil || !filepath.IsLocal(pattern) || path.Clean(pattern) != pattern {
						return struct{}{}, fmt.Errorf("invalid group pattern %q", pattern)
					}
					groups[group] = append(groups[group], path.Join(node.repo.Path, pattern))
				}
			}
			node.groups = groups
			for _, c := range children {
				sub := repository{
					Path:   path.Join(node.repo.Path, c.path),
					dir:    filepath.Join(node.repo.dir, c.path),
					Kind:   "clone",
					Remote: c.remote,
					Lazy:   c.lazy,
					Target: c.branch,
					url:    c.url,
				}
				if c.skip {
					node.entries = append(node.entries, scanEntry{skippedPath: sub.Path})
					continue
				}
				if slices.Contains(node.repo.ConflictFiles, c.path) {
					continue
				}
				pin, err := indexPin(node.repo.dir, c)
				if err != nil {
					return struct{}{}, err
				}
				if c.module != "" {
					sub.Kind = "submodule"
					sub.parent, sub.rel = node.repo.Path, c.path
					if c.branch == "." && node.repo.Branch != "(detached)" {
						sub.Target = node.repo.Branch
					}
				}
				if !exists(filepath.Join(sub.dir, ".git")) {
					sub.Missing = true
					node.entries = append(node.entries, scanEntry{node: &scanNode{repo: sub, depth: node.depth + 1}})
					continue
				}
				node.entries = append(node.entries, scanEntry{node: &scanNode{
					repo:     sub,
					pin:      pin,
					isSubmod: c.module != "",
					depth:    node.depth + 1,
				}})
			}
			return struct{}{}, nil
		})
		for _, err := range errs {
			if err != nil {
				return err
			}
		}
		var next []*scanNode
		for _, node := range frontier {
			for _, entry := range node.entries {
				if entry.node == nil {
					continue
				}
				total++
				if total > 1024 {
					return errors.New("workspace exceeds 1024 repositories")
				}
				if !entry.node.repo.Missing {
					next = append(next, entry.node)
				}
			}
		}
		frontier = next
	}

	// Flatten in strict DFS pre-order so repos, groups, and skipped match serial discovery identically.
	var flatten func(node *scanNode)
	flatten = func(node *scanNode) {
		for k, v := range node.groups {
			w.groups[k] = append(w.groups[k], v...)
		}
		w.repos = append(w.repos, node.repo)
		for _, entry := range node.entries {
			if entry.skippedPath != "" {
				w.skipped = append(w.skipped, entry.skippedPath)
				continue
			}
			if entry.node != nil {
				flatten(entry.node)
			}
		}
	}
	flatten(rootNode)
	return nil
}

func (w *workspace) visit(r repository, init bool, opts initOptions, depth int) error {
	if depth > 16 || len(w.repos) >= 1024 {
		return errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
	}
	if err := r.inspect(); err != nil {
		return err
	}
	m, err := loadManifest(r.dir)
	if err != nil {
		return err
	}
	if r.Remote == "" {
		r.Remote = m.matchRemoteAlias(r.effectiveURL())
	}
	children, err := m.children(r.dir)
	if err != nil {
		return fmt.Errorf("%s: %w", r.Path, err)
	}
	for name, patterns := range m.Groups {
		group := path.Join(r.Path, name)
		if name == "" || path.Base(name) != name || name == ".." || name == "." {
			return fmt.Errorf("invalid group name %q", name)
		}
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || !filepath.IsLocal(pattern) || path.Clean(pattern) != pattern {
				return fmt.Errorf("invalid group pattern %q", pattern)
			}
			w.groups[group] = append(w.groups[group], path.Join(r.Path, pattern))
		}
	}
	index := len(w.repos)
	w.repos = append(w.repos, r)
	for _, c := range children {
		sub := repository{
			Path:   path.Join(r.Path, c.path),
			dir:    filepath.Join(r.dir, c.path),
			Kind:   "clone",
			Remote: c.remote,
			Lazy:   c.lazy,
			Target: c.branch,
			url:    c.url,
		}
		if c.skip {
			w.skipped = append(w.skipped, sub.Path)
			continue
		}
		if len(w.repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		if !init && slices.Contains(r.ConflictFiles, c.path) {
			continue
		}
		pin, err := indexPin(r.dir, c)
		if err != nil {
			return err
		}
		if c.module != "" {
			sub.Kind = "submodule"
			sub.parent, sub.rel = r.Path, c.path
			// Keep "." unresolved for status and locked restores on a detached parent.
			if c.branch == "." && r.Branch != "(detached)" {
				sub.Target = r.Branch
			}
		}
		if init && opts.shouldInit(sub.Path, c.lazy) {
			if err := initialize(r.dir, c); err != nil {
				return fmt.Errorf("%s: %w", sub.Path, err)
			}
		}
		if !exists(filepath.Join(sub.dir, ".git")) {
			sub.Missing = true
			w.repos = append(w.repos, sub)
			continue
		}
		at := len(w.repos)
		if err := w.visit(sub, init, opts, depth+1); err != nil {
			return err
		}
		if c.module != "" {
			w.repos[at].PointerChanged = pin != w.repos[at].Head
		}
	}
	if init {
		// Initializing children can change this repository's ignore file.
		current := repository{dir: r.dir, Path: r.Path, Kind: r.Kind, Remote: r.Remote, Lazy: r.Lazy, Target: r.Target, url: r.url, parent: r.parent, rel: r.rel}
		if err := current.inspect(); err != nil {
			return err
		}
		w.repos[index] = current
	}
	return nil
}

func indexPin(parent string, c child) (string, error) {
	entry, err := git(parent, "ls-files", "--stage", "-z", "--", c.path)
	if err != nil {
		return "", err
	}
	if c.module == "" {
		if entry != "" {
			return "", fmt.Errorf("%s: path already tracked by parent", c.path)
		}
		return "", nil
	}
	if !strings.HasPrefix(entry, "160000 ") || !strings.HasSuffix(entry, " 0\t"+c.path+"\x00") || strings.Count(entry, "\x00") != 1 {
		return "", fmt.Errorf("%s: missing or conflicted gitlink", c.path)
	}
	return strings.Fields(entry)[1], nil
}

func initialize(parent string, c child) error {
	dir := filepath.Join(parent, c.path)
	if !exists(filepath.Join(dir, ".git")) {
		if contents, err := os.ReadDir(dir); !errors.Is(err, os.ErrNotExist) && (err != nil || len(contents) != 0) {
			return errors.New("refusing to overwrite existing directory")
		}
		if c.module != "" {
			_, err := git(parent, "submodule", "update", "--init", "--checkout", "--", c.path)
			return err
		}
		if !strings.HasPrefix(c.url, "https://") && !strings.HasPrefix(c.url, "ssh://") && !strings.HasPrefix(c.url, "git@") && !filepath.IsAbs(c.url) {
			return errors.New("use HTTPS, SSH or an absolute local repository path")
		}
		args := []string{"clone", "--no-recurse-submodules"}
		if c.branch != "" {
			args = append(args, "--branch", c.branch)
		}
		if _, err := git(parent, append(args, "--", c.url, c.path)...); err != nil {
			return err
		}
	}
	if c.module != "" {
		return nil
	}
	// Only ignore a checkout after verifying its root and identity.
	if err := checkOrigin(dir, c.url); err != nil {
		return err
	}
	return ignoreClone(parent, c.path)
}

func ignoreClone(parent, rel string) error {
	// check-ignore does not support Git's literal pathspec mode. Match anchored
	// lines directly so a developer's global ignore cannot hide a missing rule.
	file := filepath.Join(parent, ".gitignore")
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return errors.New("unsafe .gitignore")
	}
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	rule := "/" + rel + "/"
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(line, "\r") == rule {
			return nil
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		rule = "\n" + rule
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintln(f, rule)
	return errors.Join(writeErr, f.Close())
}

func withFiles(repos []repository) []repository {
	out := make([]repository, len(repos))
	for i, r := range repos {
		r.UnstagedFiles = append([]string(nil), r.unstaged...)
		r.UntrackedFiles = append([]string(nil), r.untracked...)
		out[i] = r
	}
	return out
}

func normalizeSelector(filter string) string {
	if filter == "" || strings.HasPrefix(filter, "@") {
		return filter
	}
	cleaned := strings.TrimSuffix(filter, "/")
	if cleaned == "" || cleaned == "." || cleaned == "./" {
		return "."
	}
	return strings.TrimPrefix(cleaned, "./")
}

func isWholeWorkspace(filters []string, rf repoFilter) bool {
	if rf.Exact || rf.hasDynamic() {
		return false
	}
	if len(filters) == 0 {
		return true
	}
	return len(filters) == 1 && !strings.HasPrefix(filters[0], "!") && (filters[0] == "" || normalizeSelector(filters[0]) == ".")
}

func (w *workspace) selectRepos(filters []string, exact bool) ([]repository, error) {
	return w.selectReposWithExcludes(filters, exact)
}
