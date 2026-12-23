package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/links"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/view"
)

// Repository represents a single discovered Git repository in the workspace.
//
//nolint:recvcheck // Repository is a value snapshot passed in slices while Inspect mutates in place
type Repository struct {
	Operation          string             `json:"operation,omitempty"`
	Path               string             `json:"path"`
	Kind               string             `json:"kind"`
	Remote             string             `json:"remote,omitempty"`
	Desc               string             `json:"desc,omitempty"`
	Tags               []string           `json:"tags,omitempty"`
	Lazy               bool               `json:"lazy,omitempty"`
	Missing            bool               `json:"missing,omitempty"`
	LinkKind           string             `json:"linkKind,omitempty"`
	LinkPolicy         string             `json:"linkPolicy,omitempty"`
	LinkStatus         string             `json:"linkStatus,omitempty"`
	LinkError          string             `json:"linkError,omitempty"`
	LinkMounted        bool               `json:"linkMounted,omitempty"`
	InspectStatus      string             `json:"inspectStatus,omitempty"`
	InspectError       string             `json:"inspectError,omitempty"`
	InspectStep        string             `json:"inspectStep,omitempty"`
	InspectDurationMs  int64              `json:"inspectDurationMs,omitempty"`
	ScanPolicy         string             `json:"scanPolicy,omitempty"`
	SyncPolicy         string             `json:"syncPolicy,omitempty"`
	ScanDeferred       bool               `json:"scanDeferred,omitempty"`
	ScanCached         bool               `json:"scanCached,omitempty"`
	ScanCachedAt       time.Time          `json:"scanCachedAt,omitzero"`
	Branch             string             `json:"branch,omitempty"`
	Head               string             `json:"head,omitempty"`
	Upstream           string             `json:"upstream,omitempty"`
	Target             string             `json:"target,omitempty"`
	Ahead              int                `json:"ahead"`
	Behind             int                `json:"behind"`
	Changes            int                `json:"changes"`
	StagedFiles        []string           `json:"stagedFiles,omitempty"`
	UnstagedFiles      []string           `json:"unstagedFiles,omitempty"`
	UntrackedFiles     []string           `json:"untrackedFiles,omitempty"`
	ConflictFiles      []string           `json:"conflictFiles,omitempty"`
	Staged             bool               `json:"staged"`
	Conflicts          int                `json:"conflicts"`
	PointerChanged     bool               `json:"pointerChanged,omitempty"`
	SkippedNested      *SkippedNestedInfo `json:"skippedNested,omitempty"`
	Dir                string             `json:"-"`
	URL                string             `json:"-"`
	originURL          string
	unstaged           []string
	untracked          []string
	parent, rel, index string
	parentDir          string
	pin                string
	targetSHA          string
	preverifiedGitDir  string
	legacyLink         bool
	scanDefault        bool
	syncDefault        bool
	inspectDuration    time.Duration
	inspected          bool
}

const (
	kindLinked     = "linked"
	kindSubmodule  = "submodule"
	branchDetached = "(detached)"
)

// IsLazyUncloned reports whether r is a lazy/archive repository that has not been cloned locally.
func (r Repository) IsLazyUncloned() bool {
	return r.Lazy && r.Missing
}

// IsExplicitOnly reports whether r is a linked runtime repository excluded from unscoped
// operational commands unless explicitly selected.
func (r Repository) IsExplicitOnly() bool {
	return r.Kind == kindLinked && r.LinkPolicy == manifest.LinkPolicyExplicit
}

// IsDirLink reports whether r is a linked non-Git external directory (`kind: dir`).
func (r Repository) IsDirLink() bool {
	return r.Kind == kindLinked && r.LinkKind == manifest.LinkKindDir
}

// HasLinkProblem reports whether r is a managed linked repository whose active binding
// has drifted or gone stale and requires re-applying before write/exec operations.
func (r Repository) HasLinkProblem() bool {
	return r.Kind == kindLinked && (r.LinkStatus == links.StatusDrifted || r.LinkStatus == links.StatusStale)
}

