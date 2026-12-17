package view

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

func basePath(raw string) (string, error) {
	if strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		raw = filepath.Join(home, raw[2:])
	}
	if !filepath.IsAbs(raw) {
		return "", errors.New("expected an absolute view base")
	}
	base := filepath.Clean(raw)
	// Resolve existing ancestors so a symlink cannot redirect the creation into the source.
	for dir := base; ; dir = filepath.Dir(dir) {
		physical, err := filepath.EvalSymlinks(dir)
		if err == nil {
			rel, err := filepath.Rel(dir, base)
			if err != nil {
				return "", err
			}
			return filepath.Join(physical, rel), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return "", err
		}
		if _, statErr := os.Lstat(dir); statErr == nil {
			return "", fmt.Errorf("dangling symlink: %s", dir)
		}
	}
}

func absent(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("already exists: %s", path)
}

func (v *View) checkRoot() error {
	physical, err := filepath.EvalSymlinks(v.Root)
	if err != nil {
		return err
	}
	if physical != v.Root {
		return fmt.Errorf("view path changed: %s", v.Root)
	}
	return nil
}

func (v *View) identity(m Member) error {
	dir := filepath.Join(v.Root, m.Path)
	if m.Path != "." {
		if err := manifest.CheckPath(v.Root, m.Path); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%s: expected a linked worktree", m.Path)
	}
	if err := gitx.Checkout(dir); err != nil {
		return err
	}
	actual, err := gitx.Git(dir, "rev-parse", "--absolute-git-dir")
	if err != nil || filepath.Clean(actual) != m.GitDir || filepath.Dir(m.GitDir) != filepath.Join(m.Common, "worktrees") {
		return fmt.Errorf("%s: worktree identity changed", m.Path)
	}
	data, err := os.ReadFile(filepath.Join(m.GitDir, "gitdir"))
	if err != nil || filepath.Clean(strings.TrimSpace(string(data))) != filepath.Join(dir, ".git") {
		return fmt.Errorf("%s: invalid worktree backlink", m.Path)
	}
	return nil
}

func (v *View) checkMember(m *Member) error {
	if m.Path != "." {
		if !Independent(m.Kind) {
			return fmt.Errorf("%s: only independent checkouts are supported", m.Path)
		}
		if err := manifest.CheckPath(v.Source, m.Path); err != nil {
			return err
		}
	}
	src := filepath.Join(v.Source, m.Path)
	if err := gitx.Checkout(src); err != nil {
		return err
	}
	head, err := gitx.Git(src, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	common, err := gitx.Git(src, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	m.Head = head
	m.Common = filepath.Clean(common)
	if _, err := gitx.Git(src, "show-ref", "--verify", "--quiet", "refs/heads/"+v.Branch); !gitx.NoMatch(err) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: branch %s already exists", m.Path, v.Branch)
	}
	if m.Path != "." && v.ParentMode == Worktree {
		// A parent tree may contain a tracked file, symlink or gitlink at an ancestor.
		for p := m.Path; p != "."; p = filepath.ToSlash(filepath.Dir(p)) {
			entry, err := gitx.Git(v.Source, "ls-tree", v.Members[0].Head, "--", p)
			if err != nil {
				return err
			}
			if entry != "" && (p == m.Path || !strings.HasPrefix(entry, "040000 ")) {
				return fmt.Errorf("parent tracks conflicting path %s", p)
			}
		}
	}
	return nil
}

// Plan performs read-only checks. Parent worktrees are first for creation, last for removal.
func Plan(source, name, branch string, opts config.ViewSettings, members []Member) (*View, error) {
	file, err := record(key(source), name)
	if err != nil {
		return nil, err
	}
	if err := absent(file); err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, errors.New("select at least one checked-out repository")
	}
	base, err := basePath(opts.BaseDir)
	if err != nil {
		return nil, err
	}
	root := filepath.Join(base, "arv1-"+key(source), name)
	if within(source, root) || within(root, source) {
		return nil, errors.New("view must be outside source workspace")
	}
	if err := absent(root); err != nil {
		return nil, err
	}
	if branch == "" {
		branch = strings.ReplaceAll(opts.BranchTemplate, "{name}", name)
	}
	if branch == "" || strings.HasPrefix(branch, "-") || branch == "HEAD" || strings.Contains(branch, "@{") {
		return nil, errors.New("invalid branch name")
	}
	if _, err := gitx.Git(source, "check-ref-format", "refs/heads/"+branch); err != nil {
		return nil, err
	}
	if opts.ParentMode == Worktree {
		members = append([]Member{{Path: ".", Kind: "root"}}, members...)
	}
	v := &View{Name: name, Root: root, Branch: branch, Source: source, ParentMode: opts.ParentMode, Members: members, Status: creating}
	for i := range v.Members {
		m := &v.Members[i]
		if m.Path == "." && (i != 0 || opts.ParentMode != Worktree) {
			return nil, errors.New("use --parent-mode worktree for the root")
		}
		if err := v.checkMember(m); err != nil {
			return nil, err
		}
		for _, prev := range v.Members[:i] {
			a, b := strings.ToLower(prev.Path)+"/", strings.ToLower(m.Path)+"/"
			if m.Common == prev.Common || strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return nil, fmt.Errorf("overlapping members: %s, %s", prev.Path, m.Path)
			}
		}
	}
	return v, nil
}

func (v *View) manifestData() ([]byte, error) {
	repos := map[string]manifest.Declaration{}
	for _, m := range v.Members {
		repos[m.Path] = manifest.Declaration{Desc: m.Desc, Tags: m.Tags}
	}
	return yaml.Marshal(struct {
		Version int                             `yaml:"version"`
		Repos   map[string]manifest.Declaration `yaml:"repos"`
	}{1, repos})
}

func (v *View) add(m *Member) error {
	dir := filepath.Join(v.Root, m.Path)
	if m.Path != "." {
		if err := manifest.CheckPath(v.Root, m.Path); err != nil {
			return err
		}
		if err := absent(dir); err != nil {
			return err
		}
	}
	src := filepath.Join(v.Source, m.Path)
	head, err := gitx.Git(src, "rev-parse", "HEAD")
	if err != nil || head != m.Head {
		return fmt.Errorf("%s: source changed during creation", m.Path)
	}
	if _, err := gitx.Git(src, "worktree", "add", "--no-track", "-b", v.Branch, "--", dir, m.Head); err != nil {
		return err
	}
	admin, err := gitx.Git(dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	m.GitDir = filepath.Clean(admin)
	if err := v.identity(*m); err != nil {
		return err
	}
	return v.save()
}

// Create materializes a checked plan while its caller holds the name lock.
func (v *View) Create() error {
	if err := os.MkdirAll(filepath.Dir(v.Root), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(v.Root, 0o700); err != nil {
		return err
	}
	if err := v.checkRoot(); err != nil {
		return err
	}
	if err := v.save(); err != nil {
		return errors.Join(err, os.Remove(v.Root))
	}
	if v.ParentMode == Directory {
		data, err := v.manifestData()
		if err != nil {
			return err
		}
		if err := gitx.AtomicWriteFile(filepath.Join(v.Root, manifest.ManifestName), data, 0o600); err != nil {
			return errors.Join(err, v.Remove(false))
		}
	}
	for i := range v.Members {
		if err := v.add(&v.Members[i]); err != nil {
			return errors.Join(err, v.Remove(false))
		}
	}
	v.Status = Ready
	return v.save()
}

// Independent reports which manifest entries can be projected without a parent gitlink.
func Independent(kind string) bool { return kind == "clone" || kind == "discovered" }
