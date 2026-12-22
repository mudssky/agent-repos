package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// CatalogStartMarker delimits the beginning of an auto-generated catalog block in Markdown files.
	CatalogStartMarker = "<!-- agent-repos:catalog:start -->"
	// CatalogEndMarker delimits the end of an auto-generated catalog block in Markdown files.
	CatalogEndMarker = "<!-- agent-repos:catalog:end -->"
)

// CatalogEntry represents a single repository row in a generated workspace catalog.
type CatalogEntry struct {
	Path     string   `json:"path"`
	Kind     string   `json:"kind"`
	Remote   string   `json:"remote,omitempty"`
	Platform string   `json:"platform,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Lazy     bool     `json:"lazy,omitempty"`
	Missing  bool     `json:"missing,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Desc     string   `json:"desc,omitempty"`
	URL      string   `json:"url,omitempty"`
}

// CatalogSection groups catalog entries under a top-level directory or nested hub heading.
type CatalogSection struct {
	Name    string         `json:"name"`
	Desc    string         `json:"desc,omitempty"`
	Entries []CatalogEntry `json:"entries"`
}

// CatalogDocument is the structured workspace catalog emitted by `agent-repos catalog`.
type CatalogDocument struct {
	Root      string           `json:"root"`
	Name      string           `json:"name"`
	Desc      string           `json:"desc,omitempty"`
	Total     int              `json:"total"`
	Shown     int              `json:"shown,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Hint      string           `json:"hint,omitempty"`
	Groups    []string         `json:"groups,omitempty"`
	Sections  []CatalogSection `json:"sections"`
}

// CompactCatalogEntry is the token-efficient per-repo entry emitted by `catalog --json --compact`.
type CompactCatalogEntry struct {
	Path string   `json:"path"`
	Desc string   `json:"desc,omitempty"`
	Tags []string `json:"tags,omitempty"`
	Lazy bool     `json:"lazy,omitempty"`
}

// CompactCatalogDocument is the compact JSON projection of CatalogDocument for AI agents.
type CompactCatalogDocument struct {
	Name      string                `json:"name"`
	Total     int                   `json:"total"`
	Shown     int                   `json:"shown,omitempty"`
	Truncated bool                  `json:"truncated,omitempty"`
	Hint      string                `json:"hint,omitempty"`
	Groups    []string              `json:"groups,omitempty"`
	Repos     []CompactCatalogEntry `json:"repos"`
}

// CatalogRenderOptions controls how `agent-repos catalog` serializes output.
type CatalogRenderOptions struct {
	WriteFile string
	AsJSON    bool
	Compact   bool
}

// CatalogWriteResult summarizes updating a Markdown file with a generated catalog block.
type CatalogWriteResult struct {
	File    string `json:"file"`
	Created bool   `json:"created,omitempty"`
	Updated bool   `json:"updated"`
}

func findNestedParents(repos []workspace.Repository) (map[string]workspace.Repository, map[string]bool) {
	repoByPath := make(map[string]workspace.Repository, len(repos))
	for _, r := range repos {
		repoByPath[r.Path] = r
	}
	nestedParents := map[string]bool{}
	for _, r := range repos {
		if r.Path == "." {
			continue
		}
		for cand := range repoByPath {
			if cand != "." && cand != r.Path && strings.HasPrefix(r.Path, cand+"/") {
				nestedParents[cand] = true
			}
		}
	}
	return repoByPath, nestedParents
}

func resolveCatalogSection(repoPath string, nestedParents map[string]bool, repoByPath map[string]workspace.Repository) (string, string) {
	bestParent := ""
	for cand := range nestedParents {
		if strings.HasPrefix(repoPath, cand+"/") && len(cand) > len(bestParent) {
			bestParent = cand
		}
	}
	if bestParent != "" {
		return bestParent, strings.TrimSpace(repoByPath[bestParent].Desc)
	}
	if idx := strings.IndexByte(repoPath, '/'); idx > 0 {
		return repoPath[:idx], ""
	}
	return "root", ""
}

// BuildCatalog organizes selected workspace repositories into deterministic catalog sections.
// Repositories under a nested parent repository (such as hubs/agent-hub/*) are grouped into
// their parent hub's section so multi-level workspaces stay readable.
func BuildCatalog(root string, w *workspace.Workspace, repos []workspace.Repository) CatalogDocument {
	doc := CatalogDocument{
		Root: root,
		Name: filepath.Base(root),
		Desc: strings.TrimSpace(w.RootDesc),
	}
	if len(w.Groups) > 0 {
		doc.Groups = make([]string, 0, len(w.Groups))
		for name := range w.Groups {
			doc.Groups = append(doc.Groups, name)
		}
		sort.Strings(doc.Groups)
	}

	repoByPath, nestedParents := findNestedParents(repos)
	sectionOrder := []string{}
	sectionMap := map[string]*CatalogSection{}
	ensureSection := func(name, desc string) *CatalogSection {
		if s, ok := sectionMap[name]; ok {
			if s.Desc == "" && desc != "" {
				s.Desc = desc
			}
			return s
		}
		s := &CatalogSection{Name: name, Desc: desc}
		sectionMap[name] = s
		sectionOrder = append(sectionOrder, name)
		return s
	}

	for _, r := range repos {
		if r.Path == "." {
			if doc.Desc == "" && strings.TrimSpace(r.Desc) != "" {
				doc.Desc = strings.TrimSpace(r.Desc)
			}
			continue
		}
		doc.Total++
		branch := r.Target
		if branch == "" {
			branch = r.Branch
		}
		entry := CatalogEntry{
			Path:     r.Path,
			Kind:     r.Kind,
			Remote:   r.Remote,
			Platform: manifest.DetectRemotePlatform(r.Remote, r.EffectiveURL()),
			Branch:   branch,
			Lazy:     r.Lazy,
			Missing:  r.Missing,
			Tags:     append([]string(nil), r.Tags...),
			Desc:     strings.TrimSpace(r.Desc),
			URL:      r.EffectiveURL(),
		}
		secName, secDesc := resolveCatalogSection(r.Path, nestedParents, repoByPath)
		sec := ensureSection(secName, secDesc)
		sec.Entries = append(sec.Entries, entry)
	}

	doc.Sections = make([]CatalogSection, 0, len(sectionOrder))
	for _, name := range sectionOrder {
		doc.Sections = append(doc.Sections, *sectionMap[name])
	}
	return doc
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func formatCatalogPathCell(e CatalogEntry) string {
	pathCell := "`" + escapeMDCell(e.Path) + "`"
	switch {
	case e.Lazy:
		return pathCell + " _(lazy)_"
	case e.Kind == "submodule":
		return pathCell + " _(submodule)_"
	case e.Kind == "discovered":
		return pathCell + " _(discovered)_"
	case e.Kind == "linked":
		return pathCell + " _(linked)_"
	default:
		return pathCell
	}
}

func renderCatalogSectionMarkdown(b *strings.Builder, l i18n.Language, sec CatalogSection, headers []string) {
	b.WriteString("\n### ")
	if sec.Name == "root" {
		b.WriteString(l.T("catalog.section.root"))
	} else {
		b.WriteString("`")
		b.WriteString(sec.Name)
		b.WriteString("/`")
	}
	fmt.Fprintf(b, " (%d)\n", len(sec.Entries))
	if sec.Desc != "" {
		b.WriteString("\n")
		b.WriteString(sec.Desc)
		b.WriteString("\n")
	}
	b.WriteString("\n| ")
	b.WriteString(strings.Join(headers, " | "))
	b.WriteString(" |\n| --- | --- | --- | --- | --- |\n")
	for _, e := range sec.Entries {
		remoteCell := e.Remote
		if remoteCell == "" {
			remoteCell = e.Platform
		}
		if remoteCell == "" {
			remoteCell = "-"
		}
		branchCell := e.Branch
		if branchCell == "" {
			branchCell = "-"
		}
		tagsCell := "-"
		if len(e.Tags) > 0 {
			quoted := make([]string, len(e.Tags))
			for i, t := range e.Tags {
				quoted[i] = "`" + escapeMDCell(t) + "`"
			}
			tagsCell = strings.Join(quoted, " ")
		}
		descCell := escapeMDCell(e.Desc)
		if descCell == "" {
			descCell = "-"
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n",
			formatCatalogPathCell(e), escapeMDCell(remoteCell), escapeMDCell(branchCell), tagsCell, descCell)
	}
}

