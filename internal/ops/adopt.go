package ops

import (
	"bytes"
	"context"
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

	"github.com/mudssky/agent-repos/internal/config"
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

func walkUnmanagedRepos(ctx context.Context, m manifest.Manifest, managed map[string]bool, absDir, relDir string, depth int, found *[]UnmanagedRepo) error {
	if depth > maxUnmanagedScanDepth {
		return nil
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || skipScanDirs[name] || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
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
			if m.MatchesDiscover(childRel) {
				continue
			}
			if err := gitx.CheckoutContext(ctx, childAbs); err != nil {
				continue
			}
			origin, _ := gitx.GitReadContext(ctx, childAbs, "config", "--get", "remote.origin.url")
			branch, _ := gitx.GitReadContext(ctx, childAbs, "branch", "--show-current")
			*found = append(*found, UnmanagedRepo{
				Path:   childRel,
				Origin: strings.TrimSpace(origin),
				Branch: strings.TrimSpace(branch),
			})
			continue
		}
		if err := walkUnmanagedRepos(ctx, m, managed, childAbs, childRel, depth+1, found); err != nil {
			return err
		}
	}
	return nil
}

// ScanUnmanagedRepos walks root for local Git repositories not yet declared in
// root's direct repos.yaml or .gitmodules. It stops descending whenever it hits
// an existing managed repository or a newly discovered unmanaged repository so
// nested .gitmodules / repos.yaml remain owned by their direct parent.
func ScanUnmanagedRepos(root string) ([]UnmanagedRepo, error) {
	return ScanUnmanagedReposContext(context.Background(), root)
}

// ScanUnmanagedReposContext is the context-aware variant of ScanUnmanagedRepos.
func ScanUnmanagedReposContext(ctx context.Context, root string) ([]UnmanagedRepo, error) {
	m, err := manifest.Load(root)
	if err != nil {
		return nil, err
	}
	subs, err := manifest.SubmodulesContext(ctx, root)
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
	if err := walkUnmanagedRepos(ctx, m, managed, root, "", 0, &found); err != nil && !errors.Is(err, fs.ErrNotExist) {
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

func filterAdoptCandidates(root string, unmanaged []UnmanagedRepo, selectors []string) ([]UnmanagedRepo, []AdoptSkipped) {
	var candidates []UnmanagedRepo
	var skipped []AdoptSkipped
	for _, u := range unmanaged {
		if !matchesAdoptSelectors(u.Path, selectors) {
			continue
		}
		if err := manifest.CheckPath(root, u.Path); err != nil {
			skipped = append(skipped, AdoptSkipped{Path: u.Path, Reason: err.Error()})
			continue
		}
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
	return candidates, skipped
}

func clusterAdoptRemotes(m manifest.Manifest, candidates []UnmanagedRepo, manifestCreated bool) (map[string]string, map[string]string) {
	usedAliases := map[string]bool{}
	prefixToAlias := map[string]string{}
	for alias, base := range m.Remotes {
		norm := strings.TrimRight(strings.TrimSpace(base), "/")
		usedAliases[alias] = true
		if norm != "" {
			prefixToAlias[norm] = alias
		}
	}

	prefixCounts := map[string]int{}
	var prefixOrder []string
	for _, c := range candidates {
		prefix, _, ok := manifest.SplitRemoteURL(c.Origin)
		if !ok {
			continue
		}
		if _, existsAlias := prefixToAlias[prefix]; existsAlias {
			continue
		}
		if prefixCounts[prefix] == 0 {
			prefixOrder = append(prefixOrder, prefix)
		}
		prefixCounts[prefix]++
	}
	sort.Strings(prefixOrder)

	addedRemotes := map[string]string{}
	for _, prefix := range prefixOrder {
		platform := manifest.DetectRemotePlatform("", prefix+"/repo.git")
		wellKnown := platform == "github" || platform == "gitea" || platform == "gitlab" || platform == "bitbucket"
		if prefixCounts[prefix] >= 2 || wellKnown || (manifestCreated && len(prefixOrder) == 1) {
			alias := suggestRemoteAlias(prefix, usedAliases)
			usedAliases[alias] = true
			prefixToAlias[prefix] = alias
			addedRemotes[alias] = prefix
		}
	}
	return prefixToAlias, addedRemotes
}

func loadOrInitManifestDoc(manifestFile string, create bool) (yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if create {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return doc, nil, err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return doc, nil, err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return doc, nil, err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return doc, nil, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	return doc, doc.Content[0], nil
}

func ensureMappingNode(n *yaml.Node) {
	if n.Kind != yaml.MappingNode {
		n.Kind = yaml.MappingNode
		n.Tag = yamlTagMap
		n.Value = ""
		n.Content = nil
	}
}

func encodeAndValidateManifest(doc *yaml.Node, errPrefix string) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	newYAML := buf.Bytes()
	var checkM manifest.Manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return nil, fmt.Errorf("%s %s failed validation: %w", errPrefix, manifest.ManifestName, err)
	}
	return newYAML, nil
}

func appendSuggestedGroups(rootMap *yaml.Node, suggestedGroups map[string]bool, rep *AdoptReport) {
	if len(suggestedGroups) == 0 {
		return
	}
	groupsNode := manifest.MappingValue(rootMap, "groups")
	ensureMappingNode(groupsNode)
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
		seq.Kind, seq.Tag, seq.Style = yaml.SequenceNode, "!!seq", yaml.FlowStyle
		seq.Content = []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: g + "/*"}}
		rep.AddedGroups = append(rep.AddedGroups, g)
	}
}

