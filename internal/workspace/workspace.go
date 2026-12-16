package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// Repository represents a single discovered Git repository in the workspace.
type Repository struct {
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
	Dir                string   `json:"-"`
	URL                string   `json:"-"`
	originURL          string
	unstaged           []string
	untracked          []string
	parent, rel, index string
}

// IsLazyUncloned reports whether r is a lazy/archive repository that has not been cloned locally.
func (r Repository) IsLazyUncloned() bool {
	return r.Lazy && r.Missing
}

// EffectiveURL returns the manifest-declared URL or falls back to the repository's local origin URL.
func (r Repository) EffectiveURL() string {
	if r.URL != "" {
		return r.URL
	}
	return r.originURL
}

// InitOptions controls selective or lazy-inclusive initialization during discovery.
type InitOptions struct {
	IncludeLazy bool
	Targets     map[string]bool
}

func (o InitOptions) shouldInit(repoPath string, lazy bool) bool {
	if len(o.Targets) > 0 {
		return o.Targets[repoPath]
	}
	return !lazy || o.IncludeLazy
}

// Workspace holds the discovered repositories, resolved group patterns, and skipped submodule paths.
type Workspace struct {
	Refreshed bool
	Repos     []Repository
	Groups    map[string][]string
	Skipped   []string
}

// Names formats a list of file or repository names using Go quoting separated by Chinese enumeration commas.
func Names(files []string) string {
	parts := make([]string, len(files))
	for i, file := range files {
		parts[i] = strconv.Quote(file)
	}
	return strings.Join(parts, "、")
}

