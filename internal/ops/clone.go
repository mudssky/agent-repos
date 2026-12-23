package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// CloneModeRef clones a third-party repository into reference/<platform>/<owner>/<repo>.
	CloneModeRef = "ref"
	// CloneModeFork clones a personal fork into forks/<repo> with optional upstream remote wiring.
	CloneModeFork  = "fork"
	cloneSchemeGit = "git"
	yamlTagMap     = "!!map"
)

// ParsedCloneURL holds the normalized components extracted from a Git remote URL or local path.
type ParsedCloneURL struct {
	Raw      string
	Platform string
	Owner    string
	Repo     string
}

// CloneOptions configures `agent-repos clone`.
type CloneOptions struct {
	URL         string
	Mode        string // "ref" (default) or "fork"
	Path        string // Optional custom workspace-relative destination path
	Branch      string
	Upstream    string
	Register    bool
	Desc        string
	Tags        []string
	Recursive   bool
	NoRecursive bool
	IncludeLazy bool
	DryRun      bool
}

// CloneReport summarizes the outcome (or dry-run preview) of `agent-repos clone`.
type CloneReport struct {
	DryRun           bool                          `json:"dryRun"`
	Mode             string                        `json:"mode"`
	URL              string                        `json:"url"`
	Platform         string                        `json:"platform"`
	Owner            string                        `json:"owner,omitempty"`
	Repo             string                        `json:"repo"`
	Path             string                        `json:"path"`
	Branch           string                        `json:"branch,omitempty"`
	Upstream         string                        `json:"upstream,omitempty"`
	Cloned           bool                          `json:"cloned"`
	Registered       bool                          `json:"registered"`
	Discovered       bool                          `json:"discovered"`
	IgnoredByGit     bool                          `json:"ignoredByGit"`
	GitignoreUpdated bool                          `json:"gitignoreUpdated,omitempty"`
	SkippedNested    []workspace.SkippedNestedInfo `json:"skippedNested,omitempty"`
	Warnings         []string                      `json:"warnings,omitempty"`
}

// ParseCloneURL parses HTTPS, SSH, SCP-style, file://, and local filesystem Git URLs
// into canonical platform, owner, and repository slugs suitable for workspace directory placement.
func ParseCloneURL(rawURL string) (ParsedCloneURL, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ParsedCloneURL{}, errors.New("repository URL is required")
	}
	if strings.HasPrefix(raw, "-") || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return ParsedCloneURL{}, fmt.Errorf("invalid repository URL %q", rawURL)
	}

	if filepath.IsAbs(raw) {
		return parseLocalClonePath(raw, raw)
	}
	if strings.HasPrefix(raw, "file://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ParsedCloneURL{}, fmt.Errorf("invalid file URL %q: %w", rawURL, err)
		}
		return parseLocalClonePath(raw, u.Path)
	}

	host, rawPath, err := splitCloneHostAndPath(raw)
	if err != nil {
		return ParsedCloneURL{}, err
	}
	owner, repo, err := splitOwnerAndRepo(rawPath)
	if err != nil {
		return ParsedCloneURL{}, fmt.Errorf("cannot derive repository path from %q: %w", rawURL, err)
	}
	return ParsedCloneURL{
		Raw:      raw,
		Platform: CanonicalPlatformSlug(host),
		Owner:    owner,
		Repo:     repo,
	}, nil
}

func parseLocalClonePath(raw, fsPath string) (ParsedCloneURL, error) {
	clean := filepath.ToSlash(filepath.Clean(fsPath))
	clean = strings.TrimRight(clean, "/")
	base := strings.TrimSuffix(path.Base(clean), ".git")
	if err := validatePathSlug(base); err != nil {
		return ParsedCloneURL{}, fmt.Errorf("invalid local repository path %q: %w", raw, err)
	}
	parent := path.Base(path.Dir(clean))
	if parent == "." || parent == "/" || validatePathSlug(parent) != nil {
		parent = ""
	}
	return ParsedCloneURL{
		Raw:      raw,
		Platform: "local",
		Owner:    parent,
		Repo:     base,
	}, nil
}