// CheckOperationalLinkHealth returns an error if any selected repository has a drifted
// or stale runtime link binding, blocking write or execution commands until fixed.
func CheckOperationalLinkHealth(repos []Repository) error {
	for _, r := range repos {
		if !r.HasLinkProblem() {
			continue
		}
		detail := r.LinkError
		if detail == "" {
			detail = "active link binding is " + r.LinkStatus
		}
		return fmt.Errorf("%s: %s (run 'agent-repos links apply' or 'agent-repos links remove %s')", r.Path, detail, r.Path)
	}
	return nil
}

// IsSyncExplicit reports whether r uses the explicit/on-demand sync policy
// (skipped by unscoped sync/pull/fetch runs unless explicitly selected or --all is passed).
func (r Repository) IsSyncExplicit() bool {
	return r.SyncPolicy == manifest.SyncPolicyExplicit
}

// FilterOperationalRepos returns a shallow copy of repos excluding explicit-only runtime links
// and unscoped deferred explicit-scan repositories.
func FilterOperationalRepos(repos []Repository) []Repository {
	out := make([]Repository, 0, len(repos))
	for _, r := range repos {
		if r.IsExplicitOnly() || r.IsScanDeferred() {
			continue
		}
		out = append(out, r)
	}
	return out
}

// FilterSyncRepos returns a shallow copy of repos excluding explicit-only runtime links,
// deferred explicit-scan repositories, and sync: explicit repositories.
func FilterSyncRepos(repos []Repository) []Repository {
	out := make([]Repository, 0, len(repos))
	for _, r := range repos {
		if r.IsExplicitOnly() || r.IsScanDeferred() || r.IsSyncExplicit() {
			continue
		}
		out = append(out, r)
	}
	return out
}

// EffectiveURL returns the manifest-declared URL or falls back to the repository's local origin URL.
func (r Repository) EffectiveURL() string {
	if r.URL != "" {
		return r.URL
	}
	return r.originURL
}

// InitOptions controls selective, lazy-inclusive, and recursive initialization during discovery.
type InitOptions struct {
	IncludeLazy     bool
	HasTargets      bool
	Targets         map[string]bool
	ExcludePatterns []string
	Exact           bool
	RecursivePolicy *config.CloneRecursivePolicy
	Observer        BatchObserver
}

// applyManifestMetadata merges child-level manifest, package.json, and pyproject.toml metadata onto r.
// Priority: child agent-repos.yaml/.agent-repos.yaml > package.json#agentRepos / pyproject.toml#[tool.agent-repos]
// > parent manifest > package.json#description / pyproject.toml#[project].description fallback.
func applyManifestMetadata(r *Repository, m manifest.Manifest) {
	pkg := manifest.LoadPackageJSON(r.Dir)
	py := manifest.LoadPyprojectTOML(r.Dir)
	switch {
	case strings.TrimSpace(m.Desc) != "":
		r.Desc = strings.TrimSpace(m.Desc)
	case pkg.ExplicitDesc != "":
		r.Desc = pkg.ExplicitDesc
	case py.ExplicitDesc != "":
		r.Desc = py.ExplicitDesc
	case strings.TrimSpace(r.Desc) == "" && pkg.FallbackDesc != "":
		r.Desc = pkg.FallbackDesc
	case strings.TrimSpace(r.Desc) == "" && py.FallbackDesc != "":
		r.Desc = py.FallbackDesc
	}
	if len(pkg.Tags) > 0 || len(py.Tags) > 0 || len(m.Tags) > 0 {
		r.Tags = manifest.MergeTags(r.Tags, pkg.Tags, py.Tags, m.Tags)
	}
}

// DiscoverConfig controls workspace discovery behavior including initialization, timeouts,
// progress callbacks, explicit-scan inclusion, optional read-only TTL cache, and deferred Git inspection.
type DiscoverConfig struct {
	Init            bool
	InitOpts        InitOptions
	SkipInspect     bool
	IncludeDeferred bool
	WakePaths       map[string]bool
	CacheTTL        time.Duration
	Fresh           bool
	Concurrency     int
	Timeout         time.Duration
	Observer        ScanObserver
}

