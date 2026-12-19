package ops

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

func sortRelocations(entries []Relocation) {
	slices.SortFunc(entries, func(a, b Relocation) int {
		return cmp.Or(strings.Compare(a.Destination, b.Destination), strings.Compare(a.Source, b.Source))
	})
}

// Match only network origins. Preserve namespace case and nonstandard endpoints;
// never infer that different hosts, custom ports or local paths are aliases.
func remoteIdentity(raw string) string {
	if !strings.Contains(raw, "://") {
		host, repo, ok := strings.Cut(raw, ":")
		if !ok || strings.ContainsAny(host, "/\\") || len(host) < 2 || strings.HasPrefix(repo, "/") {
			return ""
		}
		raw = "ssh://" + host + "/" + repo
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return ""
	}
	defaults := map[string]string{"ssh": "22", "https": "443", "http": "80"}
	port, ok := defaults[u.Scheme]
	if !ok {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if u.Port() != "" && u.Port() != port {
		host = u.Scheme + "://" + strings.ToLower(u.Host)
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if repo == "" || repo == "/" || path.Clean(repo) != repo {
		return ""
	}
	return host + repo
}

func checkoutIdentity(dir string) string {
	if gitx.Checkout(dir) != nil {
		return ""
	}
	raw, err := gitx.Git(dir, "remote", "get-url", "--all", "origin")
	if err != nil || strings.Contains(raw, "\n") {
		return ""
	}
	return remoteIdentity(raw)
}

// Treat permission errors and dangling links as occupied, not missing.
func absent(name string) bool {
	_, err := os.Lstat(name)
	return errors.Is(err, fs.ErrNotExist)
}

func relocationSources(root string, from []string) (map[string][]string, error) {
	sources := map[string][]string{}
	var roots []string
	for _, dir := range from {
		base, err := externalRoot(root, dir, roots)
		if err != nil {
			return nil, err
		}
		roots = append(roots, base)
		err = filepath.WalkDir(base, func(name string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !d.IsDir() {
				return nil
			}
			if name != base && (strings.HasPrefix(d.Name(), ".") || skipScanDirs[d.Name()]) {
				return filepath.SkipDir
			}
			if !absent(filepath.Join(name, ".git")) {
				id := checkoutIdentity(name)
				sources[id] = append(sources[id], name)
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return sources, nil
}

func externalRoot(root, dir string, other []string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("empty --from")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("expected a non-symlink directory: %q", abs)
	}
	base, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	for parent := filepath.Dir(base); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if strings.EqualFold(filepath.Base(parent), ".git") || !absent(filepath.Join(parent, ".git")) {
			return "", fmt.Errorf("source inside another checkout: %q", base)
		}
	}
	for _, p := range append(other, root) {
		if overlaps(base, p) {
			return "", fmt.Errorf("overlapping relocation roots: %q and %q", base, p)
		}
	}
	return base, nil
}

func overlaps(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	rel, err := filepath.Rel(a, b)
	if err == nil && filepath.IsLocal(rel) {
		return true
	}
	rel, err = filepath.Rel(b, a)
	return err == nil && filepath.IsLocal(rel)
}

func inspectRelocation(root, src, rel, id string, withWorktrees bool) (*relocationPlan, error) {
	if err := manifest.CheckPath(root, rel); err != nil {
		return nil, err
	}
	dst := filepath.Join(root, rel)
	if !absent(dst) {
		return nil, errors.New("destination occupied")
	}
	resolved, err := filepath.EvalSymlinks(src)
	if err != nil || resolved != src || checkoutIdentity(src) != id {
		return nil, errors.New("source changed")
	}
	gitDir := filepath.Join(src, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil || !info.IsDir() {
		return nil, errors.New("linked worktree or external Git directory")
	}
	parent := filepath.Dir(dst)
	for absent(parent) {
		parent = filepath.Dir(parent)
	}
	if err := checkVolume(src, parent); err != nil {
		return nil, err
	}
	if withWorktrees {
		return inspectComplexRelocation(src, dst)
	}
	for _, p := range []string{"worktrees", "modules", "objects/info/alternates", "commondir", "index.lock"} {
		if !absent(filepath.Join(gitDir, p)) {
			if p == "worktrees" || p == "modules" {
				return nil, fmt.Errorf("manual review: .git/%s (pass --with-worktrees to relocate and repair)", p)
			}
			return nil, fmt.Errorf("manual review: .git/%s", p)
		}
	}
	if _, err := gitx.Git(src, "config", "--get", "core.worktree"); !gitx.NoMatch(err) {
		return nil, errors.New("explicit core.worktree")
	}
	if !absent(filepath.Join(src, ".gitmodules")) {
		return nil, errors.New("submodules require manual review (pass --with-worktrees to relocate relative submodules)")
	}
	// Even ignored directories may contain a linked checkout; moving its parent
	// would invalidate the back-reference in the external Git directory.
	err = filepath.WalkDir(src, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == gitDir {
			return filepath.SkipDir
		}
		if strings.EqualFold(d.Name(), ".git") {
			return errors.New("nested checkout requires manual review (pass --with-worktrees to inspect)")
		}
		return nil
	})
	return nil, err
}
