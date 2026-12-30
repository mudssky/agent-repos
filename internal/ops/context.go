package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// DefaultContextMaxInstructionChars is the default character limit kept from a repository's
	// primary instruction file (AGENTS.md / CLAUDE.md) in `agent-repos context`.
	DefaultContextMaxInstructionChars = 6000
	// DefaultContextMaxSkills is the default maximum number of project-level skills shown per repo.
	DefaultContextMaxSkills = 20
	// DefaultContextMaxSkillDescChars is the default character limit kept per skill description.
	DefaultContextMaxSkillDescChars = compactSkillDescMaxRunes
	// DefaultContextRepoLimit is the default maximum number of repositories expanded in one call.
	DefaultContextRepoLimit = 3
	// maxInstructionReadBytes bounds raw file reading so abnormally huge files cannot exhaust memory.
	maxInstructionReadBytes = 512 * 1024
)

var repoInstructionCandidates = []string{
	"AGENTS.md",
	"CLAUDE.md",
}

// ContextOptions controls truncation bounds and policy filtering for `agent-repos context`.
// A zero value for MaxInstructionChars, MaxSkills, MaxSkillDescChars, or RepoLimit disables that cap.
type ContextOptions struct {
	MaxInstructionChars int
	MaxSkills           int
	MaxSkillDescChars   int
	RepoLimit           int
	Full                bool
	NoPolicy            bool
	Policy              *config.ContextPolicy
}

// DefaultContextOptions returns the built-in safe truncation defaults for `agent-repos context`.
func DefaultContextOptions() ContextOptions {
	return ContextOptions{
		MaxInstructionChars: DefaultContextMaxInstructionChars,
		MaxSkills:           DefaultContextMaxSkills,
		MaxSkillDescChars:   DefaultContextMaxSkillDescChars,
		RepoLimit:           DefaultContextRepoLimit,
	}
}

// RepoContextLimits records the effective truncation limits applied when building a context document.
type RepoContextLimits struct {
	MaxInstructionChars int `json:"maxInstructionChars"`
	MaxSkills           int `json:"maxSkills"`
	MaxSkillDescChars   int `json:"maxSkillDescChars"`
}

// RepoInstructionContext describes the primary instruction document loaded for a repository.
type RepoInstructionContext struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Truncated  bool   `json:"truncated,omitempty"`
	ReadCapped bool   `json:"readCapped,omitempty"`
	ShownChars int    `json:"shownChars"`
	TotalChars int    `json:"totalChars"`
	ShownLines int    `json:"shownLines"`
	TotalLines int    `json:"totalLines"`
	TotalBytes int64  `json:"totalBytes"`
}

// TruncatedFileNotice identifies a file whose content or summary was truncated so agents can
// read the original file directly when needed.
type TruncatedFileNotice struct {
	Repo       string `json:"repo"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	ShownChars int    `json:"shownChars,omitempty"`
	TotalChars int    `json:"totalChars,omitempty"`
	ShownLines int    `json:"shownLines,omitempty"`
	TotalLines int    `json:"totalLines,omitempty"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
	ReadCapped bool   `json:"readCapped,omitempty"`
}

// RepoInjectedContext describes one parent-workspace context block (inline text or file)
// injected for a child repository by workspace context.byPath policy.
type RepoInjectedContext struct {
	Source     string `json:"source"`
	Path       string `json:"path,omitempty"`
	Content    string `json:"content,omitempty"`
	Missing    bool   `json:"missing,omitempty"`
	Error      string `json:"error,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	ReadCapped bool   `json:"readCapped,omitempty"`
	ShownChars int    `json:"shownChars,omitempty"`
	TotalChars int    `json:"totalChars,omitempty"`
	ShownLines int    `json:"shownLines,omitempty"`
	TotalLines int    `json:"totalLines,omitempty"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
}

// SkippedSkillNotice records a project-level skill hidden by workspace context.excludeSkills policy.
type SkippedSkillNotice struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source"`
}

