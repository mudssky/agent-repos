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

// Relocation records one source or manifest slot. Only moved entries need rollback.
type Relocation struct {
	Status      string `json:"status"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Reason      string `json:"reason,omitempty"`
	identity    string
}

// RelocateReport retains completed moves even when a later rename fails.
type RelocateReport struct {
	Root    string       `json:"root"`
	DryRun  bool         `json:"dryRun"`
	Entries []Relocation `json:"entries"`
}

// RunRelocate matches external checkouts to direct manifest clones without registering them.
func RunRelocate(root string, from []string, apply bool) (RelocateReport, error) {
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
	if len(from) == 0 || len(m.Repos) == 0 {
		return report, errors.New("relocate requires --from and explicit manifest repositories")
	}
	children, err := m.Children(root)
	if err != nil {
		return report, err
	}
	sources, err := relocationSources(root, from)
	if err != nil {
		return report, err
	}
	report.Root, report.DryRun = root, !apply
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
		report.Entries = append(report.Entries, planSlot(root, c.Path, id, targets[id], sources[id])...)
	}
	for id, paths := range sources {
		if targets[id] == 0 || id == "" {
			for _, src := range paths {
				report.Entries = append(report.Entries, Relocation{Status: "unknown", Source: src, Reason: "no unique supported origin in manifest"})
			}
		}
	}
	sortRelocations(report.Entries)
	if apply {
		err = report.apply()
	}
	return report, err
}

func planSlot(root, rel, id string, count int, sources []string) []Relocation {
	row := Relocation{Destination: rel, identity: id, Status: "missing"}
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
		if err := checkRelocation(root, sources[0], rel, id); err != nil {
			row.Status, row.Reason = relocationConflict, err.Error()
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

func (e Relocation) move(root string) error {
	if err := checkRelocation(root, e.Source, e.Destination, e.identity); err != nil {
		return err
	}
	dst := filepath.Join(root, e.Destination)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	if err := manifest.CheckPath(root, e.Destination); err != nil {
		return err
	}
	return renameExclusive(e.Source, dst)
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
		fmt.Fprintf(out, "%-9s %q → %q  %s\n", strings.ToUpper(e.Status), e.Source, e.Destination, e.Reason)
	}
	if moved {
		fmt.Fprintln(out, l.T("relocate.sync"))
	}
	return nil
}