func splitCloneHostAndPath(raw string) (host, repoPath string, err error) {
	if strings.Contains(raw, "://") {
		u, parseErr := url.Parse(raw)
		if parseErr != nil {
			return "", "", fmt.Errorf("invalid repository URL %q: %w", raw, parseErr)
		}
		if u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh" && u.Scheme != cloneSchemeGit {
			return "", "", fmt.Errorf("unsupported URL scheme %q in %q", u.Scheme, raw)
		}
		host = strings.ToLower(strings.TrimSpace(u.Hostname()))
		if host == "" {
			return "", "", fmt.Errorf("missing host in repository URL %q", raw)
		}
		return host, u.Path, nil
	}
	// SCP-like syntax: git@github.com:owner/repo.git
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return "", "", fmt.Errorf("unsupported repository URL %q (expected https://, ssh://, git@host:owner/repo, or local path)", raw)
	}
	hostPart := raw[:colon]
	if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
		hostPart = hostPart[at+1:]
	}
	host = strings.ToLower(strings.TrimSpace(hostPart))
	if host == "" || strings.Contains(host, "/") {
		return "", "", fmt.Errorf("invalid host in repository URL %q", raw)
	}
	return host, raw[colon+1:], nil
}

func splitOwnerAndRepo(rawPath string) (owner, repo string, err error) {
	trimmed := strings.Trim(strings.TrimSpace(rawPath), "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if trimmed == "" {
		return "", "", errors.New("empty repository path")
	}
	parts := strings.Split(trimmed, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		if err := validatePathSlug(seg); err != nil {
			return "", "", err
		}
		cleanParts = append(cleanParts, seg)
	}
	repo = cleanParts[len(cleanParts)-1]
	if len(cleanParts) > 1 {
		owner = strings.Join(cleanParts[:len(cleanParts)-1], "/")
	}
	return owner, repo, nil
}

func validatePathSlug(seg string) error {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\\x00") || strings.IndexFunc(seg, unicode.IsControl) >= 0 {
		return fmt.Errorf("unsafe path segment %q", seg)
	}
	return nil
}

// CanonicalPlatformSlug normalizes a Git host name into a concise directory-safe platform slug.
func CanonicalPlatformSlug(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch {
	case h == "github.com" || strings.HasSuffix(h, ".github.com") || strings.Contains(h, "github"):
		return "github"
	case h == "gitlab.com" || strings.HasSuffix(h, ".gitlab.com") || strings.Contains(h, "gitlab"):
		return "gitlab"
	case h == "codeberg.org":
		return "codeberg"
	case h == "huggingface.co":
		return "huggingface"
	case h == "bitbucket.org":
		return "bitbucket"
	case h == "gitee.com":
		return "gitee"
	}
	var b strings.Builder
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return cloneSchemeGit
	}
	return b.String()
}

// ResolveCloneTargetPath computes the workspace-relative path for a parsed URL and clone mode.
func ResolveCloneTargetPath(parsed ParsedCloneURL, mode, customPath string) (string, error) {
	if norm := workspace.NormalizeSelector(customPath); norm != "" {
		return norm, nil
	}
	switch mode {
	case "", CloneModeRef:
		if parsed.Owner != "" {
			return path.Join("reference", parsed.Platform, parsed.Owner, parsed.Repo), nil
		}
		return path.Join("reference", parsed.Platform, parsed.Repo), nil
	case CloneModeFork:
		return path.Join("forks", parsed.Repo), nil
	default:
		return "", fmt.Errorf("invalid clone mode %q (expected %q or %q)", mode, CloneModeRef, CloneModeFork)
	}
}

