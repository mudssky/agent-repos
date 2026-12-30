package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// maxSkillFrontmatterBytes caps how much of a SKILL.md header is read during L1 discovery
	// so large skill bodies are never loaded into memory when only name/description are needed.
	maxSkillFrontmatterBytes = 16 * 1024
	// compactSkillDescMaxRunes trims long descriptions in --compact mode to keep L1 index tight.
	compactSkillDescMaxRunes = 160
)

// RepoSkillSearchRoots defines the project-level skill directories scanned per repository,
// ordered by canonical priority so symlinked host mirrors (e.g. .claude/skills -> .agents/skills)
// deduplicate in favor of the canonical .agents/skills path.
var RepoSkillSearchRoots = []string{
	".agents/skills",
	".claude/skills",
	".codex/skills",
}

// RepoSkillEntry describes one discovered project-level skill (L1 progressive-loading metadata).
type RepoSkillEntry struct {
	Repo        string `json:"repo"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	Source      string `json:"source,omitempty"`
}

// RepoSkillsGroup groups discovered skills belonging to a single repository.
type RepoSkillsGroup struct {
	Repo   string           `json:"repo"`
	Skills []RepoSkillEntry `json:"skills"`
}

// RepoSkillsDocument is the structured result emitted by `agent-repos skills`.
type RepoSkillsDocument struct {
	Root            string            `json:"root,omitempty"`
	Total           int               `json:"total"`
	Shown           int               `json:"shown,omitempty"`
	Truncated       bool              `json:"truncated,omitempty"`
	Hint            string            `json:"hint,omitempty"`
	SkippedByPolicy int               `json:"skippedByPolicy,omitempty"`
	SkippedRepos    []string          `json:"skippedRepos,omitempty"`
	Repos           []RepoSkillsGroup `json:"repos"`
}

// CompactRepoSkill is the token-efficient flat entry emitted by `agent-repos skills --json --compact`.
type CompactRepoSkill struct {
	Repo        string `json:"repo"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
}

// CompactRepoSkillsDocument is the compact JSON projection of RepoSkillsDocument for AI agents.
type CompactRepoSkillsDocument struct {
	Total           int                `json:"total"`
	Shown           int                `json:"shown,omitempty"`
	Truncated       bool               `json:"truncated,omitempty"`
	Hint            string             `json:"hint,omitempty"`
	SkippedByPolicy int                `json:"skippedByPolicy,omitempty"`
	SkippedRepos    []string           `json:"skippedRepos,omitempty"`
	Skills          []CompactRepoSkill `json:"skills"`
}