// Workspace holds the discovered repositories, resolved group patterns, and skipped submodule paths.
type Workspace struct {
	viewParent         *Repository
	Refreshed          bool
	RootDesc           string
	Repos              []Repository
	Groups             map[string][]string
	Skipped            []string
	SkippedNested      []SkippedNestedInfo
	nestedScanExplicit []scopedPolicyRule
	nestedSyncExplicit []scopedPolicyRule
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
	return r.InspectContext(context.Background())
}

// InspectContext reads Git status, staged entries, conflicts, and in-progress operations for r
// while honoring ctx cancellation and deadlines.
func (r *Repository) InspectContext(ctx context.Context) error {
	return r.inspectWithSteps(ctx, nil)
}

func (r *Repository) inspectIdentityAndOrigin(ctx context.Context, notify func(string)) (string, error) {
	if r.preverifiedGitDir != "" {
		notify("origin")
		if err := r.readOrVerifyOrigin(ctx); err != nil {
			return "", err
		}
		return r.preverifiedGitDir, nil
	}
	notify("identity")
	id, err := gitx.InspectWorktreeContext(ctx, r.Dir)
	if err != nil {
		return "", err
	}
	notify("origin")
	if err := r.readOrVerifyOrigin(ctx); err != nil {
		return "", err
	}
	return id.GitDir, nil
}

func (r *Repository) readOrVerifyOrigin(ctx context.Context) error {
	origin, err := gitx.GitReadContext(ctx, r.Dir, "config", "--get", "remote.origin.url")
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		if r.URL != "" {
			return fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", r.Dir)
		}
		return nil
	}
	origin = strings.TrimSpace(origin)
	if r.URL != "" && strings.TrimSuffix(origin, ".git") != strings.TrimSuffix(r.URL, ".git") {
		return fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", r.Dir)
	}
	r.originURL = origin
	if r.URL != "" {
		r.originURL = r.URL
	}
	return nil
}

func (r *Repository) inspectWithSteps(ctx context.Context, onStep func(string)) error {
	if r.IsDirLink() {
		return nil
	}
	notify := func(step string) {
		if onStep != nil {
			onStep(step)
		}
	}

	gitDir, err := r.inspectIdentityAndOrigin(ctx, notify)
	if err != nil {
		return err
	}

	notify("status")
	data, err := gitx.GitReadContext(ctx, r.Dir, "status", "--branch", "--ahead-behind", "--porcelain=v2", "--ignore-submodules=dirty", "-unormal", "-z")
	if err != nil {
		return err
	}
	hasStagedOrConflict, err := r.parsePorcelainStatus(data)
	if err != nil {
		return err
	}

	// Only query cached raw diff when status reported staged or unmerged entries.
	// With --ignore-submodules=dirty, staged and conflicted gitlinks also appear in status,
	// so skipping diff --cached on clean indices preserves exact r.index / fingerprint semantics.
	if hasStagedOrConflict {
		notify("diff")
		if err := r.inspectCachedIndex(ctx); err != nil {
			return err
		}
	} else {
		r.index = ""
		r.StagedFiles = nil
		r.ConflictFiles = nil
	}
	r.Staged = len(r.StagedFiles) > 0
	r.Conflicts = len(r.ConflictFiles)
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if gitx.Exists(filepath.Join(gitDir, name)) {
			r.Operation = name
			break
		}
	}
	r.inspected = true
	return nil
}

func (r *Repository) parsePorcelainStatus(data string) (bool, error) {
	if data == "" {
		return false, nil
	}
	hasStagedOrConflict := false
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
				return false, err
			}
		case strings.HasPrefix(line, "u "):
			hasStagedOrConflict = true
		case strings.HasPrefix(line, "1 "):
			if parseTrackedStatusEntry(r, line, 9, 8) {
				hasStagedOrConflict = true
			}
		case strings.HasPrefix(line, "2 "):
			if parseTrackedStatusEntry(r, line, 10, 9) {
				hasStagedOrConflict = true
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
	return hasStagedOrConflict, nil
}