// RepoContextEntry holds the combined parent-injected context, instruction document, and L1
// project-level skill index collected for a single repository.
type RepoContextEntry struct {
	Repo                     string                  `json:"repo"`
	Desc                     string                  `json:"desc,omitempty"`
	Tags                     []string                `json:"tags,omitempty"`
	Missing                  bool                    `json:"missing,omitempty"`
	Injected                 []RepoInjectedContext   `json:"injected,omitempty"`
	Instructions             *RepoInstructionContext `json:"instructions,omitempty"`
	InstructionsSkipped      bool                    `json:"instructionsSkipped,omitempty"`
	InstructionsPolicySource string                  `json:"instructionsPolicySource,omitempty"`
	OtherInstructionFiles    []string                `json:"otherInstructionFiles,omitempty"`
	Skills                   []RepoSkillEntry        `json:"skills"`
	TotalSkills              int                     `json:"totalSkills"`
	ShownSkills              int                     `json:"shownSkills"`
	SkillsTruncated          bool                    `json:"skillsTruncated,omitempty"`
	SkillsHint               string                  `json:"skillsHint,omitempty"`
	SkillsSkipped            bool                    `json:"skillsSkipped,omitempty"`
	SkillsPolicySource       string                  `json:"skillsPolicySource,omitempty"`
	SkippedSkills            []SkippedSkillNotice    `json:"skippedSkills,omitempty"`
}

// RepoContextDocument is the structured result emitted by `agent-repos context`.
type RepoContextDocument struct {
	Root           string                `json:"root,omitempty"`
	Limits         RepoContextLimits     `json:"limits"`
	TotalRepos     int                   `json:"totalRepos"`
	ShownRepos     int                   `json:"shownRepos"`
	ReposTruncated bool                  `json:"reposTruncated,omitempty"`
	Hint           string                `json:"hint,omitempty"`
	Repos          []RepoContextEntry    `json:"repos"`
	TruncatedFiles []TruncatedFileNotice `json:"truncatedFiles,omitempty"`
}

// ContextRenderOptions controls how `agent-repos context` formats its output.
type ContextRenderOptions struct {
	AsJSON bool
}

// CollectRepoContext gathers each selected repository's primary instruction document
// (AGENTS.md preferred, falling back to CLAUDE.md) and project-level L1 skill metadata
// while enforcing bounded truncation and listing every truncated file path.
func CollectRepoContext(workspaceRoot string, repos []workspace.Repository, opts ContextOptions) RepoContextDocument {
	if opts.Full {
		opts.MaxInstructionChars = 0
		opts.MaxSkills = 0
		opts.MaxSkillDescChars = 0
	}
	sorted := sortContextRepos(repos)
	totalRepos := len(sorted)

	doc := RepoContextDocument{
		Root: workspaceRoot,
		Limits: RepoContextLimits{
			MaxInstructionChars: opts.MaxInstructionChars,
			MaxSkills:           opts.MaxSkills,
			MaxSkillDescChars:   opts.MaxSkillDescChars,
		},
		TotalRepos: totalRepos,
		Repos:      []RepoContextEntry{},
	}

	if opts.RepoLimit > 0 && len(sorted) > opts.RepoLimit {
		sorted = sorted[:opts.RepoLimit]
		doc.ReposTruncated = true
		doc.Hint = fmt.Sprintf(
			"... showing %d of %d repos (pass an exact repo path or --limit 0 to expand all)",
			opts.RepoLimit,
			totalRepos,
		)
	}

	for _, r := range sorted {
		entry, notices := collectSingleRepoContext(workspaceRoot, r, opts)
		doc.Repos = append(doc.Repos, entry)
		doc.TruncatedFiles = append(doc.TruncatedFiles, notices...)
	}
	doc.ShownRepos = len(doc.Repos)
	return doc
}

func sortContextRepos(repos []workspace.Repository) []workspace.Repository {
	sorted := make([]workspace.Repository, len(repos))
	copy(sorted, repos)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Path == "." && sorted[j].Path != "." {
			return true
		}
		if sorted[i].Path != "." && sorted[j].Path == "." {
			return false
		}
		return sorted[i].Path < sorted[j].Path
	})
	return sorted
}

