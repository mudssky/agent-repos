package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/links"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	// InspectStatusTimedOut marks a repository whose per-repo Git inspection exceeded the scan timeout.
	InspectStatusTimedOut = "timed_out"
	// InspectStatusError marks a repository whose per-repo Git inspection failed without completing.
	InspectStatusError = "error"

	lsFilesBatchSize = 200
)

// ScanEventKind identifies the phase of a workspace scan progress notification.
type ScanEventKind string

const (
	// ScanEventDiscovering is emitted when topology discovery starts.
	ScanEventDiscovering ScanEventKind = "discovering"
	// ScanEventDiscovered is emitted once the total number of repositories to inspect is known.
	ScanEventDiscovered ScanEventKind = "discovered"
	// ScanEventRepoStart is emitted when a worker starts inspecting a repository.
	ScanEventRepoStart ScanEventKind = "repo_start"
	// ScanEventRepoStep is emitted when a repository moves to a new Git inspection step.
	ScanEventRepoStep ScanEventKind = "repo_step"
	// ScanEventRepoDone is emitted when a repository finishes inspection (ok, timed out, or error).
	ScanEventRepoDone ScanEventKind = "repo_done"
)

// ScanEvent carries asynchronous scan progress updates to CLI progress bars or the TUI.
type ScanEvent struct {
	Kind      ScanEventKind
	RepoPath  string
	Step      string
	Total     int
	Completed int
	TimedOut  int
	Failed    int
	Elapsed   time.Duration
	Err       error
}

// ScanObserver receives scan progress notifications from concurrent workers.
// Implementations must be safe for concurrent invocation.
type ScanObserver func(ScanEvent)

// InspectOptions configures deferred or standalone repository Git inspection.
type InspectOptions struct {
	Concurrency     int
	Timeout         time.Duration
	IncludeDeferred bool
	// AllowDefer enables scan: explicit deferral even when targetPaths is non-nil
	// (e.g. static pre-filtering from exclude-only selectors or --tag/--kind filters).
	AllowDefer bool
	WakePaths  map[string]bool
	CacheTTL   time.Duration
	Fresh      bool
	Observer   ScanObserver
}

// HasInspectProblem reports whether r failed to complete Git inspection (e.g. timed out)
// and therefore must never be treated as clean or safe for write operations.
func (r Repository) HasInspectProblem() bool {
	return r.InspectStatus == InspectStatusTimedOut || r.InspectStatus == InspectStatusError
}

// IsTimedOut reports whether r's Git inspection exceeded the per-repository timeout.
func (r Repository) IsTimedOut() bool {
	return r.InspectStatus == InspectStatusTimedOut
}

// IncompleteRepos returns the subset of repos whose Git inspection did not finish cleanly.
func IncompleteRepos(repos []Repository) []Repository {
	var out []Repository
	for _, r := range repos {
		if r.HasInspectProblem() {
			out = append(out, r)
		}
	}
	return out
}

// IncompleteRepos returns all repositories in w whose Git inspection timed out or failed.
func (w *Workspace) IncompleteRepos() []Repository {
	if w == nil {
		return nil
	}
	return IncompleteRepos(w.Repos)
}

// CheckReadOnlyScanHealth returns an error if any repository has an incomplete or timed-out
// scan state, while allowing intentionally deferred explicit-scan repositories.
func CheckReadOnlyScanHealth(repos []Repository) error {
	incomplete := IncompleteRepos(repos)
	if len(incomplete) == 0 {
		return nil
	}
	first := incomplete[0]
	detail := first.InspectError
	if detail == "" {
		detail = "scan " + first.InspectStatus
	}
	if len(incomplete) == 1 {
		return fmt.Errorf("%s: incomplete scan (%s); refusing to proceed without verified Git state", first.Path, detail)
	}
	return fmt.Errorf("%d repositories have incomplete scan results (first: %s: %s); refusing to proceed without verified Git state",
		len(incomplete), first.Path, detail)
}

