package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const maxUnmanagedScanDepth = 8

var skipScanDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"__pycache__":  true,
}

// unmanagedRepo describes a local Git repository found under a workspace root
// that is not declared in repos.yaml or .gitmodules.
type unmanagedRepo struct {
	Path   string `json:"path"`
	Origin string `json:"origin,omitempty"`
	Branch string `json:"branch,omitempty"`
}

type adoptOptions struct {
	DryRun    bool
	Selectors []string
}

type adoptedEntry struct {
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
	Repo   string `json:"repo,omitempty"`
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch,omitempty"`
}

type adoptSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type adoptReport struct {
	DryRun          bool              `json:"dryRun"`
	ManifestCreated bool              `json:"manifestCreated,omitempty"`
	Adopted         []adoptedEntry    `json:"adopted"`
	Skipped         []adoptSkipped    `json:"skipped,omitempty"`
	AddedRemotes    map[string]string `json:"addedRemotes,omitempty"`
	AddedGroups     []string          `json:"addedGroups,omitempty"`
	GitignoreAdded  []string          `json:"gitignoreAdded,omitempty"`
}

// scanUnmanagedRepos walks root for local Git repositories not yet declared in
// root's direct repos.yaml or .gitmodules. It stops descending whenever it hits
// an existing managed repository or a newly discovered unmanaged repository so
// nested .gitmodules / repos.yaml remain owned by their direct parent.
func scanUnmanagedRepos(root string) ([]unmanagedRepo, error) {
	m, err := loadManifest(root)
	if err != nil {
		return nil, err
	}
	subs, err := submodules(root)
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for rel := range m.Repos {
		managed[rel] = true
	}
	for rel := range subs {
		managed[rel] = true
	}

	var found []unmanagedRepo
	var walk func(absDir, relDir string, depth int) error
	walk = func(absDir, relDir string, depth int) error {
		if depth > maxUnmanagedScanDepth {
			return nil
		}
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || skipScanDirs[name] {
				continue
			}
			// Never follow symlinks when scanning disk for unmanaged repositories.
			if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
				continue
			}
			childRel := name
			if relDir != "" {
				childRel = relDir + "/" + name
			}
			if managed[childRel] {
				continue
			}
			childAbs := filepath.Join(absDir, name)
			if exists(filepath.Join(childAbs, ".git")) {
				// Respect direct parent ownership: do not recurse inside this child repo.
				if err := checkout(childAbs); err != nil {
					continue
				}
				origin, _ := git(childAbs, "config", "--get", "remote.origin.url")
				branch, _ := git(childAbs, "branch", "--show-current")
				found = append(found, unmanagedRepo{
					Path:   childRel,
					Origin: strings.TrimSpace(origin),
					Branch: strings.TrimSpace(branch),
				})
				continue
			}
			if err := walk(childAbs, childRel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(root, "", 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Path < found[j].Path })
	return found, nil
}

// splitRemoteURL separates a Git remote URL into its base prefix and repository name
// (without .git suffix). Returns ok=false for unrecognized or malformed URLs.
func splitRemoteURL(raw string) (prefix, repoName string, ok bool) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "", "", false
	}
	// SCP-like SSH syntax: git@github.com:owner/repo.git
	if !strings.Contains(u, "://") && !filepath.IsAbs(u) {
		colon := strings.IndexByte(u, ':')
		if colon <= 0 || colon >= len(u)-1 {
			return "", "", false
		}
		hostPart := u[:colon]
		pathPart := u[colon+1:]
		slash := strings.LastIndexByte(pathPart, '/')
		if slash >= 0 {
			prefix = hostPart + ":" + pathPart[:slash]
			repoName = strings.TrimSuffix(pathPart[slash+1:], ".git")
		} else {
			prefix = hostPart + ":"
			repoName = strings.TrimSuffix(pathPart, ".git")
		}
		return prefix, repoName, repoName != ""
	}
	slash := strings.LastIndexByte(u, '/')
	if slash <= 0 || slash >= len(u)-1 {
		return "", "", false
	}
	prefix = u[:slash]
	repoName = strings.TrimSuffix(u[slash+1:], ".git")
	if strings.HasSuffix(prefix, "://") || repoName == "" {
		return "", "", false
	}
	return prefix, repoName, true
}

