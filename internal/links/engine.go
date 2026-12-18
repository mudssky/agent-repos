package links

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

func sortedTemplateKeys(m manifest.Manifest) []string {
	keys := make([]string, 0, len(m.LinkTemplates))
	for k := range m.LinkTemplates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func selectTargetKeys(m manifest.Manifest, requested []string) ([]string, error) {
	if len(requested) == 0 {
		return sortedTemplateKeys(m), nil
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range requested {
		k := strings.Trim(strings.TrimSpace(filepath.ToSlash(raw)), "/")
		if k == "" {
			continue
		}
		if _, ok := m.LinkTemplates[k]; !ok {
			return nil, fmt.Errorf("unknown linkTemplate key %q", raw)
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

func resolveRuleForKey(ctx *workspaceContext, key string, env RuntimeEnv) ResolvedRule {
	tpl := ctx.manifest.LinkTemplates[key]
	var ov *config.LinkOverride
	if v, ok := ctx.overrides[key]; ok {
		copyV := v
		ov = &copyV
	}
	return ResolveRule(key, tpl, ov, env)
}

func activeMountedKeys(st *StateFile) []string {
	var mounted []string
	for k, e := range st.Entries {
		if e.Active && e.BoundMount {
			mounted = append(mounted, k)
		}
	}
	sort.Strings(mounted)
	return mounted
}

// LoadActiveBindings returns all explicitly activated template-backed links for daily
// workspace discovery. It NEVER probes known-missing or inactive template paths on disk,
// and validates active bindings for rule staleness, mount consistency, and exact Git root.
func LoadActiveBindings(root string) ([]ActiveBinding, error) {
	return LoadActiveBindingsWithEnv(root, DefaultRuntimeEnv())
}

// LoadActiveBindingsContext is the context-, concurrency-, and timeout-aware variant of
// LoadActiveBindings used during workspace discovery.
func LoadActiveBindingsContext(ctx context.Context, root string, concurrency int, timeout time.Duration) ([]ActiveBinding, error) {
	return loadActiveBindingsContextWithEnv(ctx, root, DefaultRuntimeEnv(), concurrency, timeout)
}

// LoadActiveBindingsWithEnv is the RuntimeEnv-injectable variant of LoadActiveBindings.
func LoadActiveBindingsWithEnv(root string, env RuntimeEnv) ([]ActiveBinding, error) {
	return loadActiveBindingsContextWithEnv(context.Background(), root, env, gitx.DefaultLocalConcurrency(), 0)
}

func loadActiveBindingsContextWithEnv(ctx context.Context, root string, env RuntimeEnv, concurrency int, timeout time.Duration) ([]ActiveBinding, error) {
	wctx, err := loadWorkspaceContextWithContext(ctx, root)
	if err != nil {
		return nil, err
	}
	if len(wctx.manifest.LinkTemplates) == 0 {
		return nil, nil
	}
	st, err := LoadState(root)
	if err != nil {
		return nil, err
	}

	keys := sortedTemplateKeys(wctx.manifest)
	type activeCandidate struct {
		key    string
		cached EntryState
		rule   ResolvedRule
	}
	var candidates []activeCandidate
	for _, key := range keys {
		cached, ok := st.Entries[key]
		if !ok || !cached.Active {
			continue
		}
		candidates = append(candidates, activeCandidate{
			key:    key,
			cached: cached,
			rule:   resolveRuleForKey(wctx, key, env),
		})
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	limit := concurrency
	if limit <= 0 {
		limit = gitx.DefaultLocalConcurrency()
	}
	bindings, errs := gitx.RunBounded(ctx, len(candidates), limit, func(workerCtx context.Context, idx int) (ActiveBinding, error) {
		cand := candidates[idx]
		verifyCtx := workerCtx
		var cancel context.CancelFunc
		if timeout > 0 {
			verifyCtx, cancel = context.WithTimeout(workerCtx, timeout)
			defer cancel()
		}
		status, reason, gitDir, timedOut := verifyActiveBindingContext(verifyCtx, root, cand.rule, cand.cached)
		if workerCtx.Err() != nil {
			return ActiveBinding{}, workerCtx.Err()
		}
		if status == StatusStale {
			// Stale rule/override changes must not authorize a new path.
			// Surface as drifted/stale on the old binding so commands refuse writes until re-applied.
			return ActiveBinding{
				Key:        cand.key,
				Kind:       cand.rule.Kind,
				Dir:        cand.cached.BoundRealPath,
				RealPath:   cand.cached.BoundRealPath,
				Branch:     cand.rule.Branch,
				Remote:     cand.rule.Remote,
				Desc:       cand.rule.Desc,
				Tags:       cand.rule.Tags,
				Policy:     cand.cached.Policy,
				Mounted:    cand.cached.BoundMount,
				LinkStatus: StatusStale,
				LinkError:  reason,
			}, nil
		}
		return ActiveBinding{
			Key:        cand.key,
			Kind:       cand.rule.Kind,
			Dir:        cand.cached.BoundRealPath,
			RealPath:   cand.cached.BoundRealPath,
			Branch:     cand.rule.Branch,
			Remote:     cand.rule.Remote,
			Desc:       cand.rule.Desc,
			Tags:       cand.rule.Tags,
			Policy:     cand.rule.Policy,
			Mounted:    cand.cached.BoundMount,
			LinkStatus: status,
			LinkError:  reason,
			GitDir:     gitDir,
			TimedOut:   timedOut,
		}, nil
	})
	for _, berr := range errs {
		if berr != nil {
			return nil, berr
		}
	}
	return bindings, nil
}

// Scan probes declared linkTemplates on demand and persists discovery state under
// runstate.StateDir() without activating bindings, creating mounts, or editing local config.
func Scan(root string, keys []string, env RuntimeEnv) (ScanReport, error) {
	ctx, err := loadWorkspaceContext(root)
	if err != nil {
		return ScanReport{}, err
	}
	targetKeys, err := selectTargetKeys(ctx.manifest, keys)
	if err != nil {
		return ScanReport{}, err
	}
	st, err := LoadState(root)
	if err != nil {
		return ScanReport{}, err
	}

	now := time.Now().UTC()
	entries := make([]ListEntry, 0, len(targetKeys))
	for _, key := range targetKeys {
		rule := resolveRuleForKey(ctx, key, env)
		probed := probeTarget(ctx, rule)
		prev := st.Entries[key]

		next := EntryState{
			Key:             key,
			Kind:            rule.Kind,
			RuleFingerprint: rule.RuleFingerprint,
			HitLayer:        rule.HitLayer,
			RawPath:         rule.RawPath,
			ResolvedPath:    rule.ResolvedPath,
			RealPath:        probed.RealPath,
			Mount:           rule.Mount,
			Policy:          rule.Policy,
			Status:          probed.Status,
			Reason:          probed.Reason,
			CheckedAt:       now,
		}
		if prev.Active {
			next.Active = true
			next.ActivatedAt = prev.ActivatedAt
			next.BoundRealPath = prev.BoundRealPath
			next.BoundMount = prev.BoundMount
			next.MountKind = prev.MountKind
			// Preserve old rule fingerprint when active binding became stale so old binding
			// cannot silently authorize a new target without explicit `links apply`.
			if prev.RuleFingerprint != rule.RuleFingerprint {
				next.RuleFingerprint = prev.RuleFingerprint
				next.Status = StatusStale
				next.Reason = "rule, local override, or resolved path changed; re-run 'agent-repos links apply'"
			} else {
				liveStatus, liveReason := verifyActiveBinding(root, rule, prev)
				next.Status = liveStatus
				next.Reason = liveReason
			}
		}
		st.Entries[key] = next
		entries = append(entries, entryFromState(rule, next))
	}
	if err := SaveState(root, st); err != nil {
		return ScanReport{}, err
	}
	return ScanReport{
		Workspace: ctx.canonRoot,
		CheckedAt: now,
		Entries:   entries,
	}, nil
}

// List returns link status entries from cached state and manifest/local config.
// Known-missing entries are NOT probed on disk; only active bindings are verified live.
func List(root string, keys []string, showAll bool, env RuntimeEnv) ([]ListEntry, error) {
	ctx, err := loadWorkspaceContext(root)
	if err != nil {
		return nil, err
	}
	targetKeys, err := selectTargetKeys(ctx.manifest, keys)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(root)
	if err != nil {
		return nil, err
	}

	var entries []ListEntry
	for _, key := range targetKeys {
		rule := resolveRuleForKey(ctx, key, env)
		cached, hasCached := st.Entries[key]
		entry := buildCachedListEntry(root, rule, cached, hasCached)
		if !showAll && len(keys) == 0 && !entry.Active {
			continue
		}
		entries = append(entries, entry)
	}

	if showAll && len(keys) == 0 {
		entries = append(entries, buildOrphanOverrideEntries(ctx)...)
		entries = append(entries, buildLegacyListEntries(ctx)...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Key < entries[j].Key })
	return entries, nil
}

func buildCachedListEntry(root string, rule ResolvedRule, cached EntryState, hasCached bool) ListEntry {
	return buildCachedListEntryContext(context.Background(), root, rule, cached, hasCached)
}

func buildCachedListEntryContext(reqCtx context.Context, root string, rule ResolvedRule, cached EntryState, hasCached bool) ListEntry {
	entry := ListEntry{
		Key:          rule.Key,
		Kind:         rule.Kind,
		Source:       "template",
		HitLayer:     rule.HitLayer,
		RawPath:      rule.RawPath,
		ResolvedPath: rule.ResolvedPath,
		Mount:        rule.Mount,
		Policy:       rule.Policy,
		Branch:       rule.Branch,
		Remote:       rule.Remote,
		Desc:         rule.Desc,
		Tags:         rule.Tags,
	}
	if rule.Disabled {
		entry.Status = StatusDisabled
		entry.Reason = "disabled by linkOverrides"
		if hasCached && cached.Active {
			entry.Active = true
			entry.Status = StatusStale
			entry.Reason = "disabled by linkOverrides while still bound; run 'agent-repos links remove'"
		}
		return entry
	}
	if rule.ResolveErr != nil {
		entry.Status = StatusInvalid
		entry.Reason = rule.ResolveErr.Error()
		return entry
	}
	if !hasCached {
		if rule.HitLayer == HitLayerNone {
			entry.Status = StatusMissing
			entry.Reason = "no path declared for current platform"
		} else {
			entry.Status = StatusStale
			entry.Reason = "not scanned yet; run 'agent-repos links scan' or 'agent-repos links apply --dry-run'"
		}
		return entry
	}
	if !cached.CheckedAt.IsZero() {
		t := cached.CheckedAt
		entry.CheckedAt = &t
	}
	if cached.Active {
		entry.Active = true
		entry.RealPath = cached.BoundRealPath
		entry.MountKind = cached.MountKind
		if !cached.ActivatedAt.IsZero() {
			t := cached.ActivatedAt
			entry.ActivatedAt = &t
		}
		liveStatus, liveReason, _, _ := verifyActiveBindingContext(reqCtx, root, rule, cached)
		entry.Status = liveStatus
		entry.Reason = liveReason
		return entry
	}
	entry.RealPath = cached.RealPath
	if cached.RuleFingerprint != rule.RuleFingerprint {
		entry.Status = StatusStale
		entry.Reason = "rule, local override, or resolved path changed; run 'agent-repos links scan'"
		return entry
	}
	entry.Status = cached.Status
	entry.Reason = cached.Reason
	return entry
}

func buildOrphanOverrideEntries(ctx *workspaceContext) []ListEntry {
	var out []ListEntry
	for key, ov := range ctx.overrides {
		if _, exists := ctx.manifest.LinkTemplates[key]; exists {
			continue
		}
		out = append(out, ListEntry{
			Key:     key,
			Source:  "override",
			Status:  StatusInvalid,
			RawPath: ov.Path,
			Policy:  ov.Policy,
			Reason:  "linkOverride key is not declared in shared linkTemplates",
		})
	}
	return out
}

func buildLegacyListEntries(ctx *workspaceContext) []ListEntry {
	var out []ListEntry
	for _, lk := range ctx.legacyLinks {
		out = append(out, ListEntry{
			Key:          lk.Key,
			Kind:         manifest.LinkKindRepo,
			Source:       "legacy",
			Status:       StatusLegacy,
			Active:       true,
			HitLayer:     HitLayerLegacy,
			ResolvedPath: lk.Dir,
			Mount:        false,
			MountKind:    MountKindVirtual,
			Policy:       manifest.LinkPolicyDefault,
			Branch:       lk.Branch,
			Remote:       lk.Remote,
			Desc:         lk.Desc,
			Tags:         lk.Tags,
		})
	}
	return out
}

func entryFromState(rule ResolvedRule, st EntryState) ListEntry {
	entry := ListEntry{
		Key:          rule.Key,
		Kind:         rule.Kind,
		Source:       "template",
		Status:       st.Status,
		Active:       st.Active,
		HitLayer:     st.HitLayer,
		RawPath:      st.RawPath,
		ResolvedPath: st.ResolvedPath,
		RealPath:     st.RealPath,
		Mount:        st.Mount,
		MountKind:    st.MountKind,
		Policy:       st.Policy,
		Branch:       rule.Branch,
		Remote:       rule.Remote,
		Desc:         rule.Desc,
		Tags:         rule.Tags,
		Reason:       st.Reason,
	}
	if st.Active && st.BoundRealPath != "" {
		entry.RealPath = st.BoundRealPath
	}
	if !st.CheckedAt.IsZero() {
		t := st.CheckedAt
		entry.CheckedAt = &t
	}
	if !st.ActivatedAt.IsZero() {
		t := st.ActivatedAt
		entry.ActivatedAt = &t
	}
	return entry
}

// Apply evaluates and (unless dryRun) activates link bindings, workspace directory mounts,
// and .git/info/exclude entries. Dry-run performs zero filesystem or state writes.
func Apply(root string, keys []string, dryRun bool, env RuntimeEnv) (ApplyReport, error) {
	ctx, err := loadWorkspaceContext(root)
	if err != nil {
		return ApplyReport{}, err
	}
	targetKeys, err := selectTargetKeys(ctx.manifest, keys)
	if err != nil {
		return ApplyReport{}, err
	}
	st, err := LoadState(root)
	if err != nil {
		return ApplyReport{}, err
	}

	// Track canonical target paths already bound by other active links outside targetKeys.
	usedRealPaths := map[string]string{}
	targetSet := map[string]bool{}
	for _, k := range targetKeys {
		targetSet[k] = true
	}
	for k, e := range st.Entries {
		if e.Active && e.BoundRealPath != "" && !targetSet[k] {
			usedRealPaths[filepath.Clean(e.BoundRealPath)] = k
		}
	}

	report := ApplyReport{
		Workspace: ctx.canonRoot,
		DryRun:    dryRun,
		Success:   true,
	}
	now := time.Now().UTC()
	stateChanged := false

	for _, key := range targetKeys {
		rule := resolveRuleForKey(ctx, key, env)
		prev := st.Entries[key]
		item, nextState := planOrApplySingle(ctx, rule, prev, usedRealPaths, dryRun, now)
		if item.Action == actionConflict || item.Action == actionError {
			report.Success = false
		}
		report.Items = append(report.Items, item)
		if !dryRun && nextState != nil {
			st.Entries[key] = *nextState
			stateChanged = true
		}
	}

	if !dryRun && stateChanged {
		if err := syncManagedExcludes(root, activeMountedKeys(st)); err != nil {
			return report, err
		}
		report.ExcludeSynced = true
		if err := SaveState(root, st); err != nil {
			return report, err
		}
	}
	return report, nil
}

func planNonAvailableApply(rule ResolvedRule, prev EntryState, probed probeResult, item ApplyItem, now time.Time) (ApplyItem, *EntryState, bool) {
	switch probed.Status {
	case StatusDisabled:
		item.Action = "skip_disabled"
		if prev.Active {
			item.Action = actionConflict
			item.Status = StatusStale
			item.Reason = "link is disabled by linkOverrides but still active; run 'agent-repos links remove " + rule.Key + "'"
			return item, nil, true
		}
		st := buildNonActiveState(rule, probed, now)
		return item, &st, true
	case StatusMissing:
		item.Action = "skip_missing"
		if prev.Active {
			item.Action = actionConflict
			item.Status = StatusDrifted
			item.Reason = "target path is missing while link is active; inspect or run 'agent-repos links remove " + rule.Key + "'"
			return item, nil, true
		}
		st := buildNonActiveState(rule, probed, now)
		return item, &st, true
	case StatusInvalid:
		item.Action = actionError
		if prev.Active {
			return item, nil, true
		}
		st := buildNonActiveState(rule, probed, now)
		return item, &st, true
	default:
		return item, nil, false
	}
}

func planOrApplySingle(
	ctx *workspaceContext,
	rule ResolvedRule,
	prev EntryState,
	usedRealPaths map[string]string,
	dryRun bool,
	now time.Time,
) (ApplyItem, *EntryState) {
	item := ApplyItem{
		Key:          rule.Key,
		Kind:         rule.Kind,
		HitLayer:     rule.HitLayer,
		RawPath:      rule.RawPath,
		ResolvedPath: rule.ResolvedPath,
		Mount:        rule.Mount,
		Policy:       rule.Policy,
		MountKind:    MountKindVirtual,
	}
	if rule.Mount {
		item.MountKind = defaultMountKind()
	}

	probed := probeTarget(ctx, rule)
	item.RealPath = probed.RealPath
	item.Status = probed.Status
	item.Reason = probed.Reason

	if handledItem, handledState, handled := planNonAvailableApply(rule, prev, probed, item, now); handled {
		return handledItem, handledState
	}

	// Realpath deduplication across runtime links.
	for existingReal, ownerKey := range usedRealPaths {
		if sameCanonicalPath(existingReal, probed.RealPath) {
			item.Action = actionConflict
			item.Status = StatusInvalid
			item.Reason = fmt.Sprintf("duplicate target real path already bound by %q", ownerKey)
			return item, nil
		}
	}

	action, mountErr := evaluateMountAction(ctx.root, rule, prev, probed.RealPath)
	if mountErr != nil {
		item.Action = actionConflict
		item.Status = StatusInvalid
		item.Reason = mountErr.Error()
		return item, nil
	}
	item.Action = action
	usedRealPaths[filepath.Clean(probed.RealPath)] = rule.Key

	if dryRun {
		item.Status = StatusActive
		return item, nil
	}

	mountKind, err := executeMountAction(ctx.root, rule, prev, probed.RealPath, action)
	if err != nil {
		item.Action = actionError
		item.Status = StatusInvalid
		item.Reason = err.Error()
		return item, nil
	}
	item.MountKind = mountKind
	item.Status = StatusActive
	item.Reason = ""

	activatedAt := now
	if prev.Active && action == "unchanged" && !prev.ActivatedAt.IsZero() {
		activatedAt = prev.ActivatedAt
	}
	next := EntryState{
		Key:             rule.Key,
		Kind:            rule.Kind,
		RuleFingerprint: rule.RuleFingerprint,
		HitLayer:        rule.HitLayer,
		RawPath:         rule.RawPath,
		ResolvedPath:    rule.ResolvedPath,
		RealPath:        probed.RealPath,
		Mount:           rule.Mount,
		Policy:          rule.Policy,
		Status:          StatusActive,
		CheckedAt:       now,
		Active:          true,
		ActivatedAt:     activatedAt,
		BoundRealPath:   probed.RealPath,
		BoundMount:      rule.Mount,
		MountKind:       mountKind,
	}
	return item, &next
}

func buildNonActiveState(rule ResolvedRule, probed probeResult, now time.Time) EntryState {
	return EntryState{
		Key:             rule.Key,
		Kind:            rule.Kind,
		RuleFingerprint: rule.RuleFingerprint,
		HitLayer:        rule.HitLayer,
		RawPath:         rule.RawPath,
		ResolvedPath:    rule.ResolvedPath,
		RealPath:        probed.RealPath,
		Mount:           rule.Mount,
		Policy:          rule.Policy,
		Status:          probed.Status,
		Reason:          probed.Reason,
		CheckedAt:       now,
		Active:          false,
	}
}

func evaluateMountAction(root string, rule ResolvedRule, prev EntryState, realTarget string) (string, error) {
	linkPath := filepath.Join(root, filepath.FromSlash(rule.Key))
	if !rule.Mount {
		if prev.Active && prev.BoundMount {
			if err := verifyOwnedMountForChange(linkPath, prev); err != nil {
				return "", err
			}
			return actionUpdate, nil
		}
		if prev.Active && prev.RuleFingerprint == rule.RuleFingerprint && sameCanonicalPath(prev.BoundRealPath, realTarget) {
			return "unchanged", nil
		}
		if prev.Active {
			return actionUpdate, nil
		}
		return "activate", nil
	}

	if err := checkMountParentSafe(root, rule.Key); err != nil {
		return "", err
	}
	insp, err := inspectMount(linkPath)
	if err != nil {
		return "", err
	}
	if !insp.Exists {
		if prev.Active {
			return actionUpdate, nil
		}
		return "activate", nil
	}
	if !insp.IsLink {
		return "", fmt.Errorf("workspace path %q already exists and is not a link", rule.Key)
	}
	if !insp.TargetBroken && sameCanonicalPath(insp.RealTarget, realTarget) {
		if prev.Active && prev.BoundMount && prev.RuleFingerprint == rule.RuleFingerprint && sameCanonicalPath(prev.BoundRealPath, realTarget) {
			return "unchanged", nil
		}
		if prev.Active {
			return actionUpdate, nil
		}
		return "rebind", nil
	}
	// Existing link points elsewhere: only allow replacing if it matches our previously recorded binding.
	if prev.Active && prev.BoundMount && (insp.TargetBroken || sameCanonicalPath(insp.RealTarget, prev.BoundRealPath)) {
		return actionUpdate, nil
	}
	return "", fmt.Errorf("existing link at %q points to a different target (%s)", rule.Key, insp.RawTarget)
}

func verifyOwnedMountForChange(linkPath string, prev EntryState) error {
	insp, err := inspectMount(linkPath)
	if err != nil {
		return err
	}
	if !insp.Exists {
		return nil
	}
	if !insp.IsLink {
		return fmt.Errorf("refusing to remove %s: path is not a link", linkPath)
	}
	if !insp.TargetBroken && prev.BoundRealPath != "" && !sameCanonicalPath(insp.RealTarget, prev.BoundRealPath) {
		return fmt.Errorf("refusing to modify %s: link target does not match bound repository", linkPath)
	}
	return nil
}

func existingMountKind(insp mountInspect) string {
	if insp.MountKind != "" {
		return insp.MountKind
	}
	return defaultMountKind()
}

func prepareUpdateMount(linkPath, realTarget string) (string, bool, error) {
	insp, err := inspectMount(linkPath)
	if err != nil {
		return "", false, err
	}
	if !insp.Exists {
		return "", false, nil
	}
	if insp.IsLink && !insp.TargetBroken && sameCanonicalPath(insp.RealTarget, realTarget) {
		return existingMountKind(insp), true, nil
	}
	if err := removeMount(linkPath); err != nil {
		return "", false, err
	}
	return "", false, nil
}

func executeMountAction(root string, rule ResolvedRule, prev EntryState, realTarget, action string) (string, error) {
	linkPath := filepath.Join(root, filepath.FromSlash(rule.Key))
	if !rule.Mount {
		if prev.Active && prev.BoundMount {
			if err := removeMount(linkPath); err != nil {
				return "", err
			}
			pruneEmptyParentDirs(root, linkPath)
		}
		return MountKindVirtual, nil
	}
	if action == "unchanged" || action == "rebind" {
		insp, err := inspectMount(linkPath)
		if err != nil {
			return "", err
		}
		return existingMountKind(insp), nil
	}
	if action == actionUpdate {
		if kind, kept, err := prepareUpdateMount(linkPath, realTarget); err != nil || kept {
			return kind, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o750); err != nil {
		return "", err
	}
	return createMount(linkPath, realTarget)
}

func selectRemoveKeys(ctx *workspaceContext, st *StateFile, keys []string, removeAll bool) ([]string, error) {
	var targetKeys []string
	if removeAll {
		for k, e := range st.Entries {
			if e.Active {
				targetKeys = append(targetKeys, k)
			}
		}
		sort.Strings(targetKeys)
		return targetKeys, nil
	}
	for _, raw := range keys {
		k := strings.Trim(strings.TrimSpace(filepath.ToSlash(raw)), "/")
		if k == "" {
			continue
		}
		_, inTpl := ctx.manifest.LinkTemplates[k]
		_, inSt := st.Entries[k]
		if !inTpl && !inSt {
			return nil, fmt.Errorf("unknown link key %q", raw)
		}
		if !slices.Contains(targetKeys, k) {
			targetKeys = append(targetKeys, k)
		}
	}
	sort.Strings(targetKeys)
	return targetKeys, nil
}

func removeSingleLink(ctx *workspaceContext, st *StateFile, key string, dryRun bool, env RuntimeEnv) (RemoveItem, bool) {
	prev, ok := st.Entries[key]
	if !ok || !prev.Active {
		return RemoveItem{
			Key:    key,
			Action: "skip_inactive",
			Reason: "link is not currently active",
		}, false
	}
	item := RemoveItem{
		Key:           key,
		Action:        "remove",
		BoundRealPath: prev.BoundRealPath,
	}
	linkPath := filepath.Join(ctx.root, filepath.FromSlash(key))
	if prev.BoundMount {
		if err := verifyOwnedMountForChange(linkPath, prev); err != nil {
			item.Action = actionConflict
			item.Reason = err.Error()
			return item, false
		}
		insp, _ := inspectMount(linkPath)
		item.MountRemoved = insp.Exists
	}
	if dryRun {
		return item, false
	}
	if prev.BoundMount {
		if err := removeMount(linkPath); err != nil {
			item.Action = actionError
			item.Reason = err.Error()
			return item, false
		}
		pruneEmptyParentDirs(ctx.root, linkPath)
	}
	clearRemovedState(ctx, st, key, prev, env)
	return item, true
}

func clearRemovedState(ctx *workspaceContext, st *StateFile, key string, prev EntryState, env RuntimeEnv) {
	prev.Active = false
	prev.ActivatedAt = time.Time{}
	prev.BoundRealPath = ""
	prev.BoundMount = false
	prev.MountKind = ""
	if _, exists := ctx.manifest.LinkTemplates[key]; exists {
		rule := resolveRuleForKey(ctx, key, env)
		probed := probeTarget(ctx, rule)
		prev.Kind = rule.Kind
		prev.RuleFingerprint = rule.RuleFingerprint
		prev.Status = probed.Status
		prev.Reason = probed.Reason
		prev.CheckedAt = time.Now().UTC()
		st.Entries[key] = prev
		return
	}
	delete(st.Entries, key)
}

// Remove safely unbinds active runtime links and removes verified workspace directory mounts
// plus their .git/info/exclude entries without ever touching target repository files.
func Remove(root string, keys []string, removeAll, dryRun bool, env RuntimeEnv) (RemoveReport, error) {
	ctx, err := loadWorkspaceContext(root)
	if err != nil {
		return RemoveReport{}, err
	}
	st, err := LoadState(root)
	if err != nil {
		return RemoveReport{}, err
	}
	targetKeys, err := selectRemoveKeys(ctx, st, keys, removeAll)
	if err != nil {
		return RemoveReport{}, err
	}

	report := RemoveReport{
		Workspace: ctx.canonRoot,
		DryRun:    dryRun,
		Success:   true,
	}
	stateChanged := false

	for _, key := range targetKeys {
		item, changed := removeSingleLink(ctx, st, key, dryRun, env)
		if item.Action == actionConflict || item.Action == actionError {
			report.Success = false
		}
		if changed {
			stateChanged = true
		}
		report.Items = append(report.Items, item)
	}

	if !dryRun && stateChanged {
		if err := syncManagedExcludes(root, activeMountedKeys(st)); err != nil {
			return report, err
		}
		report.ExcludeSynced = true
		if err := SaveState(root, st); err != nil {
			return report, err
		}
	}
	return report, nil
}

// Doctor performs a read-only diagnostic check across templates, local overrides,
// active bindings, on-disk mounts, and .git/info/exclude consistency.
func Doctor(root string, keys []string, env RuntimeEnv) (DoctorReport, error) {
	return DoctorContext(context.Background(), root, keys, env)
}

// DoctorContext is the context-aware variant of Doctor.
func DoctorContext(reqCtx context.Context, root string, keys []string, env RuntimeEnv) (DoctorReport, error) {
	ctx, err := loadWorkspaceContextWithContext(reqCtx, root)
	if err != nil {
		return DoctorReport{}, err
	}
	targetKeys, err := selectTargetKeys(ctx.manifest, keys)
	if err != nil {
		return DoctorReport{}, err
	}
	st, err := LoadState(root)
	if err != nil {
		return DoctorReport{}, err
	}

	report := DoctorReport{
		Workspace: ctx.canonRoot,
		OK:        true,
	}

	for _, key := range targetKeys {
		rule := resolveRuleForKey(ctx, key, env)
		cached, hasCached := st.Entries[key]
		entry := diagnoseTemplateKey(reqCtx, ctx, rule, cached, hasCached, &report)
		report.Entries = append(report.Entries, entry)
	}

	if len(keys) == 0 {
		diagnoseExtras(reqCtx, ctx, st, &report)
	}

	for _, iss := range report.Issues {
		if iss.Severity == "error" {
			report.OK = false
			break
		}
	}
	return report, nil
}

func diagnoseTemplateKey(reqCtx context.Context, ctx *workspaceContext, rule ResolvedRule, cached EntryState, hasCached bool, report *DoctorReport) ListEntry {
	probed := probeTargetContext(reqCtx, ctx, rule)
	entry := buildCachedListEntryContext(reqCtx, ctx.root, rule, cached, hasCached)
	if !hasCached || !cached.Active {
		entry.Status = probed.Status
		entry.RealPath = probed.RealPath
		entry.Reason = probed.Reason
		if probed.Status == StatusInvalid {
			report.Issues = append(report.Issues, DoctorIssue{
				Key:      rule.Key,
				Severity: "error",
				Code:     "invalid_target",
				Message:  probed.Reason,
				Hint:     "fix the path in agent-repos.yaml or agent-repos.local.yaml linkOverrides",
			})
		}
		if rule.Mount && probed.Status == StatusAvailable {
			linkPath := filepath.Join(ctx.root, filepath.FromSlash(rule.Key))
			if insp, err := inspectMount(linkPath); err == nil && insp.Exists && !insp.IsLink {
				report.Issues = append(report.Issues, DoctorIssue{
					Key:      rule.Key,
					Severity: "error",
					Code:     "mount_path_occupied",
					Message:  fmt.Sprintf("workspace path %q already exists and is not a link", rule.Key),
					Hint:     "move or rename the conflicting path before running 'agent-repos links apply'",
				})
			}
		}
		return entry
	}

	// Active binding checks.
	switch entry.Status {
	case StatusStale:
		report.Issues = append(report.Issues, DoctorIssue{
			Key:      rule.Key,
			Severity: "warn",
			Code:     "stale_binding",
			Message:  entry.Reason,
			Hint:     "run 'agent-repos links apply --dry-run' then 'agent-repos links apply'",
		})
	case StatusDrifted:
		report.Issues = append(report.Issues, DoctorIssue{
			Key:      rule.Key,
			Severity: actionError,
			Code:     "drifted_binding",
			Message:  entry.Reason,
			Hint:     "re-run 'agent-repos links apply' or unbind with 'agent-repos links remove " + rule.Key + "'",
		})
	}
	return entry
}

func diagnoseExtras(reqCtx context.Context, ctx *workspaceContext, st *StateFile, report *DoctorReport) {
	for _, ovEntry := range buildOrphanOverrideEntries(ctx) {
		report.Entries = append(report.Entries, ovEntry)
		report.Issues = append(report.Issues, DoctorIssue{
			Key:      ovEntry.Key,
			Severity: "error",
			Code:     "orphan_override",
			Message:  ovEntry.Reason,
			Hint:     "remove the stale key from agent-repos.local.yaml linkOverrides or declare it in agent-repos.yaml",
		})
	}
	for k, e := range st.Entries {
		if !e.Active {
			continue
		}
		if _, exists := ctx.manifest.LinkTemplates[k]; !exists {
			report.Issues = append(report.Issues, DoctorIssue{
				Key:      k,
				Severity: "warn",
				Code:     "removed_template_still_bound",
				Message:  fmt.Sprintf("active binding %q is no longer declared in linkTemplates", k),
				Hint:     "run 'agent-repos links remove " + k + "' to clean up the binding and link",
			})
		}
	}
	expectedExcludes := activeMountedKeys(st)
	actualExcludes, err := readManagedExcludesContext(reqCtx, ctx.root)
	if err == nil && !slices.Equal(uniqueSorted(expectedExcludes), uniqueSorted(actualExcludes)) {
		report.Issues = append(report.Issues, DoctorIssue{
			Severity: "warn",
			Code:     "exclude_out_of_sync",
			Message:  ".git/info/exclude managed links block is out of sync with active mounts",
			Hint:     "run 'agent-repos links apply' to refresh managed exclude entries",
		})
	}
}