func collectSingleRepoContext(
	workspaceRoot string,
	repo workspace.Repository,
	opts ContextOptions,
) (RepoContextEntry, []TruncatedFileNotice) {
	entry := RepoContextEntry{
		Repo:    repo.Path,
		Desc:    strings.TrimSpace(repo.Desc),
		Tags:    repo.Tags,
		Missing: repo.Missing,
		Skills:  []RepoSkillEntry{},
	}
	if repo.Missing || strings.TrimSpace(repo.Dir) == "" {
		return entry, nil
	}

	var repoPolicy *config.ResolvedRepoContextPolicy
	if !opts.NoPolicy && opts.Policy != nil && !opts.Policy.IsEmpty() {
		rp := opts.Policy.ResolveRepo(repo.Path)
		repoPolicy = &rp
	}

	var notices []TruncatedFileNotice
	if repoPolicy != nil && len(repoPolicy.Injections) > 0 {
		injected, injNotices := collectInjectedContext(workspaceRoot, repo.Path, repoPolicy.Injections, opts.MaxInstructionChars)
		entry.Injected = injected
		notices = append(notices, injNotices...)
	}

	if repoPolicy != nil && !repoPolicy.InstructionsEnabled {
		entry.InstructionsSkipped = true
		entry.InstructionsPolicySource = repoPolicy.InstructionsSource
	} else {
		inst, others, instNotice := readPrimaryInstruction(workspaceRoot, repo, opts.MaxInstructionChars)
		entry.Instructions = inst
		entry.OtherInstructionFiles = others
		if instNotice != nil {
			notices = append(notices, *instNotice)
		}
	}

	if repoPolicy != nil && !repoPolicy.SkillsEnabled {
		entry.SkillsSkipped = true
		entry.SkillsPolicySource = repoPolicy.SkillsSource
		return entry, notices
	}

	skills, totalSkills, skillsTruncated, skippedSkills, skillNotices := collectRepoContextSkills(workspaceRoot, repo, opts, repoPolicy)
	entry.Skills = skills
	entry.TotalSkills = totalSkills
	entry.ShownSkills = len(skills)
	entry.SkillsTruncated = skillsTruncated
	entry.SkippedSkills = skippedSkills
	if skillsTruncated {
		entry.SkillsHint = fmt.Sprintf(
			"... showing %d of %d skills (run `agent-repos skills --exact %s --limit 0` for full list)",
			len(skills),
			totalSkills,
			repo.Path,
		)
	}
	notices = append(notices, skillNotices...)
	return entry, notices
}

func collectInjectedContext(
	workspaceRoot, repoPath string,
	specs []config.ContextInjectionSpec,
	maxChars int,
) ([]RepoInjectedContext, []TruncatedFileNotice) {
	items := make([]RepoInjectedContext, 0, len(specs))
	var notices []TruncatedFileNotice
	for _, spec := range specs {
		if spec.File == "" {
			items = append(items, buildInlineInjectedContext(spec.Source, spec.Text, maxChars))
			continue
		}
		item, notice := loadInjectedFile(workspaceRoot, repoPath, spec.Source, spec.File, maxChars)
		items = append(items, item)
		if notice != nil {
			notices = append(notices, *notice)
		}
	}
	return items, notices
}

func buildInlineInjectedContext(source, raw string, maxChars int) RepoInjectedContext {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimRight(text, "\n")

	totalChars := utf8.RuneCountInString(text)
	totalLines := countTextLines(text)
	shown := text
	truncated := false
	if maxChars > 0 && totalChars > maxChars {
		shown = truncateTextAtLineBoundary(text, maxChars)
		truncated = true
	}
	return RepoInjectedContext{
		Source:     source,
		Content:    shown,
		Truncated:  truncated,
		ShownChars: utf8.RuneCountInString(shown),
		TotalChars: totalChars,
		ShownLines: countTextLines(shown),
		TotalLines: totalLines,
	}
}