// RepoSkillsRenderOptions controls how `agent-repos skills` formats its output.
type RepoSkillsRenderOptions struct {
	AsJSON  bool
	Compact bool
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// DiscoverRepoSkills scans selected repositories for project-level skills under
// RepoSkillSearchRoots, parsing only YAML frontmatter (name + description) and
// deduplicating symlinked SKILL.md targets.
func DiscoverRepoSkills(root string, repos []workspace.Repository, limit int) RepoSkillsDocument {
	return DiscoverRepoSkillsWithPolicy(root, repos, limit, nil)
}

// DiscoverRepoSkillsWithPolicy scans selected repositories while honoring an optional
// workspace ContextPolicy (skills: false and excludeSkills).
func DiscoverRepoSkillsWithPolicy(root string, repos []workspace.Repository, limit int, pol *config.ContextPolicy) RepoSkillsDocument {
	doc := RepoSkillsDocument{
		Root:  root,
		Repos: []RepoSkillsGroup{},
	}

	sorted := sortContextRepos(repos)
	seenReal := make(map[string]bool)
	var allGroups []RepoSkillsGroup
	total := 0

	for _, r := range sorted {
		if r.Missing || strings.TrimSpace(r.Dir) == "" {
			continue
		}
		skills, repoSkipped, skippedCount := discoverSingleRepoSkills(root, r, seenReal, pol)
		if repoSkipped {
			doc.SkippedRepos = append(doc.SkippedRepos, r.Path)
			continue
		}
		doc.SkippedByPolicy += skippedCount
		if len(skills) == 0 {
			continue
		}
		total += len(skills)
		allGroups = append(allGroups, RepoSkillsGroup{
			Repo:   r.Path,
			Skills: skills,
		})
	}

	doc.Total = total
	if limit > 0 && total > limit {
		doc.Truncated = true
		doc.Shown = limit
		doc.Hint = fmt.Sprintf("... showing %d of %d skills (use --limit 0, path, @group, or --tag to narrow scope)", limit, total)
		doc.Repos = sliceRepoSkillsGroups(allGroups, limit)
		return doc
	}

	doc.Repos = allGroups
	return doc
}

func discoverSingleRepoSkills(
	root string,
	r workspace.Repository,
	seenReal map[string]bool,
	pol *config.ContextPolicy,
) (skills []RepoSkillEntry, repoSkipped bool, skippedCount int) {
	var repoPolicy *config.ResolvedRepoContextPolicy
	if pol != nil && !pol.IsEmpty() {
		rp := pol.ResolveRepo(r.Path)
		repoPolicy = &rp
		if !rp.SkillsEnabled {
			return nil, true, 0
		}
	}
	skills = scanRepoSkillDirs(root, r, seenReal)
	if repoPolicy != nil && len(repoPolicy.ExcludeRules) > 0 && len(skills) > 0 {
		filtered, skipped := filterSkillsByPolicy(skills, repoPolicy)
		return filtered, false, len(skipped)
	}
	return skills, false, 0
}

func sliceRepoSkillsGroups(allGroups []RepoSkillsGroup, limit int) []RepoSkillsGroup {
	out := make([]RepoSkillsGroup, 0, len(allGroups))
	remaining := limit
	for _, g := range allGroups {
		if remaining <= 0 {
			break
		}
		if len(g.Skills) <= remaining {
			out = append(out, g)
			remaining -= len(g.Skills)
			continue
		}
		out = append(out, RepoSkillsGroup{
			Repo:   g.Repo,
			Skills: g.Skills[:remaining],
		})
		remaining = 0
	}
	return out
}

func filterSkillsByPolicy(skills []RepoSkillEntry, pol *config.ResolvedRepoContextPolicy) ([]RepoSkillEntry, []SkippedSkillNotice) {
	kept := make([]RepoSkillEntry, 0, len(skills))
	var skipped []SkippedSkillNotice
	for _, sk := range skills {
		if excluded, src := pol.ShouldExcludeSkill(sk.Name); excluded {
			skipped = append(skipped, SkippedSkillNotice{
				Name:   sk.Name,
				Path:   sk.Path,
				Source: src,
			})
			continue
		}
		kept = append(kept, sk)
	}
	return kept, skipped
}

func scanRepoSkillDirs(workspaceRoot string, repo workspace.Repository, seenReal map[string]bool) []RepoSkillEntry {
	var found []RepoSkillEntry
	for _, relRoot := range RepoSkillSearchRoots {
		baseDir := filepath.Join(repo.Dir, filepath.FromSlash(relRoot))
		info, err := os.Stat(baseDir)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(baseDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			skillDir := filepath.Join(baseDir, name)
			skillFile := filepath.Join(skillDir, "SKILL.md")
			fileInfo, statErr := os.Stat(skillFile)
			if statErr != nil || !fileInfo.Mode().IsRegular() {
				continue
			}
			canonicalKey := canonicalSkillFileKey(skillFile)
			if seenReal[canonicalKey] {
				continue
			}
			seenReal[canonicalKey] = true

			fm := readSkillFrontmatter(skillFile)
			skillName := strings.TrimSpace(fm.Name)
			if skillName == "" {
				skillName = name
			}
			desc := normalizeInlineText(fm.Description)
			relPath := workspaceRelativeSlash(workspaceRoot, repo, relRoot, name)
			found = append(found, RepoSkillEntry{
				Repo:        repo.Path,
				Name:        skillName,
				Description: desc,
				Path:        relPath,
				Source:      relRoot,
			})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Name != found[j].Name {
			return found[i].Name < found[j].Name
		}
		return found[i].Path < found[j].Path
	})
	return found
}

func canonicalSkillFileKey(skillFile string) string {
	if resolved, err := filepath.EvalSymlinks(skillFile); err == nil {
		return filepath.Clean(resolved)
	}
	if abs, err := filepath.Abs(skillFile); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(skillFile)
}

func workspaceRelativeSlash(workspaceRoot string, repo workspace.Repository, relRoot, skillDirName string) string {
	if workspaceRoot != "" && repo.Dir != "" {
		full := filepath.Join(repo.Dir, filepath.FromSlash(relRoot), skillDirName, "SKILL.md")
		if rel, err := filepath.Rel(workspaceRoot, full); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	if repo.Path == "." || repo.Path == "" {
		return relRoot + "/" + skillDirName + "/SKILL.md"
	}
	return repo.Path + "/" + relRoot + "/" + skillDirName + "/SKILL.md"
}

func readSkillFrontmatter(path string) skillFrontmatter {
	f, err := os.Open(path)
	if err != nil {
		return skillFrontmatter{}
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxSkillFrontmatterBytes))
	if err != nil || len(raw) == 0 {
		return skillFrontmatter{}
	}
	return parseSkillFrontmatterBytes(raw)
}

func parseSkillFrontmatterBytes(raw []byte) skillFrontmatter {
	// Strip optional UTF-8 BOM and normalize line endings.
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	if !strings.HasPrefix(text, "---\n") {
		return skillFrontmatter{}
	}
	rest := text[len("---\n"):]
	body, ok := extractFrontmatterBlock(rest)
	if !ok {
		return skillFrontmatter{}
	}

	var fm skillFrontmatter
	if err := yaml.Unmarshal([]byte(body), &fm); err == nil {
		if strings.TrimSpace(fm.Name) != "" || strings.TrimSpace(fm.Description) != "" {
			return fm
		}
	}
	return parseFrontmatterFallback(body)
}

func extractFrontmatterBlock(rest string) (string, bool) {
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			return strings.Join(lines[:i], "\n"), true
		}
	}
	return "", false
}

