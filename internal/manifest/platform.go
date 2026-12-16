package manifest

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// ValidColumns lists all supported display columns for status/tree tables.
var ValidColumns = []string{"path", "remote", "source", "branch", "status", "desc"}

// ColumnPresets lists selectable ui.columns presets shown in the interactive TUI settings.
var ColumnPresets = []string{
	"auto",
	"path,remote,source,branch,status,desc",
	"path,remote,branch,status,desc",
	"path,remote,source,branch,status",
	"path,remote,branch,status",
	"path,source,branch,status",
	"path,branch,status,desc",
	"path,branch,status",
}

// ValidateColumns checks that a ui.columns value is either "auto" or a non-empty
// comma-separated list of distinct known columns.
func ValidateColumns(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "auto" {
		return nil
	}
	seen := map[string]bool{}
	for part := range strings.SplitSeq(trimmed, ",") {
		col := strings.TrimSpace(part)
		if col == "" {
			return fmt.Errorf("ui.columns: empty column name in %q", raw)
		}
		if !slices.Contains(ValidColumns, col) {
			return fmt.Errorf("ui.columns: unknown column %q (expected subset of %s)", col, strings.Join(ValidColumns, ", "))
		}
		if seen[col] {
			return fmt.Errorf("ui.columns: duplicate column %q", col)
		}
		seen[col] = true
	}
	return nil
}

// ExtractRemoteHost returns the lowercased hostname from an HTTPS, SSH, or SCP-style Git URL.
func ExtractRemoteHost(rawURL string) string {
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

// SplitRemoteURL separates a Git remote URL into its base prefix and repository name
// (without .git suffix). Returns ok=false for unrecognized or malformed URLs.
func SplitRemoteURL(raw string) (prefix, repoName string, ok bool) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "", "", false
	}
	// SCP-like SSH syntax: git@github.com:owner/repo.git
	if !strings.Contains(u, "://") && !filepath.IsAbs(u) {
		colon := strings.IndexByte(u, ':')
		if colon <= 0 || colon >= len(u)-1 {
			return "", "", false
		}
		hostPart := u[:colon]
		pathPart := u[colon+1:]
		slash := strings.LastIndexByte(pathPart, '/')
		if slash >= 0 {
			prefix = hostPart + ":" + pathPart[:slash]
			repoName = strings.TrimSuffix(pathPart[slash+1:], ".git")
		} else {
			prefix = hostPart + ":"
			repoName = strings.TrimSuffix(pathPart, ".git")
		}
		return prefix, repoName, repoName != ""
	}
	slash := strings.LastIndexByte(u, '/')
	if slash <= 0 || slash >= len(u)-1 {
		return "", "", false
	}
	prefix = u[:slash]
	repoName = strings.TrimSuffix(u[slash+1:], ".git")
	if strings.HasSuffix(prefix, "://") || repoName == "" {
		return "", "", false
	}
	return prefix, repoName, true
}

// DetectRemotePlatform classifies a remote alias and URL into a canonical hosting platform
// identifier (github, gitea, gitlab, bitbucket, local, git, or empty).
func DetectRemotePlatform(remoteAlias, rawURL string) string {
	alias := strings.ToLower(strings.TrimSpace(remoteAlias))
	rawURL = strings.TrimSpace(rawURL)
	host := ExtractRemoteHost(rawURL)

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