// CheckOperationalScanHealth returns an error if any selected repository has an incomplete,
// timed-out, deferred, or cached scan state, blocking write, execution, and planning operations until resolved.
func CheckOperationalScanHealth(repos []Repository) error {
	if err := CheckOperationalDeferredHealth(repos); err != nil {
		return err
	}
	if err := CheckOperationalCachedHealth(repos); err != nil {
		return err
	}
	return CheckReadOnlyScanHealth(repos)
}

func emitScanEvent(obs ScanObserver, ev ScanEvent) {
	if obs != nil {
		obs(ev)
	}
}

type indexPinEntry struct {
	pin        string
	conflicted bool
}

// indexPinsContext checks parent's Git index for all non-skipped children in batched
// `git ls-files --stage -z` calls instead of one Git invocation per child.
func indexPinsContext(ctx context.Context, parent string, children []manifest.Child) (map[string]indexPinEntry, error) {
	paths, byPath := collectNonSkippedPaths(children)
	if len(paths) == 0 {
		return map[string]indexPinEntry{}, nil
	}
	rawRecords, err := queryIndexStageRecords(ctx, parent, paths, byPath)
	if err != nil {
		return nil, err
	}
	return buildIndexPinEntries(children, rawRecords)
}

func collectNonSkippedPaths(children []manifest.Child) ([]string, map[string]manifest.Child) {
	var paths []string
	byPath := make(map[string]manifest.Child, len(children))
	for _, c := range children {
		if c.Skip {
			continue
		}
		paths = append(paths, c.Path)
		byPath[c.Path] = c
	}
	return paths, byPath
}

func queryIndexStageRecords(ctx context.Context, parent string, paths []string, byPath map[string]manifest.Child) (map[string][]string, error) {
	rawRecords := make(map[string][]string, len(paths))
	for start := 0; start < len(paths); start += lsFilesBatchSize {
		end := min(start+lsFilesBatchSize, len(paths))
		batch := paths[start:end]
		args := append([]string{"ls-files", "--stage", "-z", "--"}, batch...)
		data, err := gitx.GitReadContext(ctx, parent, args...)
		if err != nil {
			return nil, err
		}
		appendStageRecords(rawRecords, data, batch, byPath)
	}
	return rawRecords, nil
}

func appendStageRecords(rawRecords map[string][]string, data string, batch []string, byPath map[string]manifest.Child) {
	if data == "" {
		return
	}
	for rec := range strings.SplitSeq(strings.TrimSuffix(data, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		_, rel, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		key := matchStageRecordKey(rel, batch, byPath)
		rawRecords[key] = append(rawRecords[key], rec)
	}
}

func matchStageRecordKey(rel string, batch []string, byPath map[string]manifest.Child) string {
	if _, direct := byPath[rel]; direct {
		return rel
	}
	for _, p := range batch {
		if strings.HasPrefix(rel, p+"/") {
			return p
		}
	}
	return rel
}

func buildIndexPinEntries(children []manifest.Child, rawRecords map[string][]string) (map[string]indexPinEntry, error) {
	out := make(map[string]indexPinEntry, len(children))
	for _, c := range children {
		if c.Skip {
			continue
		}
		recs := rawRecords[c.Path]
		if c.Module == "" {
			if len(recs) > 0 {
				return nil, fmt.Errorf("%s: path already tracked by parent", c.Path)
			}
			continue
		}
		entry, err := parseSubmodulePinRecords(c.Path, recs)
		if err != nil {
			return nil, err
		}
		out[c.Path] = entry
	}
	return out, nil
}

func parseSubmodulePinRecords(rel string, recs []string) (indexPinEntry, error) {
	if len(recs) == 0 {
		return indexPinEntry{}, fmt.Errorf("%s: missing or conflicted gitlink", rel)
	}
	if hasConflictedStage(recs) {
		return indexPinEntry{conflicted: true}, nil
	}
	rec := recs[0]
	if len(recs) != 1 || !strings.HasPrefix(rec, "160000 ") || !strings.HasSuffix(rec, " 0\t"+rel) {
		return indexPinEntry{}, fmt.Errorf("%s: missing or conflicted gitlink", rel)
	}
	fields := strings.Fields(rec)
	if len(fields) < 2 {
		return indexPinEntry{}, fmt.Errorf("%s: missing or conflicted gitlink", rel)
	}
	return indexPinEntry{pin: fields[1]}, nil
}

func hasConflictedStage(recs []string) bool {
	for _, rec := range recs {
		meta, _, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) >= 3 && fields[2] != "0" {
			return true
		}
	}
	return false
}