// parseFrontmatterFallback handles slightly non-standard YAML frontmatter (for example
// unquoted colons inside description values) so one malformed file never drops discovery.
func parseFrontmatterFallback(body string) skillFrontmatter {
	var fm skillFrontmatter
	lines := strings.Split(body, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k := strings.TrimSpace(key)
		v := strings.TrimSpace(val)
		if v == "|" || v == ">" || v == "|-" || v == ">-" || v == "" {
			var block []string
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(lines[j], " ") || strings.HasPrefix(lines[j], "\t") {
					block = append(block, strings.TrimSpace(lines[j]))
					i = j
					continue
				}
				if strings.TrimSpace(lines[j]) == "" {
					continue
				}
				break
			}
			v = strings.Join(block, " ")
		}
		v = trimSurroundingQuotes(v)
		switch k {
		case "name":
			if fm.Name == "" {
				fm.Name = v
			}
		case "description":
			if fm.Description == "" {
				fm.Description = v
			}
		}
	}
	return fm
}

func trimSurroundingQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func normalizeInlineText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

// RenderRepoSkills writes discovered project-level skills in text or JSON format.
func RenderRepoSkills(l i18n.Language, out io.Writer, doc RepoSkillsDocument, opts RepoSkillsRenderOptions) error {
	if opts.AsJSON {
		return renderRepoSkillsJSON(out, doc, opts.Compact)
	}
	if len(doc.Repos) == 0 {
		return renderRepoSkillsEmpty(l, out, doc)
	}
	if opts.Compact {
		return renderRepoSkillsCompactText(l, out, doc)
	}
	return renderRepoSkillsGroupedText(l, out, doc)
}

func renderRepoSkillsJSON(out io.Writer, doc RepoSkillsDocument, compact bool) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if !compact {
		return enc.Encode(doc)
	}
	flat := CompactRepoSkillsDocument{
		Total:           doc.Total,
		Shown:           doc.Shown,
		Truncated:       doc.Truncated,
		Hint:            doc.Hint,
		SkippedByPolicy: doc.SkippedByPolicy,
		SkippedRepos:    doc.SkippedRepos,
		Skills:          make([]CompactRepoSkill, 0, doc.Total),
	}
	for _, g := range doc.Repos {
		for _, sk := range g.Skills {
			flat.Skills = append(flat.Skills, CompactRepoSkill{
				Repo:        sk.Repo,
				Name:        sk.Name,
				Description: truncateRunes(sk.Description, compactSkillDescMaxRunes),
				Path:        sk.Path,
			})
		}
	}
	return enc.Encode(flat)
}