func loadInjectedFile(
	workspaceRoot, repoPath, source, relPath string,
	maxChars int,
) (RepoInjectedContext, *TruncatedFileNotice) {
	fullPath, missing, err := resolveWorkspaceSafeFile(workspaceRoot, relPath)
	if missing {
		return RepoInjectedContext{
			Source:  source,
			Path:    relPath,
			Missing: true,
		}, nil
	}
	if err != nil {
		return RepoInjectedContext{
			Source: source,
			Path:   relPath,
			Error:  err.Error(),
		}, nil
	}
	inst, ok := loadInstructionFile(fullPath, relPath, maxChars)
	if !ok {
		return RepoInjectedContext{
			Source: source,
			Path:   relPath,
			Error:  "failed to read injected file",
		}, nil
	}
	item := RepoInjectedContext{
		Source:     source,
		Path:       inst.Path,
		Content:    inst.Content,
		Truncated:  inst.Truncated,
		ReadCapped: inst.ReadCapped,
		ShownChars: inst.ShownChars,
		TotalChars: inst.TotalChars,
		ShownLines: inst.ShownLines,
		TotalLines: inst.TotalLines,
		TotalBytes: inst.TotalBytes,
	}
	var notice *TruncatedFileNotice
	if inst.Truncated {
		notice = &TruncatedFileNotice{
			Repo:       repoPath,
			Path:       inst.Path,
			Kind:       "injected",
			ShownChars: inst.ShownChars,
			TotalChars: inst.TotalChars,
			ShownLines: inst.ShownLines,
			TotalLines: inst.TotalLines,
			TotalBytes: inst.TotalBytes,
			ReadCapped: inst.ReadCapped,
		}
	}
	return item, notice
}

func resolveWorkspaceSafeFile(workspaceRoot, relPath string) (fullPath string, missing bool, err error) {
	cleaned, err := manifest.ValidateContextInjectFile(relPath)
	if err != nil {
		return "", false, err
	}
	candidate := filepath.Join(workspaceRoot, filepath.FromSlash(cleaned))
	info, statErr := os.Stat(candidate)
	if os.IsNotExist(statErr) {
		return "", true, nil
	}
	if statErr != nil {
		return "", false, statErr
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("injected path is not a regular file: %s", cleaned)
	}
	realRoot, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		realRoot, err = filepath.Abs(workspaceRoot)
		if err != nil {
			return "", false, err
		}
	}
	realFile, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", false, err
	}
	relCheck, err := filepath.Rel(realRoot, realFile)
	if err != nil || !filepath.IsLocal(relCheck) || relCheck == "." || strings.HasPrefix(relCheck, "..") {
		return "", false, fmt.Errorf("injected file escapes workspace root: %s", cleaned)
	}
	return realFile, false, nil
}

func readPrimaryInstruction(
	workspaceRoot string,
	repo workspace.Repository,
	maxChars int,
) (*RepoInstructionContext, []string, *TruncatedFileNotice) {
	var primaryFile, primaryRel, primaryCanon string
	var others []string

	for _, name := range repoInstructionCandidates {
		candidate := filepath.Join(repo.Dir, name)
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		canon := canonicalSkillFileKey(candidate)
		rel := repoFileRelativeSlash(workspaceRoot, repo, name)
		if primaryFile == "" {
			primaryFile = candidate
			primaryRel = rel
			primaryCanon = canon
			continue
		}
		if canon != primaryCanon {
			others = append(others, rel)
		}
	}
	if primaryFile == "" {
		return nil, nil, nil
	}

	inst, ok := loadInstructionFile(primaryFile, primaryRel, maxChars)
	if !ok {
		return nil, others, nil
	}
	var notice *TruncatedFileNotice
	if inst.Truncated {
		notice = &TruncatedFileNotice{
			Repo:       repo.Path,
			Path:       inst.Path,
			Kind:       "instructions",
			ShownChars: inst.ShownChars,
			TotalChars: inst.TotalChars,
			ShownLines: inst.ShownLines,
			TotalLines: inst.TotalLines,
			TotalBytes: inst.TotalBytes,
			ReadCapped: inst.ReadCapped,
		}
	}
	return inst, others, notice
}

