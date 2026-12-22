package ops

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
)

//go:embed skilldata/SKILL.md skilldata/SKILL.zh-CN.md skilldata/references/*.md skilldata/references-zh-CN/*.md
var embeddedSkills embed.FS

// SkillName is the canonical directory name for the bundled agent-repos skill.
const (
	SkillName   = "agent-repos"
	skillLangZH = "zh-CN"
)

// SkillContent returns the canonical language ("en" or "zh-CN") and embedded SKILL.md bytes.
func SkillContent(lang i18n.Language) (string, []byte, error) {
	if lang == skillLangZH {
		data, err := embeddedSkills.ReadFile("skilldata/SKILL.zh-CN.md")
		return skillLangZH, data, err
	}
	data, err := embeddedSkills.ReadFile("skilldata/SKILL.md")
	return "en", data, err
}

// SkillFiles returns the canonical language ("en" or "zh-CN") and the complete relative file
// map to install under `<skillsBaseDir>/agent-repos/` (SKILL.md + references/*.md).
func SkillFiles(lang i18n.Language) (string, map[string][]byte, error) {
	canon, skillBytes, err := SkillContent(lang)
	if err != nil {
		return "", nil, err
	}
	files := map[string][]byte{
		"SKILL.md": skillBytes,
	}
	refDir := "skilldata/references"
	if canon == skillLangZH {
		refDir = "skilldata/references-zh-CN"
	}
	entries, err := fs.ReadDir(embeddedSkills, refDir)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		data, rerr := embeddedSkills.ReadFile(path.Join(refDir, entry.Name()))
		if rerr != nil {
			return "", nil, rerr
		}
		files[path.Join("references", entry.Name())] = data
	}
	return canon, files, nil
}

// SkillInstallOptions configures `agent-repos skill install`.
type SkillInstallOptions struct {
	Root   string
	Global bool
	Dir    string // Optional custom skills base directory (overrides Global and Root)
	Lang   i18n.Language
	Force  bool
	DryRun bool
}

// SkillInstallReport summarizes the planned or completed `agent-repos skill install`.
type SkillInstallReport struct {
	DryRun       bool     `json:"dryRun"`
	Scope        string   `json:"scope"` // global, workspace, custom
	Lang         string   `json:"lang"`
	SkillFile    string   `json:"skillFile"`
	Files        []string `json:"files,omitempty"`
	Status       string   `json:"status"` // installed, updated, unchanged
	ClaudeLink   string   `json:"claudeLink,omitempty"`
	ClaudeLinked bool     `json:"claudeLinked,omitempty"`
	ClaudeCopied bool     `json:"claudeCopied,omitempty"`
	ReplacedLink bool     `json:"replacedSymlink,omitempty"`
}

// SkillLocationStatus reports installation state for a single skill location.
type SkillLocationStatus struct {
	Scope      string `json:"scope"` // global or workspace
	SkillFile  string `json:"skillFile"`
	Installed  bool   `json:"installed"`
	Symlink    string `json:"symlink,omitempty"`
	Lang       string `json:"lang,omitempty"` // en, zh-CN, or custom
	UpToDate   bool   `json:"upToDate"`
	ClaudeLink string `json:"claudeLink,omitempty"`
}

// SkillStatusReport summarizes bundled skill availability and installed locations.
type SkillStatusReport struct {
	DefaultLang string                `json:"defaultLang"`
	Languages   []string              `json:"languages"`
	Locations   []SkillLocationStatus `json:"locations"`
}

func globalSkillsBaseDir() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills"), nil
}

