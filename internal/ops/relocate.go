package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
)

const (
	relocationFailed   = "failed"
	relocationMoved    = "moved"
	relocationMove     = "move"
	relocationConflict = "conflict"
)

// RelocateOptions configures `agent-repos relocate`.
type RelocateOptions struct {
	From          []string
	Apply         bool
	WithWorktrees bool
	LeaveSymlink  bool
}

// Relocation records one source or manifest slot. Only moved entries need rollback.
type Relocation struct {
	Status           string   `json:"status"`
	Source           string   `json:"source,omitempty"`
	Destination      string   `json:"destination,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	Submodules       int      `json:"submodules,omitempty"`
	InsideWorktrees  int      `json:"insideWorktrees,omitempty"`
	OutsideWorktrees int      `json:"outsideWorktrees,omitempty"`
	Repaired         []string `json:"repaired,omitempty"`
	CompatSymlink    string   `json:"compatSymlink,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
	identity         string
	withWorktrees    bool
	leaveSymlink     bool
}

// RelocateReport retains completed moves even when a later rename fails.
type RelocateReport struct {
	Root    string       `json:"root"`
	DryRun  bool         `json:"dryRun"`
	Entries []Relocation `json:"entries"`
}

// RunRelocate matches external checkouts to direct manifest clones without registering them.
func RunRelocate(root string, from []string, apply bool) (RelocateReport, error) {
	return RunRelocateWithOptions(root, RelocateOptions{From: from, Apply: apply})
}

// RunRelocateWithOptions matches external checkouts to direct manifest clones with explicit options.
func RunRelocateWithOptions(root string, opts RelocateOptions) (RelocateReport, error) {
	var report RelocateReport
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return report, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return report, err
	}
	if err = gitx.Checkout(root); err != nil {
		return report, err
	}
	m, err := manifest.Load(root)
	if err != nil {
		return report, err
	}
	if len(opts.From) == 0 || len(m.Repos) == 0 {
		return report, errors.New("relocate requires --from and explicit manifest repositories")
	}
	children, err := m.Children(root)
	if err != nil {
		return report, err
	}
	sources, err := relocationSources(root, opts.From)
	if err != nil {
		return report, err
	}
	report.Root, report.DryRun = root, !opts.Apply
	targets := map[string]int{}
	for _, c := range children {
		if _, ok := m.Repos[c.Path]; ok {
			targets[remoteIdentity(c.URL)]++
		}
	}
	for _, c := range children {
		if _, ok := m.Repos[c.Path]; !ok {
			continue
		}
		id := remoteIdentity(c.URL)
		report.Entries = append(report.Entries, planSlot(root, c.Path, id, targets[id], sources[id], opts.WithWorktrees, opts.LeaveSymlink)...)
	}
	for id, paths := range sources {
		if targets[id] == 0 || id == "" {
			for _, src := range paths {
				report.Entries = append(report.Entries, Relocation{Status: "unknown", Source: src, Reason: "no unique supported origin in manifest"})
			}
		}
	}
	sortRelocations(report.Entries)
	if opts.Apply {
		err = report.apply()
	}
	return report, err
}

func planSlot(root, rel, id string, count int, sources []string, withWorktrees, leaveSymlink bool) []Relocation {
	row := Relocation{Destination: rel, identity: id, withWorktrees: withWorktrees, leaveSymlink: leaveSymlink, Status: "missing"}
	dst := filepath.Join(root, rel)
	switch {
	case id == "":
		row.Status, row.Reason = relocationConflict, "unsupported manifest URL"
		return []Relocation{row}
	case count > 1 || len(sources) > 1:
		row.Status, row.Reason = relocationConflict, "ambiguous source or destination"
	case !absent(dst):
		if len(sources) == 0 && checkoutIdentity(dst) == id {
			row.Status = "exists"
		} else {
			row.Status, row.Reason = relocationConflict, "destination occupied"
		}
	case len(sources) == 1:
		row.Status = relocationMove
		plan, err := inspectRelocation(root, sources[0], rel, id, withWorktrees)
		if err != nil {
			row.Status, row.Reason = relocationConflict, err.Error()
		} else {
			if plan != nil {
				row.Submodules = plan.submoduleCount
				row.InsideWorktrees = plan.insideWorktrees
				row.OutsideWorktrees = plan.outsideWorktrees
				row.Warnings = append([]string(nil), plan.warnings...)
			}
			if leaveSymlink {
				row.CompatSymlink = sources[0]
			}
		}
	}
	if len(sources) == 0 {
		return []Relocation{row}
	}
	rows := make([]Relocation, 0, len(sources))
	for _, src := range sources {
		row.Source = src
		rows = append(rows, row)
	}
	return rows
}