// discoverTwoPhase separates fast manifest/topology discovery (Phase 1) from bounded flat
// parallel Git status inspection (Phase 2), eliminating per-level barriers and enabling
// immediate total-count progress feedback.
func (w *Workspace) discoverTwoPhase(ctx context.Context, root string, cfg DiscoverConfig) error {
	limit := cfg.Concurrency
	if limit <= 0 {
		limit = gitx.DefaultLocalConcurrency()
	}
	emitScanEvent(cfg.Observer, ScanEvent{Kind: ScanEventDiscovering, Step: "discover"})

	rootManifest, _ := manifest.Load(root)
	if err := w.discoverTopology(ctx, root, rootManifest, cfg.SkipInspect, limit); err != nil {
		return err
	}
	if err := w.attachLocalLinksPhase1(ctx, root, limit, cfg.Timeout); err != nil {
		return err
	}
	if err := w.applyExplicitScanPolicies(ctx, root, rootManifest); err != nil {
		return err
	}
	if err := w.applyExplicitSyncPolicies(ctx, root, rootManifest); err != nil {
		return err
	}
	if len(w.Repos) > 0 && w.Repos[0].Path == "." {
		w.RootDesc = w.Repos[0].Desc
	}
	if cfg.SkipInspect {
		return nil
	}
	return w.InspectPathsWithOptions(ctx, root, nil, InspectOptions{
		Concurrency:     limit,
		Timeout:         cfg.Timeout,
		IncludeDeferred: cfg.IncludeDeferred,
		WakePaths:       cfg.WakePaths,
		CacheTTL:        cfg.CacheTTL,
		Fresh:           cfg.Fresh,
		Observer:        cfg.Observer,
	})
}

func (w *Workspace) discoverTopology(ctx context.Context, root string, rootManifest manifest.Manifest, skipInspect bool, limit int) error {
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
		_, errs := gitx.RunBounded(ctx, len(frontier), limit, func(workerCtx context.Context, idx int) (struct{}, error) {
			return struct{}{}, expandTopologyNode(workerCtx, frontier[idx], skipInspect)
		})
		if err := firstError(errs); err != nil {
			return err
		}
		next, nextTotal, err := advanceFrontier(frontier, total)
		if err != nil {
			return err
		}
		frontier, total = next, nextTotal
	}
	w.flattenScanTree(rootNode, rootManifest)
	return nil
}