func normalizeLF(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func skillTreeMatches(skillDir string, expected map[string][]byte) bool {
	for rel, want := range expected {
		got, err := os.ReadFile(filepath.Join(skillDir, filepath.FromSlash(rel)))
		if err != nil {
			return false
		}
		if !bytes.Equal(normalizeLF(got), normalizeLF(want)) {
			return false
		}
	}
	// Check for stale files inside references/ that are no longer part of the bundle.
	refDir := filepath.Join(skillDir, "references")
	entries, err := os.ReadDir(refDir)
	if err == nil {
		for _, entry := range entries {
			rel := path.Join("references", entry.Name())
			if _, ok := expected[rel]; !ok {
				return false
			}
		}
	}
	return true
}

func detectInstalledSkillTree(skillDir string) (string, bool) {
	_, enFiles, _ := SkillFiles("en")
	_, zhFiles, _ := SkillFiles(skillLangZH)
	if skillTreeMatches(skillDir, enFiles) {
		return "en", true
	}
	if skillTreeMatches(skillDir, zhFiles) {
		return skillLangZH, true
	}
	// Fall back to identifying language from SKILL.md so outdated trees still report their language.
	if data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md")); err == nil {
		norm := normalizeLF(data)
		if bytes.Equal(norm, normalizeLF(enFiles["SKILL.md"])) {
			return "en", false
		}
		if bytes.Equal(norm, normalizeLF(zhFiles["SKILL.md"])) {
			return skillLangZH, false
		}
	}
	return "custom", false
}