func (r *RelocateReport) apply() error {
	for i := range r.Entries {
		entry := &r.Entries[i]
		if entry.Status != relocationMove {
			continue
		}
		if err := entry.move(r.Root); err != nil {
			entry.Status, entry.Reason = relocationFailed, err.Error()
			return fmt.Errorf("relocate stopped at %q: %w", entry.Source, err)
		}
		entry.Status = relocationMoved
	}
	return nil
}

func (e *Relocation) move(root string) error {
	plan, err := inspectRelocation(root, e.Source, e.Destination, e.identity, e.withWorktrees)
	if err != nil {
		return err
	}
	dst := filepath.Join(root, e.Destination)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	if err := manifest.CheckPath(root, e.Destination); err != nil {
		return err
	}
	if err := renameExclusive(e.Source, dst); err != nil {
		return err
	}
	if err := e.applyRepair(dst, plan); err != nil {
		return err
	}
	if e.leaveSymlink {
		return e.createCompatSymlink(dst, plan)
	}
	return nil
}

func (e *Relocation) applyRepair(dst string, plan *relocationPlan) error {
	if plan == nil {
		return nil
	}
	e.Submodules = plan.submoduleCount
	e.InsideWorktrees = plan.insideWorktrees
	e.OutsideWorktrees = plan.outsideWorktrees
	e.Warnings = append([]string(nil), plan.warnings...)
	if !plan.needsRepair() {
		return nil
	}
	repaired, repairErr := plan.repair(dst)
	if repairErr == nil {
		e.Repaired = repaired
		return nil
	}
	if rbErr := plan.rollback(e.Source, dst); rbErr != nil {
		return fmt.Errorf("worktree repair failed (%w); rollback also failed (%w)", repairErr, rbErr)
	}
	return fmt.Errorf("worktree repair failed (rolled back to source): %w", repairErr)
}

func (e *Relocation) createCompatSymlink(dst string, plan *relocationPlan) error {
	// Create the compatibility symlink only AFTER worktree repair finishes so Git
	// never resolves old paths through the symlink during repair verification.
	if err := os.Symlink(dst, e.Source); err != nil {
		var rbErr error
		if plan != nil {
			rbErr = plan.rollback(e.Source, dst)
		} else {
			rbErr = renameExclusive(dst, e.Source)
		}
		if rbErr != nil {
			return fmt.Errorf("create compat symlink failed (%w); rollback also failed (%w)", err, rbErr)
		}
		return fmt.Errorf("create compat symlink failed (rolled back to source): %w", err)
	}
	e.CompatSymlink = e.Source
	return nil
}

func formatRelocationDetail(e Relocation) string {
	var meta []string
	if e.Submodules > 0 {
		meta = append(meta, fmt.Sprintf("submodules=%d", e.Submodules))
	}
	if e.InsideWorktrees > 0 || e.OutsideWorktrees > 0 {
		meta = append(meta, fmt.Sprintf("worktrees=%d inside/%d outside", e.InsideWorktrees, e.OutsideWorktrees))
	}
	if len(e.Repaired) > 0 {
		meta = append(meta, fmt.Sprintf("repaired=%d", len(e.Repaired)))
	}
	if e.CompatSymlink != "" {
		meta = append(meta, "compat-symlink")
	}
	if len(meta) == 0 {
		return e.Reason
	}
	tag := "[" + strings.Join(meta, ", ") + "]"
	if e.Reason == "" {
		return tag
	}
	return e.Reason + " " + tag
}

// RenderRelocateReport prints the plan or the actual partial/full result, never remote URLs.
func RenderRelocateReport(l i18n.Language, out io.Writer, r RelocateReport, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	if r.DryRun {
		fmt.Fprintln(out, l.T("relocate.preview"))
	} else {
		fmt.Fprintln(out, l.T("relocate.result"))
	}
	moved := false
	for _, e := range r.Entries {
		moved = moved || e.Status == relocationMoved
		fmt.Fprintf(out, "%-9s %q → %q  %s\n", strings.ToUpper(e.Status), e.Source, e.Destination, formatRelocationDetail(e))
		for _, w := range e.Warnings {
			fmt.Fprintf(out, "          warning: %s\n", w)
		}
	}
	if moved {
		fmt.Fprintln(out, l.T("relocate.sync"))
	}
	return nil
}