func loadInstructionFile(fullPath, relPath string, maxChars int) (*RepoInstructionContext, bool) {
	info, err := os.Stat(fullPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxInstructionReadBytes+1))
	if err != nil {
		return nil, false
	}
	readCapped := len(raw) > maxInstructionReadBytes
	if readCapped {
		raw = trimIncompleteUTF8Suffix(raw[:maxInstructionReadBytes])
	}

	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimRight(text, "\n")

	totalChars := utf8.RuneCountInString(text)
	totalLines := countTextLines(text)
	shown := text
	truncated := readCapped

	if maxChars > 0 && totalChars > maxChars {
		shown = truncateTextAtLineBoundary(text, maxChars)
		truncated = true
	}

	return &RepoInstructionContext{
		Path:       relPath,
		Content:    shown,
		Truncated:  truncated,
		ReadCapped: readCapped,
		ShownChars: utf8.RuneCountInString(shown),
		TotalChars: totalChars,
		ShownLines: countTextLines(shown),
		TotalLines: totalLines,
		TotalBytes: info.Size(),
	}, true
}

func collectRepoContextSkills(
	workspaceRoot string,
	repo workspace.Repository,
	opts ContextOptions,
	repoPolicy *config.ResolvedRepoContextPolicy,
) ([]RepoSkillEntry, int, bool, []SkippedSkillNotice, []TruncatedFileNotice) {
	all := scanRepoSkillDirs(workspaceRoot, repo, make(map[string]bool))
	var skipped []SkippedSkillNotice
	if repoPolicy != nil && len(repoPolicy.ExcludeRules) > 0 && len(all) > 0 {
		all, skipped = filterSkillsByPolicy(all, repoPolicy)
	}
	total := len(all)
	if total == 0 {
		return []RepoSkillEntry{}, 0, false, skipped, nil
	}

	skillsTruncated := false
	shown := all
	if opts.MaxSkills > 0 && total > opts.MaxSkills {
		shown = all[:opts.MaxSkills]
		skillsTruncated = true
	}

	result := make([]RepoSkillEntry, 0, len(shown))
	var notices []TruncatedFileNotice
	for _, sk := range shown {
		if opts.MaxSkillDescChars > 0 {
			origRunes := utf8.RuneCountInString(sk.Description)
			if origRunes > opts.MaxSkillDescChars {
				sk.Description = truncateRunes(sk.Description, opts.MaxSkillDescChars)
				notices = append(notices, TruncatedFileNotice{
					Repo:       repo.Path,
					Path:       sk.Path,
					Kind:       "skill_description",
					ShownChars: opts.MaxSkillDescChars,
					TotalChars: origRunes,
				})
			}
		}
		result = append(result, sk)
	}
	return result, total, skillsTruncated, skipped, notices
}