// RenderCatalogMarkdown renders doc as GitHub-flavored Markdown tables grouped by section.
func RenderCatalogMarkdown(l i18n.Language, doc CatalogDocument) string {
	var b strings.Builder
	if doc.Desc != "" {
		b.WriteString(doc.Desc)
		b.WriteString("\n\n")
	}
	if doc.Total == 0 {
		b.WriteString(l.T("catalog.empty"))
		b.WriteString("\n")
		return b.String()
	}
	b.WriteString(l.Tf("catalog.summary", doc.Total, len(doc.Sections)))
	b.WriteString("\n")

	headers := []string{
		l.T("catalog.col.path"),
		l.T("catalog.col.remote"),
		l.T("catalog.col.branch"),
		l.T("catalog.col.tags"),
		l.T("catalog.col.desc"),
	}
	for _, sec := range doc.Sections {
		renderCatalogSectionMarkdown(&b, l, sec, headers)
	}
	return b.String()
}

// WriteCatalogFile updates or appends the delimited catalog block in filePath atomically.
func WriteCatalogFile(filePath, markdown string) (CatalogWriteResult, error) {
	block := CatalogStartMarker + "\n" + strings.TrimRight(markdown, "\n") + "\n" + CatalogEndMarker + "\n"
	existing, err := os.ReadFile(filePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return CatalogWriteResult{}, err
		}
		if err := os.MkdirAll(filepath.Dir(filePath), 0o750); err != nil {
			return CatalogWriteResult{}, err
		}
		if err := gitx.AtomicWriteFile(filePath, []byte(block), 0o644); err != nil {
			return CatalogWriteResult{}, err
		}
		return CatalogWriteResult{File: filePath, Created: true, Updated: true}, nil
	}

	raw := string(existing)
	startIdx := strings.Index(raw, CatalogStartMarker)
	endIdx := strings.Index(raw, CatalogEndMarker)
	var next string
	switch {
	case startIdx >= 0 && endIdx > startIdx:
		afterEnd := endIdx + len(CatalogEndMarker)
		if afterEnd < len(raw) && raw[afterEnd] == '\r' {
			afterEnd++
		}
		if afterEnd < len(raw) && raw[afterEnd] == '\n' {
			afterEnd++
		}
		next = raw[:startIdx] + block + raw[afterEnd:]
	case startIdx >= 0 || endIdx >= 0:
		return CatalogWriteResult{}, fmt.Errorf("%s: mismatched catalog markers; expected both %s and %s", filePath, CatalogStartMarker, CatalogEndMarker)
	default:
		sep := "\n\n"
		if strings.HasSuffix(raw, "\n\n") || raw == "" {
			sep = ""
		} else if strings.HasSuffix(raw, "\n") {
			sep = "\n"
		}
		next = raw + sep + block
	}
	if next == raw {
		return CatalogWriteResult{File: filePath, Updated: false}, nil
	}
	if err := gitx.AtomicWriteFile(filePath, []byte(next), 0o644); err != nil {
		return CatalogWriteResult{}, err
	}
	return CatalogWriteResult{File: filePath, Updated: true}, nil
}

