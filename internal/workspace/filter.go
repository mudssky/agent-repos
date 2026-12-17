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
	Exact  bool   `json:"exact,omitempty"`
	Since  string `json:"since,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
	Clean  bool   `json:"clean,omitempty"`
	Staged bool   `json:"staged,omitempty"`
	Behind bool   `json:"behind,omitempty"`
	Ahead  bool   `json:"ahead,omitempty"`
	Branch string `json:"branch,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Remote string `json:"remote,omitempty"`
	Tag    string `json:"tag,omitempty"`
}

// HasDynamic reports whether any dynamic filter flag is set.
func (f Filter) HasDynamic() bool {
	return f.Since != "" || f.Dirty || f.Clean || f.Staged || f.Behind || f.Ahead || f.Branch != "" || f.Kind != "" || f.Remote != "" || f.Tag != ""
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
	if f.Kind != "" && f.Kind != "root" && f.Kind != "clone" && f.Kind != "submodule" && f.Kind != "linked" && f.Kind != "discovered" {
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

// ParseSince parses relative durations (30d, 2w, 24h, 90m) or calendar dates (2006-01-02, RFC3339).
func ParseSince(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("--since cannot be empty")
	}
	if len(s) >= 2 {
		unit := s[len(s)-1]
		if unit == 'd' || unit == 'D' || unit == 'w' || unit == 'W' {
			n, err := strconv.Atoi(s[:len(s)-1])
			if err == nil && n > 0 {
				hours := time.Duration(n) * 24 * time.Hour
				if unit == 'w' || unit == 'W' {
					hours *= 7
				}
				return now.Add(-hours), nil
			}
		}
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
	repos, err := w.SelectReposWithExcludes(selectors, rf.Exact)
	if err != nil {
		return nil, err
	}
	var out []Repository
	for _, r := range repos {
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

func (w *Workspace) matchSelector(raw string, exact bool, isExclude bool) (map[string]bool, error) {
	filter := NormalizeSelector(raw)
	matched := map[string]bool{}
	if filter == "" {
		return nil, fmt.Errorf("empty selector %q", raw)
	}
	// Excluding "." removes only the root repository, never the entire workspace.
	if filter == "." {
		if exact || isExclude {
			for _, r := range w.Repos {
				if r.Path == "." {
					matched[r.Path] = true
				}
			}
			return matched, nil
		}
		for _, r := range w.Repos {
			matched[r.Path] = true
		}
		return matched, nil
	}
	var patterns []string
	if strings.HasPrefix(filter, "@") {
		groupName := filter[1:]
		var ok bool
		patterns, ok = w.Groups[groupName]
		if !ok || len(patterns) == 0 {
			return nil, fmt.Errorf("unknown group %q", filter)
		}
	} else {
		patterns = []string{filter}
	}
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

// SelectRepos resolves include/exclude selectors on w.
func (w *Workspace) SelectRepos(filters []string, exact bool) ([]Repository, error) {
	return w.SelectReposWithExcludes(filters, exact)
}

// SelectAndFilter resolves selectors and applies dynamic filter flags.
func (w *Workspace) SelectAndFilter(ctx context.Context, selectors []string, rf Filter, localLimit int) ([]Repository, error) {
	if err := rf.Validate(); err != nil {
		return nil, err
	}
	repos, err := w.SelectReposWithExcludes(selectors, rf.Exact)
	if err != nil {
		return nil, err
	}
	if !rf.HasDynamic() {
		return repos, nil
	}
	return applyDynamicFilter(ctx, repos, rf, localLimit, time.Now())
}

// SelectReposWithExcludes resolves positive selectors and `!` exclusions while keeping workspace order.
func (w *Workspace) SelectReposWithExcludes(filters []string, exact bool) ([]Repository, error) {
	// Never include the parent in bulk operations, even via a wildcard.
	if w.viewParent != nil && exact && slices.Contains(filters, ".") {
		parent := *w.viewParent
		scoped := *w
		scoped.viewParent = nil
		scoped.Repos = append([]Repository{parent}, w.Repos...)
		return scoped.SelectReposWithExcludes(filters, true)
	}
	var includes, excludes []string
	for _, raw := range filters {
		if after, ok := strings.CutPrefix(raw, "!"); ok {
			expr := after
			if expr == "" {
				return nil, fmt.Errorf("invalid exclude selector %q", raw)
			}
			excludes = append(excludes, expr)
		} else {
			includes = append(includes, raw)
		}
	}
	if exact && len(includes) == 0 && len(excludes) == 0 {
		return nil, errors.New("--exact requires at least one selector")
	}

	selected := map[string]bool{}
	if len(includes) == 0 {
		for _, r := range w.Repos {
			selected[r.Path] = true
		}
	} else {
		for _, raw := range includes {
			m, err := w.matchSelector(raw, exact, false)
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
	}
	for _, raw := range excludes {
		m, err := w.matchSelector(raw, exact, true)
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
		if rf.Dirty && (r.Changes <= 0 && !r.Staged && r.Conflicts <= 0) {
			continue
		}
		if rf.Clean && (r.Missing || r.Changes > 0 || r.Staged || r.Conflicts > 0 || r.Operation != "") {
			continue
		}
		if rf.Staged && !r.Staged {
			continue
		}
		if rf.Behind && r.Behind <= 0 {
			continue
		}
		if rf.Ahead && r.Ahead <= 0 {
			continue
		}
		if rf.Kind != "" && r.Kind != rf.Kind {
			continue
		}
		if rf.Remote != "" && !MatchesRemoteFilter(r, rf.Remote) {
			continue
		}
		if rf.Tag != "" && !MatchesTagFilter(r, rf.Tag) {
			continue
		}
		if rf.Branch != "" {
			if r.Missing {
				continue
			}
			ok, err := path.Match(rf.Branch, r.Branch)
			if err != nil || !ok {
				continue
			}
		}
		if rf.Since != "" && r.Missing {
			continue
		}
		stage1 = append(stage1, r)
	}

	if rf.Since == "" || len(stage1) == 0 {
		return stage1, nil
	}

	cutoffUnix := cutoff.Unix()
	timestamps, errs := gitx.RunBounded(ctx, len(stage1), localLimit, func(c context.Context, idx int) (int64, error) {
		out, err := gitx.GitContext(c, stage1[idx].Dir, "log", "-1", "--format=%ct")
		if err != nil {
			// An unborn repository has no commits yet and does not match --since.
			return 0, nil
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