// RunClone clones a repository into a convention-aligned reference or fork directory,
// optionally wiring an upstream remote and registering the repository in agent-repos.yaml.
func RunClone(ctx context.Context, root string, opts CloneOptions) (CloneReport, error) {
	if _, err := gitx.InspectWorktreeContext(ctx, root); err != nil {
		return CloneReport{}, err
	}
	rep, err := prepareCloneReport(ctx, root, opts)
	if err != nil {
		return CloneReport{}, err
	}
	if opts.DryRun {
		rep.Cloned = true
		rep.Registered = opts.Register
		rep.Warnings = buildCloneWarnings(rep.Path, opts.Register, rep.IgnoredByGit, rep.Discovered)
		return rep, nil
	}
	pol, err := config.LoadCloneRecursivePolicyContext(ctx, root)
	if err != nil {
		return CloneReport{}, err
	}
	pol = pol.WithCLIOverride(opts.Recursive, opts.NoRecursive)
	if err := executeCloneCheckout(ctx, root, rep); err != nil {
		return CloneReport{}, err
	}
	rep.Cloned = true
	if opts.Register {
		if err := registerClonedRepo(root, &rep, opts); err != nil {
			return CloneReport{}, err
		}
	}
	destAbs := filepath.Join(root, filepath.FromSlash(rep.Path))
	remoteAlias := ""
	if rootM, merr := manifest.Load(root); merr == nil {
		remoteAlias = rootM.MatchRemoteAlias(rep.URL)
	}
	skipped, err := workspace.InitializeSubtree(ctx, destAbs, rep.Path, rep.URL, remoteAlias, workspace.InitOptions{
		IncludeLazy:     opts.IncludeLazy,
		RecursivePolicy: &pol,
	})
	if err != nil {
		return CloneReport{}, err
	}
	rep.SkippedNested = skipped
	rep.Warnings = buildCloneWarnings(rep.Path, rep.Registered, rep.IgnoredByGit, rep.Discovered)
	return rep, nil
}

