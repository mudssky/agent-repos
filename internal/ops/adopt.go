package ops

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

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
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

// UnmanagedRepo describes a local Git repository found under a workspace root
// that is not declared in repos.yaml or .gitmodules.
type UnmanagedRepo struct {
	Path   string `json:"path"`
	Origin string `json:"origin,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// AdoptOptions configures `agent-repos adopt` / `init --scan`.
type AdoptOptions struct {
	DryRun    bool
	Selectors []string
}

// AdoptedEntry describes one repository adopted into repos.yaml.
type AdoptedEntry struct {
	Path   string `json:"path"`
	Remote string `json:"remote,omitempty"`
	Repo   string `json:"repo,omitempty"`
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// AdoptSkipped records an unmanaged repository skipped during adoption.
type AdoptSkipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// AdoptReport summarizes the result of `agent-repos adopt`.
type AdoptReport struct {
	DryRun          bool              `json:"dryRun"`
	ManifestCreated bool              `json:"manifestCreated,omitempty"`
	Adopted         []AdoptedEntry    `json:"adopted"`
	Skipped         []AdoptSkipped    `json:"skipped,omitempty"`
	AddedRemotes    map[string]string `json:"addedRemotes,omitempty"`
	AddedGroups     []string          `json:"addedGroups,omitempty"`
	GitignoreAdded  []string          `json:"gitignoreAdded,omitempty"`
}

// ScanUnmanagedRepos walks root for local Git repositories not yet declared in
// root's direct repos.yaml or .gitmodules. It stops descending whenever it hits
// an existing managed repository or a newly discovered unmanaged repository so
// nested .gitmodules / repos.yaml remain owned by their direct parent.
func ScanUnmanagedRepos(root string) ([]UnmanagedRepo, error) {
	m, err := manifest.Load(root)
	if err != nil {
		return nil, err
	}
	subs, err := manifest.Submodules(root)
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for rel := range m.Repos {
		managed[rel] = true
	}
	for rel := range m.LinkTemplates {
		managed[rel] = true
	}
	for rel := range subs {
		managed[rel] = true
	}

	var found []UnmanagedRepo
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
			if gitx.Exists(filepath.Join(childAbs, ".git")) {
				// Respect direct parent ownership: do not recurse inside this child repo.
				// Skip repositories already auto-managed via manifest discover patterns.
				if m.MatchesDiscover(childRel) {
					continue
				}
				if err := gitx.Checkout(childAbs); err != nil {
					continue
				}
				origin, _ := gitx.Git(childAbs, "config", "--get", "remote.origin.url")
				branch, _ := gitx.Git(childAbs, "branch", "--show-current")
				found = append(found, UnmanagedRepo{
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

func suggestRemoteAlias(prefix string, used map[string]bool) string {
	base := manifest.DetectRemotePlatform("", prefix+"/repo.git")
	if base == "" || base == "git" {
		host := manifest.ExtractRemoteHost(prefix + "/repo.git")
		if host != "" {
			label, _, _ := strings.Cut(host, ".")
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
		sel := workspace.NormalizeSelector(raw)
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

// RunAdopt discovers unmanaged local Git repositories under root, clusters frequent
// remote URL prefixes into remotes aliases, and updates repos.yaml and .gitignore.
func RunAdopt(root string, opts AdoptOptions) (AdoptReport, error) {
	if err := gitx.Checkout(root); err != nil {
		return AdoptReport{}, err
	}
	unmanaged, err := ScanUnmanagedRepos(root)
	if err != nil {
		return AdoptReport{}, err
	}

	manifestFile := manifest.DefaultPath(root)
	manifestCreated := !gitx.Exists(manifestFile)
	m, err := manifest.Load(root)
	if err != nil {
		return AdoptReport{}, err
	}

	var candidates []UnmanagedRepo
	var skipped []AdoptSkipped
	for _, u := range unmanaged {
		if !matchesAdoptSelectors(u.Path, opts.Selectors) {
			continue
		}
		if err := manifest.CheckPath(root, u.Path); err != nil {
			skipped = append(skipped, AdoptSkipped{Path: u.Path, Reason: err.Error()})
			continue
		}
		// Never adopt a path tracked by parent's Git index.
		if tracked, gerr := gitx.Git(root, "ls-files", "--stage", "-z", "--", u.Path); gerr == nil && tracked != "" {
			skipped = append(skipped, AdoptSkipped{Path: u.Path, Reason: "path already tracked by parent"})
			continue
		}
		if u.Origin == "" {
			skipped = append(skipped, AdoptSkipped{Path: u.Path, Reason: "no origin remote configured"})
			continue
		}
		candidates = append(candidates, u)
	}

	rep := AdoptReport{
		DryRun:          opts.DryRun,
		ManifestCreated: manifestCreated && len(candidates) > 0,
		Adopted:         []AdoptedEntry{},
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
		if prefix, _, ok := manifest.SplitRemoteURL(c.Origin); ok {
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
		platform := manifest.DetectRemotePlatform("", prefix+"/repo.git")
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

	var doc yaml.Node
	if manifestCreated {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return AdoptReport{}, err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return AdoptReport{}, err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return AdoptReport{}, err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return AdoptReport{}, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]

	if len(addedRemotes) > 0 {
		remotesNode := manifest.MappingValue(rootMap, "remotes")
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
			v := manifest.MappingValue(remotesNode, a)
			v.SetString(addedRemotes[a])
		}
	}

	reposNode := manifest.MappingValue(rootMap, "repos")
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
		entry := AdoptedEntry{Path: c.Path, Branch: c.Branch}
		vNode := manifest.MappingValue(reposNode, c.Path)
		vNode.Kind = yaml.MappingNode
		vNode.Tag = "!!map"
		vNode.Value = ""
		vNode.Content = nil

		prefix, repoName, ok := manifest.SplitRemoteURL(c.Origin)
		if ok && prefixToAlias[prefix] != "" {
			alias := prefixToAlias[prefix]
			entry.Remote = alias
			if alias != defaultRemote {
				manifest.MappingValue(vNode, "remote").SetString(alias)
			}
			if repoName != "" && repoName != path.Base(c.Path) {
				entry.Repo = repoName
				manifest.MappingValue(vNode, "repo").SetString(repoName)
			}
		} else {
			entry.URL = c.Origin
			manifest.MappingValue(vNode, "url").SetString(c.Origin)
		}
		if c.Branch != "" && c.Branch != defaultBranch {
			manifest.MappingValue(vNode, "branch").SetString(c.Branch)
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
		groupsNode := manifest.MappingValue(rootMap, "groups")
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
			if manifest.FindMappingNode(groupsNode, g) != nil {
				continue
			}
			seq := manifest.MappingValue(groupsNode, g)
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
		return AdoptReport{}, err
	}
	if err := enc.Close(); err != nil {
		return AdoptReport{}, err
	}
	newYAML := buf.Bytes()

	// Validate rewritten manifest in memory before touching disk.
	var checkM manifest.Manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return AdoptReport{}, fmt.Errorf("adopted %s failed validation: %w", manifest.ManifestName, err)
	}

	for _, entry := range rep.Adopted {
		ok, err := workspace.HasAnchoredIgnoreLine(root, entry.Path)
		if err != nil {
			return AdoptReport{}, err
		}
		if !ok {
			rep.GitignoreAdded = append(rep.GitignoreAdded, "/"+entry.Path+"/")
		}
	}

	if opts.DryRun {
		return rep, nil
	}

	if err := gitx.AtomicWriteFile(manifestFile, newYAML, 0o644); err != nil {
		return AdoptReport{}, err
	}
	for _, entry := range rep.Adopted {
		if err := workspace.IgnoreClone(root, entry.Path); err != nil {
			return AdoptReport{}, err
		}
	}
	return rep, nil
}

// RenderAdoptReport prints an AdoptReport in JSON or human-readable format.
func RenderAdoptReport(l i18n.Language, out io.Writer, rep AdoptReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if len(rep.Adopted) == 0 {
		fmt.Fprintln(out, l.T("adopt.none_found"))
		for _, s := range rep.Skipped {
			fmt.Fprintf(out, "  - %s (%s)\n", s.Path, s.Reason)
		}
		return nil
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.T("adopt.dry_run_header"), len(rep.Adopted))
	} else {
		fmt.Fprintf(out, l.T("adopt.done_header"), len(rep.Adopted))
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

// AddRepoOptions configures `agent-repos add`.
type AddRepoOptions struct {
	Target string // URL or short repo name when --remote / defaults.remote applies
	Path   string // Optional relative checkout path
	Branch string
	Remote string
	Desc   string
	Tags   []string
	Lazy   bool
	DryRun bool
}

// AddRepoReport summarizes the result of `agent-repos add`.
type AddRepoReport struct {
	DryRun           bool     `json:"dryRun"`
	Path             string   `json:"path"`
	URL              string   `json:"url"`
	Remote           string   `json:"remote,omitempty"`
	Repo             string   `json:"repo,omitempty"`
	Branch           string   `json:"branch,omitempty"`
	Desc             string   `json:"desc,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	Lazy             bool     `json:"lazy,omitempty"`
	Cloned           bool     `json:"cloned"`
	AdoptedExisting  bool     `json:"adoptedExisting,omitempty"`
	GitignoreUpdated bool     `json:"gitignoreUpdated"`
}

