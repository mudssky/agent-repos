package ui

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
	"github.com/muesli/termenv"

	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// SortPriority orders repositories by operational urgency (conflicts/dirty/ahead first).
	SortPriority = "priority"
	// SortPath keeps the manifest/path alphabetical order.
	SortPath = "path"
	// SortRecent orders repositories by most recent local Git activity first.
	SortRecent = "recent"
)

const (
	priorityBlocked = 0 // conflicts, in-progress operation, or diverged history
	priorityDirty   = 1 // staged or unstaged/untracked local changes
	prioritySync    = 2 // ahead, behind, or submodule snapshot pointer diff
	priorityWarn    = 3 // missing checkout, branch mismatch, missing upstream, detached HEAD, or other blocker
	priorityClean   = 4 // clean repository
	priorityLazy    = 5 // uncloned lazy repository
)

// ValidateSort normalizes and validates a --sort value ("", "priority", "path", or "recent").
func ValidateSort(raw string) (string, error) {
	return ValidateSortWithDefault(raw, SortPriority)
}

// ValidateSortWithDefault normalizes and validates a --sort value with a caller-provided default.
func ValidateSortWithDefault(raw, fallback string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		v = fallback
	}
	switch v {
	case "", SortPriority:
		return SortPriority, nil
	case SortPath:
		return SortPath, nil
	case SortRecent:
		return SortRecent, nil
	default:
		return "", fmt.Errorf("--sort: invalid mode %q (expected priority, path, or recent)", raw)
	}
}

// RepoPriority classifies a repository's urgency tier for priority-first display sorting.
// Lower numbers sort earlier so conflicts and active local work always appear above missing or clean checkouts.
func RepoPriority(r workspace.Repository) int {
	if r.IsLazyUncloned() || r.IsScanDeferred() {
		return priorityLazy
	}
	if r.HasInspectProblem() || r.HasLinkProblem() || r.Conflicts > 0 || r.Operation != "" || (r.Ahead > 0 && r.Behind > 0) {
		return priorityBlocked
	}
	if r.IsDirLink() {
		if r.Missing {
			return priorityWarn
		}
		return priorityClean
	}
	if r.Staged || r.Changes > 0 {
		return priorityDirty
	}
	if r.Ahead > 0 || r.Behind > 0 || r.PointerChanged {
		return prioritySync
	}
	noUpstream := (r.Kind != "submodule" || r.Target != "") && r.Upstream == ""
	wrongTarget := r.Target == "." || (r.Target != "" && r.Branch != r.Target)
	if r.Missing || noUpstream || wrongTarget || r.Blocker() != "" {
		return priorityWarn
	}
	return priorityClean
}

// IsNoteworthyRepo reports whether r has any active change, sync delta, warning, or blocker.
func IsNoteworthyRepo(r workspace.Repository) bool {
	return RepoPriority(r) < priorityClean
}

// SortReposByPriority returns a stably sorted copy of repos ordered by urgency tier ascending,
// preserving existing path order within each tier.
func SortReposByPriority(repos []workspace.Repository) []workspace.Repository {
	out := append([]workspace.Repository(nil), repos...)
	sort.SliceStable(out, func(i, j int) bool {
		return RepoPriority(out[i]) < RepoPriority(out[j])
	})
	return out
}

// SortSummaryRows sorts overview/dashboard rows in place by urgency tier ascending while
// preserving deterministic path order within each tier.
func SortSummaryRows(rows []SummaryRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		return RepoPriority(rows[i].Repo) < RepoPriority(rows[j].Repo)
	})
}

type uiPalette struct {
	enabled bool
	title   lipgloss.Style
	header  lipgloss.Style
	dim     lipgloss.Style
	danger  lipgloss.Style
	warn    lipgloss.Style
	staged  lipgloss.Style
	sync    lipgloss.Style
	ok      lipgloss.Style
}