func parseTrackedStatusEntry(r *Repository, line string, fieldsN, pathIdx int) bool {
	parts := strings.SplitN(line, " ", fieldsN)
	if len(parts) != fieldsN || len(parts[1]) != 2 {
		r.Changes++
		return false
	}
	x, y := parts[1][0], parts[1][1]
	staged := x != '.'
	// A changed gitlink in the working tree is not a file edit; only a staged pointer blocks sync.
	if !staged && isUnstagedGitlinkEntry(parts[2], parts[4]) {
		return false
	}
	r.Changes++
	if y != '.' {
		r.unstaged = append(r.unstaged, parts[pathIdx])
	}
	return staged
}

func isUnstagedGitlinkEntry(subField, indexMode string) bool {
	return indexMode == "160000" || strings.HasPrefix(subField, "S")
}

func (r *Repository) inspectCachedIndex(ctx context.Context) error {
	staged, err := gitx.GitReadContext(ctx, r.Dir, "diff", "--cached", "--raw", "--no-abbrev", "-z", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if staged == "" {
		return nil
	}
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
	return nil
}

// ResolveRoot returns the explicit directory when explicit is true; otherwise
// it walks up from dir to find the nearest enclosing managing workspace root
// (via agent-repos.yaml/.agent-repos.yaml with child repos/discover or .gitmodules),
// matching pnpm workspace resolution. Falls back to the nearest Git worktree root.
func ResolveRoot(dir string, explicit bool) (string, error) {
	return ResolveRootWithOptions(dir, explicit, false)
}

// ResolveRootWithOptions resolves the workspace root from dir.
// When explicit is true, abs(dir) is returned as-is.
// When top is false (default), the nearest enclosing managing workspace root is selected
// (stopping at the current repo if it manages children itself).
// When top is true, the outermost managing workspace root owning dir is selected.
func ResolveRootWithOptions(dir string, explicit, top bool) (string, error) {
	return ResolveBoundedRoot(dir, explicit, top, false)
}

// ResolveRootWithContext is the context-aware variant of ResolveRootWithOptions.
func ResolveRootWithContext(ctx context.Context, dir string, explicit, top bool) (string, error) {
	return resolveBoundedRootContext(ctx, dir, explicit, top, false)
}

func resolveUnboundedRootContext(ctx context.Context, dir string, explicit, top bool) (string, error) {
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
	if top {
		// Walk from outermost to innermost candidate root and pick the outermost one
		// whose manifest or .gitmodules owns a prefix of the current path.
		for i := len(gitRoots) - 1; i >= 1; i-- {
			cand := gitRoots[i]
			rel, err := filepath.Rel(cand, abs)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				continue
			}
			if workspaceOwnsPathContext(ctx, cand, filepath.ToSlash(rel)) {
				return cand, nil
			}
		}
		return gitRoots[0], nil
	}
	// Default (pnpm-style): if the innermost Git root itself manages children
	// (repos, discover, or .gitmodules), stay inside this workspace boundary.
	if isManagingWorkspaceContext(ctx, gitRoots[0]) {
		return gitRoots[0], nil
	}
	// Otherwise walk from nearest enclosing parent upward to find the nearest managing workspace.
	for i := 1; i < len(gitRoots); i++ {
		cand := gitRoots[i]
		rel, err := filepath.Rel(cand, abs)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		if workspaceOwnsPathContext(ctx, cand, filepath.ToSlash(rel)) {
			return cand, nil
		}
	}
	return gitRoots[0], nil
}

// isManagingWorkspaceContext reports whether root declares child repositories (via manifest
// repos/discover or .gitmodules). Leaf repositories carrying only metadata (desc/tags)
// in .agent-repos.yaml return false so commands inside them still resolve to their parent.
func isManagingWorkspaceContext(ctx context.Context, root string) bool {
	if gitx.Exists(filepath.Join(root, ".gitmodules")) {
		if subs, err := manifest.SubmodulesContext(ctx, root); err == nil && len(subs) > 0 {
			return true
		}
	}
	if manifest.ResolvePath(root) == "" {
		return false
	}
	m, err := manifest.Load(root)
	if err != nil {
		return false
	}
	return len(m.Repos) > 0 || len(m.Discover) > 0
}