// BuildCompactCatalog converts a full CatalogDocument into a token-efficient compact JSON payload.
func BuildCompactCatalog(doc CatalogDocument) CompactCatalogDocument {
	entries := make([]CompactCatalogEntry, 0, doc.Total)
	for _, sec := range doc.Sections {
		for _, e := range sec.Entries {
			entries = append(entries, CompactCatalogEntry{
				Path: e.Path,
				Desc: e.Desc,
				Tags: e.Tags,
				Lazy: e.Lazy,
			})
		}
	}
	return CompactCatalogDocument{
		Name:      doc.Name,
		Total:     doc.Total,
		Shown:     doc.Shown,
		Truncated: doc.Truncated,
		Hint:      doc.Hint,
		Groups:    doc.Groups,
		Repos:     entries,
	}
}

// RenderCatalogOutput writes catalog results to out in Markdown or JSON form,
// optionally updating a target Markdown file when writeFile is non-empty.
func RenderCatalogOutput(l i18n.Language, out io.Writer, doc CatalogDocument, writeFile string, asJSON bool) error {
	return RenderCatalogOutputWithOptions(l, out, doc, CatalogRenderOptions{
		WriteFile: writeFile,
		AsJSON:    asJSON,
	})
}

// RenderCatalogOutputWithOptions writes catalog results with optional compact JSON projection.
func RenderCatalogOutputWithOptions(l i18n.Language, out io.Writer, doc CatalogDocument, opts CatalogRenderOptions) error {
	md := RenderCatalogMarkdown(l, doc)
	if doc.Truncated && doc.Hint != "" && opts.WriteFile == "" {
		md += "\n" + doc.Hint + "\n"
	}
	if opts.WriteFile != "" {
		return renderCatalogWriteFile(l, out, doc, md, opts)
	}
	if opts.AsJSON {
		return encodeCatalogJSON(out, catalogPayload(doc, opts.Compact))
	}
	_, err := io.WriteString(out, md)
	return err
}

func catalogPayload(doc CatalogDocument, compact bool) any {
	if compact {
		return BuildCompactCatalog(doc)
	}
	return doc
}

func encodeCatalogJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func renderCatalogWriteFile(l i18n.Language, out io.Writer, doc CatalogDocument, md string, opts CatalogRenderOptions) error {
	res, err := WriteCatalogFile(opts.WriteFile, md)
	if err != nil {
		return err
	}
	if opts.AsJSON {
		return encodeCatalogJSON(out, map[string]any{
			"write":   res,
			"catalog": catalogPayload(doc, opts.Compact),
		})
	}
	if res.Updated {
		fmt.Fprintf(out, l.T("catalog.written"), res.File, doc.Total)
	} else {
		fmt.Fprintf(out, l.T("catalog.unchanged"), res.File)
	}
	return nil
}
