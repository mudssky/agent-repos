package ui

import (
	"io"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func workspaceLanguageSetting(flags *pflag.FlagSet) string {
	dir, _ := flags.GetString("directory")
	top, _ := flags.GetBool("top")
	noParent, _ := flags.GetBool("no-parent")
	root, err := workspace.ResolveBoundedRoot(dir, flags.Changed("directory"), top, noParent)
	if err != nil {
		return ""
	}
	if _, cfg, err := config.LocalConfig(root); err == nil && cfg["ui.language"] != "" {
		return cfg["ui.language"]
	}
	if m, err := manifest.Load(root); err == nil {
		return m.UI["language"]
	}
	return ""
}

// CommandLanguage resolves the active UI language from CLI flag, env var,
// workspace preferences, global config, and system locale.
// Help runs before Cobra's pre-run hooks and must also work outside a repository.
func CommandLanguage(cmd *cobra.Command) i18n.Language {
	if cmd == nil {
		return i18n.Resolve(os.Getenv("AGENT_REPOS_LANG"))
	}
	flags := cmd.Root().PersistentFlags()
	value, _ := flags.GetString("lang")
	if value == "" {
		value = os.Getenv("AGENT_REPOS_LANG")
	}
	if value == "" {
		value = workspaceLanguageSetting(flags)
	}
	if value == "" {
		if _, cfg, gf, err := config.GlobalConfig(); err == nil && gf != "" && gitx.Exists(gf) {
			value = cfg["ui.language"]
		}
	}
	return i18n.Resolve(value)
}

func resolveAutoColumns(repos []workspace.Repository) []string {
	showRemote := false
	showDesc := false
	for _, r := range repos {
		if !showRemote && hasRecognizedRemote(r) {
			showRemote = true
		}
		if !showDesc && strings.TrimSpace(r.Desc) != "" {
			showDesc = true
		}
		if showRemote && showDesc {
			break
		}
	}
	cols := []string{"path"}
	if showRemote {
		cols = append(cols, "remote")
	}
	cols = append(cols, "source", "branch", "status")
	if showDesc {
		cols = append(cols, "desc")
	}
	return cols
}

func hasRecognizedRemote(r workspace.Repository) bool {
	if r.Remote != "" {
		return true
	}
	switch manifest.DetectRemotePlatform(r.Remote, r.EffectiveURL()) {
	case "github", "gitea", "gitlab", "bitbucket":
		return true
	default:
		return false
	}
}

// ResolveColumns returns the ordered list of display columns for a repository table.
// When raw is empty or "auto", the remote column is automatically included whenever
// any repository declares a remote alias or resolves to a recognized hosting platform,
// and the desc column is appended whenever any repository carries a description.
func ResolveColumns(raw string, repos []workspace.Repository) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "auto" {
		return resolveAutoColumns(repos)
	}
	var cols []string
	for part := range strings.SplitSeq(trimmed, ",") {
		if col := strings.TrimSpace(part); col != "" {
			cols = append(cols, col)
		}
	}
	if len(cols) == 0 {
		return []string{"path", "source", "branch", "status"}
	}
	return cols
}

// SingleLineDesc collapses newlines and runs of whitespace in a repository description
// so table rows remain strictly single-line.
func SingleLineDesc(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// TruncateDisplay truncates s to at most maxWidth terminal display cells, appending "…"
// when truncated. Wide CJK characters and ANSI sequences are measured accurately.
func TruncateDisplay(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	return ansi.Truncate(s, maxWidth, "…")
}

// TruncatePathDisplay truncates a repository path to at most maxWidth terminal display cells.
// Multi-segment paths keep their trailing repository name with a leading "…" so entries remain
// recognizable on narrow terminals; tree-indented or single-segment names fall back to trailing
// truncation so indentation is preserved.
func TruncatePathDisplay(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	if strings.HasPrefix(s, " ") || !strings.Contains(s, "/") {
		return TruncateDisplay(s, maxWidth)
	}
	target := maxWidth - 1
	runes := []rune(s)
	used := 0
	start := len(runes)
	for i, r := range slices.Backward(runes) {
		w := ansi.StringWidth(string(r))
		if used+w > target {
			break
		}
		used += w
		start = i
	}
	if start < len(runes) && runes[start] != '/' {
		if slashOffset := slices.Index(runes[start:], '/'); slashOffset > 0 && slashOffset <= 3 && start+slashOffset+1 < len(runes) {
			start += slashOffset
		}
	}
	return "…" + string(runes[start:])
}

// TerminalWidth detects the terminal column width for out when it is a TTY, or returns 0.
func TerminalWidth(out io.Writer) int {
	f, ok := UnwrapWriter(out).(*os.File)
	if !ok || !isatty.IsTerminal(f.Fd()) {
		return 0
	}
	w, _, err := term.GetSize(f.Fd())
	if err != nil || w <= 0 {
		return 0
	}
	return w
}

// ResolveIconMode chooses the effective icon rendering mode (nerdfont, unicode, or ascii)
// from explicit config, environment override, terminal capabilities, and plain/NO_COLOR flags.
func ResolveIconMode(pref string, out io.Writer, plain bool) string {
	if env := strings.TrimSpace(os.Getenv("AGENT_REPOS_ICONS")); env != "" && config.ValidatePref("ui.icons", env) == nil {
		pref = env
	}
	if pref == "" || pref == "auto" {
		if plain || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
			return "ascii"
		}
		if os.Getenv("NERD_FONT") == "0" {
			return "unicode"
		}
		if os.Getenv("NERD_FONT") == "1" {
			return "nerdfont"
		}
		if UnwrapWriter(out) == os.Stdout && isatty.IsTerminal(os.Stdout.Fd()) {
			return "nerdfont"
		}
		return "unicode"
	}
	return pref
}

// FormatRemoteCell renders the compact remote platform indicator for a repository.
func FormatRemoteCell(r workspace.Repository, mode string) string {
	platform := manifest.DetectRemotePlatform(r.Remote, r.EffectiveURL())
	switch mode {
	case "nerdfont":
		switch platform {
		case "github":
			return "" // nf-oct-mark_github
		case "gitea":
			return "" // nf-fa-coffee / tea cup
		case "gitlab":
			return "" // nf-fa-gitlab
		case "bitbucket":
			return "" // nf-fa-bitbucket
		case "local":
			return "" // nf-fa-folder
		case "git":
			return "" // nf-dev-git
		default:
			return "-"
		}
	case "unicode":
		switch platform {
		case "github":
			return "◆GH"
		case "gitea":
			return "◈GT"
		case "gitlab":
			return "▲GL"
		case "bitbucket":
			return "■BB"
		case "local":
			return "○loc"
		case "git":
			return "●git"
		default:
			return "-"
		}
	default: // ascii
		if r.Remote != "" {
			return r.Remote
		}
		if platform != "" {
			return platform
		}
		return "-"
	}
}

// ColumnHeader returns the localized column heading for col.
func ColumnHeader(l i18n.Language, col string) string {
	switch col {
	case "path":
		return l.T("display.col.path")
	case "remote":
		return l.T("display.col.remote")
	case "source":
		return l.T("display.col.source")
	case "branch":
		return l.T("display.col.branch")
	case "status":
		return l.T("display.col.status")
	case "desc":
		return l.T("display.col.desc")
	default:
		return strings.ToUpper(col)
	}
}

func hasColumn(cols []string, name string) bool {
	return slices.Contains(cols, name)
}