// UnwrapWriter peels off transparent io.Writer wrappers (such as telemetry.CountingWriter)
// that implement Unwrap() io.Writer so callers can inspect the underlying terminal/file.
func UnwrapWriter(w io.Writer) io.Writer {
	for {
		u, ok := w.(interface{ Unwrap() io.Writer })
		if !ok {
			return w
		}
		next := u.Unwrap()
		if next == nil || next == w {
			return w
		}
		w = next
	}
}

// IsTTY reports whether w (or its unwrapped underlying writer) is an interactive terminal.
func IsTTY(w io.Writer) bool {
	f, ok := UnwrapWriter(w).(*os.File)
	if !ok {
		return false
	}
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

func writerIsTTY(w io.Writer) bool {
	return IsTTY(w)
}

// resolvePalette enables semantic ANSI coloring only on interactive TTYs (or when forced
// for tests) and disables it automatically for --plain, NO_COLOR, TERM=dumb, or mono theme.
func resolvePalette(out io.Writer, theme string, plain, forceColor bool) uiPalette {
	t := strings.ToLower(strings.TrimSpace(theme))
	if plain || t == "mono" || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return uiPalette{}
	}
	if !forceColor && !writerIsTTY(out) {
		return uiPalette{}
	}

	accentColor := "6"
	headerColor := "252"
	dimColor := "242"
	dangerColor := "196"
	warnColor := "214"
	stagedColor := "45"
	syncColor := "75"
	okColor := "42"

	switch t {
	case "dark":
		accentColor = "80"
		headerColor = "254"
		dimColor = "244"
		dangerColor = "203"
		warnColor = "221"
		stagedColor = "81"
		syncColor = "111"
		okColor = "78"
	case "light":
		accentColor = "25"
		headerColor = "236"
		dimColor = "244"
		dangerColor = "160"
		warnColor = "130"
		stagedColor = "30"
		syncColor = "26"
		okColor = "28"
	}

	r := lipgloss.NewRenderer(UnwrapWriter(out))
	if forceColor && r.ColorProfile() == termenv.Ascii {
		r.SetColorProfile(termenv.ANSI256)
	}

	return uiPalette{
		enabled: true,
		title:   r.NewStyle().Bold(true).Foreground(lipgloss.Color(accentColor)),
		header:  r.NewStyle().Bold(true).Foreground(lipgloss.Color(headerColor)),
		dim:     r.NewStyle().Foreground(lipgloss.Color(dimColor)),
		danger:  r.NewStyle().Bold(true).Foreground(lipgloss.Color(dangerColor)),
		warn:    r.NewStyle().Foreground(lipgloss.Color(warnColor)),
		staged:  r.NewStyle().Foreground(lipgloss.Color(stagedColor)),
		sync:    r.NewStyle().Foreground(lipgloss.Color(syncColor)),
		ok:      r.NewStyle().Bold(true).Foreground(lipgloss.Color(okColor)),
	}
}

func (p uiPalette) render(style lipgloss.Style, text string) string {
	if !p.enabled || text == "" {
		return text
	}
	return style.Render(text)
}

func (p uiPalette) styleStatus(r workspace.Repository, text string) string {
	if !p.enabled || text == "" {
		return text
	}
	switch RepoPriority(r) {
	case priorityBlocked:
		return p.danger.Render(text)
	case priorityDirty:
		if r.Staged && r.Changes == 0 {
			return p.staged.Render(text)
		}
		return p.warn.Render(text)
	case prioritySync:
		return p.sync.Render(text)
	case priorityWarn:
		return p.warn.Render(text)
	default:
		return p.dim.Render(text)
	}
}

func (p uiPalette) stylePath(r workspace.Repository, text string) string {
	if !p.enabled || text == "" {
		return text
	}
	switch RepoPriority(r) {
	case priorityBlocked:
		return p.danger.Render(text)
	case priorityClean, priorityLazy:
		return p.dim.Render(text)
	default:
		return text
	}
}