func workspaceOwnsPathContext(ctx context.Context, root, relSlash string) bool {
	if manifest.ResolvePath(root) == "" && !gitx.Exists(filepath.Join(root, ".gitmodules")) {
		return false
	}
	m, err := manifest.Load(root)
	if err != nil {
		return false
	}
	children, err := m.ChildrenContext(ctx, root)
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
	return DiscoverWithConfig(context.Background(), root, DiscoverConfig{
		Init:        init,
		Concurrency: gitx.DefaultLocalConcurrency(),
	})
}

// DiscoverWithConcurrency scans the workspace rooted at root with the specified concurrency limit.
func DiscoverWithConcurrency(ctx context.Context, root string, init bool, limit int) (*Workspace, error) {
	return DiscoverWithConfig(ctx, root, DiscoverConfig{
		Init:        init,
		Concurrency: limit,
	})
}

// DiscoverWithOptions scans (and optionally initializes) the workspace rooted at root.
func DiscoverWithOptions(ctx context.Context, root string, init bool, opts InitOptions, limit int) (*Workspace, error) {
	return DiscoverWithConfig(ctx, root, DiscoverConfig{
		Init:        init,
		InitOpts:    opts,
		Concurrency: limit,
	})
}

// DiscoverManifestOnly scans manifests, .gitmodules, discover globs, and local links without
// invoking per-repository Git status checks. Call InspectPaths afterwards for targeted repos.
func DiscoverManifestOnly(ctx context.Context, root string, limit int) (*Workspace, error) {
	return DiscoverWithConfig(ctx, root, DiscoverConfig{
		SkipInspect: true,
		Concurrency: limit,
	})
}

// DiscoverWithConfig scans the workspace rooted at root according to cfg.
//
//nolint:contextcheck // defensive fallback to context.Background when caller passes a nil context
func DiscoverWithConfig(ctx context.Context, root string, cfg DiscoverConfig) (*Workspace, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	v, err := view.Open(root)
	if err != nil {
		return nil, err
	}
	if v != nil {
		return discoverView(ctx, v, cfg)
	}
	w := &Workspace{Groups: map[string][]string{}}
	if !cfg.Init {
		if err := w.discoverTwoPhase(ctx, root, cfg); err != nil {
			return w, err
		}
		return w, nil
	}
	if err := ctx.Err(); err != nil {
		return w, err
	}
	rootManifest, _ := manifest.Load(root)
	if err := w.visit(ctx, Repository{Path: ".", Kind: "root", Dir: root}, cfg.Init, cfg.InitOpts, cfg.SkipInspect, 0, false); err != nil {
		return w, err
	}
	if err := w.attachLocalLinksPhase1(ctx, root, cfg.Concurrency, cfg.Timeout); err != nil {
		return w, err
	}
	if err := w.applyExplicitScanPolicies(ctx, root, rootManifest); err != nil {
		return w, err
	}
	if err := w.applyExplicitSyncPolicies(ctx, root, rootManifest); err != nil {
		return w, err
	}
	if !cfg.SkipInspect {
		if err := w.InspectPathsWithOptions(ctx, root, nil, InspectOptions{
			Concurrency:     cfg.Concurrency,
			Timeout:         cfg.Timeout,
			IncludeDeferred: cfg.IncludeDeferred,
			WakePaths:       cfg.WakePaths,
			Observer:        cfg.Observer,
		}); err != nil {
			return w, err
		}
	}
	if len(w.Repos) > 0 && w.Repos[0].Path == "." {
		w.RootDesc = w.Repos[0].Desc
	}
	return w, nil
}

// InspectPaths runs Git status inspection concurrently for uninspected, non-missing repositories
// whose paths appear in targetPaths (or all uninspected repositories when targetPaths is nil).
// This enables deferred inspection so scoped commands avoid running Git in unselected repos.
func (w *Workspace) InspectPaths(ctx context.Context, root string, targetPaths map[string]bool, limit int) error {
	return w.InspectPathsWithOptions(ctx, root, targetPaths, InspectOptions{Concurrency: limit})
}

type scanEntry struct {
	skippedPath string
	node        *scanNode
}