func prepareCloneReport(ctx context.Context, root string, opts CloneOptions) (CloneReport, error) {
	mode := strings.TrimSpace(opts.Mode)
	if mode == "" {
		mode = CloneModeRef
	}
	parsed, err := ParseCloneURL(opts.URL)
	if err != nil {
		return CloneReport{}, err
	}
	rel, err := ResolveCloneTargetPath(parsed, mode, opts.Path)
	if err != nil {
		return CloneReport{}, err
	}
	if err := manifest.CheckPath(root, rel); err != nil {
		return CloneReport{}, err
	}
	upstream := strings.TrimSpace(opts.Upstream)
	if upstream != "" && (strings.HasPrefix(upstream, "-") || strings.IndexFunc(upstream, unicode.IsControl) >= 0) {
		return CloneReport{}, fmt.Errorf("invalid upstream URL %q", opts.Upstream)
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch != "" {
		if validated, berr := gitx.GitReadContext(ctx, root, "check-ref-format", "--branch", branch); berr != nil || validated != branch {
			return CloneReport{}, fmt.Errorf("invalid branch %q", branch)
		}
	}
	m, err := manifest.Load(root)
	if err != nil {
		return CloneReport{}, err
	}
	if err := validateCloneDestination(ctx, root, rel, m, opts.Register); err != nil {
		return CloneReport{}, err
	}
	return CloneReport{
		DryRun:       opts.DryRun,
		Mode:         mode,
		URL:          parsed.Raw,
		Platform:     parsed.Platform,
		Owner:        parsed.Owner,
		Repo:         parsed.Repo,
		Path:         rel,
		Branch:       branch,
		Upstream:     upstream,
		Discovered:   m.MatchesDiscover(rel),
		IgnoredByGit: isPathIgnoredByParentGitignore(root, rel),
	}, nil
}

func executeCloneCheckout(ctx context.Context, root string, rep CloneReport) error {
	destAbs := filepath.Join(root, filepath.FromSlash(rep.Path))
	if err := os.MkdirAll(filepath.Dir(destAbs), 0o750); err != nil {
		return err
	}
	cloneArgs := []string{"clone", "--no-recurse-submodules"}
	if rep.Branch != "" {
		cloneArgs = append(cloneArgs, "--branch", rep.Branch)
	}
	cloneArgs = append(cloneArgs, "--", rep.URL, destAbs)
	if _, err := gitx.GitContext(ctx, root, cloneArgs...); err != nil {
		return err
	}
	if rep.Upstream != "" {
		if _, err := gitx.GitContext(ctx, destAbs, "remote", "add", "upstream", "--", rep.Upstream); err != nil {
			return fmt.Errorf("cloned %s, but failed to add upstream remote: %w", rep.Path, err)
		}
	}
	return nil
}

func registerClonedRepo(root string, rep *CloneReport, opts CloneOptions) error {
	manifestFile := manifest.DefaultPath(root)
	var doc yaml.Node
	if !gitx.Exists(manifestFile) {
		if err := yaml.Unmarshal([]byte("version: 1\nrepos: {}\n"), &doc); err != nil {
			return err
		}
	} else {
		rawYAML, err := os.ReadFile(manifestFile)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
			return err
		}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	reposNode := manifest.MappingValue(doc.Content[0], "repos")
	if reposNode.Kind != yaml.MappingNode {
		reposNode.Kind = yaml.MappingNode
		reposNode.Tag = yamlTagMap
		reposNode.Value = ""
		reposNode.Content = nil
	}
	entryNode := manifest.MappingValue(reposNode, rep.Path)
	entryNode.Kind = yaml.MappingNode
	entryNode.Tag = yamlTagMap
	entryNode.Value = ""
	entryNode.Content = nil
	manifest.MappingValue(entryNode, "url").SetString(rep.URL)
	if rep.Branch != "" {
		manifest.MappingValue(entryNode, "branch").SetString(rep.Branch)
	}
	if desc := strings.TrimSpace(opts.Desc); desc != "" {
		manifest.MappingValue(entryNode, "desc").SetString(desc)
	}
	if err := setClonedRepoTags(entryNode, opts.Tags); err != nil {
		return err
	}
	newYAML, err := encodeValidatedManifest(&doc)
	if err != nil {
		return err
	}
	if !rep.IgnoredByGit {
		if err := workspace.IgnoreClone(root, rep.Path); err != nil {
			return err
		}
		rep.GitignoreUpdated = true
		rep.IgnoredByGit = true
	}
	if err := gitx.AtomicWriteFile(manifestFile, newYAML, 0o644); err != nil {
		return err
	}
	rep.Registered = true
	return nil
}

func setClonedRepoTags(entryNode *yaml.Node, rawTags []string) error {
	var cleanTags []string
	for _, rawTag := range rawTags {
		for part := range strings.SplitSeq(rawTag, ",") {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			if err := manifest.ValidateTag(tag); err != nil {
				return err
			}
			cleanTags = append(cleanTags, tag)
		}
	}
	cleanTags = manifest.MergeTags(cleanTags)
	if len(cleanTags) == 0 {
		return nil
	}
	tn := manifest.MappingValue(entryNode, "tags")
	tn.Kind = yaml.SequenceNode
	tn.Tag = "!!seq"
	tn.Style = yaml.FlowStyle
	tn.Content = nil
	for _, tag := range cleanTags {
		tn.Content = append(tn.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: tag})
	}
	return nil
}

func encodeValidatedManifest(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	var checkM manifest.Manifest
	dec := yaml.NewDecoder(bytes.NewReader(buf.Bytes()))
	dec.KnownFields(true)
	if err := dec.Decode(&checkM); err != nil {
		return nil, fmt.Errorf("updated %s failed validation: %w", manifest.ManifestName, err)
	}
	return buf.Bytes(), nil
}