func writeSkillTree(skillDir string, files map[string][]byte) error {
	if err := os.MkdirAll(skillDir, 0o750); err != nil {
		return err
	}
	relPaths := sortedKeys(files)
	for _, rel := range relPaths {
		dst := filepath.Join(skillDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		if err := gitx.AtomicWriteFile(dst, files[rel], 0o644); err != nil {
			return err
		}
	}
	// Clean up stale files in references/ left over from earlier versions.
	refDir := filepath.Join(skillDir, "references")
	if entries, err := os.ReadDir(refDir); err == nil {
		for _, entry := range entries {
			rel := path.Join("references", entry.Name())
			if _, ok := files[rel]; !ok {
				_ = os.RemoveAll(filepath.Join(refDir, entry.Name()))
			}
		}
	}
	return nil
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

type claudeSkillSyncPlan struct {
	linkPath         string
	linkTarget       string
	shouldLink       bool
	shouldSyncCopied bool
}

func planClaudeSkillSync(scope, claudeSkillsDir string, files map[string][]byte) claudeSkillSyncPlan {
	if scope != "global" || claudeSkillsDir == "" {
		return claudeSkillSyncPlan{}
	}
	cInfo, cerr := os.Stat(claudeSkillsDir)
	if cerr != nil || !cInfo.IsDir() {
		return claudeSkillSyncPlan{}
	}
	plan := claudeSkillSyncPlan{
		linkPath:   filepath.Join(claudeSkillsDir, SkillName),
		linkTarget: filepath.Join("..", "..", ".agents", "skills", SkillName),
	}
	lInfo, lerr := os.Lstat(plan.linkPath)
	switch {
	case errors.Is(lerr, os.ErrNotExist):
		plan.shouldLink = true
	case lerr == nil && lInfo.Mode()&os.ModeSymlink != 0:
		if cur, _ := os.Readlink(plan.linkPath); cur != plan.linkTarget {
			plan.shouldLink = true
		}
	case lerr == nil && lInfo.IsDir():
		if !skillTreeMatches(plan.linkPath, files) {
			plan.shouldSyncCopied = true
		}
	}
	return plan
}

func applyClaudeSkillSync(plan claudeSkillSyncPlan, files map[string][]byte, rep *SkillInstallReport) error {
	if plan.shouldLink {
		_ = os.Remove(plan.linkPath)
		if err := os.Symlink(plan.linkTarget, plan.linkPath); err != nil {
			if cpErr := writeSkillTree(plan.linkPath, files); cpErr != nil {
				return fmt.Errorf("copy Claude Code skill %s (symlink failed: %w): %w", plan.linkPath, err, cpErr)
			}
			rep.ClaudeLinked = false
			rep.ClaudeCopied = true
		}
		return nil
	}
	if plan.shouldSyncCopied {
		if cpErr := writeSkillTree(plan.linkPath, files); cpErr != nil {
			return fmt.Errorf("sync copied Claude Code skill %s: %w", plan.linkPath, cpErr)
		}
	}
	return nil
}

func resolveSkillInstallScope(opts SkillInstallOptions) (baseDir, claudeSkillsDir, scope string, err error) {
	switch {
	case strings.TrimSpace(opts.Dir) != "":
		abs, absErr := filepath.Abs(strings.TrimSpace(opts.Dir))
		return abs, "", "custom", absErr
	case opts.Global:
		base, claudeDir, gErr := globalSkillsBaseDir()
		return base, claudeDir, "global", gErr
	default:
		if strings.TrimSpace(opts.Root) == "" {
			return "", "", "", errors.New("workspace root is required for project-local install; pass --global or --dir")
		}
		return filepath.Join(opts.Root, ".agents", "skills"), "", "workspace", nil
	}
}

// RunSkillInstall writes the bundled SKILL.md and references/*.md in the requested language
// into the workspace, user-global (~/.agents/skills/agent-repos/), or custom skills directory.
func RunSkillInstall(opts SkillInstallOptions) (SkillInstallReport, error) {
	canonLang, files, err := SkillFiles(opts.Lang)
	if err != nil {
		return SkillInstallReport{}, err
	}
	baseDir, claudeSkillsDir, scope, err := resolveSkillInstallScope(opts)
	if err != nil {
		return SkillInstallReport{}, err
	}

	skillDir := filepath.Join(baseDir, SkillName)
	skillFile := filepath.Join(skillDir, "SKILL.md")

	rep := SkillInstallReport{
		DryRun:    opts.DryRun,
		Scope:     scope,
		Lang:      canonLang,
		SkillFile: skillFile,
		Files:     sortedKeys(files),
	}

	replacedSymlink := false
	if info, lerr := os.Lstat(skillDir); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		if !opts.Force {
			target, _ := os.Readlink(skillDir)
			return SkillInstallReport{}, fmt.Errorf("%s is a symlink (-> %s); pass --force to replace it with an installed copy", skillDir, target)
		}
		replacedSymlink = true
		rep.ReplacedLink = true
	}

	_, statErr := os.Stat(skillFile)
	switch {
	case statErr == nil && !replacedSymlink && skillTreeMatches(skillDir, files):
		rep.Status = "unchanged"
	case statErr == nil:
		rep.Status = "updated"
	default:
		rep.Status = "installed"
	}

	claudePlan := planClaudeSkillSync(scope, claudeSkillsDir, files)
	if claudePlan.shouldLink {
		rep.ClaudeLink = claudePlan.linkPath
		rep.ClaudeLinked = true
	} else if claudePlan.shouldSyncCopied {
		rep.ClaudeLink = claudePlan.linkPath
		rep.ClaudeCopied = true
	}

	if opts.DryRun {
		return rep, nil
	}

	if replacedSymlink {
		if err := os.Remove(skillDir); err != nil {
			return SkillInstallReport{}, err
		}
	}
	if rep.Status != "unchanged" {
		if err := writeSkillTree(skillDir, files); err != nil {
			return SkillInstallReport{}, err
		}
	}
	if err := applyClaudeSkillSync(claudePlan, files, &rep); err != nil {
		return SkillInstallReport{}, err
	}
	return rep, nil
}

// RunSkillStatus inspects global and (optionally) workspace-local installations of the agent-repos skill.
func RunSkillStatus(root string, defaultLang i18n.Language) SkillStatusReport {
	canon := "en"
	if defaultLang == skillLangZH {
		canon = skillLangZH
	}
	rep := SkillStatusReport{
		DefaultLang: canon,
		Languages:   []string{"en", skillLangZH},
		Locations:   []SkillLocationStatus{},
	}

	inspectLoc := func(scope, baseDir, claudeSkillsDir string) SkillLocationStatus {
		skillDir := filepath.Join(baseDir, SkillName)
		skillFile := filepath.Join(skillDir, "SKILL.md")
		loc := SkillLocationStatus{Scope: scope, SkillFile: skillFile}
		if info, err := os.Lstat(skillDir); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if target, rerr := os.Readlink(skillDir); rerr == nil {
				loc.Symlink = target
			}
		}
		if _, err := os.Stat(skillFile); err == nil {
			loc.Installed = true
			loc.Lang, loc.UpToDate = detectInstalledSkillTree(skillDir)
		}
		if claudeSkillsDir != "" {
			cp := filepath.Join(claudeSkillsDir, SkillName)
			if _, err := os.Lstat(cp); err == nil {
				loc.ClaudeLink = cp
			}
		}
		return loc
	}

	if root != "" {
		rep.Locations = append(rep.Locations, inspectLoc("workspace", filepath.Join(root, ".agents", "skills"), ""))
	}
	if globalBase, claudeBase, err := globalSkillsBaseDir(); err == nil {
		rep.Locations = append(rep.Locations, inspectLoc("global", globalBase, claudeBase))
	}
	return rep
}