func firstError(errs []error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func advanceFrontier(frontier []*scanNode, total int) ([]*scanNode, int, error) {
	var next []*scanNode
	for _, node := range frontier {
		for _, entry := range node.entries {
			if entry.node == nil {
				continue
			}
			total++
			if total > 1024 {
				return nil, total, errors.New("workspace exceeds 1024 repositories")
			}
			if !entry.node.repo.Missing {
				next = append(next, entry.node)
			}
		}
	}
	return next, total, nil
}

func (w *Workspace) flattenScanTree(node *scanNode, rootManifest manifest.Manifest) {
	for k, v := range node.groups {
		w.Groups[k] = append(w.Groups[k], v...)
	}
	if node.repo.Path != "." {
		if len(node.scanExplicit) > 0 {
			w.nestedScanExplicit = append(w.nestedScanExplicit, scopedPolicyRule{parentPath: node.repo.Path, patterns: node.scanExplicit})
		}
		if len(node.syncExplicit) > 0 {
			w.nestedSyncExplicit = append(w.nestedSyncExplicit, scopedPolicyRule{parentPath: node.repo.Path, patterns: node.syncExplicit})
		}
	}
	if node.repo.Remote == "" && node.repo.URL != "" {
		node.repo.Remote = rootManifest.MatchRemoteAlias(node.repo.URL)
	}
	w.Repos = append(w.Repos, node.repo)
	for _, entry := range node.entries {
		if entry.skippedPath != "" {
			w.Skipped = append(w.Skipped, entry.skippedPath)
			continue
		}
		if entry.node != nil {
			w.flattenScanTree(entry.node, rootManifest)
		}
	}
}

func expandTopologyNode(ctx context.Context, node *scanNode, skipInspect bool) error {
	if node.depth > 16 {
		return errors.New("workspace exceeds recursion limit (16 levels, 1024 repositories)")
	}
	m, err := manifest.Load(node.repo.Dir)
	if err != nil {
		return err
	}
	applyManifestMetadata(&node.repo, m)
	children, err := m.ChildrenContext(ctx, node.repo.Dir)
	if err != nil {
		return fmt.Errorf("%s: %w", node.repo.Path, err)
	}
	groups, err := collectNodeGroups(node.repo.Path, m.Groups)
	if err != nil {
		return err
	}
	node.groups = groups
	if node.repo.Path != "." {
		node.scanExplicit = m.ScanExplicit
		node.syncExplicit = m.SyncExplicit
	}

	var pins map[string]indexPinEntry
	if !skipInspect && len(children) > 0 {
		pins, err = indexPinsContext(ctx, node.repo.Dir, children)
		if err != nil {
			return err
		}
	}

	for _, c := range children {
		sub := buildChildRepository(node.repo, c)
		if c.Skip {
			node.entries = append(node.entries, scanEntry{skippedPath: sub.Path})
			continue
		}
		pinEntry := pins[c.Path]
		if !skipInspect && pinEntry.conflicted {
			continue
		}
		if c.Module != "" {
			sub.Kind = kindSubmodule
			sub.parent, sub.rel, sub.parentDir = node.repo.Path, c.Path, node.repo.Dir
			sub.pin = pinEntry.pin
		}
		if !gitx.Exists(filepath.Join(sub.Dir, ".git")) {
			sub.Missing = true
			node.entries = append(node.entries, scanEntry{node: &scanNode{repo: sub, depth: node.depth + 1}})
			continue
		}
		node.entries = append(node.entries, scanEntry{node: &scanNode{
			repo:     sub,
			pin:      pinEntry.pin,
			isSubmod: c.Module != "",
			depth:    node.depth + 1,
		}})
	}
	return nil
}

func collectNodeGroups(repoPath string, raw map[string][]string) (map[string][]string, error) {
	groups := map[string][]string{}
	for name, patterns := range raw {
		group := path.Join(repoPath, name)
		if name == "" || path.Base(name) != name || name == ".." || name == "." {
			return nil, fmt.Errorf("invalid group name %q", name)
		}
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || !filepath.IsLocal(pattern) || path.Clean(pattern) != pattern {
				return nil, fmt.Errorf("invalid group pattern %q", pattern)
			}
			groups[group] = append(groups[group], path.Join(repoPath, pattern))
		}
	}
	return groups, nil
}