func suggestRemoteAlias(prefix string, used map[string]bool) string {
	base := detectRemotePlatform(repository{url: prefix + "/repo.git"})
	if base == "" || base == "git" {
		host := extractRemoteHost(prefix + "/repo.git")
		if host != "" {
			// Take first DNS label as a concise alias.
			label := strings.Split(host, ".")[0]
			if label != "" && label != "www" && label != "git" {
				base = label
			}
		}
	}
	if base == "" || base == "git" {
		base = "origin"
	}
	if !used[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !used[cand] {
			return cand
		}
	}
}

func matchesAdoptSelectors(rel string, selectors []string) bool {
	if len(selectors) == 0 {
		return true
	}
	for _, raw := range selectors {
		sel := normalizeSelector(raw)
		if sel == "." || sel == "" {
			return true
		}
		if rel == sel || strings.HasPrefix(rel, sel+"/") {
			return true
		}
		if hit, err := path.Match(sel, rel); err == nil && hit {
			return true
		}
	}
	return false
}

// runAdopt discovers unmanaged local Git repositories under root, clusters frequent
// remote URL prefixes into remotes aliases, and updates repos.yaml and .gitignore.
func runAdopt(root string, opts adoptOptions) (adoptReport, error) {
	if err := checkout(root); err != nil {
		return adoptReport{}, err
	}
	unmanaged, err := scanUnmanagedRepos(root)
	if err != nil {
		return adoptReport{}, err
	}

	manifestFile := filepath.Join(root, "repos.yaml")
	manifestCreated := !exists(manifestFile)
	m, err := loadManifest(root)
	if err != nil {
		return adoptReport{}, err
	}

	var candidates []unmanagedRepo
	var skipped []adoptSkipped
	for _, u := range unmanaged {
		if !matchesAdoptSelectors(u.Path, opts.Selectors) {
			continue
		}
		if err := checkPath(root, u.Path); err != nil {
			skipped = append(skipped, adoptSkipped{Path: u.Path, Reason: err.Error()})
			continue
		}
		// Never adopt a path tracked by parent's Git index.
		if tracked, gerr := git(root, "ls-files", "--stage", "-z", "--", u.Path); gerr == nil && tracked != "" {
			skipped = append(skipped, adoptSkipped{Path: u.Path, Reason: "path already tracked by parent"})
			continue
		}
		if u.Origin == "" {
			skipped = append(skipped, adoptSkipped{Path: u.Path, Reason: "no origin remote configured"})
			continue
		}
		candidates = append(candidates, u)
	}

	rep := adoptReport{
		DryRun:          opts.DryRun,
		ManifestCreated: manifestCreated && len(candidates) > 0,
		Adopted:         []adoptedEntry{},
		Skipped:         skipped,
	}
	if len(candidates) == 0 {
		return rep, nil
	}

	// Build prefix table: preserve existing remotes first, then cluster newly discovered prefixes.
	remotes := map[string]string{}
	usedAliases := map[string]bool{}
	prefixToAlias := map[string]string{}
	for alias, base := range m.Remotes {
		norm := strings.TrimRight(strings.TrimSpace(base), "/")
		remotes[alias] = norm
		usedAliases[alias] = true
		if norm != "" {
			prefixToAlias[norm] = alias
		}
	}

	prefixCounts := map[string]int{}
	var prefixOrder []string
	for _, c := range candidates {
		if prefix, _, ok := splitRemoteURL(c.Origin); ok {
			if _, existsAlias := prefixToAlias[prefix]; !existsAlias {
				if prefixCounts[prefix] == 0 {
					prefixOrder = append(prefixOrder, prefix)
				}
				prefixCounts[prefix]++
			}
		}
	}
	sort.Strings(prefixOrder)

	addedRemotes := map[string]string{}
	for _, prefix := range prefixOrder {
		// Promote to a named remote alias when used by >=2 repos, or when it is a
		// well-known platform / sole prefix for a newly created manifest.
		platform := detectRemotePlatform(repository{url: prefix + "/repo.git"})
		wellKnown := platform == "github" || platform == "gitea" || platform == "gitlab" || platform == "bitbucket"
		if prefixCounts[prefix] >= 2 || wellKnown || (manifestCreated && len(prefixOrder) == 1) {
			alias := suggestRemoteAlias(prefix, usedAliases)
			usedAliases[alias] = true
			remotes[alias] = prefix
			prefixToAlias[prefix] = alias
			addedRemotes[alias] = prefix
		}
	}
	if len(addedRemotes) > 0 {
		rep.AddedRemotes = addedRemotes
	}

	// Load or initialize yaml.Node document for repos.yaml.
	var doc yaml.Node
	if manifestCreated {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return adoptReport{}, err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return adoptReport{}, err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return adoptReport{}, err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return adoptReport{}, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]

	if len(addedRemotes) > 0 {
		remotesNode := mappingValue(rootMap, "remotes")
		if remotesNode.Kind != yaml.MappingNode {
			remotesNode.Kind = yaml.MappingNode
			remotesNode.Tag = "!!map"
			remotesNode.Value = ""
			remotesNode.Content = nil
		}
		aliases := make([]string, 0, len(addedRemotes))
		for a := range addedRemotes {
			aliases = append(aliases, a)
		}
		sort.Strings(aliases)
		for _, a := range aliases {
			v := mappingValue(remotesNode, a)
			v.SetString(addedRemotes[a])
		}
	}

	reposNode := mappingValue(rootMap, "repos")
	if reposNode.Kind != yaml.MappingNode {
		reposNode.Kind = yaml.MappingNode
		reposNode.Tag = "!!map"
		reposNode.Value = ""
		reposNode.Content = nil
	}

	defaultRemote := m.Defaults.Remote
	defaultBranch := m.Defaults.Branch

	suggestedGroups := map[string]bool{}
	for _, c := range candidates {
		entry := adoptedEntry{Path: c.Path, Branch: c.Branch}
		vNode := mappingValue(reposNode, c.Path)
		vNode.Kind = yaml.MappingNode
		vNode.Tag = "!!map"
		vNode.Value = ""
		vNode.Content = nil

		prefix, repoName, ok := splitRemoteURL(c.Origin)
		if ok && prefixToAlias[prefix] != "" {
			alias := prefixToAlias[prefix]
			entry.Remote = alias
			if alias != defaultRemote {
				mappingValue(vNode, "remote").SetString(alias)
			}
			if repoName != "" && repoName != path.Base(c.Path) {
				entry.Repo = repoName
				mappingValue(vNode, "repo").SetString(repoName)
			}
		} else {
			entry.URL = c.Origin
			mappingValue(vNode, "url").SetString(c.Origin)
		}
		if c.Branch != "" && c.Branch != defaultBranch {
			mappingValue(vNode, "branch").SetString(c.Branch)
		}
		rep.Adopted = append(rep.Adopted, entry)

		if idx := strings.IndexByte(c.Path, '/'); idx > 0 {
			topDir := c.Path[:idx]
			if _, existsGroup := m.Groups[topDir]; !existsGroup {
				suggestedGroups[topDir] = true
			}
		}
	}

	if len(suggestedGroups) > 0 {
		groupsNode := mappingValue(rootMap, "groups")
		if groupsNode.Kind != yaml.MappingNode {
			groupsNode.Kind = yaml.MappingNode
			groupsNode.Tag = "!!map"
			groupsNode.Value = ""
			groupsNode.Content = nil
		}
		names := make([]string, 0, len(suggestedGroups))
		for g := range suggestedGroups {
			names = append(names, g)
		}
		sort.Strings(names)
		for _, g := range names {
			if findMappingNode(groupsNode, g) != nil {
				continue
			}
			seq := mappingValue(groupsNode, g)
			seq.Kind = yaml.SequenceNode
			seq.Tag = "!!seq"
			seq.Style = yaml.FlowStyle
			seq.Content = []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: g + "/*"}}
			rep.AddedGroups = append(rep.AddedGroups, g)
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return adoptReport{}, err
	}
	if err := enc.Close(); err != nil {
		return adoptReport{}, err
	}
	newYAML := buf.Bytes()

	// Validate rewritten manifest in memory before touching disk.
	var checkM manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return adoptReport{}, fmt.Errorf("adopted repos.yaml failed validation: %w", err)
	}

	// Determine missing .gitignore rules.
	for _, entry := range rep.Adopted {
		ok, err := hasAnchoredIgnoreLine(root, entry.Path)
		if err != nil {
			return adoptReport{}, err
		}
		if !ok {
			rep.GitignoreAdded = append(rep.GitignoreAdded, "/"+entry.Path+"/")
		}
	}

	if opts.DryRun {
		return rep, nil
	}

	if err := atomicWriteFile(manifestFile, newYAML, 0644); err != nil {
		return adoptReport{}, err
	}
	for _, entry := range rep.Adopted {
		if err := ignoreClone(root, entry.Path); err != nil {
			return adoptReport{}, err
		}
	}
	return rep, nil
}