type scanNode struct {
	repo         Repository
	pin          string
	isSubmod     bool
	depth        int
	groups       map[string][]string
	scanExplicit []string
	syncExplicit []string
	entries      []scanEntry
}

func (w *Workspace) visit(ctx context.Context, r Repository, init bool, opts InitOptions, skipInspect bool, depth int, inheritedRecursive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > 16 || len(w.Repos) >= 1024 {
		return errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
	}
	if !skipInspect {
		if err := r.InspectContext(ctx); err != nil {
			return err
		}
	}
	m, children, err := w.loadVisitNode(ctx, &r, skipInspect)
	if err != nil {
		return err
	}
	index := len(w.Repos)
	w.Repos = append(w.Repos, r)

	childInheritedRecursive, skippedInfo := w.evaluateNodeRecursion(r, children, init, opts, depth, inheritedRecursive)

	if err := w.visitChildren(ctx, r, children, init, opts, skipInspect, depth, childInheritedRecursive); err != nil {
		return err
	}
	if init && !skipInspect {
		// Initializing children can change this repository's ignore file.
		current := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, Remote: r.Remote, Desc: r.Desc, Tags: r.Tags, Lazy: r.Lazy, Target: r.Target, URL: r.URL, parent: r.parent, rel: r.rel, parentDir: r.parentDir}
		if err := current.InspectContext(ctx); err != nil {
			return err
		}
		applyManifestMetadata(&current, m)
		current.SkippedNested = skippedInfo
		w.Repos[index] = current
	} else if skippedInfo != nil {
		w.Repos[index].SkippedNested = skippedInfo
	}
	return nil
}

func (w *Workspace) loadVisitNode(ctx context.Context, r *Repository, skipInspect bool) (manifest.Manifest, []manifest.Child, error) {
	m, err := manifest.Load(r.Dir)
	if err != nil {
		return manifest.Manifest{}, nil, err
	}
	applyManifestMetadata(r, m)
	if !skipInspect && r.Remote == "" {
		r.Remote = m.MatchRemoteAlias(r.EffectiveURL())
		if r.Remote == "" && len(w.Repos) > 0 {
			if rootM, rerr := manifest.Load(w.Repos[0].Dir); rerr == nil {
				r.Remote = rootM.MatchRemoteAlias(r.EffectiveURL())
			}
		}
	}
	if r.Path != "." {
		if len(m.ScanExplicit) > 0 {
			w.nestedScanExplicit = append(w.nestedScanExplicit, scopedPolicyRule{parentPath: r.Path, patterns: m.ScanExplicit})
		}
		if len(m.SyncExplicit) > 0 {
			w.nestedSyncExplicit = append(w.nestedSyncExplicit, scopedPolicyRule{parentPath: r.Path, patterns: m.SyncExplicit})
		}
	}
	children, err := m.ChildrenContext(ctx, r.Dir)
	if err != nil {
		return manifest.Manifest{}, nil, fmt.Errorf("%s: %w", r.Path, err)
	}
	groups, err := collectNodeGroups(r.Path, m.Groups)
	if err != nil {
		return manifest.Manifest{}, nil, err
	}
	for k, v := range groups {
		w.Groups[k] = append(w.Groups[k], v...)
	}
	return m, children, nil
}

func (w *Workspace) visitChildren(ctx context.Context, r Repository, children []manifest.Child, init bool, opts InitOptions, skipInspect bool, depth int, inheritedRecursive bool) error {
	var pins map[string]indexPinEntry
	var err error
	if !skipInspect && len(children) > 0 {
		pins, err = indexPinsContext(ctx, r.Dir, children)
		if err != nil {
			return err
		}
	}
	for _, c := range children {
		if err := w.visitChild(ctx, r, c, pins, init, opts, skipInspect, depth, inheritedRecursive); err != nil {
			return err
		}
	}
	return nil
}