func buildChildRepository(parent Repository, c manifest.Child) Repository {
	kind := "clone"
	if c.Discovered {
		kind = "discovered"
	}
	scanPolicy := ""
	if !c.ScanDefault && (c.ScanExplicit || parent.IsScanExplicit()) {
		scanPolicy = manifest.ScanPolicyExplicit
	}
	syncPolicy := ""
	if !c.SyncDefault && (c.SyncExplicit || parent.IsSyncExplicit()) {
		syncPolicy = manifest.SyncPolicyExplicit
	}
	return Repository{
		Path:        path.Join(parent.Path, c.Path),
		Dir:         filepath.Join(parent.Dir, c.Path),
		Kind:        kind,
		Remote:      c.Remote,
		Desc:        c.Desc,
		Tags:        manifest.MergeTags(c.Tags),
		Lazy:        c.Lazy,
		ScanPolicy:  scanPolicy,
		SyncPolicy:  syncPolicy,
		scanDefault: c.ScanDefault,
		syncDefault: c.SyncDefault,
		Target:      c.Branch,
		URL:         c.URL,
	}
}

func (w *Workspace) attachLocalLinksPhase1(ctx context.Context, root string, limit int, timeout time.Duration) error {
	activeBindings, err := links.LoadActiveBindingsContext(ctx, root, limit, timeout)
	if err != nil {
		return err
	}
	legacyLinks, err := config.LoadLocalLinksContext(ctx, root)
	if err != nil {
		return err
	}
	if len(activeBindings) == 0 && len(legacyLinks) == 0 {
		return nil
	}
	existing := map[string]bool{}
	seenReals := map[string]string{}
	for _, r := range w.Repos {
		existing[r.Path] = true
		if r.Dir != "" && !r.Missing {
			if realDir, rerr := filepath.EvalSymlinks(r.Dir); rerr == nil {
				seenReals[filepath.Clean(realDir)] = r.Path
			}
		}
	}

	if err := w.appendActiveLinkEntries(activeBindings, existing, seenReals, timeout); err != nil {
		return err
	}
	return w.appendLegacyLinkEntries(legacyLinks, existing, seenReals)
}

