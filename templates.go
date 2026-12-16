package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// initTemplates lists canonical template names supported by `agent-repos init --template`.
var initTemplates = []string{"minimal", "workspace", "hybrid-submodules", "monorepo-hub"}

func normalizeTemplateName(name string) (string, error) {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "", "minimal":
		return "minimal", nil
	case "workspace", "polyrepo":
		return "workspace", nil
	case "hybrid-submodules", "hybrid":
		return "hybrid-submodules", nil
	case "monorepo-hub", "monorepo":
		return "monorepo-hub", nil
	default:
		return "", fmt.Errorf("unknown init template %q (expected: %s)", name, strings.Join(initTemplates, ", "))
	}
}

func renderInitTemplate(name string) (string, error) {
	canon, err := normalizeTemplateName(name)
	if err != nil {
		return "", err
	}
	switch canon {
	case "minimal":
		return "version: 1\nrepos: {}\n", nil
	case "workspace":
		return `version: 1
# Multi-repo workspace manifest (supports multiple remotes, groups, lazy archive paths, and scripts).
# Local-only preferences and external cross-directory links belong in untracked repos.local.yaml.
defaults:
  remote: gitea
  branch: main

remotes:
  gitea: ssh://git@git.internal:32222/owner
  github: https://github.com/owner

lazy:
  - "archive/*"

repos: {}

groups:
  apps: ["apps/*"]
  tools: ["tools/*"]
  libs: ["libs/*"]
  infra: ["infra/*"]
  labs: ["labs/*"]
  archive: ["archive/*"]

scripts:
  sync-active:
    desc: Fast-forward active repositories updated in the last 30 days
    cmd: "agent-repos sync --behind --since 30d '!@archive'"
`, nil
	case "hybrid-submodules":
		return `version: 1
# Gradual migration manifest for workspaces that already use .gitmodules.
# Existing submodule paths are discovered automatically; do not duplicate them under repos.
defaults:
  branch: main

remotes: {}

repos: {}

groups: {}

scripts: {}
`, nil
	case "monorepo-hub":
		return `version: 1
# Multi-monorepo hub manifest with cross-repo verification scripts.
defaults:
  branch: main

remotes: {}

lazy:
  - "archive/*"

repos: {}

groups:
  services: ["services/*"]
  packages: ["packages/*"]
  archive: ["archive/*"]

scripts:
  test:
    desc: Run tests across active repositories
    cmd: "agent-repos exec --since 30d '!@archive' -- git status -s"
  check:
    desc: Run read-only workspace diagnostics
    cmd: ["agent-repos", "doctor"]
`, nil
	default:
		return "", fmt.Errorf("unknown init template %q", name)
	}
}

// scaffoldWorkspace initializes a Git repository (when gitInit is true) and writes
// the chosen repos.yaml template if absent. Refuses to overwrite an existing repos.yaml.
func scaffoldWorkspace(root, template string, templateExplicit, gitInit bool) (bool, error) {
	if gitInit && !exists(filepath.Join(root, ".git")) {
		if err := os.MkdirAll(root, 0755); err != nil {
			return false, err
		}
		if _, err := git(root, "init", "-q", "-b", "main"); err != nil {
			return false, err
		}
	}
	if err := checkout(root); err != nil {
		return false, err
	}
	file := filepath.Join(root, "repos.yaml")
	if exists(file) {
		if templateExplicit {
			return false, fmt.Errorf("%s already exists; refusing to overwrite with --template", file)
		}
		return false, nil
	}
	if !templateExplicit && exists(filepath.Join(root, ".gitmodules")) {
		return false, nil
	}
	content, err := renderInitTemplate(template)
	if err != nil {
		return false, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return false, err
	}
	_, writeErr := f.WriteString(content)
	if closeErr := f.Close(); closeErr != nil {
		return false, closeErr
	}
	if writeErr != nil {
		return false, writeErr
	}
	return true, nil
}
