package ops

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
)

//go:embed skilldata/*
var embeddedSkills embed.FS

// SkillName is the canonical directory name for the bundled agent-repos skill.
const SkillName = "agent-repos"

// SkillContent returns the canonical language ("en" or "zh-CN") and embedded SKILL.md bytes.
func SkillContent(lang i18n.Language) (string, []byte, error) {
	if lang == "zh-CN" {
		data, err := embeddedSkills.ReadFile("skilldata/SKILL.zh-CN.md")
		return "zh-CN", data, err
	}
	data, err := embeddedSkills.ReadFile("skilldata/SKILL.md")
	return "en", data, err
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
	DryRun       bool   `json:"dryRun"`
	Scope        string `json:"scope"` // global, workspace, custom
	Lang         string `json:"lang"`
	SkillFile    string `json:"skillFile"`
	Status       string `json:"status"` // installed, updated, unchanged
	ClaudeLink   string `json:"claudeLink,omitempty"`
	ClaudeLinked bool   `json:"claudeLinked,omitempty"`
	ClaudeCopied bool   `json:"claudeCopied,omitempty"`
	ReplacedLink bool   `json:"replacedSymlink,omitempty"`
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

func detectInstalledSkillLang(data []byte) (string, bool) {
	enData, _ := embeddedSkills.ReadFile("skilldata/SKILL.md")
	zhData, _ := embeddedSkills.ReadFile("skilldata/SKILL.zh-CN.md")
	norm := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if bytes.Equal(norm, bytes.ReplaceAll(enData, []byte("\r\n"), []byte("\n"))) {
		return "en", true
	}
	if bytes.Equal(norm, bytes.ReplaceAll(zhData, []byte("\r\n"), []byte("\n"))) {
		return "zh-CN", true
	}
	return "custom", false
}

// RunSkillInstall writes the bundled SKILL.md in the requested language into the workspace,
// user-global (~/.agents/skills/agent-repos/SKILL.md), or custom skills directory.
func RunSkillInstall(opts SkillInstallOptions) (SkillInstallReport, error) {
	canonLang, content, err := SkillContent(opts.Lang)
	if err != nil {
		return SkillInstallReport{}, err
	}

	var baseDir, claudeSkillsDir, scope string
	switch {
	case strings.TrimSpace(opts.Dir) != "":
		abs, err := filepath.Abs(strings.TrimSpace(opts.Dir))
		if err != nil {
			return SkillInstallReport{}, err
		}
		baseDir = abs
		scope = "custom"
	case opts.Global:
		baseDir, claudeSkillsDir, err = globalSkillsBaseDir()
		if err != nil {
			return SkillInstallReport{}, err
		}
		scope = "global"
	default:
		if strings.TrimSpace(opts.Root) == "" {
			return SkillInstallReport{}, errors.New("workspace root is required for project-local install; pass --global or --dir")
		}
		baseDir = filepath.Join(opts.Root, ".agents", "skills")
		scope = "workspace"
	}

	skillDir := filepath.Join(baseDir, SkillName)
	skillFile := filepath.Join(skillDir, "SKILL.md")

	rep := SkillInstallReport{
		DryRun:    opts.DryRun,
		Scope:     scope,
		Lang:      canonLang,
		SkillFile: skillFile,
	}

	// Guard against writing through an existing symlinked skill directory unless --force is passed,
	// so `skill install` never accidentally overwrites a checked-out source repository.
	replacedSymlink := false
	if info, lerr := os.Lstat(skillDir); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		if !opts.Force {
			target, _ := os.Readlink(skillDir)
			return SkillInstallReport{}, fmt.Errorf("%s is a symlink (-> %s); pass --force to replace it with an installed copy", skillDir, target)
		}
		replacedSymlink = true
		rep.ReplacedLink = true
	}

	existing, rerr := os.ReadFile(skillFile)
	switch {
	case rerr == nil && !replacedSymlink:
		if bytes.Equal(bytes.ReplaceAll(existing, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))) {
			rep.Status = "unchanged"
		} else {
			rep.Status = "updated"
		}
	case rerr == nil && replacedSymlink:
		rep.Status = "updated"
	default:
		rep.Status = "installed"
	}

	// For global installs, keep ~/.claude/skills/agent-repos symlinked if ~/.claude/skills exists.
	var linkPath, linkTarget string
	shouldLinkClaude := false
	if scope == "global" && claudeSkillsDir != "" {
		if cInfo, cerr := os.Stat(claudeSkillsDir); cerr == nil && cInfo.IsDir() {
			linkPath = filepath.Join(claudeSkillsDir, SkillName)
			linkTarget = filepath.Join("..", "..", ".agents", "skills", SkillName)
			if lInfo, lerr := os.Lstat(linkPath); errors.Is(lerr, os.ErrNotExist) {
				shouldLinkClaude = true
			} else if lerr == nil && lInfo.Mode()&os.ModeSymlink != 0 {
				if cur, _ := os.Readlink(linkPath); cur != linkTarget {
					shouldLinkClaude = true
				}
			}
			if shouldLinkClaude {
				rep.ClaudeLink = linkPath
				rep.ClaudeLinked = true
			}
		}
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
		if err := os.MkdirAll(skillDir, 0o750); err != nil {
			return SkillInstallReport{}, err
		}
		if err := gitx.AtomicWriteFile(skillFile, content, 0o644); err != nil {
			return SkillInstallReport{}, err
		}
	}
	if shouldLinkClaude {
		_ = os.Remove(linkPath)
		if err := os.Symlink(linkTarget, linkPath); err != nil {
			// Fall back to copying SKILL.md on platforms where symlink creation requires elevated privileges (e.g. Windows).
			if mkErr := os.MkdirAll(linkPath, 0o750); mkErr != nil {
				return SkillInstallReport{}, fmt.Errorf("create Claude Code skill dir %s (symlink failed: %w): %w", linkPath, err, mkErr)
			}
			if cpErr := gitx.AtomicWriteFile(filepath.Join(linkPath, "SKILL.md"), content, 0o644); cpErr != nil {
				return SkillInstallReport{}, fmt.Errorf("copy Claude Code skill %s: %w", linkPath, cpErr)
			}
			rep.ClaudeLinked = false
			rep.ClaudeCopied = true
		}
	}
	return rep, nil
}

// RunSkillStatus inspects global and (optionally) workspace-local installations of the agent-repos skill.
func RunSkillStatus(root string, defaultLang i18n.Language) SkillStatusReport {
	canon := "en"
	if defaultLang == "zh-CN" {
		canon = "zh-CN"
	}
	rep := SkillStatusReport{
		DefaultLang: canon,
		Languages:   []string{"en", "zh-CN"},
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
		if data, err := os.ReadFile(skillFile); err == nil {
			loc.Installed = true
			loc.Lang, loc.UpToDate = detectInstalledSkillLang(data)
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
	if rep.DryRun {
		fmt.Fprintf(out, l.T("skill.install_dry_run"), rep.Lang, rep.SkillFile, rep.Status)
	} else if rep.Status == "unchanged" {
		fmt.Fprintf(out, l.T("skill.install_unchanged"), rep.Lang, rep.SkillFile)
	} else {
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