func validateCloneDestination(ctx context.Context, root, rel string, m manifest.Manifest, register bool) error {
	if register {
		if _, ok := m.Repos[rel]; ok {
			return fmt.Errorf("%q is already declared in %s", rel, manifest.ManifestName)
		}
	}
	if tracked, err := gitx.GitReadContext(ctx, root, "ls-files", "--stage", "-z", "--", rel); err == nil && tracked != "" {
		return fmt.Errorf("%s: path already tracked by parent", rel)
	}
	destAbs := filepath.Join(root, filepath.FromSlash(rel))
	if gitx.Exists(destAbs) {
		entries, err := os.ReadDir(destAbs)
		if err != nil || len(entries) != 0 {
			return fmt.Errorf("%s: destination already exists and is not empty", rel)
		}
	}
	return nil
}

func isPathIgnoredByParentGitignore(root, rel string) bool {
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return false
	}
	prefixes := make([]string, 0, 4)
	for cur := rel; cur != "" && cur != "."; cur = path.Dir(cur) {
		prefixes = append(prefixes, cur)
	}
	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		norm := strings.TrimPrefix(strings.TrimSuffix(line, "/"), "/")
		if slices.Contains(prefixes, norm) {
			return true
		}
	}
	return false
}

func buildCloneWarnings(rel string, registered, ignored, discovered bool) []string {
	var warnings []string
	if !registered && !ignored {
		warnings = append(warnings, fmt.Sprintf("%s is not covered by parent .gitignore; add an ignore rule or pass --register", rel))
	}
	if !registered && !discovered {
		warnings = append(warnings, fmt.Sprintf("%s does not match discover rules in %s; pass --register or configure discover to include it in workspace commands", rel, manifest.ManifestName))
	}
	return warnings
}

// RenderCloneReport formats a CloneReport as JSON or concise human-readable lines.
func RenderCloneReport(l i18n.Language, out io.Writer, rep CloneReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.T("clone.dry_run_header"), rep.Mode, rep.Path)
	} else {
		fmt.Fprintf(out, l.T("clone.done_header"), rep.Mode, rep.Path)
	}
	fmt.Fprintf(out, "  url: %s\n", rep.URL)
	if rep.Branch != "" {
		fmt.Fprintf(out, "  branch: %s\n", rep.Branch)
	}
	if rep.Upstream != "" {
		fmt.Fprintf(out, "  upstream: %s\n", rep.Upstream)
	}
	if rep.Registered {
		fmt.Fprintf(out, "  + registered in %s\n", manifest.ManifestName)
	} else if rep.Discovered {
		fmt.Fprintf(out, "  · auto-discovered by workspace discover rules\n")
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(out, "  ! %s\n", w)
	}
	RenderSkippedNestedHints(l, out, rep.SkippedNested, "  ! ")
	return nil
}

// RenderSkippedNestedHints prints human-readable guidance for any checked-out repositories
// whose nested manifest children or Git submodules were skipped due to recursive clone policy.
func RenderSkippedNestedHints(l i18n.Language, out io.Writer, skipped []workspace.SkippedNestedInfo, prefix string) {
	if len(skipped) == 0 {
		return
	}
	showConfigTip := false
	for _, info := range skipped {
		if info.TotalSkipped() == 0 {
			continue
		}
		reason := info.Reason
		if reason == "" {
			reason = "default"
		}
		if reason == "default" {
			showConfigTip = true
		}
		var line string
		switch {
		case info.NestedRepos > 0 && info.Submodules > 0:
			line = l.Tf("clone.skipped_nested_both", info.ParentPath, info.NestedRepos, info.Submodules, reason, info.ParentPath)
		case info.NestedRepos > 0:
			line = l.Tf("clone.skipped_nested_repos", info.ParentPath, info.NestedRepos, reason, info.ParentPath)
		default:
			line = l.Tf("clone.skipped_nested_submodules", info.ParentPath, info.Submodules, reason, info.ParentPath)
		}
		fmt.Fprintf(out, "%s%s\n", prefix, line)
	}
	if showConfigTip {
		fmt.Fprintf(out, "%s%s\n", prefix, l.T("clone.skipped_nested_config_hint"))
	}
}