func renderRepoSkillsEmpty(l i18n.Language, out io.Writer, doc RepoSkillsDocument) error {
	if doc.SkippedByPolicy > 0 || len(doc.SkippedRepos) > 0 {
		if l == skillLangZH {
			_, err := fmt.Fprintf(
				out,
				"所选仓库中未发现可见的项目级 Skill（已按 context 策略跳过 %d 个仓库、%d 条 Skill；加 --no-policy 查看全部）。\n",
				len(doc.SkippedRepos), doc.SkippedByPolicy,
			)
			return err
		}
		_, err := fmt.Fprintf(
			out,
			"No visible project-level skills found (%d repo(s), %d skill(s) skipped by context policy; pass --no-policy to show all).\n",
			len(doc.SkippedRepos), doc.SkippedByPolicy,
		)
		return err
	}
	if l == skillLangZH {
		_, err := fmt.Fprintln(out, "所选仓库中未发现项目级 Skill。")
		return err
	}
	_, err := fmt.Fprintln(out, "No project-level skills found in selected repositories.")
	return err
}

func renderRepoSkillsPolicyFooter(l i18n.Language, out io.Writer, doc RepoSkillsDocument, leadingBlank bool) error {
	if doc.SkippedByPolicy == 0 && len(doc.SkippedRepos) == 0 {
		return nil
	}
	prefix := ""
	if leadingBlank {
		prefix = "\n"
	}
	if l == skillLangZH {
		_, err := fmt.Fprintf(
			out,
			"%s[已按 context 策略跳过 %d 个仓库、%d 条 Skill；加 --no-policy 查看全部]\n",
			prefix, len(doc.SkippedRepos), doc.SkippedByPolicy,
		)
		return err
	}
	_, err := fmt.Fprintf(
		out,
		"%s[%d repo(s), %d skill(s) skipped by context policy; pass --no-policy to show all]\n",
		prefix, len(doc.SkippedRepos), doc.SkippedByPolicy,
	)
	return err
}

func renderRepoSkillsCompactText(l i18n.Language, out io.Writer, doc RepoSkillsDocument) error {
	for _, g := range doc.Repos {
		for _, sk := range g.Skills {
			desc := truncateRunes(sk.Description, compactSkillDescMaxRunes)
			var err error
			if desc != "" {
				_, err = fmt.Fprintf(out, "[%s] %s — %s (%s)\n", sk.Repo, sk.Name, desc, sk.Path)
			} else {
				_, err = fmt.Fprintf(out, "[%s] %s (%s)\n", sk.Repo, sk.Name, sk.Path)
			}
			if err != nil {
				return err
			}
		}
	}
	if doc.Truncated && doc.Hint != "" {
		if _, err := fmt.Fprintln(out, doc.Hint); err != nil {
			return err
		}
	}
	return renderRepoSkillsPolicyFooter(l, out, doc, false)
}

func renderRepoSkillsGroupedText(l i18n.Language, out io.Writer, doc RepoSkillsDocument) error {
	for idx, g := range doc.Repos {
		if idx > 0 {
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
		}
		if err := renderRepoSkillGroupHeader(l, out, g); err != nil {
			return err
		}
		for _, sk := range g.Skills {
			if err := renderRepoSkillItem(out, sk); err != nil {
				return err
			}
		}
	}
	if doc.Truncated && doc.Hint != "" {
		if _, err := fmt.Fprintf(out, "\n%s\n", doc.Hint); err != nil {
			return err
		}
	}
	return renderRepoSkillsPolicyFooter(l, out, doc, true)
}

func renderRepoSkillGroupHeader(l i18n.Language, out io.Writer, g RepoSkillsGroup) error {
	if l == skillLangZH {
		_, err := fmt.Fprintf(out, "%s（%d 个 Skill）:\n", g.Repo, len(g.Skills))
		return err
	}
	noun := "skills"
	if len(g.Skills) == 1 {
		noun = "skill"
	}
	_, err := fmt.Fprintf(out, "%s (%d %s):\n", g.Repo, len(g.Skills), noun)
	return err
}

func renderRepoSkillItem(out io.Writer, sk RepoSkillEntry) error {
	if sk.Description != "" {
		if _, err := fmt.Fprintf(out, "  - %s: %s\n", sk.Name, sk.Description); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(out, "  - %s\n", sk.Name); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "    %s\n", sk.Path)
	return err
}
