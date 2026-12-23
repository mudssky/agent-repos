package workspace

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// Filter holds dynamic repository selection flags shared across commands.
type Filter struct {
	Exact               bool   `json:"exact,omitempty"`
	Since               string `json:"since,omitempty"`
	Dirty               bool   `json:"dirty,omitempty"`
	Clean               bool   `json:"clean,omitempty"`
	Missing             bool   `json:"missing,omitempty"`
	Staged              bool   `json:"staged,omitempty"`
	Behind              bool   `json:"behind,omitempty"`
	Ahead               bool   `json:"ahead,omitempty"`
	Branch              string `json:"branch,omitempty"`
	Kind                string `json:"kind,omitempty"`
	Remote              string `json:"remote,omitempty"`
	Tag                 string `json:"tag,omitempty"`
	IncludeExplicit     bool   `json:"-"`
	ExcludeSyncExplicit bool   `json:"-"`
}

// HasDynamic reports whether any dynamic filter flag is set.
func (f Filter) HasDynamic() bool {
	return f.Since != "" || f.Dirty || f.Clean || f.Missing || f.Staged || f.Behind || f.Ahead || f.Branch != "" || f.Kind != "" || f.Remote != "" || f.Tag != ""
}

// RequiresInspect reports whether evaluating f requires live Git status inspection.
func (f Filter) RequiresInspect() bool {
	return f.Since != "" || f.Dirty || f.Clean || f.Staged || f.Behind || f.Ahead || f.Branch != ""
}

// CLIFlags reconstructs canonical CLI flags matching f.
func (f Filter) CLIFlags() []string {
	var args []string
	if f.Exact {
		args = append(args, "--exact")
	}
	if f.Since != "" {
		args = append(args, "--since", f.Since)
	}
	if f.Dirty {
		args = append(args, "--dirty")
	}
	if f.Clean {
		args = append(args, "--clean")
	}
	if f.Missing {
		args = append(args, "--missing")
	}
	if f.Staged {
		args = append(args, "--staged")
	}
	if f.Behind {
		args = append(args, "--behind")
	}
	if f.Ahead {
		args = append(args, "--ahead")
	}
	if f.Branch != "" {
		args = append(args, "--branch", f.Branch)
	}
	if f.Kind != "" {
		args = append(args, "--kind", f.Kind)
	}
	if f.Remote != "" {
		args = append(args, "--remote", f.Remote)
	}
	if f.Tag != "" {
		args = append(args, "--tag", f.Tag)
	}
	return args
}