func (w *Workspace) appendActiveLinkEntries(
	bindings []links.ActiveBinding,
	existing map[string]bool,
	seenReals map[string]string,
	timeout time.Duration,
) error {
	for _, b := range bindings {
		if existing[b.Key] {
			return fmt.Errorf("link %q conflicts with workspace repository path", b.Key)
		}
		if len(w.Repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		canonReal := filepath.Clean(b.RealPath)
		if canonReal != "" {
			if _, dup := seenReals[canonReal]; dup {
				continue
			}
		}
		r := Repository{
			Path:              b.Key,
			Dir:               b.Dir,
			Kind:              kindLinked,
			Remote:            b.Remote,
			Desc:              b.Desc,
			Tags:              manifest.MergeTags(b.Tags),
			Target:            b.Branch,
			LinkKind:          b.Kind,
			LinkPolicy:        b.Policy,
			LinkStatus:        b.LinkStatus,
			LinkError:         b.LinkError,
			LinkMounted:       b.Mounted,
			preverifiedGitDir: b.GitDir,
		}
		switch {
		case b.TimedOut:
			r.InspectStatus = InspectStatusTimedOut
			r.InspectStep = "identity"
			r.InspectError = formatScanTimeoutError("identity", timeout)
			r.InspectDurationMs = timeout.Milliseconds()
		case b.Kind == manifest.LinkKindDir:
			info, statErr := os.Stat(b.Dir)
			if b.Dir == "" || statErr != nil || !info.IsDir() {
				r.Missing = true
			}
		default:
			hasGit := b.Dir != "" && gitx.Exists(filepath.Join(b.Dir, ".git"))
			if !hasGit {
				r.Missing = true
			} else if b.LinkStatus != links.StatusDrifted {
				if m, merr := manifest.Load(b.Dir); merr == nil {
					applyManifestMetadata(&r, m)
				}
			}
		}
		w.Repos = append(w.Repos, r)
		existing[b.Key] = true
		if canonReal != "" {
			seenReals[canonReal] = b.Key
		}
	}
	return nil
}

func (w *Workspace) appendLegacyLinkEntries(
	legacyLinks []config.LocalLink,
	existing map[string]bool,
	seenReals map[string]string,
) error {
	for _, lk := range legacyLinks {
		if existing[lk.Key] {
			return fmt.Errorf("%s: link %q conflicts with workspace repository path", config.LocalName, lk.Key)
		}
		if len(w.Repos) >= 1024 {
			return errors.New("workspace exceeds 1024 repositories")
		}
		r := Repository{
			Path:       lk.Key,
			Dir:        lk.Dir,
			Kind:       kindLinked,
			Remote:     lk.Remote,
			Desc:       lk.Desc,
			Tags:       manifest.MergeTags(lk.Tags),
			Target:     lk.Branch,
			legacyLink: true,
		}
		if !gitx.Exists(filepath.Join(lk.Dir, ".git")) {
			r.Missing = true
			w.Repos = append(w.Repos, r)
			existing[lk.Key] = true
			continue
		}
		if realDir, rerr := filepath.EvalSymlinks(lk.Dir); rerr == nil {
			canon := filepath.Clean(realDir)
			if _, dup := seenReals[canon]; dup {
				continue
			}
			seenReals[canon] = lk.Key
		}
		if m, err := manifest.Load(lk.Dir); err == nil {
			applyManifestMetadata(&r, m)
		}
		w.Repos = append(w.Repos, r)
		existing[lk.Key] = true
	}
	return nil
}

func formatScanTimeoutError(step string, timeout time.Duration) string {
	if step == "" {
		return fmt.Sprintf("scan timed out after %s", timeout)
	}
	return fmt.Sprintf("scan timed out at %s after %s", step, timeout)
}

// InspectPathsWithOptions runs bounded parallel Git status inspection for uninspected,
// non-missing repositories in targetPaths (or all uninspected repositories when targetPaths is nil),
// enforcing per-repository timeouts and emitting asynchronous progress events.
func (w *Workspace) InspectPathsWithOptions(ctx context.Context, root string, targetPaths map[string]bool, opts InspectOptions) error {
	limit := opts.Concurrency
	if limit <= 0 {
		limit = gitx.DefaultLocalConcurrency()
	}
	if w.viewParent != nil && !w.viewParent.inspected && (targetPaths == nil || targetPaths["."]) {
		single := Workspace{Repos: []Repository{*w.viewParent}}
		if err := single.InspectPathsWithOptions(ctx, root, targetPaths, opts); err != nil {
			return err
		}
		*w.viewParent = single.Repos[0]
	}

	allCandidates := w.selectInspectIndices(root, targetPaths, opts)
	rootManifest, _ := manifest.Load(root)
	indices, cacheFile := w.applyScanCache(root, allCandidates, opts, rootManifest)
	total := len(indices)
	emitScanEvent(opts.Observer, ScanEvent{Kind: ScanEventDiscovered, Total: total})
	if total == 0 {
		return w.finalizeInspectedMetadata(ctx, allCandidates, opts.Timeout)
	}

	dispatch := orderInspectIndicesByIndexSize(w.Repos, indices)

	var completed, timedOut, failed atomic.Int64

	_, errs := gitx.RunBounded(ctx, total, limit, func(workerCtx context.Context, idx int) (struct{}, error) {
		r := &w.Repos[dispatch[idx]]
		return struct{}{}, inspectSingleRepo(workerCtx, r, rootManifest, opts, total, &completed, &timedOut, &failed)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	if err := w.finalizeInspectedMetadata(ctx, allCandidates, opts.Timeout); err != nil {
		return err
	}
	w.updateScanPolicyBaselines(root, indices)
	w.persistScanCache(root, cacheFile, indices)
	return nil
}

func (w *Workspace) selectInspectIndices(root string, targetPaths map[string]bool, opts InspectOptions) []int {
	var policyState *scanPolicyStateFile
	policyDirty := false
	now := time.Now().UTC()
	allowDefer := (targetPaths == nil || opts.AllowDefer) && !opts.IncludeDeferred

	var indices []int
	for i := range w.Repos {
		r := &w.Repos[i]
		if r.Missing || r.inspected || r.IsDirLink() || r.HasInspectProblem() || r.LinkStatus == links.StatusDrifted {
			continue
		}
		if targetPaths != nil && !targetPaths[r.Path] {
			continue
		}
		if allowDefer && r.IsScanExplicit() && !opts.WakePaths[r.Path] {
			if policyState == nil {
				policyState = loadScanPolicyState(root)
			}
			deferNow, mutated := shouldDeferExplicitRepo(*r, policyState, now)
			if mutated {
				policyDirty = true
			}
			if deferNow {
				r.ScanDeferred = true
				continue
			}
		}
		r.ScanDeferred = false
		indices = append(indices, i)
	}
	if policyDirty && policyState != nil {
		saveScanPolicyState(root, policyState)
	}
	return indices
}

// orderInspectIndicesByIndexSize applies Longest Processing Time First (LPT) scheduling by
// sorting dispatch indices in descending order of each repository's .git/index byte size.
// Ties preserve the original workspace order, and w.Repos itself is never reordered.
func orderInspectIndicesByIndexSize(repos []Repository, indices []int) []int {
	if len(indices) <= 1 {
		return indices
	}
	type weightedIndex struct {
		idx  int
		size int64
	}
	weighted := make([]weightedIndex, len(indices))
	for i, repoIdx := range indices {
		weighted[i] = weightedIndex{
			idx:  repoIdx,
			size: gitx.IndexFileSize(repos[repoIdx].Dir),
		}
	}
	slices.SortStableFunc(weighted, func(a, b weightedIndex) int {
		return cmp.Compare(b.size, a.size)
	})
	ordered := make([]int, len(indices))
	for i, w := range weighted {
		ordered[i] = w.idx
	}
	return ordered
}

func inspectSingleRepo(
	workerCtx context.Context,
	r *Repository,
	rootManifest manifest.Manifest,
	opts InspectOptions,
	total int,
	completed, timedOut, failed *atomic.Int64,
) error {
	started := time.Now()
	emitScanEvent(opts.Observer, ScanEvent{
		Kind: ScanEventRepoStart, RepoPath: r.Path, Step: "identity",
		Total: total, Completed: int(completed.Load()), TimedOut: int(timedOut.Load()), Failed: int(failed.Load()),
	})

	repoCtx := workerCtx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		repoCtx, cancel = context.WithTimeout(workerCtx, opts.Timeout)
		defer cancel()
	}

	var stepMu sync.Mutex
	currentStep := "identity"
	onStep := func(step string) {
		stepMu.Lock()
		currentStep = step
		stepMu.Unlock()
		emitScanEvent(opts.Observer, ScanEvent{
			Kind: ScanEventRepoStep, RepoPath: r.Path, Step: step,
			Total: total, Completed: int(completed.Load()), TimedOut: int(timedOut.Load()), Failed: int(failed.Load()),
			Elapsed: time.Since(started),
		})
	}

	err := r.inspectWithSteps(repoCtx, onStep)
	elapsed := time.Since(started)
	stepMu.Lock()
	lastStep := currentStep
	stepMu.Unlock()

	if err != nil {
		return handleInspectRepoError(workerCtx, repoCtx, r, err, lastStep, elapsed, opts, total, completed, timedOut, failed)
	}
	r.inspectDuration = elapsed
	resolveRepoRemoteAlias(r, rootManifest)
	emitScanEvent(opts.Observer, ScanEvent{
		Kind: ScanEventRepoDone, RepoPath: r.Path, Step: "done",
		Total: total, Completed: int(completed.Add(1)), TimedOut: int(timedOut.Load()), Failed: int(failed.Load()),
		Elapsed: elapsed,
	})
	return nil
}

func handleInspectRepoError(
	workerCtx, repoCtx context.Context,
	r *Repository,
	err error,
	lastStep string,
	elapsed time.Duration,
	opts InspectOptions,
	total int,
	completed, timedOut, failed *atomic.Int64,
) error {
	if workerCtx.Err() != nil {
		return workerCtx.Err()
	}
	if errors.Is(repoCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		r.InspectStatus = InspectStatusTimedOut
		r.InspectStep = lastStep
		r.InspectError = formatScanTimeoutError(lastStep, opts.Timeout)
		r.InspectDurationMs = elapsed.Milliseconds()
		emitScanEvent(opts.Observer, ScanEvent{
			Kind: ScanEventRepoDone, RepoPath: r.Path, Step: lastStep,
			Total: total, Completed: int(completed.Add(1)), TimedOut: int(timedOut.Add(1)), Failed: int(failed.Load()),
			Elapsed: elapsed, Err: context.DeadlineExceeded,
		})
		return nil
	}
	if r.Kind == kindLinked && !r.legacyLink {
		r.LinkStatus = links.StatusDrifted
		r.LinkError = err.Error()
		emitScanEvent(opts.Observer, ScanEvent{
			Kind: ScanEventRepoDone, RepoPath: r.Path, Step: lastStep,
			Total: total, Completed: int(completed.Add(1)), TimedOut: int(timedOut.Load()), Failed: int(failed.Load()),
			Elapsed: elapsed,
		})
		return nil
	}
	failed.Add(1)
	if r.legacyLink {
		return fmt.Errorf("%s (%s): %w", r.Path, r.Dir, err)
	}
	return err
}

func resolveRepoRemoteAlias(r *Repository, rootManifest manifest.Manifest) {
	if r.Remote != "" {
		return
	}
	if m, merr := manifest.Load(r.Dir); merr == nil {
		r.Remote = m.MatchRemoteAlias(r.EffectiveURL())
	}
	if r.Remote == "" {
		r.Remote = rootManifest.MatchRemoteAlias(r.EffectiveURL())
	}
}

func (w *Workspace) finalizeInspectedMetadata(ctx context.Context, indices []int, timeout time.Duration) error {
	parentBranch := map[string]string{}
	for _, r := range w.Repos {
		if r.inspected && r.Branch != "" {
			parentBranch[r.Path] = r.Branch
		}
	}
	for _, idx := range indices {
		r := &w.Repos[idx]
		if !r.inspected || r.Kind != kindSubmodule || r.parentDir == "" || r.rel == "" {
			continue
		}
		if err := finalizeSubmoduleMetadata(ctx, r, parentBranch, timeout); err != nil {
			return err
		}
	}
	return nil
}

func finalizeSubmoduleMetadata(ctx context.Context, r *Repository, parentBranch map[string]string, timeout time.Duration) error {
	if r.pin == "" {
		pin, timedOut, err := lookupSubmodulePin(ctx, r.parentDir, r.rel, timeout)
		if err != nil {
			return err
		}
		if timedOut {
			r.inspected = false
			r.InspectStatus = InspectStatusTimedOut
			r.InspectStep = "submodule_pin"
			r.InspectError = formatScanTimeoutError("submodule_pin", timeout)
			return nil
		}
		r.pin = pin
	}
	r.PointerChanged = r.pin != r.Head
	if r.Target == "." {
		if pb := parentBranch[r.parent]; pb != "" && pb != branchDetached {
			r.Target = pb
		} else if pb, err := gitx.GitReadContext(ctx, r.parentDir, "branch", "--show-current"); err == nil && strings.TrimSpace(pb) != "" {
			r.Target = strings.TrimSpace(pb)
		}
	}
	return nil
}

func lookupSubmodulePin(ctx context.Context, parentDir, rel string, timeout time.Duration) (string, bool, error) {
	pinCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		pinCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	pin, err := indexPinContext(pinCtx, parentDir, manifest.Child{Path: rel, Module: kindSubmodule})
	if err == nil {
		return pin, false, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "", true, nil
	}
	return "", false, err
}

// isParentConflictedChild reports whether childPath appears in parent's conflict list.
func isParentConflictedChild(conflicts []string, childPath string) bool {
	return slices.Contains(conflicts, childPath)
}