// Inspect reads Git status, staged entries, conflicts, and in-progress operations for r.
func (r *Repository) Inspect() error {
	if err := gitx.CheckOrigin(r.Dir, r.URL); err != nil {
		return err
	}
	if r.URL != "" {
		r.originURL = r.URL
	} else if origin, err := gitx.Git(r.Dir, "config", "--get", "remote.origin.url"); err == nil {
		r.originURL = strings.TrimSpace(origin)
	}
	data, err := gitx.Git(r.Dir, "status", "--branch", "--ahead-behind", "--porcelain=v2", "--ignore-submodules=all", "-unormal", "-z")
	if err != nil {
		return err
	}
	if data != "" {
		records := strings.Split(strings.TrimSuffix(data, "\x00"), "\x00")
		for i := 0; i < len(records); i++ {
			line := records[i]
			switch {
			case strings.HasPrefix(line, "# branch.head "):
				r.Branch = strings.TrimPrefix(line, "# branch.head ")
			case strings.HasPrefix(line, "# branch.oid "):
				r.Head = strings.TrimPrefix(line, "# branch.oid ")
			case strings.HasPrefix(line, "# branch.upstream "):
				r.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
			case strings.HasPrefix(line, "# branch.ab "):
				if _, err := fmt.Sscanf(line, "# branch.ab +%d -%d", &r.Ahead, &r.Behind); err != nil {
					return err
				}
			case strings.HasPrefix(line, "u "):
				// Count below, including unmerged gitlinks hidden by status.
			case strings.HasPrefix(line, "1 "):
				r.Changes++
				if parts := strings.SplitN(line, " ", 9); len(parts) == 9 && len(parts[1]) == 2 && parts[1][1] != '.' {
					r.unstaged = append(r.unstaged, parts[8])
				}
			case strings.HasPrefix(line, "2 "):
				r.Changes++
				if parts := strings.SplitN(line, " ", 10); len(parts) == 10 && len(parts[1]) == 2 && parts[1][1] != '.' {
					r.unstaged = append(r.unstaged, parts[9])
				}
				// Porcelain v2 -z follows rename/copy entries with a NUL-terminated origPath.
				i++
			case strings.HasPrefix(line, "? "):
				r.Changes++
				r.untracked = append(r.untracked, strings.TrimPrefix(line, "? "))
			case line != "" && !strings.HasPrefix(line, "#"):
				r.Changes++
			}
		}
	}
	// A changed gitlink is not a file edit. A staged pointer still blocks sync.
	staged, err := gitx.Git(r.Dir, "diff", "--cached", "--raw", "--no-abbrev", "-z", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if staged != "" {
		r.index = staged
		fields := strings.Split(strings.TrimSuffix(staged, "\x00"), "\x00")
		if len(fields)%2 != 0 {
			return errors.New("invalid Git index output")
		}
		for i := 1; i < len(fields); i += 2 {
			if strings.HasSuffix(fields[i-1], " U") {
				r.ConflictFiles = append(r.ConflictFiles, fields[i])
			} else {
				r.StagedFiles = append(r.StagedFiles, fields[i])
			}
		}
	}
	r.Staged = len(r.StagedFiles) > 0
	r.Conflicts = len(r.ConflictFiles)
	dir, err := gitx.Git(r.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if gitx.Exists(filepath.Join(dir, name)) {
			r.Operation = name
			break
		}
	}
	return nil
}

// ResolveRoot returns the explicit directory when explicit is true; otherwise
// it walks up from dir to find the outermost managing workspace root (via repos.yaml
// or .gitmodules), falling back to the nearest enclosing Git worktree root.
func ResolveRoot(dir string, explicit bool) (string, error) {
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
		if gitx.Exists(filepath.Join(cur, ".git")) {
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
	if !gitx.Exists(filepath.Join(root, "repos.yaml")) && !gitx.Exists(filepath.Join(root, ".gitmodules")) {
		return false
	}
	m, err := manifest.Load(root)
	if err != nil {
		return false
	}
	children, err := m.Children(root)
	if err != nil {
		return false
	}
	for _, c := range children {
		if relSlash == c.Path || strings.HasPrefix(relSlash, c.Path+"/") {
			return true
		}
	}
	return false
}

// Discover scans the workspace rooted at root using default local concurrency.
func Discover(root string, init bool) (*Workspace, error) {
	return DiscoverWithOptions(context.Background(), root, init, InitOptions{}, gitx.DefaultLocalConcurrency())
}

// DiscoverWithConcurrency scans the workspace rooted at root with the specified concurrency limit.
func DiscoverWithConcurrency(ctx context.Context, root string, init bool, limit int) (*Workspace, error) {
	return DiscoverWithOptions(ctx, root, init, InitOptions{}, limit)
}

// DiscoverWithOptions scans (and optionally initializes) the workspace rooted at root.
func DiscoverWithOptions(ctx context.Context, root string, init bool, opts InitOptions, limit int) (*Workspace, error) {
	w := &Workspace{Groups: map[string][]string{}}
	var err error
	if init || limit <= 1 {
		if err := ctx.Err(); err != nil {
			return w, err
		}
		err = w.visit(Repository{Path: ".", Kind: "root", Dir: root}, init, opts, 0)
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
func (w *Workspace) appendLocalLinks(root string) error {
	links, err := config.LoadLocalLinks(root)
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	existing := map[string]bool{}
	for _, r := range w.Repos {
		existing[r.Path] = true
	}
	rootManifest, _ := manifest.Load(root)
	for _, lk := range links {
		if existing[lk.Key] {
			return fmt.Errorf("%s: link %q conflicts with workspace repository path", config.LocalName, lk.Key)
		}
		if len(w.Repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		r := Repository{
			Path:   lk.Key,
			Dir:    lk.Dir,
			Kind:   "linked",
			Remote: lk.Remote,
			Target: lk.Branch,
		}
		if !gitx.Exists(filepath.Join(lk.Dir, ".git")) {
			r.Missing = true
			w.Repos = append(w.Repos, r)
			existing[lk.Key] = true
			continue
		}
		if err := r.Inspect(); err != nil {
			return fmt.Errorf("%s (%s): %w", lk.Key, lk.Dir, err)
		}
		if r.Remote == "" {
			r.Remote = rootManifest.MatchRemoteAlias(r.EffectiveURL())
		}
		w.Repos = append(w.Repos, r)
		existing[lk.Key] = true
	}
	return nil
}

type scanEntry struct {
	skippedPath string
	node        *scanNode
}

type scanNode struct {
	repo     Repository
	pin      string
	isSubmod bool
	depth    int
	groups   map[string][]string
	entries  []scanEntry
}

func (w *Workspace) discoverConcurrent(ctx context.Context, root string, limit int) error {
	rootNode := &scanNode{
		repo:  Repository{Path: ".", Kind: "root", Dir: root},
		depth: 0,
	}
	frontier := []*scanNode{rootNode}
	total := 1

	for len(frontier) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, errs := gitx.RunBounded(ctx, len(frontier), limit, func(ctx context.Context, idx int) (struct{}, error) {
			node := frontier[idx]
			if node.depth > 16 {
				return struct{}{}, errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
			}
			if err := node.repo.Inspect(); err != nil {
				return struct{}{}, err
			}
			if node.isSubmod {
				node.repo.PointerChanged = node.pin != node.repo.Head
			}
			m, err := manifest.Load(node.repo.Dir)
			if err != nil {
				return struct{}{}, err
			}
			if node.repo.Remote == "" {
				node.repo.Remote = m.MatchRemoteAlias(node.repo.EffectiveURL())
			}
			children, err := m.Children(node.repo.Dir)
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
				sub := Repository{
					Path:   path.Join(node.repo.Path, c.Path),
					Dir:    filepath.Join(node.repo.Dir, c.Path),
					Kind:   "clone",
					Remote: c.Remote,
					Lazy:   c.Lazy,
					Target: c.Branch,
					URL:    c.URL,
				}
				if c.Skip {
					node.entries = append(node.entries, scanEntry{skippedPath: sub.Path})
					continue
				}
				if slices.Contains(node.repo.ConflictFiles, c.Path) {
					continue
				}
				pin, err := indexPin(node.repo.Dir, c)
				if err != nil {
					return struct{}{}, err
				}
				if c.Module != "" {
					sub.Kind = "submodule"
					sub.parent, sub.rel = node.repo.Path, c.Path
					if c.Branch == "." && node.repo.Branch != "(detached)" {
						sub.Target = node.repo.Branch
					}
				}
				if !gitx.Exists(filepath.Join(sub.Dir, ".git")) {
					sub.Missing = true
					node.entries = append(node.entries, scanEntry{node: &scanNode{repo: sub, depth: node.depth + 1}})
					continue
				}
				node.entries = append(node.entries, scanEntry{node: &scanNode{
					repo:     sub,
					pin:      pin,
					isSubmod: c.Module != "",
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
			w.Groups[k] = append(w.Groups[k], v...)
		}
		w.Repos = append(w.Repos, node.repo)
		for _, entry := range node.entries {
			if entry.skippedPath != "" {
				w.Skipped = append(w.Skipped, entry.skippedPath)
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

func (w *Workspace) visit(r Repository, init bool, opts InitOptions, depth int) error {
	if depth > 16 || len(w.Repos) >= 1024 {
		return errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
	}
	if err := r.Inspect(); err != nil {
		return err
	}
	m, err := manifest.Load(r.Dir)
	if err != nil {
		return err
	}
	if r.Remote == "" {
		r.Remote = m.MatchRemoteAlias(r.EffectiveURL())
	}
	children, err := m.Children(r.Dir)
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
			w.Groups[group] = append(w.Groups[group], path.Join(r.Path, pattern))
		}
	}
	index := len(w.Repos)
	w.Repos = append(w.Repos, r)
	for _, c := range children {
		sub := Repository{
			Path:   path.Join(r.Path, c.Path),
			Dir:    filepath.Join(r.Dir, c.Path),
			Kind:   "clone",
			Remote: c.Remote,
			Lazy:   c.Lazy,
			Target: c.Branch,
			URL:    c.URL,
		}
		if c.Skip {
			w.Skipped = append(w.Skipped, sub.Path)
			continue
		}
		if len(w.Repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		if !init && slices.Contains(r.ConflictFiles, c.Path) {
			continue
		}
		pin, err := indexPin(r.Dir, c)
		if err != nil {
			return err
		}
		if c.Module != "" {
			sub.Kind = "submodule"
			sub.parent, sub.rel = r.Path, c.Path
			// Keep "." unresolved for status and locked restores on a detached parent.
			if c.Branch == "." && r.Branch != "(detached)" {
				sub.Target = r.Branch
			}
		}
		if init && opts.shouldInit(sub.Path, c.Lazy) {
			if err := Initialize(r.Dir, c); err != nil {
				return fmt.Errorf("%s: %w", sub.Path, err)
			}
		}
		if !gitx.Exists(filepath.Join(sub.Dir, ".git")) {
			sub.Missing = true
			w.Repos = append(w.Repos, sub)
			continue
		}
		at := len(w.Repos)
		if err := w.visit(sub, init, opts, depth+1); err != nil {
			return err
		}
		if c.Module != "" {
			w.Repos[at].PointerChanged = pin != w.Repos[at].Head
		}
	}
	if init {
		// Initializing children can change this repository's ignore file.
		current := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, Remote: r.Remote, Lazy: r.Lazy, Target: r.Target, URL: r.URL, parent: r.parent, rel: r.rel}
		if err := current.Inspect(); err != nil {
			return err
		}
		w.Repos[index] = current
	}
	return nil
}

func indexPin(parent string, c manifest.Child) (string, error) {
	entry, err := gitx.Git(parent, "ls-files", "--stage", "-z", "--", c.Path)
	if err != nil {
		return "", err
	}
	if c.Module == "" {
		if entry != "" {
			return "", fmt.Errorf("%s: path already tracked by parent", c.Path)
		}
		return "", nil
	}
	if !strings.HasPrefix(entry, "160000 ") || !strings.HasSuffix(entry, " 0\t"+c.Path+"\x00") || strings.Count(entry, "\x00") != 1 {
		return "", fmt.Errorf("%s: missing or conflicted gitlink", c.Path)
	}
	return strings.Fields(entry)[1], nil
}

// Initialize clones a missing manifest child or initializes a submodule, then verifies
// origin identity and ensures the direct parent's .gitignore has an anchored rule.
func Initialize(parent string, c manifest.Child) error {
	dir := filepath.Join(parent, c.Path)
	if !gitx.Exists(filepath.Join(dir, ".git")) {
		if contents, err := os.ReadDir(dir); !errors.Is(err, os.ErrNotExist) && (err != nil || len(contents) != 0) {
			return errors.New("refusing to overwrite existing directory")
		}
		if c.Module != "" {
			_, err := gitx.Git(parent, "submodule", "update", "--init", "--checkout", "--", c.Path)
			return err
		}
		if !strings.HasPrefix(c.URL, "https://") && !strings.HasPrefix(c.URL, "ssh://") && !strings.HasPrefix(c.URL, "git@") && !filepath.IsAbs(c.URL) {
			return errors.New("use HTTPS, SSH or an absolute local repository path")
		}
		args := []string{"clone", "--no-recurse-submodules"}
		if c.Branch != "" {
			args = append(args, "--branch", c.Branch)
		}
		if _, err := gitx.Git(parent, append(args, "--", c.URL, c.Path)...); err != nil {
			return err
		}
	}
	if c.Module != "" {
		return nil
	}
	// Only ignore a checkout after verifying its root and identity.
	if err := gitx.CheckOrigin(dir, c.URL); err != nil {
		return err
	}
	return IgnoreClone(parent, c.Path)
}

// HasAnchoredIgnoreLine checks whether parentDir/.gitignore contains the literal rule /<rel>/.
func HasAnchoredIgnoreLine(parentDir, rel string) (bool, error) {
	file := filepath.Join(parentDir, ".gitignore")
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("unsafe .gitignore")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	rule := "/" + rel + "/"
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(line, "\r") == rule {
			return true, nil
		}
	}
	return false, nil
}

// IgnoreClone appends an anchored /<rel>/ rule to parent/.gitignore if not already present.
func IgnoreClone(parent, rel string) error {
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

// WithFiles returns a copy of repos with UnstagedFiles and UntrackedFiles populated.
func WithFiles(repos []Repository) []Repository {
	out := make([]Repository, len(repos))
	for i, r := range repos {
		r.UnstagedFiles = append([]string(nil), r.unstaged...)
		r.UntrackedFiles = append([]string(nil), r.untracked...)
		out[i] = r
	}
	return out
}

// NormalizeSelector normalizes a user-supplied repository path or @group selector.
func NormalizeSelector(filter string) string {
	if filter == "" || strings.HasPrefix(filter, "@") {
		return filter
	}
	cleaned := strings.TrimSuffix(filter, "/")
	if cleaned == "" || cleaned == "." || cleaned == "./" {
		return "."
	}
	return strings.TrimPrefix(cleaned, "./")
}

// IsWholeWorkspace reports whether the selector and dynamic filter target the entire workspace.
func IsWholeWorkspace(filters []string, rf Filter) bool {
	if rf.Exact || rf.HasDynamic() {
		return false
	}
	if len(filters) == 0 {
		return true
	}
	return len(filters) == 1 && !strings.HasPrefix(filters[0], "!") && (filters[0] == "" || NormalizeSelector(filters[0]) == ".")
}
