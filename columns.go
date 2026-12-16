package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mattn/go-isatty"
)

var validColumns = []string{"path", "remote", "source", "branch", "status"}

var columnPresets = []string{
	"auto",
	"path,remote,source,branch,status",
	"path,remote,branch,status",
	"path,source,branch,status",
	"path,branch,status",
}

// validateColumns checks that a ui.columns value is either "auto" or a non-empty
// comma-separated list of distinct known columns.
func validateColumns(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "auto" {
		return nil
	}
	seen := map[string]bool{}
	parts := strings.Split(trimmed, ",")
	for _, part := range parts {
		col := strings.TrimSpace(part)
		if col == "" {
			return fmt.Errorf("ui.columns: empty column name in %q", raw)
		}
		if !slices.Contains(validColumns, col) {
			return fmt.Errorf("ui.columns: unknown column %q (expected subset of %s)", col, strings.Join(validColumns, ", "))
		}
		if seen[col] {
			return fmt.Errorf("ui.columns: duplicate column %q", col)
		}
		seen[col] = true
	}
	return nil
}

// resolveColumns returns the ordered list of display columns for a repository table.
// When raw is empty or "auto", the remote column is automatically included whenever
// any repository declares a remote alias or resolves to a recognized hosting platform.
func resolveColumns(raw string, repos []repository) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "auto" {
		showRemote := false
		for _, r := range repos {
			if r.Remote != "" {
				showRemote = true
				break
			}
			p := detectRemotePlatform(r)
			if p == "github" || p == "gitea" || p == "gitlab" || p == "bitbucket" {
				showRemote = true
				break
			}
		}
		if showRemote {
			return []string{"path", "remote", "source", "branch", "status"}
		}
		return []string{"path", "source", "branch", "status"}
	}
	var cols []string
	for _, part := range strings.Split(trimmed, ",") {
		if col := strings.TrimSpace(part); col != "" {
			cols = append(cols, col)
		}
	}
	if len(cols) == 0 {
		return []string{"path", "source", "branch", "status"}
	}
	return cols
}

func extractRemoteHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	// SCP-like SSH syntax: git@github.com:owner/repo.git
	if !strings.Contains(rawURL, "://") {
		if at := strings.IndexByte(rawURL, '@'); at >= 0 {
			rest := rawURL[at+1:]
			if colon := strings.IndexByte(rest, ':'); colon > 0 {
				return strings.ToLower(rest[:colon])
			}
		}
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// detectRemotePlatform classifies a repository's remote host/alias into a canonical
// platform identifier (github, gitea, gitlab, bitbucket, local, git, or empty).
func detectRemotePlatform(r repository) string {
	alias := strings.ToLower(strings.TrimSpace(r.Remote))
	rawURL := strings.TrimSpace(r.effectiveURL())
	host := extractRemoteHost(rawURL)

	check := func(s string) string {
		switch {
		case strings.Contains(s, "github"):
			return "github"
		case strings.Contains(s, "gitea") || strings.Contains(s, "forgejo") || strings.Contains(s, "codeberg"):
			return "gitea"
		case strings.Contains(s, "gitlab"):
			return "gitlab"
		case strings.Contains(s, "bitbucket"):
			return "bitbucket"
		}
		return ""
	}

	if p := check(host); p != "" {
		return p
	}
	if p := check(alias); p != "" {
		return p
	}
	if rawURL == "" && alias == "" {
		return ""
	}
	if rawURL != "" && (filepath.IsAbs(rawURL) || strings.HasPrefix(rawURL, "file://")) {
		return "local"
	}
	return "git"
}

func matchesRemoteFilter(r repository, pattern string) bool {
	if r.Remote != "" {
		if ok, err := path.Match(pattern, r.Remote); err == nil && ok {
			return true
		}
	}
	platform := detectRemotePlatform(r)
	if platform != "" {
		if ok, err := path.Match(pattern, platform); err == nil && ok {
			return true
		}
	}
	return false
}

// resolveIconMode chooses the effective icon rendering mode (nerdfont, unicode, or ascii)
// from explicit config, environment override, terminal capabilities, and plain/NO_COLOR flags.
func resolveIconMode(pref string, out io.Writer, plain bool) string {
	if env := strings.TrimSpace(os.Getenv("AGENT_REPOS_ICONS")); env != "" && validatePref("ui.icons", env) == nil {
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
		if out == os.Stdout && isatty.IsTerminal(os.Stdout.Fd()) {
			return "nerdfont"
		}
		return "unicode"
	}
	return pref
}

// formatRemoteCell renders the compact remote platform indicator for a repository.
func formatRemoteCell(r repository, mode string) string {
	platform := detectRemotePlatform(r)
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

func (l language) columnHeader(col string) string {
	switch col {
	case "path":
		return l.t("display.col.path")
	case "remote":
		return l.t("display.col.remote")
	case "source":
		return l.t("display.col.source")
	case "branch":
		return l.t("display.col.branch")
	case "status":
		return l.t("display.col.status")
	default:
		return strings.ToUpper(col)
	}
}
