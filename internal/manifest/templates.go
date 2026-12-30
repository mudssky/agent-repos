package manifest

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
)

//go:embed templates/*
var templateFS embed.FS

// InitTemplates lists canonical template names supported by `agent-repos init --template`.
var InitTemplates = []string{"minimal", "workspace", "hybrid-submodules", "monorepo-hub"}

// NormalizeTemplateName resolves template aliases to their canonical names.
func NormalizeTemplateName(name string) (string, error) {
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
		return "", fmt.Errorf("unknown init template %q (expected: %s)", name, strings.Join(InitTemplates, ", "))
	}
}

// RenderInitTemplate returns the YAML body for the named scaffold template from embedded files.
func RenderInitTemplate(name string) (string, error) {
	canon, err := NormalizeTemplateName(name)
	if err != nil {
		return "", err
	}
	data, err := templateFS.ReadFile("templates/" + canon + ".yaml")
	if err != nil {
		return "", fmt.Errorf("load init template %q: %w", canon, err)
	}
	return string(data), nil
}

// RenderInitIgnoreTemplate returns the optional companion .ignore content for a template,
// or an empty string when the template does not ship a companion .ignore file.
func RenderInitIgnoreTemplate(name string) (string, error) {
	canon, err := NormalizeTemplateName(name)
	if err != nil {
		return "", err
	}
	data, err := templateFS.ReadFile("templates/" + canon + ".ignore")
	if err != nil {
		return "", nil //nolint:nilerr // companion .ignore file is optional for templates
	}
	return string(data), nil
}

// RenderInitAgentsTemplate returns the optional minimal companion AGENTS.md content
// for multi-repo scaffold templates (workspace, monorepo-hub, hybrid-submodules),
// or an empty string for the minimal template.
func RenderInitAgentsTemplate(name string) (string, error) {
	canon, err := NormalizeTemplateName(name)
	if err != nil {
		return "", err
	}
	if canon == "minimal" {
		return "", nil
	}
	data, err := templateFS.ReadFile("templates/agents-md.md")
	if err != nil {
		return "", fmt.Errorf("load init AGENTS.md template: %w", err)
	}
	return string(data), nil
}

func writeCompanionIfAbsent(path, content string) {
	if content == "" || gitx.Exists(path) {
		return
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(content)
		_ = f.Close()
	}
}

// ScaffoldWorkspace initializes a Git repository (when gitInit is true) and writes
// the chosen agent-repos.yaml template (and optional companion .ignore) if absent.
// Refuses to overwrite an existing manifest.
func ScaffoldWorkspace(root, template string, templateExplicit, gitInit bool) (bool, error) {
	if gitInit && !gitx.Exists(filepath.Join(root, ".git")) {
		if err := os.MkdirAll(root, 0o750); err != nil {
			return false, err
		}
		if _, err := gitx.Git(root, "init", "-q", "-b", "main"); err != nil {
			return false, err
		}
	}
	if err := gitx.Checkout(root); err != nil {
		return false, err
	}
	if existing := ResolvePath(root); existing != "" {
		if templateExplicit {
			return false, fmt.Errorf("%s already exists; refusing to overwrite with --template", existing)
		}
		return false, nil
	}
	if !templateExplicit && gitx.Exists(filepath.Join(root, ".gitmodules")) {
		return false, nil
	}
	content, err := RenderInitTemplate(template)
	if err != nil {
		return false, err
	}
	file := filepath.Join(root, ManifestName)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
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
	if ignoreContent, err := RenderInitIgnoreTemplate(template); err == nil && ignoreContent != "" {
		writeCompanionIfAbsent(filepath.Join(root, ".ignore"), ignoreContent)
	}
	if agentsContent, err := RenderInitAgentsTemplate(template); err == nil && agentsContent != "" {
		writeCompanionIfAbsent(filepath.Join(root, "AGENTS.md"), agentsContent)
	}
	return true, nil
}