func (l language) renderAdoptReport(out io.Writer, rep adoptReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if len(rep.Adopted) == 0 {
		fmt.Fprintln(out, l.t("adopt.none_found"))
		for _, s := range rep.Skipped {
			fmt.Fprintf(out, "  - %s (%s)\n", s.Path, s.Reason)
		}
		return nil
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.t("adopt.dry_run_header"), len(rep.Adopted))
	} else {
		fmt.Fprintf(out, l.t("adopt.done_header"), len(rep.Adopted))
	}
	if len(rep.AddedRemotes) > 0 {
		aliases := make([]string, 0, len(rep.AddedRemotes))
		for a := range rep.AddedRemotes {
			aliases = append(aliases, a)
		}
		sort.Strings(aliases)
		for _, a := range aliases {
			fmt.Fprintf(out, "  + remote %s = %s\n", a, rep.AddedRemotes[a])
		}
	}
	for _, e := range rep.Adopted {
		detail := e.URL
		if e.Remote != "" {
			detail = e.Remote
			if e.Repo != "" {
				detail += "/" + e.Repo
			}
		}
		if e.Branch != "" {
			detail += " [" + e.Branch + "]"
		}
		fmt.Fprintf(out, "  + %s  (%s)\n", e.Path, detail)
	}
	if len(rep.AddedGroups) > 0 {
		fmt.Fprintf(out, "  + groups: %s\n", strings.Join(rep.AddedGroups, ", "))
	}
	if len(rep.GitignoreAdded) > 0 {
		fmt.Fprintf(out, "  + .gitignore: %s\n", strings.Join(rep.GitignoreAdded, ", "))
	}
	for _, s := range rep.Skipped {
		fmt.Fprintf(out, "  ! skipped %s (%s)\n", s.Path, s.Reason)
	}
	return nil
}