func repoFileRelativeSlash(workspaceRoot string, repo workspace.Repository, filename string) string {
	if workspaceRoot != "" && repo.Dir != "" {
		full := filepath.Join(repo.Dir, filename)
		if rel, err := filepath.Rel(workspaceRoot, full); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	if repo.Path == "." || repo.Path == "" {
		return filename
	}
	return repo.Path + "/" + filename
}

func trimIncompleteUTF8Suffix(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return b
}

func countTextLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// truncateTextAtLineBoundary trims text to at most maxChars runes, preferring a newline boundary
// when doing so preserves at least half of the character budget.
func truncateTextAtLineBoundary(s string, maxChars int) string {
	if maxChars <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	prefix := string(runes[:maxChars])
	if idx := strings.LastIndex(prefix, "\n"); idx > 0 {
		candidate := strings.TrimRight(prefix[:idx], "\n")
		if utf8.RuneCountInString(candidate)*2 >= maxChars {
			return candidate
		}
	}
	return strings.TrimRight(prefix, "\n")
}

// RenderRepoContext writes a repository context document in Markdown-friendly text or JSON format.
func RenderRepoContext(l i18n.Language, out io.Writer, doc RepoContextDocument, opts ContextRenderOptions) error {
	if opts.AsJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if len(doc.Repos) == 0 {
		if l == skillLangZH {
			_, err := fmt.Fprintln(out, "未匹配到目标仓库。")
			return err
		}
		_, err := fmt.Fprintln(out, "No matching repositories found.")
		return err
	}

	for idx, entry := range doc.Repos {
		if idx > 0 {
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
		}
		if err := renderRepoContextEntry(l, out, entry); err != nil {
			return err
		}
	}
	if len(doc.TruncatedFiles) > 0 {
		if err := renderTruncatedFilesSummary(l, out, doc.TruncatedFiles); err != nil {
			return err
		}
	}
	if doc.ReposTruncated && doc.Hint != "" {
		if _, err := fmt.Fprintf(out, "\n%s\n", doc.Hint); err != nil {
			return err
		}
	}
	return nil
}

func renderRepoContextEntry(l i18n.Language, out io.Writer, entry RepoContextEntry) error {
	if _, err := fmt.Fprintf(out, "# Context: %s\n", entry.Repo); err != nil {
		return err
	}
	if entry.Desc != "" {
		if _, err := fmt.Fprintf(out, "Desc: %s\n", entry.Desc); err != nil {
			return err
		}
	}
	if len(entry.Tags) > 0 {
		if _, err := fmt.Fprintf(out, "Tags: %s\n", strings.Join(entry.Tags, ", ")); err != nil {
			return err
		}
	}
	if entry.Missing {
		if l == skillLangZH {
			_, err := fmt.Fprintln(out, "Status: 未克隆（本地目录缺失）")
			return err
		}
		_, err := fmt.Fprintln(out, "Status: missing (not cloned locally)")
		return err
	}
	if err := renderRepoInjectedSection(l, out, entry.Injected); err != nil {
		return err
	}
	if err := renderRepoInstructionsSection(l, out, entry); err != nil {
		return err
	}
	return renderRepoContextSkillsSection(l, out, entry)
}

func renderRepoInjectedSection(l i18n.Language, out io.Writer, injected []RepoInjectedContext) error {
	for _, item := range injected {
		if err := renderRepoInjectedItem(l, out, item); err != nil {
			return err
		}
	}
	return nil
}

func renderRepoInjectedItem(l i18n.Language, out io.Writer, item RepoInjectedContext) error {
	headerLabel := item.Source
	if item.Path != "" {
		headerLabel = fmt.Sprintf("%s; %s", item.Path, item.Source)
	}
	if _, err := fmt.Fprintf(out, "\n## Workspace Context (%s)\n", headerLabel); err != nil {
		return err
	}
	if item.Missing {
		if l == skillLangZH {
			_, err := fmt.Fprintf(out, "[缺失: 注入文件不存在 — %s]\n", item.Path)
			return err
		}
		_, err := fmt.Fprintf(out, "[missing: injected file not found — %s]\n", item.Path)
		return err
	}
	if item.Error != "" {
		if l == skillLangZH {
			_, err := fmt.Fprintf(out, "[跳过: %s]\n", item.Error)
			return err
		}
		_, err := fmt.Fprintf(out, "[skipped: %s]\n", item.Error)
		return err
	}
	if item.Content != "" {
		if _, err := fmt.Fprintln(out, item.Content); err != nil {
			return err
		}
	}
	if item.Truncated {
		return renderInjectedTruncatedLine(l, out, item)
	}
	return nil
}

func renderInjectedTruncatedLine(l i18n.Language, out io.Writer, item RepoInjectedContext) error {
	if item.Path != "" {
		return renderInstructionTruncatedLine(l, out, &RepoInstructionContext{
			Path:       item.Path,
			Truncated:  item.Truncated,
			ReadCapped: item.ReadCapped,
			ShownChars: item.ShownChars,
			TotalChars: item.TotalChars,
			ShownLines: item.ShownLines,
			TotalLines: item.TotalLines,
			TotalBytes: item.TotalBytes,
		})
	}
	if l == skillLangZH {
		_, err := fmt.Fprintf(
			out,
			"[已裁剪: 展示 %d/%d 行（%d/%d 字符）— 加 --full 可查看完整注入内容]\n",
			item.ShownLines, item.TotalLines, item.ShownChars, item.TotalChars,
		)
		return err
	}
	_, err := fmt.Fprintf(
		out,
		"[truncated: showed %d/%d lines (%d/%d chars) — pass --full for full injected content]\n",
		item.ShownLines, item.TotalLines, item.ShownChars, item.TotalChars,
	)
	return err
}

func renderRepoInstructionsSection(l i18n.Language, out io.Writer, entry RepoContextEntry) error {
	if entry.InstructionsSkipped {
		if l == skillLangZH {
			_, err := fmt.Fprintf(out, "\nInstructions: 已跳过（被策略禁用: %s；加 --no-policy 可临时读取）\n", entry.InstructionsPolicySource)
			return err
		}
		_, err := fmt.Fprintf(out, "\nInstructions: skipped (disabled by config: %s; pass --no-policy to read)\n", entry.InstructionsPolicySource)
		return err
	}
	if entry.Instructions == nil {
		if l == skillLangZH {
			_, err := fmt.Fprintln(out, "\nInstructions: 无（未发现 AGENTS.md / CLAUDE.md）")
			return err
		}
		_, err := fmt.Fprintln(out, "\nInstructions: none (no AGENTS.md / CLAUDE.md found)")
		return err
	}

	inst := entry.Instructions
	if _, err := fmt.Fprintf(out, "\n## Instructions (%s)\n", inst.Path); err != nil {
		return err
	}
	if inst.Content != "" {
		if _, err := fmt.Fprintln(out, inst.Content); err != nil {
			return err
		}
	}
	if inst.Truncated {
		if err := renderInstructionTruncatedLine(l, out, inst); err != nil {
			return err
		}
	}
	if len(entry.OtherInstructionFiles) > 0 {
		joined := strings.Join(entry.OtherInstructionFiles, ", ")
		if l == skillLangZH {
			_, err := fmt.Fprintf(out, "[其他指令文件未展开: %s（按需直接读取）]\n", joined)
			return err
		}
		_, err := fmt.Fprintf(out, "[other instruction file(s) not loaded: %s (read directly if needed)]\n", joined)
		return err
	}
	return nil
}

func renderInstructionTruncatedLine(l i18n.Language, out io.Writer, inst *RepoInstructionContext) error {
	if inst.ReadCapped {
		if l == skillLangZH {
			_, err := fmt.Fprintf(
				out,
				"[已裁剪: 仅展示前 %d 行（%d 字符，原文件共 %d 字节超过读取上限）— 需要完整内容请直接读取 %s]\n",
				inst.ShownLines, inst.ShownChars, inst.TotalBytes, inst.Path,
			)
			return err
		}
		_, err := fmt.Fprintf(
			out,
			"[truncated: showed %d lines (%d chars; file size %d bytes exceeded read cap) — read %s for full content]\n",
			inst.ShownLines, inst.ShownChars, inst.TotalBytes, inst.Path,
		)
		return err
	}
	if l == skillLangZH {
		_, err := fmt.Fprintf(
			out,
			"[已裁剪: 展示 %d/%d 行（%d/%d 字符）— 需要完整内容请直接读取 %s 或加 --full]\n",
			inst.ShownLines, inst.TotalLines, inst.ShownChars, inst.TotalChars, inst.Path,
		)
		return err
	}
	_, err := fmt.Fprintf(
		out,
		"[truncated: showed %d/%d lines (%d/%d chars) — read %s directly or pass --full]\n",
		inst.ShownLines, inst.TotalLines, inst.ShownChars, inst.TotalChars, inst.Path,
	)
	return err
}

func renderRepoContextSkillsSection(l i18n.Language, out io.Writer, entry RepoContextEntry) error {
	if entry.SkillsSkipped {
		if l == skillLangZH {
			_, err := fmt.Fprintf(out, "\nSkills: 已跳过（被策略禁用: %s；加 --no-policy 可临时读取）\n", entry.SkillsPolicySource)
			return err
		}
		_, err := fmt.Fprintf(out, "\nSkills: skipped (disabled by config: %s; pass --no-policy to read)\n", entry.SkillsPolicySource)
		return err
	}
	if entry.TotalSkills == 0 {
		if l == skillLangZH {
			if _, err := fmt.Fprintln(out, "\nSkills: 无"); err != nil {
				return err
			}
		} else if _, err := fmt.Fprintln(out, "\nSkills: none"); err != nil {
			return err
		}
		return renderSkippedSkillsLine(l, out, entry.SkippedSkills)
	}

	count := strconv.Itoa(entry.TotalSkills)
	if entry.SkillsTruncated {
		count = fmt.Sprintf("%d/%d", entry.ShownSkills, entry.TotalSkills)
	}
	var header string
	if l == skillLangZH {
		header = fmt.Sprintf("\n## Skills (%s)（命中任务时直接读取对应 SKILL.md）\n", count)
	} else {
		header = fmt.Sprintf("\n## Skills (%s) (read matching SKILL.md directly)\n", count)
	}
	if _, err := io.WriteString(out, header); err != nil {
		return err
	}
	for _, sk := range entry.Skills {
		var err error
		if sk.Description != "" {
			_, err = fmt.Fprintf(out, "- %s: %s (%s)\n", sk.Name, sk.Description, sk.Path)
		} else {
			_, err = fmt.Fprintf(out, "- %s (%s)\n", sk.Name, sk.Path)
		}
		if err != nil {
			return err
		}
	}
	if entry.SkillsTruncated && entry.SkillsHint != "" {
		if _, err := fmt.Fprintln(out, entry.SkillsHint); err != nil {
			return err
		}
	}
	return renderSkippedSkillsLine(l, out, entry.SkippedSkills)
}

func renderSkippedSkillsLine(l i18n.Language, out io.Writer, skipped []SkippedSkillNotice) error {
	if len(skipped) == 0 {
		return nil
	}
	names := make([]string, 0, len(skipped))
	for _, sk := range skipped {
		names = append(names, sk.Name)
	}
	joined := strings.Join(names, ", ")
	if l == skillLangZH {
		_, err := fmt.Fprintf(out, "[已按策略屏蔽 %d 条 Skill: %s（加 --no-policy 查看全部）]\n", len(skipped), joined)
		return err
	}
	_, err := fmt.Fprintf(out, "[%d skill(s) skipped by policy: %s (pass --no-policy to show all)]\n", len(skipped), joined)
	return err
}

func renderTruncatedFilesSummary(l i18n.Language, out io.Writer, notices []TruncatedFileNotice) error {
	if l == skillLangZH {
		if _, err := fmt.Fprintln(out, "\n## 已裁剪文件（按需直接读取）"); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(out, "\n## Truncated Files (read directly if needed)"); err != nil {
			return err
		}
	}
	for _, n := range notices {
		var err error
		isDoc := n.Kind == "instructions" || n.Kind == "injected"
		switch {
		case isDoc && n.ReadCapped:
			_, err = fmt.Fprintf(out, "- %s (%s: %d chars / %d lines shown, total %d bytes)\n",
				n.Path, n.Kind, n.ShownChars, n.ShownLines, n.TotalBytes)
		case isDoc:
			_, err = fmt.Fprintf(out, "- %s (%s: %d/%d chars, lines 1-%d/%d)\n",
				n.Path, n.Kind, n.ShownChars, n.TotalChars, n.ShownLines, n.TotalLines)
		default:
			_, err = fmt.Fprintf(out, "- %s (%s: %d/%d chars)\n",
				n.Path, n.Kind, n.ShownChars, n.TotalChars)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