func (w *Workspace) visitChild(ctx context.Context, r Repository, c manifest.Child, pins map[string]indexPinEntry, init bool, opts InitOptions, skipInspect bool, depth int, inheritedRecursive bool) error {
	sub := buildChildRepository(r, c)
	if c.Skip {
		w.Skipped = append(w.Skipped, sub.Path)
		return nil
	}
	if len(w.Repos) >= 1024 {
		return errors.New("workspace exceeds 1024 repositories")
	}
	if !init && !skipInspect && isParentConflictedChild(r.ConflictFiles, c.Path) {
		return nil
	}
	pin := pins[c.Path].pin
	if c.Module != "" {
		sub.Kind = kindSubmodule
		sub.parent, sub.rel, sub.parentDir = r.Path, c.Path, r.Dir
		sub.pin = pin
		if c.Branch == "." && !skipInspect && r.Branch != branchDetached {
			sub.Target = r.Branch
		}
	}
	if init && !c.Discovered && opts.shouldInitChild(sub.Path, c.Lazy, depth, inheritedRecursive) {
		needsClone := !gitx.Exists(filepath.Join(sub.Dir, ".git"))
		started := time.Now()
		if needsClone {
			EmitBatchEvent(opts.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseInit, RepoPath: sub.Path, Operation: PhaseInit})
		}
		if err := InitializeContext(ctx, r.Dir, c); err != nil {
			if needsClone {
				EmitBatchEvent(opts.Observer, BatchEvent{
					Kind: BatchEventItemDone, Phase: PhaseInit, RepoPath: sub.Path,
					Operation: PhaseInit, Status: resultStatusFailed, Detail: err.Error(),
					Duration: time.Since(started), Highlight: true,
				})
			}
			return fmt.Errorf("%s: %w", sub.Path, err)
		}
		if needsClone {
			EmitBatchEvent(opts.Observer, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseInit, RepoPath: sub.Path,
				Operation: PhaseInit, Status: resultStatusSucceeded, Detail: "cloned",
				Duration: time.Since(started), Highlight: true,
			})
		}
	}
	if !gitx.Exists(filepath.Join(sub.Dir, ".git")) {
		sub.Missing = true
		w.Repos = append(w.Repos, sub)
		return nil
	}
	at := len(w.Repos)
	if err := w.visit(ctx, sub, init, opts, skipInspect, depth+1, inheritedRecursive); err != nil {
		return err
	}
	if c.Module != "" && !skipInspect {
		w.Repos[at].PointerChanged = pin != w.Repos[at].Head
	}
	return nil
}

func indexPinContext(ctx context.Context, parent string, c manifest.Child) (string, error) {
	entry, err := gitx.GitReadContext(ctx, parent, "ls-files", "--stage", "-z", "--", c.Path)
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
	return InitializeContext(context.Background(), parent, c)
}

// InitializeContext is the context-aware variant of Initialize.
func InitializeContext(ctx context.Context, parent string, c manifest.Child) error {
	dir := filepath.Join(parent, c.Path)
	if !gitx.Exists(filepath.Join(dir, ".git")) {
		if contents, err := os.ReadDir(dir); !errors.Is(err, os.ErrNotExist) && (err != nil || len(contents) != 0) {
			return errors.New("refusing to overwrite existing directory")
		}
		if c.Module != "" {
			_, err := gitx.GitContext(ctx, parent, "submodule", "update", "--init", "--checkout", "--", c.Path)
			return err
		}
		if !strings.HasPrefix(c.URL, "https://") && !strings.HasPrefix(c.URL, "ssh://") && !strings.HasPrefix(c.URL, "git@") && !filepath.IsAbs(c.URL) {
			return errors.New("use HTTPS, SSH or an absolute local repository path")
		}
		args := []string{"clone", "--no-recurse-submodules"}
		if c.Branch != "" {
			args = append(args, "--branch", c.Branch)
		}
		if _, err := gitx.GitContext(ctx, parent, append(args, "--", c.URL, c.Path)...); err != nil {
			return err
		}
	}
	if c.Module != "" {
		return nil
	}
	// Only ignore a checkout after verifying its root and identity.
	if err := gitx.CheckOriginContext(ctx, dir, c.URL); err != nil {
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
	for line := range strings.SplitSeq(string(data), "\n") {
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
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSuffix(line, "\r") == rule {
			return nil
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		rule = "\n" + rule
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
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