type addRepoOptions struct {
	Target   string // URL or short repo name when --remote / defaults.remote applies
	Path     string // Optional relative checkout path
	Branch   string
	Remote   string
	Lazy     bool
	DryRun   bool
}

type addRepoReport struct {
	DryRun           bool   `json:"dryRun"`
	Path             string `json:"path"`
	URL              string `json:"url"`
	Remote           string `json:"remote,omitempty"`
	Repo             string `json:"repo,omitempty"`
	Branch           string `json:"branch,omitempty"`
	Lazy             bool   `json:"lazy,omitempty"`
	Cloned           bool   `json:"cloned"`
	AdoptedExisting  bool   `json:"adoptedExisting,omitempty"`
	GitignoreUpdated bool   `json:"gitignoreUpdated"`
}

// runAddRepo incrementally adds a single clone repository to repos.yaml, cloning it
// (unless lazy or already checked out with matching origin) and updating .gitignore.
func runAddRepo(root string, opts addRepoOptions) (addRepoReport, error) {
	if err := checkout(root); err != nil {
		return addRepoReport{}, err
	}
	rawTarget := strings.TrimSpace(opts.Target)
	if rawTarget == "" {
		return addRepoReport{}, errors.New("repository URL or name is required")
	}

	manifestFile := filepath.Join(root, "repos.yaml")
	m, err := loadManifest(root)
	if err != nil {
		return addRepoReport{}, err
	}
	subs, err := submodules(root)
	if err != nil {
		return addRepoReport{}, err
	}

	isFullURL := strings.HasPrefix(rawTarget, "https://") ||
		strings.HasPrefix(rawTarget, "ssh://") ||
		strings.HasPrefix(rawTarget, "git@") ||
		filepath.IsAbs(rawTarget)

	var resolvedURL, remoteAlias, repoName string
	if isFullURL {
		if opts.Remote != "" {
			return addRepoReport{}, errors.New("pass either a full URL or --remote with a repository name, not both")
		}
		resolvedURL = rawTarget
		if prefix, name, ok := splitRemoteURL(rawTarget); ok {
			repoName = name
			if alias := m.matchRemoteAlias(rawTarget); alias != "" {
				// Ensure matched remote prefix matches the exact base prefix.
				if strings.TrimRight(m.Remotes[alias], "/") == prefix {
					remoteAlias = alias
				}
			}
		}
	} else {
		alias := strings.TrimSpace(opts.Remote)
		if alias == "" {
			alias = m.Defaults.Remote
		}
		base := strings.TrimRight(m.Remotes[alias], "/")
		if base == "" {
			return addRepoReport{}, fmt.Errorf("unknown remote %q; pass a full URL or configure remotes in repos.yaml", alias)
		}
		name := strings.TrimSuffix(rawTarget, ".git")
		if !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, "\\") {
			return addRepoReport{}, fmt.Errorf("invalid repository name %q", rawTarget)
		}
		remoteAlias = alias
		repoName = name
		resolvedURL = base + "/" + name + ".git"
	}

	rel := normalizeSelector(opts.Path)
	if rel == "" {
		if repoName != "" {
			rel = repoName
		} else {
			rel = strings.TrimSuffix(path.Base(strings.TrimRight(resolvedURL, "/")), ".git")
		}
	}
	if err := checkPath(root, rel); err != nil {
		return addRepoReport{}, err
	}
	if _, ok := m.Repos[rel]; ok {
		return addRepoReport{}, fmt.Errorf("%q is already declared in repos.yaml", rel)
	}
	if _, ok := subs[rel]; ok {
		return addRepoReport{}, fmt.Errorf("%q already belongs to .gitmodules", rel)
	}
	for other := range m.Repos {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return addRepoReport{}, fmt.Errorf("path %q conflicts with repository %q", rel, other)
		}
	}
	for other := range subs {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return addRepoReport{}, fmt.Errorf("path %q conflicts with submodule %q", rel, other)
		}
	}
	if tracked, err := git(root, "ls-files", "--stage", "-z", "--", rel); err == nil && tracked != "" {
		return addRepoReport{}, fmt.Errorf("%s: path already tracked by parent", rel)
	}

	branch := strings.TrimSpace(opts.Branch)
	if branch != "" {
		if validated, err := git(root, "check-ref-format", "--branch", branch); err != nil || validated != branch {
			return addRepoReport{}, fmt.Errorf("invalid branch %q", branch)
		}
	}

	destAbs := filepath.Join(root, filepath.FromSlash(rel))
	alreadyCloned := exists(filepath.Join(destAbs, ".git"))
	if alreadyCloned {
		if err := checkOrigin(destAbs, resolvedURL); err != nil {
			return addRepoReport{}, err
		}
	} else if exists(destAbs) {
		if contents, err := os.ReadDir(destAbs); err != nil || len(contents) != 0 {
			return addRepoReport{}, fmt.Errorf("%s: refusing to overwrite existing non-empty directory", rel)
		}
	}

	effectiveLazy := opts.Lazy || m.isLazyPath(rel)
	willClone := !alreadyCloned && !effectiveLazy

	// Prepare updated repos.yaml document.
	var doc yaml.Node
	if !exists(manifestFile) {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return addRepoReport{}, err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return addRepoReport{}, err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return addRepoReport{}, err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return addRepoReport{}, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]
	reposNode := mappingValue(rootMap, "repos")
	if reposNode.Kind != yaml.MappingNode {
		reposNode.Kind = yaml.MappingNode
		reposNode.Tag = "!!map"
		reposNode.Value = ""
		reposNode.Content = nil
	}

	entryNode := mappingValue(reposNode, rel)
	entryNode.Kind = yaml.MappingNode
	entryNode.Tag = "!!map"
	entryNode.Value = ""
	entryNode.Content = nil

	writtenRepo := ""
	if remoteAlias != "" {
		if remoteAlias != m.Defaults.Remote {
			mappingValue(entryNode, "remote").SetString(remoteAlias)
		}
		if repoName != "" && repoName != path.Base(rel) {
			writtenRepo = repoName
			mappingValue(entryNode, "repo").SetString(repoName)
		}
	} else {
		mappingValue(entryNode, "url").SetString(resolvedURL)
	}
	if branch != "" && branch != m.Defaults.Branch {
		mappingValue(entryNode, "branch").SetString(branch)
	}
	if opts.Lazy && !m.isLazyPath(rel) {
		ln := mappingValue(entryNode, "lazy")
		ln.Kind = yaml.ScalarNode
		ln.Tag = "!!bool"
		ln.Value = "true"
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return addRepoReport{}, err
	}
	if err := enc.Close(); err != nil {
		return addRepoReport{}, err
	}
	newYAML := buf.Bytes()

	var checkM manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return addRepoReport{}, fmt.Errorf("updated repos.yaml failed validation: %w", err)
	}

	hasIgnore, err := hasAnchoredIgnoreLine(root, rel)
	if err != nil {
		return addRepoReport{}, err
	}

	rep := addRepoReport{
		DryRun:           opts.DryRun,
		Path:             rel,
		URL:              resolvedURL,
		Remote:           remoteAlias,
		Repo:             writtenRepo,
		Branch:           branch,
		Lazy:             effectiveLazy,
		Cloned:           willClone,
		AdoptedExisting:  alreadyCloned,
		GitignoreUpdated: !hasIgnore && (willClone || alreadyCloned),
	}
	if opts.DryRun {
		return rep, nil
	}

	if willClone {
		cloneBranch := branch
		if cloneBranch == "" {
			cloneBranch = m.Defaults.Branch
		}
		c := child{path: rel, url: resolvedURL, branch: cloneBranch}
		if err := initialize(root, c); err != nil {
			return addRepoReport{}, fmt.Errorf("%s: %w", rel, err)
		}
	} else if alreadyCloned {
		if err := ignoreClone(root, rel); err != nil {
			return addRepoReport{}, err
		}
	}
	if err := atomicWriteFile(manifestFile, newYAML, 0644); err != nil {
		return addRepoReport{}, err
	}
	return rep, nil
}

func (l language) renderAddReport(out io.Writer, rep addRepoReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.t("add.dry_run_header"), rep.Path, rep.URL)
	} else {
		fmt.Fprintf(out, l.t("add.done_header"), rep.Path, rep.URL)
	}
	if rep.Cloned {
		fmt.Fprintf(out, "  - %s\n", l.tf("add.step.clone", rep.Path))
	} else if rep.AdoptedExisting {
		fmt.Fprintf(out, "  - %s\n", l.tf("add.step.existing", rep.Path))
	} else if rep.Lazy {
		fmt.Fprintf(out, "  - %s\n", l.t("add.step.lazy"))
	}
	if rep.GitignoreUpdated {
		fmt.Fprintf(out, "  - %s\n", l.tf("add.step.gitignore", rep.Path))
	}
	return nil
}