// RenderSkillInstallReport prints a SkillInstallReport in JSON or human-readable form.
func RenderSkillInstallReport(l i18n.Language, out io.Writer, rep SkillInstallReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	switch {
	case rep.DryRun:
		fmt.Fprintf(out, l.T("skill.install_dry_run"), rep.Lang, rep.SkillFile, rep.Status)
	case rep.Status == "unchanged":
		fmt.Fprintf(out, l.T("skill.install_unchanged"), rep.Lang, rep.SkillFile)
	default:
		fmt.Fprintf(out, l.T("skill.install_done"), rep.Lang, rep.SkillFile, rep.Status)
	}
	if rep.ClaudeLinked {
		fmt.Fprintf(out, l.T("skill.claude_linked"), rep.ClaudeLink)
	}
	return nil
}

// RenderSkillStatusReport prints a SkillStatusReport in JSON or human-readable form.
func RenderSkillStatusReport(l i18n.Language, out io.Writer, rep SkillStatusReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Fprintf(out, l.T("skill.status_header"), strings.Join(rep.Languages, ", "), rep.DefaultLang)
	for _, loc := range rep.Locations {
		state := l.T("skill.state.not_installed")
		if loc.Installed {
			if loc.UpToDate {
				state = fmt.Sprintf("%s (%s)", l.T("skill.state.installed"), loc.Lang)
			} else {
				state = fmt.Sprintf("%s (%s)", l.T("skill.state.custom"), loc.Lang)
			}
		}
		extra := ""
		if loc.Symlink != "" {
			extra += " -> " + loc.Symlink
		}
		if loc.ClaudeLink != "" {
			extra += " [+claude]"
		}
		fmt.Fprintf(out, "  %-10s %-24s %s%s\n", loc.Scope, state, loc.SkillFile, extra)
	}
	return nil
}

// SkillSyncSummary describes the post-update global skill synchronization outcome.
type SkillSyncSummary struct {
	Status    string `json:"status"` // planned, updated, unchanged, skipped_not_installed, skipped_symlink, failed
	Lang      string `json:"lang,omitempty"`
	SkillFile string `json:"skillFile,omitempty"`
	Error     string `json:"error,omitempty"`
}

const (
	skillSyncStatusPlanned             = "planned"
	skillSyncStatusUpdated             = "updated"
	skillSyncStatusSkippedNotInstalled = "skipped_not_installed"
	skillSyncStatusSkippedSymlink      = "skipped_symlink"
	skillSyncStatusFailed              = "failed"
)

