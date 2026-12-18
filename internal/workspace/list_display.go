package workspace

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/i18n"
)

const (
	// ShowModeSummary collapses low-noise repositories (such as missing/uncloned) into a single footer line.
	ShowModeSummary = "summary"
	// ShowModeAll expands all repositories inline without folding.
	ShowModeAll = "all"
	// ShowModeHide suppresses folded low-noise repositories and their footer summary line.
	ShowModeHide = "hide"
)

// ListRenderOptions controls unified folding and verbosity for CLI repository lists and execution reports.
type ListRenderOptions struct {
	Verbose         bool
	ShowAll         bool
	ShowMissing     string // "summary" (default), "all", or "hide"
	StreamedResults bool   // When true, highlighted per-repo result lines were already streamed live to the terminal.
}

// ResolveShowMode normalizes a ui.showMissing / ui.showClean value with fallback.
func ResolveShowMode(raw, fallback string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case ShowModeSummary, ShowModeAll, ShowModeHide:
		return strings.TrimSpace(strings.ToLower(raw))
	default:
		return fallback
	}
}

// EffectiveMissingMode returns the active display mode for uncloned/missing repositories.
// Explicit --verbose or --all always expands missing entries; otherwise ShowMissing applies.
func (o ListRenderOptions) EffectiveMissingMode() string {
	if o.Verbose || o.ShowAll {
		return ShowModeAll
	}
	return ResolveShowMode(o.ShowMissing, ShowModeSummary)
}

// ShouldHideMissing reports whether missing repositories and their footer summary should be omitted.
func (o ListRenderOptions) ShouldHideMissing() bool {
	return o.EffectiveMissingMode() == ShowModeHide
}

// ShouldExpandMissing reports whether individual missing repository paths should be listed.
func (o ListRenderOptions) ShouldExpandMissing() bool {
	return o.EffectiveMissingMode() == ShowModeAll
}

// ResultPriority returns the canonical sort priority for repository execution statuses
// so failures and actionable items always appear above successful or skipped rows.
func ResultPriority(status string) int {
	switch status {
	case resultStatusFailed:
		return 0
	case "timed_out":
		return 1
	case "canceled":
		return 2
	case resultStatusBlocked:
		return 3
	case resultStatusNotRun:
		return 4
	case resultStatusSucceeded:
		return 5
	case resultStatusPlanned:
		return 6
	case resultStatusSkipped:
		return 7
	default:
		return 8
	}
}

// RenderFoldedMissing writes a unified footer summary for skipped uncloned/missing repositories,
// optionally expanding sorted paths underneath when opts requests expansion (-v / --all / showMissing=all).
func RenderFoldedMissing(l i18n.Language, out io.Writer, paths []string, opts ListRenderOptions) {
	if len(paths) == 0 || opts.ShouldHideMissing() {
		return
	}
	sorted := sortedUniquePaths(paths)
	if opts.ShouldExpandMissing() {
		fmt.Fprintf(out, l.T("list.folded_missing_expanded"), len(sorted))
		for _, p := range sorted {
			fmt.Fprintf(out, "      %s\n", p)
		}
		return
	}
	fmt.Fprintf(out, l.T("list.folded_missing"), len(sorted))
}

// RenderFoldedSkipped writes a unified footer summary for non-missing skipped repository groups
// (such as lazy checkouts, missing scripts, or not-run items), expanding paths only under -v / --all.
func RenderFoldedSkipped(l i18n.Language, out io.Writer, reason string, paths []string, opts ListRenderOptions) {
	if len(paths) == 0 {
		return
	}
	sorted := sortedUniquePaths(paths)
	if opts.Verbose || opts.ShowAll {
		fmt.Fprintf(out, l.T("list.folded_skipped_expanded"), len(sorted), reason)
		for _, p := range sorted {
			fmt.Fprintf(out, "      %s\n", p)
		}
		return
	}
	fmt.Fprintf(out, l.T("list.folded_skipped"), len(sorted), reason)
}

func sortedUniquePaths(paths []string) []string {
	out := slices.Clone(paths)
	slices.Sort(out)
	return slices.Compact(out)
}