// RunAddRepo incrementally adds a single clone repository to agent-repos.yaml, cloning it
// (unless lazy or already checked out with matching origin) and updating .gitignore.
func RunAddRepo(root string, opts AddRepoOptions) (AddRepoReport, error) {
	if err := gitx.Checkout(root); err != nil {
		return AddRepoReport{}, err
	}
	rawTarget := strings.TrimSpace(opts.Target)
	if rawTarget == "" {
		return AddRepoReport{}, errors.New("repository URL or name is required")
	}

	manifestFile := manifest.DefaultPath(root)
	m, err := manifest.Load(root)
	if err != nil {
		return AddRepoReport{}, err
	}
	subs, err := manifest.Submodules(root)
	if err != nil {
		return AddRepoReport{}, err
	}

	isFullURL := strings.HasPrefix(rawTarget, "https://") ||
		strings.HasPrefix(rawTarget, "ssh://") ||
		strings.HasPrefix(rawTarget, "git@") ||
		filepath.IsAbs(rawTarget)

	var resolvedURL, remoteAlias, repoName string
	if isFullURL {
		if opts.Remote != "" {
			return AddRepoReport{}, errors.New("pass either a full URL or --remote with a repository name, not both")
		}
		resolvedURL = rawTarget
		if prefix, name, ok := manifest.SplitRemoteURL(rawTarget); ok {
			repoName = name
			if alias := m.MatchRemoteAlias(rawTarget); alias != "" {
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
			return AddRepoReport{}, fmt.Errorf("unknown remote %q; pass a full URL or configure remotes in %s", alias, manifest.ManifestName)
		}
		name := strings.TrimSuffix(rawTarget, ".git")
		if !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, "\\") {
			return AddRepoReport{}, fmt.Errorf("invalid repository name %q", rawTarget)
		}
		remoteAlias = alias
		repoName = name
		resolvedURL = base + "/" + name + ".git"
	}

	rel := workspace.NormalizeSelector(opts.Path)
	if rel == "" {
		if repoName != "" {
			rel = repoName
		} else {
			rel = strings.TrimSuffix(path.Base(strings.TrimRight(resolvedURL, "/")), ".git")
		}
	}
	if err := manifest.CheckPath(root, rel); err != nil {
		return AddRepoReport{}, err
	}
	if _, ok := m.Repos[rel]; ok {
		return AddRepoReport{}, fmt.Errorf("%q is already declared in %s", rel, manifest.ManifestName)
	}
	if _, ok := subs[rel]; ok {
		return AddRepoReport{}, fmt.Errorf("%q already belongs to .gitmodules", rel)
	}
	for other := range m.Repos {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return AddRepoReport{}, fmt.Errorf("path %q conflicts with repository %q", rel, other)
		}
	}
	for other := range subs {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return AddRepoReport{}, fmt.Errorf("path %q conflicts with submodule %q", rel, other)
		}
	}
	if tracked, err := gitx.Git(root, "ls-files", "--stage", "-z", "--", rel); err == nil && tracked != "" {
		return AddRepoReport{}, fmt.Errorf("%s: path already tracked by parent", rel)
	}

	branch := strings.TrimSpace(opts.Branch)
	if branch != "" {
		if validated, err := gitx.Git(root, "check-ref-format", "--branch", branch); err != nil || validated != branch {
			return AddRepoReport{}, fmt.Errorf("invalid branch %q", branch)
		}
	}

	destAbs := filepath.Join(root, filepath.FromSlash(rel))
	alreadyCloned := gitx.Exists(filepath.Join(destAbs, ".git"))
	if alreadyCloned {
		if err := gitx.CheckOrigin(destAbs, resolvedURL); err != nil {
			return AddRepoReport{}, err
		}
	} else if gitx.Exists(destAbs) {
		if contents, err := os.ReadDir(destAbs); err != nil || len(contents) != 0 {
			return AddRepoReport{}, fmt.Errorf("%s: refusing to overwrite existing non-empty directory", rel)
		}
	}

	effectiveLazy := opts.Lazy || m.IsLazyPath(rel)
	willClone := !alreadyCloned && !effectiveLazy

	var doc yaml.Node
	if !gitx.Exists(manifestFile) {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return AddRepoReport{}, err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return AddRepoReport{}, err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return AddRepoReport{}, err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return AddRepoReport{}, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]
	reposNode := manifest.MappingValue(rootMap, "repos")
	if reposNode.Kind != yaml.MappingNode {
		reposNode.Kind = yaml.MappingNode
		reposNode.Tag = "!!map"
		reposNode.Value = ""
		reposNode.Content = nil
	}

	entryNode := manifest.MappingValue(reposNode, rel)
	entryNode.Kind = yaml.MappingNode
	entryNode.Tag = "!!map"
	entryNode.Value = ""
	entryNode.Content = nil

	writtenRepo := ""
	if remoteAlias != "" {
		if remoteAlias != m.Defaults.Remote {
			manifest.MappingValue(entryNode, "remote").SetString(remoteAlias)
		}
		if repoName != "" && repoName != path.Base(rel) {
			writtenRepo = repoName
			manifest.MappingValue(entryNode, "repo").SetString(repoName)
		}
	} else {
		manifest.MappingValue(entryNode, "url").SetString(resolvedURL)
	}
	if branch != "" && branch != m.Defaults.Branch {
		manifest.MappingValue(entryNode, "branch").SetString(branch)
	}
	if opts.Lazy && !m.IsLazyPath(rel) {
		ln := manifest.MappingValue(entryNode, "lazy")
		ln.Kind = yaml.ScalarNode
		ln.Tag = "!!bool"
		ln.Value = "true"
	}
	desc := strings.TrimSpace(opts.Desc)
	if desc != "" {
		manifest.MappingValue(entryNode, "desc").SetString(desc)
	}
	var cleanTags []string
	for _, rawTag := range opts.Tags {
		for part := range strings.SplitSeq(rawTag, ",") {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			if err := manifest.ValidateTag(tag); err != nil {
				return AddRepoReport{}, err
			}
			cleanTags = append(cleanTags, tag)
		}
	}
	cleanTags = manifest.MergeTags(cleanTags)
	if len(cleanTags) > 0 {
		tn := manifest.MappingValue(entryNode, "tags")
		tn.Kind = yaml.SequenceNode
		tn.Tag = "!!seq"
		tn.Style = yaml.FlowStyle
		tn.Content = nil
		for _, tag := range cleanTags {
			tn.Content = append(tn.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: tag})
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return AddRepoReport{}, err
	}
	if err := enc.Close(); err != nil {
		return AddRepoReport{}, err
	}
	newYAML := buf.Bytes()

	var checkM manifest.Manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return AddRepoReport{}, fmt.Errorf("updated %s failed validation: %w", manifest.ManifestName, err)
	}

	hasIgnore, err := workspace.HasAnchoredIgnoreLine(root, rel)
	if err != nil {
		return AddRepoReport{}, err
	}

	rep := AddRepoReport{
		DryRun:           opts.DryRun,
		Path:             rel,
		URL:              resolvedURL,
		Remote:           remoteAlias,
		Repo:             writtenRepo,
		Branch:           branch,
		Desc:             desc,
		Tags:             cleanTags,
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
		c := manifest.Child{Path: rel, URL: resolvedURL, Branch: cloneBranch}
		if err := workspace.Initialize(root, c); err != nil {
			return AddRepoReport{}, fmt.Errorf("%s: %w", rel, err)
		}
	} else if alreadyCloned {
		if err := workspace.IgnoreClone(root, rel); err != nil {
			return AddRepoReport{}, err
		}
	}
	if err := gitx.AtomicWriteFile(manifestFile, newYAML, 0o644); err != nil {
		return AddRepoReport{}, err
	}
	return rep, nil
}

// RenderAddReport prints an AddRepoReport in JSON or human-readable format.
func RenderAddReport(l i18n.Language, out io.Writer, rep AddRepoReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.T("add.dry_run_header"), rep.Path, rep.URL)
	} else {
		fmt.Fprintf(out, l.T("add.done_header"), rep.Path, rep.URL)
	}
	if rep.Cloned {
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.clone", rep.Path))
	} else if rep.AdoptedExisting {
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.existing", rep.Path))
	} else if rep.Lazy {
		fmt.Fprintf(out, "  - %s\n", l.T("add.step.lazy"))
	}
	if rep.GitignoreUpdated {
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.gitignore", rep.Path))
	}
	return nil
}