// PlanGlobalSkillSync inspects whether an installed global agent-repos skill exists and
// would be refreshed after a binary upgrade without modifying any files.
func PlanGlobalSkillSync(lang i18n.Language) *SkillSyncSummary {
	baseDir, _, err := globalSkillsBaseDir()
	if err != nil {
		return nil
	}
	skillDir := filepath.Join(baseDir, SkillName)
	skillFile := filepath.Join(skillDir, "SKILL.md")
	info, lerr := os.Lstat(skillDir)
	if errors.Is(lerr, os.ErrNotExist) {
		return &SkillSyncSummary{Status: skillSyncStatusSkippedNotInstalled, SkillFile: skillFile}
	}
	if lerr != nil {
		return &SkillSyncSummary{Status: skillSyncStatusFailed, SkillFile: skillFile, Error: lerr.Error()}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return &SkillSyncSummary{Status: skillSyncStatusSkippedSymlink, SkillFile: skillFile}
	}
	if _, err := os.Stat(skillFile); err != nil {
		return &SkillSyncSummary{Status: skillSyncStatusSkippedNotInstalled, SkillFile: skillFile}
	}
	canon := "en"
	if lang == skillLangZH {
		canon = skillLangZH
	}
	return &SkillSyncSummary{Status: skillSyncStatusPlanned, Lang: canon, SkillFile: skillFile}
}

// SyncInstalledGlobalSkill refreshes an existing global agent-repos skill by invoking the
// newly installed binary so embedded skill assets match the upgraded CLI version.
func SyncInstalledGlobalSkill(ctx context.Context, binaryPath string, source InstallSource, lang i18n.Language) *SkillSyncSummary {
	planned := PlanGlobalSkillSync(lang)
	if planned == nil || planned.Status != skillSyncStatusPlanned {
		return planned
	}
	exe := resolvePostUpdateBinary(binaryPath, source)
	if exe == "" {
		return &SkillSyncSummary{
			Status:    skillSyncStatusFailed,
			Lang:      planned.Lang,
			SkillFile: planned.SkillFile,
			Error:     "updated executable not found",
		}
	}

	args := []string{"skill", "install", "--global", "--lang", planned.Lang, "--json"}
	cmd := exec.CommandContext(ctx, exe, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return &SkillSyncSummary{
			Status:    skillSyncStatusFailed,
			Lang:      planned.Lang,
			SkillFile: planned.SkillFile,
			Error:     strings.TrimSpace(fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(out)))),
		}
	}

	var rep SkillInstallReport
	if jerr := json.Unmarshal(out, &rep); jerr != nil {
		return &SkillSyncSummary{
			Status:    skillSyncStatusUpdated,
			Lang:      planned.Lang,
			SkillFile: planned.SkillFile,
		}
	}
	// If ~/.claude/skills/agent-repos is an independent copied directory (not a symlink), keep it in sync too.
	syncCopiedClaudeSkill(ctx, exe, planned.Lang)
	status := rep.Status
	if status == "installed" {
		status = skillSyncStatusUpdated
	}
	return &SkillSyncSummary{
		Status:    status,
		Lang:      rep.Lang,
		SkillFile: rep.SkillFile,
	}
}

func resolvePostUpdateBinary(target string, source InstallSource) string {
	if source != InstallSourceStandalone {
		if found, err := exec.LookPath("agent-repos"); err == nil && found != "" {
			return found
		}
	}
	if strings.TrimSpace(target) != "" {
		return target
	}
	found, _ := exec.LookPath("agent-repos")
	return found
}

func syncCopiedClaudeSkill(ctx context.Context, exe, lang string) {
	_, claudeBase, err := globalSkillsBaseDir()
	if err != nil || claudeBase == "" {
		return
	}
	claudeDir := filepath.Join(claudeBase, SkillName)
	info, err := os.Lstat(claudeDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "SKILL.md")); err != nil {
		return
	}
	cmd := exec.CommandContext(ctx, exe, "skill", "install", "--dir", claudeBase, "--lang", lang, "--json")
	_, _ = cmd.CombinedOutput()
}