func appendAdoptedEntries(rootMap *yaml.Node, m manifest.Manifest, candidates []UnmanagedRepo, prefixToAlias, addedRemotes map[string]string, rep *AdoptReport) {
	if len(addedRemotes) > 0 {
		remotesNode := manifest.MappingValue(rootMap, "remotes")
		ensureMappingNode(remotesNode)
		aliases := make([]string, 0, len(addedRemotes))
		for a := range addedRemotes {
			aliases = append(aliases, a)
		}
		sort.Strings(aliases)
		for _, a := range aliases {
			manifest.MappingValue(remotesNode, a).SetString(addedRemotes[a])
		}
	}

	reposNode := manifest.MappingValue(rootMap, "repos")
	ensureMappingNode(reposNode)
	suggestedGroups := map[string]bool{}
	for _, c := range candidates {
		entry := AdoptedEntry{Path: c.Path, Branch: c.Branch}
		vNode := manifest.MappingValue(reposNode, c.Path)
		vNode.Kind, vNode.Tag, vNode.Value, vNode.Content = yaml.MappingNode, yamlTagMap, "", nil
		prefix, repoName, ok := manifest.SplitRemoteURL(c.Origin)
		if ok && prefixToAlias[prefix] != "" {
			alias := prefixToAlias[prefix]
			entry.Remote = alias
			if alias != m.Defaults.Remote {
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
		if c.Branch != "" && c.Branch != m.Defaults.Branch {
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

	appendSuggestedGroups(rootMap, suggestedGroups, rep)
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

	candidates, skipped := filterAdoptCandidates(root, unmanaged, opts.Selectors)
	rep := AdoptReport{
		DryRun:          opts.DryRun,
		ManifestCreated: manifestCreated && len(candidates) > 0,
		Adopted:         []AdoptedEntry{},
		Skipped:         skipped,
	}
	if len(candidates) == 0 {
		return rep, nil
	}

	prefixToAlias, addedRemotes := clusterAdoptRemotes(m, candidates, manifestCreated)
	if len(addedRemotes) > 0 {
		rep.AddedRemotes = addedRemotes
	}

	doc, rootMap, err := loadOrInitManifestDoc(manifestFile, manifestCreated)
	if err != nil {
		return AdoptReport{}, err
	}
	appendAdoptedEntries(rootMap, m, candidates, prefixToAlias, addedRemotes, &rep)
	newYAML, err := encodeAndValidateManifest(&doc, "adopted")
	if err != nil {
		return AdoptReport{}, err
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
	Target      string // URL or short repo name when --remote / defaults.remote applies
	Path        string // Optional relative checkout path
	Branch      string
	Remote      string
	Desc        string
	Tags        []string
	Lazy        bool
	Recursive   bool
	NoRecursive bool
	DryRun      bool
}

// AddRepoReport summarizes the result of `agent-repos add`.
type AddRepoReport struct {
	DryRun           bool                          `json:"dryRun"`
	Path             string                        `json:"path"`
	URL              string                        `json:"url"`
	Remote           string                        `json:"remote,omitempty"`
	Repo             string                        `json:"repo,omitempty"`
	Branch           string                        `json:"branch,omitempty"`
	Desc             string                        `json:"desc,omitempty"`
	Tags             []string                      `json:"tags,omitempty"`
	Lazy             bool                          `json:"lazy,omitempty"`
	Cloned           bool                          `json:"cloned"`
	AdoptedExisting  bool                          `json:"adoptedExisting,omitempty"`
	GitignoreUpdated bool                          `json:"gitignoreUpdated"`
	SkippedNested    []workspace.SkippedNestedInfo `json:"skippedNested,omitempty"`
}

func resolveAddRepoTarget(m manifest.Manifest, rawTarget, remoteOpt string) (resolvedURL, remoteAlias, repoName string, err error) {
	isFullURL := strings.HasPrefix(rawTarget, "https://") ||
		strings.HasPrefix(rawTarget, "ssh://") ||
		strings.HasPrefix(rawTarget, "git@") ||
		filepath.IsAbs(rawTarget)
	if isFullURL {
		if remoteOpt != "" {
			return "", "", "", errors.New("pass either a full URL or --remote with a repository name, not both")
		}
		resolvedURL = rawTarget
		if prefix, name, ok := manifest.SplitRemoteURL(rawTarget); ok {
			repoName = name
			if alias := m.MatchRemoteAlias(rawTarget); alias != "" && strings.TrimRight(m.Remotes[alias], "/") == prefix {
				remoteAlias = alias
			}
		}
		return resolvedURL, remoteAlias, repoName, nil
	}
	alias := strings.TrimSpace(remoteOpt)
	if alias == "" {
		alias = m.Defaults.Remote
	}
	base := strings.TrimRight(m.Remotes[alias], "/")
	if base == "" {
		return "", "", "", fmt.Errorf("unknown remote %q; pass a full URL or configure remotes in %s", alias, manifest.ManifestName)
	}
	name := strings.TrimSuffix(rawTarget, ".git")
	if !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, "\\") {
		return "", "", "", fmt.Errorf("invalid repository name %q", rawTarget)
	}
	return base + "/" + name + ".git", alias, name, nil
}

func validateAddRepoPath(ctx context.Context, root, rel string, m manifest.Manifest, subs map[string]manifest.Child) error {
	if err := manifest.CheckPath(root, rel); err != nil {
		return err
	}
	if _, ok := m.Repos[rel]; ok {
		return fmt.Errorf("%q is already declared in %s", rel, manifest.ManifestName)
	}
	if _, ok := subs[rel]; ok {
		return fmt.Errorf("%q already belongs to .gitmodules", rel)
	}
	for other := range m.Repos {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return fmt.Errorf("path %q conflicts with repository %q", rel, other)
		}
	}
	for other := range subs {
		if strings.HasPrefix(rel, other+"/") || strings.HasPrefix(other, rel+"/") {
			return fmt.Errorf("path %q conflicts with submodule %q", rel, other)
		}
	}
	if tracked, err := gitx.GitReadContext(ctx, root, "ls-files", "--stage", "-z", "--", rel); err == nil && tracked != "" {
		return fmt.Errorf("%s: path already tracked by parent", rel)
	}
	return nil
}

func normalizeAddRepoTags(rawTags []string) ([]string, error) {
	var cleanTags []string
	for _, rawTag := range rawTags {
		for part := range strings.SplitSeq(rawTag, ",") {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			if err := manifest.ValidateTag(tag); err != nil {
				return nil, err
			}
			cleanTags = append(cleanTags, tag)
		}
	}
	return manifest.MergeTags(cleanTags), nil
}

func populateAddRepoNode(entryNode *yaml.Node, m manifest.Manifest, rel, resolvedURL, remoteAlias, repoName, branch, desc string, opts AddRepoOptions, cleanTags []string) string {
	entryNode.Kind, entryNode.Tag, entryNode.Value, entryNode.Content = yaml.MappingNode, yamlTagMap, "", nil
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
		ln.Kind, ln.Tag, ln.Value = yaml.ScalarNode, "!!bool", "true"
	}
	if desc != "" {
		manifest.MappingValue(entryNode, "desc").SetString(desc)
	}
	if len(cleanTags) > 0 {
		tn := manifest.MappingValue(entryNode, "tags")
		tn.Kind, tn.Tag, tn.Style, tn.Content = yaml.SequenceNode, "!!seq", yaml.FlowStyle, nil
		for _, tag := range cleanTags {
			tn.Content = append(tn.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: tag})
		}
	}
	return writtenRepo
}

func checkAddRepoCheckout(ctx context.Context, destAbs, rel, resolvedURL string) (bool, error) {
	alreadyCloned := gitx.Exists(filepath.Join(destAbs, ".git"))
	if alreadyCloned {
		return true, gitx.CheckOriginContext(ctx, destAbs, resolvedURL)
	}
	if gitx.Exists(destAbs) {
		if contents, err := os.ReadDir(destAbs); err != nil || len(contents) != 0 {
			return false, fmt.Errorf("%s: refusing to overwrite existing non-empty directory", rel)
		}
	}
	return false, nil
}

func resolveAddRepoRelPath(rawPath, repoName, resolvedURL string) string {
	if rel := workspace.NormalizeSelector(rawPath); rel != "" {
		return rel
	}
	if repoName != "" {
		return repoName
	}
	return strings.TrimSuffix(path.Base(strings.TrimRight(resolvedURL, "/")), ".git")
}

func validateAddRepoBranch(ctx context.Context, root, rawBranch string) (string, error) {
	branch := strings.TrimSpace(rawBranch)
	if branch == "" {
		return "", nil
	}
	if validated, err := gitx.GitReadContext(ctx, root, "check-ref-format", "--branch", branch); err != nil || validated != branch {
		return "", fmt.Errorf("invalid branch %q", branch)
	}
	return branch, nil
}

// RunAddRepo incrementally adds a single clone repository to agent-repos.yaml, cloning it
// (unless lazy or already checked out with matching origin) and updating .gitignore.
func RunAddRepo(root string, opts AddRepoOptions) (AddRepoReport, error) {
	return RunAddRepoContext(context.Background(), root, opts)
}

// RunAddRepoContext is the context-aware variant of RunAddRepo.
func RunAddRepoContext(ctx context.Context, root string, opts AddRepoOptions) (AddRepoReport, error) {
	if _, err := gitx.InspectWorktreeContext(ctx, root); err != nil {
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
	subs, err := manifest.SubmodulesContext(ctx, root)
	if err != nil {
		return AddRepoReport{}, err
	}

	resolvedURL, remoteAlias, repoName, err := resolveAddRepoTarget(m, rawTarget, opts.Remote)
	if err != nil {
		return AddRepoReport{}, err
	}
	rel := resolveAddRepoRelPath(opts.Path, repoName, resolvedURL)
	if err := validateAddRepoPath(ctx, root, rel, m, subs); err != nil {
		return AddRepoReport{}, err
	}
	branch, err := validateAddRepoBranch(ctx, root, opts.Branch)
	if err != nil {
		return AddRepoReport{}, err
	}

	destAbs := filepath.Join(root, filepath.FromSlash(rel))
	alreadyCloned, err := checkAddRepoCheckout(ctx, destAbs, rel, resolvedURL)
	if err != nil {
		return AddRepoReport{}, err
	}

	effectiveLazy := opts.Lazy || m.IsLazyPath(rel)
	willClone := !alreadyCloned && !effectiveLazy

	rep, newYAML, err := buildAddRepoPlan(root, manifestFile, m, rel, resolvedURL, remoteAlias, repoName, branch, effectiveLazy, willClone, alreadyCloned, opts)
	if err != nil {
		return AddRepoReport{}, err
	}
	if opts.DryRun {
		return rep, nil
	}
	return finalizeAddRepoDiskAndSubtree(ctx, root, manifestFile, destAbs, m.Defaults.Branch, newYAML, opts, rep)
}

func buildAddRepoPlan(
	root, manifestFile string,
	m manifest.Manifest,
	rel, resolvedURL, remoteAlias, repoName, branch string,
	effectiveLazy, willClone, alreadyCloned bool,
	opts AddRepoOptions,
) (AddRepoReport, []byte, error) {
	doc, rootMap, err := loadOrInitManifestDoc(manifestFile, !gitx.Exists(manifestFile))
	if err != nil {
		return AddRepoReport{}, nil, err
	}
	reposNode := manifest.MappingValue(rootMap, "repos")
	ensureMappingNode(reposNode)
	desc := strings.TrimSpace(opts.Desc)
	cleanTags, err := normalizeAddRepoTags(opts.Tags)
	if err != nil {
		return AddRepoReport{}, nil, err
	}
	writtenRepo := populateAddRepoNode(manifest.MappingValue(reposNode, rel), m, rel, resolvedURL, remoteAlias, repoName, branch, desc, opts, cleanTags)
	newYAML, err := encodeAndValidateManifest(&doc, "updated")
	if err != nil {
		return AddRepoReport{}, nil, err
	}
	hasIgnore, err := workspace.HasAnchoredIgnoreLine(root, rel)
	if err != nil {
		return AddRepoReport{}, nil, err
	}
	return AddRepoReport{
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
	}, newYAML, nil
}

func finalizeAddRepoDiskAndSubtree(
	ctx context.Context,
	root, manifestFile, destAbs, defaultBranch string,
	newYAML []byte,
	opts AddRepoOptions,
	rep AddRepoReport,
) (AddRepoReport, error) {
	pol, err := config.LoadCloneRecursivePolicyContext(ctx, root)
	if err != nil {
		return AddRepoReport{}, err
	}
	pol = pol.WithCLIOverride(opts.Recursive, opts.NoRecursive)
	if err := applyAddRepoDiskChanges(ctx, root, manifestFile, rep.Path, rep.URL, rep.Branch, defaultBranch, rep.Cloned, rep.AdoptedExisting, newYAML); err != nil {
		return AddRepoReport{}, err
	}
	if rep.Cloned || rep.AdoptedExisting {
		skipped, err := workspace.InitializeSubtree(ctx, destAbs, rep.Path, rep.URL, rep.Remote, workspace.InitOptions{
			RecursivePolicy: &pol,
		})
		if err != nil {
			return AddRepoReport{}, err
		}
		rep.SkippedNested = skipped
	}
	return rep, nil
}

func applyAddRepoDiskChanges(ctx context.Context, root, manifestFile, rel, resolvedURL, branch, defaultBranch string, willClone, alreadyCloned bool, newYAML []byte) error {
	if willClone {
		cloneBranch := branch
		if cloneBranch == "" {
			cloneBranch = defaultBranch
		}
		c := manifest.Child{Path: rel, URL: resolvedURL, Branch: cloneBranch}
		if err := workspace.InitializeContext(ctx, root, c); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	} else if alreadyCloned {
		if err := workspace.IgnoreClone(root, rel); err != nil {
			return err
		}
	}
	return gitx.AtomicWriteFile(manifestFile, newYAML, 0o644)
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
	switch {
	case rep.Cloned:
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.clone", rep.Path))
	case rep.AdoptedExisting:
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.existing", rep.Path))
	case rep.Lazy:
		fmt.Fprintf(out, "  - %s\n", l.T("add.step.lazy"))
	}
	if rep.GitignoreUpdated {
		fmt.Fprintf(out, "  - %s\n", l.Tf("add.step.gitignore", rep.Path))
	}
	RenderSkippedNestedHints(l, out, rep.SkippedNested, "  ! ")
	return nil
}