// Validate checks mutually exclusive flags and pattern syntax.
func (f Filter) Validate() error {
	if f.Dirty && f.Clean {
		return errors.New("--dirty and --clean cannot be combined")
	}
	if f.Missing && (f.Dirty || f.Clean || f.Staged) {
		return errors.New("--missing cannot be combined with --dirty, --clean, or --staged")
	}
	if f.Kind != "" && f.Kind != "root" && f.Kind != "clone" && f.Kind != kindSubmodule && f.Kind != kindLinked && f.Kind != "discovered" {
		return fmt.Errorf("--kind: expected root, clone, submodule, linked, or discovered, got %q", f.Kind)
	}
	if f.Branch != "" {
		if _, err := path.Match(f.Branch, ""); err != nil {
			return fmt.Errorf("--branch: invalid pattern %q: %w", f.Branch, err)
		}
	}
	if f.Remote != "" {
		if _, err := path.Match(f.Remote, ""); err != nil {
			return fmt.Errorf("--remote: invalid pattern %q: %w", f.Remote, err)
		}
	}
	if f.Tag != "" {
		if _, err := path.Match(strings.ToLower(f.Tag), ""); err != nil {
			return fmt.Errorf("--tag: invalid pattern %q: %w", f.Tag, err)
		}
	}
	if f.Since != "" {
		if _, err := ParseSince(f.Since, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

func parseRelativeDayWeek(s string, now time.Time) (time.Time, bool) {
	if len(s) < 2 {
		return time.Time{}, false
	}
	unit := s[len(s)-1]
	if unit != 'd' && unit != 'D' && unit != 'w' && unit != 'W' {
		return time.Time{}, false
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	hours := time.Duration(n) * 24 * time.Hour
	if unit == 'w' || unit == 'W' {
		hours *= 7
	}
	return now.Add(-hours), true
}

// ParseSince parses relative durations (30d, 2w, 24h, 90m) or calendar dates (2006-01-02, RFC3339).
func ParseSince(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("--since cannot be empty")
	}
	if t, ok := parseRelativeDayWeek(s, now); ok {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, now.Location()); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q: expected duration (e.g. 30d, 2w, 24h) or date (YYYY-MM-DD / RFC3339)", raw)
}

// MatchesTagFilter reports whether any tag on r matches pattern (case-insensitive glob).
func MatchesTagFilter(r Repository, pattern string) bool {
	pat := strings.ToLower(strings.TrimSpace(pattern))
	if pat == "" {
		return true
	}
	for _, tag := range r.Tags {
		if ok, err := path.Match(pat, strings.ToLower(tag)); err == nil && ok {
			return true
		}
	}
	return false
}

// PreFilterStatic applies manifest-level selectors and static filters (kind, tag) without
// requiring Git status inspection, returning candidate repository paths to inspect.
func (w *Workspace) PreFilterStatic(selectors []string, rf Filter) ([]Repository, error) {
	if err := rf.Validate(); err != nil {
		return nil, err
	}
	includeExplicit := rf.IncludeExplicit || rf.Kind == kindLinked
	repos, err := w.SelectReposWithPolicy(selectors, rf.Exact, includeExplicit)
	if err != nil {
		return nil, err
	}
	var out []Repository
	for _, r := range repos {
		if rf.ExcludeSyncExplicit && r.IsSyncExplicit() {
			continue
		}
		if rf.Kind != "" && r.Kind != rf.Kind {
			continue
		}
		if rf.Tag != "" && !MatchesTagFilter(r, rf.Tag) {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// MatchesRemoteFilter reports whether r matches a remote alias or detected platform pattern.
func MatchesRemoteFilter(r Repository, pattern string) bool {
	if r.Remote != "" {
		if ok, err := path.Match(pattern, r.Remote); err == nil && ok {
			return true
		}
	}
	platform := manifest.DetectRemotePlatform(r.Remote, r.EffectiveURL())
	if platform != "" {
		if ok, err := path.Match(pattern, platform); err == nil && ok {
			return true
		}
	}
	return false
}

func (w *Workspace) matchRootSelector(exact, isExclude, includeExplicit bool) map[string]bool {
	matched := map[string]bool{}
	if exact || isExclude {
		for _, r := range w.Repos {
			if r.Path == "." {
				matched[r.Path] = true
			}
		}
		return matched
	}
	for _, r := range w.Repos {
		if !includeExplicit && (r.IsExplicitOnly() || r.IsScanDeferred()) {
			continue
		}
		matched[r.Path] = true
	}
	return matched
}

func (w *Workspace) selectorPatterns(filter string) ([]string, error) {
	if !strings.HasPrefix(filter, "@") {
		return []string{filter}, nil
	}
	patterns, ok := w.Groups[filter[1:]]
	if !ok || len(patterns) == 0 {
		return nil, fmt.Errorf("unknown group %q", filter)
	}
	return patterns, nil
}

func (w *Workspace) matchSelector(raw string, exact, isExclude, includeExplicit bool) (map[string]bool, error) {
	filter := NormalizeSelector(raw)
	if filter == "" {
		return nil, fmt.Errorf("empty selector %q", raw)
	}
	// Excluding "." removes only the root repository, never the entire workspace.
	if filter == "." {
		return w.matchRootSelector(exact, isExclude, includeExplicit), nil
	}
	patterns, err := w.selectorPatterns(filter)
	if err != nil {
		return nil, err
	}
	matched := map[string]bool{}
	for _, r := range w.Repos {
		for _, p := range patterns {
			hit, err := path.Match(p, r.Path)
			if err != nil {
				return nil, err
			}
			if hit || (!exact && strings.HasPrefix(r.Path, p+"/")) {
				matched[r.Path] = true
				break
			}
		}
	}
	return matched, nil
}

func splitSelectorFilters(filters []string) (includes, excludes []string, err error) {
	for _, raw := range filters {
		if after, ok := strings.CutPrefix(raw, "!"); ok {
			if after == "" {
				return nil, nil, fmt.Errorf("invalid exclude selector %q", raw)
			}
			excludes = append(excludes, after)
		} else {
			includes = append(includes, raw)
		}
	}
	return includes, excludes, nil
}

func (w *Workspace) resolveIncludedPaths(includes []string, exact, includeExplicit bool) (map[string]bool, error) {
	selected := map[string]bool{}
	if len(includes) == 0 {
		for _, r := range w.Repos {
			if !includeExplicit && (r.IsExplicitOnly() || r.IsScanDeferred()) {
				continue
			}
			selected[r.Path] = true
		}
		return selected, nil
	}
	for _, raw := range includes {
		m, err := w.matchSelector(raw, exact, false, includeExplicit)
		if err != nil {
			return nil, err
		}
		if len(m) == 0 {
			return nil, fmt.Errorf("no repositories match %q", raw)
		}
		for p := range m {
			selected[p] = true
		}
	}
	return selected, nil
}

// HasExplicitTargetSelector reports whether selectors explicitly target one or more
// specific paths or groups rather than an unscoped, non-exact root ("."), or exclude-only selection.
func HasExplicitTargetSelector(selectors []string, exact bool) bool {
	for _, raw := range selectors {
		if strings.HasPrefix(raw, "!") {
			continue
		}
		if NormalizeSelector(raw) == "." && !exact {
			continue
		}
		return true
	}
	return false
}

// SelectRepos resolves include/exclude selectors on w.
func (w *Workspace) SelectRepos(filters []string, exact bool) ([]Repository, error) {
	return w.SelectReposWithExcludes(filters, exact)
}

// SelectAndFilter resolves selectors and applies dynamic filter flags.
func (w *Workspace) SelectAndFilter(ctx context.Context, selectors []string, rf Filter, localLimit int) ([]Repository, error) {
	if err := rf.Validate(); err != nil {
		return nil, err
	}
	includeExplicit := rf.IncludeExplicit || rf.Kind == kindLinked
	repos, err := w.SelectReposWithPolicy(selectors, rf.Exact, includeExplicit)
	if err != nil {
		return nil, err
	}
	if rf.ExcludeSyncExplicit {
		filtered := make([]Repository, 0, len(repos))
		for _, r := range repos {
			if r.IsSyncExplicit() {
				continue
			}
			filtered = append(filtered, r)
		}
		repos = filtered
	}
	if !rf.HasDynamic() {
		return repos, nil
	}
	return applyDynamicFilter(ctx, repos, rf, localLimit, time.Now())
}

// SelectReposWithExcludes resolves positive selectors and `!` exclusions while keeping workspace order.
// Unscoped calls exclude explicit-only runtime links by default.
func (w *Workspace) SelectReposWithExcludes(filters []string, exact bool) ([]Repository, error) {
	return w.SelectReposWithPolicy(filters, exact, false)
}

// SelectReposWithPolicy resolves positive selectors and `!` exclusions while controlling whether
// unscoped calls (no positive selectors or non-exact ".") include explicit-only runtime links.
func (w *Workspace) SelectReposWithPolicy(filters []string, exact, includeExplicit bool) ([]Repository, error) {
	// Never include the parent in bulk operations, even via a wildcard.
	if w.viewParent != nil && exact && slices.Contains(filters, ".") {
		parent := *w.viewParent
		scoped := *w
		scoped.viewParent = nil
		scoped.Repos = append([]Repository{parent}, w.Repos...)
		return scoped.SelectReposWithPolicy(filters, true, includeExplicit)
	}
	includes, excludes, err := splitSelectorFilters(filters)
	if err != nil {
		return nil, err
	}
	if exact && len(includes) == 0 && len(excludes) == 0 {
		return nil, errors.New("--exact requires at least one selector")
	}
	selected, err := w.resolveIncludedPaths(includes, exact, includeExplicit)
	if err != nil {
		return nil, err
	}
	for _, raw := range excludes {
		m, err := w.matchSelector(raw, exact, true, true)
		if err != nil {
			return nil, err
		}
		for p := range m {
			delete(selected, p)
		}
	}
	var out []Repository
	for _, r := range w.Repos {
		if selected[r.Path] {
			out = append(out, r)
		}
	}
	return out, nil
}

func isRepoClean(r Repository) bool {
	return !r.Missing && !r.IsScanDeferred() && !r.HasInspectProblem() && !r.HasLinkProblem() &&
		r.Changes <= 0 && !r.Staged && r.Conflicts <= 0 && r.Operation == ""
}

func matchesRepoMetadata(r Repository, rf Filter) bool {
	if rf.Kind != "" && r.Kind != rf.Kind {
		return false
	}
	if rf.Remote != "" && !MatchesRemoteFilter(r, rf.Remote) {
		return false
	}
	if rf.Tag != "" && !MatchesTagFilter(r, rf.Tag) {
		return false
	}
	if rf.Branch != "" {
		if r.Missing {
			return false
		}
		if ok, err := path.Match(rf.Branch, r.Branch); err != nil || !ok {
			return false
		}
	}
	return rf.Since == "" || !r.Missing
}

func matchesDynamicState(r Repository, rf Filter) bool {
	if rf.Dirty && r.Changes <= 0 && !r.Staged && r.Conflicts <= 0 {
		return false
	}
	if rf.Clean && !isRepoClean(r) {
		return false
	}
	if rf.Missing && !r.Missing {
		return false
	}
	if rf.Staged && !r.Staged {
		return false
	}
	if rf.Behind && r.Behind <= 0 {
		return false
	}
	if rf.Ahead && r.Ahead <= 0 {
		return false
	}
	return matchesRepoMetadata(r, rf)
}

func applyDynamicFilter(ctx context.Context, repos []Repository, rf Filter, localLimit int, now time.Time) ([]Repository, error) {
	var cutoff time.Time
	var err error
	if rf.Since != "" {
		cutoff, err = ParseSince(rf.Since, now)
		if err != nil {
			return nil, err
		}
	}

	var stage1 []Repository
	for _, r := range repos {
		if matchesDynamicState(r, rf) {
			stage1 = append(stage1, r)
		}
	}

	if rf.Since == "" || len(stage1) == 0 {
		return stage1, nil
	}

	cutoffUnix := cutoff.Unix()
	timestamps, errs := gitx.RunBounded(ctx, len(stage1), localLimit, func(c context.Context, idx int) (int64, error) {
		out, err := gitx.GitContext(c, stage1[idx].Dir, "log", "-1", "--format=%ct")
		if err != nil {
			// An unborn repository has no commits yet and does not match --since.
			return 0, nil //nolint:nilerr // unborn repo has no commits and simply fails the --since cutoff
		}
		out = strings.TrimSpace(out)
		if out == "" {
			return 0, nil
		}
		ts, err := strconv.ParseInt(out, 10, 64)
		if err != nil {
			return 0, err
		}
		return ts, nil
	})
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	var out []Repository
	for i, r := range stage1 {
		if timestamps[i] >= cutoffUnix {
			out = append(out, r)
		}
	}
	return out, nil
}
