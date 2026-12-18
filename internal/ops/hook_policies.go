package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	hookProviderLefthook       = "lefthook"
	hookProviderLefthookPolicy = "lefthook-policy"
	lefthookInstallHint        = "install lefthook (e.g. `brew install lefthook` or `mise use -g lefthook`)"
)

var lefthookConfigCandidates = []string{
	"lefthook.yml",
	".lefthook.yml",
	"lefthook.yaml",
	".lefthook.yaml",
}

// knownGitHookStages enumerates standard Git hook stage names recognized inside lefthook YAML.
var knownGitHookStages = map[string]bool{
	"applypatch-msg":     true,
	"pre-applypatch":     true,
	"post-applypatch":    true,
	"pre-commit":         true,
	"pre-merge-commit":   true,
	"prepare-commit-msg": true,
	"commit-msg":         true,
	"post-commit":        true,
	"pre-rebase":         true,
	"post-checkout":      true,
	"post-merge":         true,
	"pre-push":           true,
	"post-rewrite":       true,
	"post-index-change":  true,
}

// HookPolicyContext carries workspace-level hookPolicies and group definitions for matching repositories.
type HookPolicyContext struct {
	Root     string
	Policies []manifest.HookPolicy
	Groups   map[string][]string
}

// LoadHookPolicyContext loads workspace-level hookPolicies and groups from root.
func LoadHookPolicyContext(root string, groups map[string][]string) (HookPolicyContext, error) {
	if strings.TrimSpace(root) == "" {
		return HookPolicyContext{}, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return HookPolicyContext{}, err
	}
	m, err := manifest.Load(absRoot)
	if err != nil {
		return HookPolicyContext{}, err
	}
	mergedGroups := groups
	if len(mergedGroups) == 0 {
		mergedGroups = m.Groups
	}
	return HookPolicyContext{
		Root:     absRoot,
		Policies: m.HookPolicies,
		Groups:   mergedGroups,
	}, nil
}

// HookExportOptions configures `agent-repos hooks export <repo>`.
type HookExportOptions struct {
	Write  bool
	Force  bool
	DryRun bool
}

// HookExportReport describes the rendered standalone lefthook.yml for one repository.
type HookExportReport struct {
	Repo     string   `json:"repo"`
	Target   string   `json:"target,omitempty"`
	Written  bool     `json:"written"`
	DryRun   bool     `json:"dryRun,omitempty"`
	Policies []string `json:"policies,omitempty"`
	Stages   []string `json:"stages,omitempty"`
	Content  string   `json:"content"`
}

func findRepoLefthookConfig(dir string) string {
	for _, name := range lefthookConfigCandidates {
		full := filepath.Join(dir, name)
		if gitx.Exists(full) {
			return full
		}
	}
	return ""
}

func hasLefthookConfig(dir string) bool {
	return findRepoLefthookConfig(dir) != ""
}

func lefthookBinary() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGENT_REPOS_LEFTHOOK_BIN")); override != "" {
		return override, nil
	}
	bin, err := exec.LookPath("lefthook")
	if err != nil {
		return "", fmt.Errorf("lefthook not found on PATH; %s", lefthookInstallHint)
	}
	return bin, nil
}

func repoMatchesGroup(groupName string, groups map[string][]string, repoPath string) bool {
	members := groups[groupName]
	for _, pat := range members {
		p := strings.TrimSpace(pat)
		if p == "" {
			continue
		}
		if p == "." && repoPath == "." {
			return true
		}
		if manifest.MatchLazyPattern(p, repoPath) {
			return true
		}
	}
	return false
}

func repoMatchesAnyTag(patterns, repoTags []string) bool {
	for _, rawPat := range patterns {
		pat := strings.ToLower(strings.TrimSpace(rawPat))
		if pat == "" {
			continue
		}
		for _, tag := range repoTags {
			t := strings.ToLower(strings.TrimSpace(tag))
			if t == pat {
				return true
			}
			if ok, _ := path.Match(pat, t); ok {
				return true
			}
		}
	}
	return false
}

func repoMatchesAnyPath(patterns []string, repoPath string) bool {
	for _, rawPat := range patterns {
		p := strings.TrimSpace(rawPat)
		if p == "" {
			continue
		}
		if p == "." && repoPath == "." {
			return true
		}
		if manifest.MatchLazyPattern(p, repoPath) {
			return true
		}
	}
	return false
}

func repoMatchesExclude(excludes []string, groups map[string][]string, r workspace.Repository) bool {
	for _, raw := range excludes {
		item := strings.TrimSpace(raw)
		switch {
		case item == "":
			continue
		case strings.HasPrefix(item, "@"):
			if repoMatchesGroup(strings.TrimPrefix(item, "@"), groups, r.Path) {
				return true
			}
		case strings.HasPrefix(item, "tag:"):
			if repoMatchesAnyTag([]string{strings.TrimPrefix(item, "tag:")}, r.Tags) {
				return true
			}
		case item == "." && r.Path == ".":
			return true
		default:
			if manifest.MatchLazyPattern(item, r.Path) {
				return true
			}
		}
	}
	return false
}

func repoMatchesPolicy(match manifest.HookPolicyMatch, groups map[string][]string, r workspace.Repository) bool {
	if repoMatchesExclude(match.Exclude, groups, r) {
		return false
	}
	if match.All {
		return !r.IsExplicitOnly()
	}
	if len(match.Tags) > 0 && !repoMatchesAnyTag(match.Tags, r.Tags) {
		return false
	}
	if len(match.Groups) > 0 {
		hit := false
		for _, g := range match.Groups {
			if repoMatchesGroup(g, groups, r.Path) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if len(match.Paths) > 0 && !repoMatchesAnyPath(match.Paths, r.Path) {
		return false
	}
	return len(match.Tags) > 0 || len(match.Groups) > 0 || len(match.Paths) > 0
}

// MatchHookPolicies returns workspace policies matching r in declaration order.
func MatchHookPolicies(policyCtx HookPolicyContext, r workspace.Repository) []manifest.HookPolicy {
	if len(policyCtx.Policies) == 0 || r.IsDirLink() {
		return nil
	}
	var matched []manifest.HookPolicy
	for _, p := range policyCtx.Policies {
		if repoMatchesPolicy(p.Match, policyCtx.Groups, r) {
			matched = append(matched, p)
		}
	}
	return matched
}

func policyConfigFiles(policyCtx HookPolicyContext, matched []manifest.HookPolicy, repoDir string) ([]string, []string) {
	names := make([]string, 0, len(matched))
	files := make([]string, 0, len(matched)+1)
	for _, p := range matched {
		names = append(names, p.Name)
		files = append(files, filepath.Join(policyCtx.Root, filepath.FromSlash(p.Lefthook)))
	}
	if localCfg := findRepoLefthookConfig(repoDir); localCfg != "" {
		files = append(files, localCfg)
	}
	return names, files
}

func collectLefthookStagesRecursive(file string, visited map[string]bool, stages map[string]bool) error {
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	if visited[abs] {
		return nil
	}
	visited[abs] = true

	data, err := os.ReadFile(filepath.Clean(abs))
	if err != nil {
		return fmt.Errorf("read lefthook config %s: %w", abs, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse lefthook config %s: %w", abs, err)
	}
	if ext, ok := doc["extends"]; ok {
		for _, rel := range toStringSlice(ext) {
			child := rel
			if !filepath.IsAbs(child) {
				child = filepath.Join(filepath.Dir(abs), filepath.FromSlash(rel))
			}
			if err := collectLefthookStagesRecursive(child, visited, stages); err != nil {
				return err
			}
		}
	}
	for k, v := range doc {
		if knownGitHookStages[k] && v != nil {
			stages[k] = true
		}
	}
	return nil
}

func toStringSlice(raw any) []string {
	switch v := raw.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return v
	}
	return nil
}

func extractLefthookStages(files []string) ([]string, error) {
	visited := make(map[string]bool)
	stageSet := make(map[string]bool)
	for _, f := range files {
		if err := collectLefthookStagesRecursive(f, visited, stageSet); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(stageSet))
	for stage := range stageSet {
		out = append(out, stage)
	}
	sort.Strings(out)
	return out, nil
}

// SynthesizedLefthookPath returns the XDG state config path generated for a repository under workspaceRoot.
func SynthesizedLefthookPath(workspaceRoot, repoPath string) (string, error) {
	stateDir, err := runstate.StateDir()
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		absRoot = filepath.Clean(workspaceRoot)
	}
	sum := sha256.Sum256([]byte(absRoot))
	wsHash := hex.EncodeToString(sum[:6])
	baseName := strings.TrimSuffix(runstate.SanitizeRepoLogName(repoPath), ".log")
	return filepath.Join(stateDir, "hooks", wsHash, baseName+".lefthook.yml"), nil
}

func renderSynthesizedLefthook(workspaceRoot, repoPath string, policyNames, configFiles []string) ([]byte, error) {
	payload := struct {
		Extends []string `yaml:"extends"`
	}{
		Extends: configFiles,
	}
	body, err := yaml.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("# Managed by agent-repos hooks (do not edit; re-run `agent-repos hooks install` to refresh)\n")
	fmt.Fprintf(&b, "# Workspace: %s\n", workspaceRoot)
	fmt.Fprintf(&b, "# Repo: %s\n", repoPath)
	fmt.Fprintf(&b, "# Policies: %s\n", strings.Join(policyNames, ", "))
	b.Write(body)
	return []byte(b.String()), nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func renderLefthookPolicyShim(stage, configPath string) []byte {
	var b strings.Builder
	b.WriteString("#!/usr/bin/env sh\n")
	b.WriteString(managedHookMarker + "\n")
	b.WriteString("# provider: " + hookProviderLefthookPolicy + "\n")
	fmt.Fprintf(&b, "# config: %s\n", configPath)
	b.WriteString("set -eu\n")
	b.WriteString("if [ \"${LEFTHOOK:-}\" = \"0\" ]; then\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("LEFTHOOK_BIN=\"${AGENT_REPOS_LEFTHOOK_BIN:-lefthook}\"\n")
	b.WriteString("if ! command -v \"$LEFTHOOK_BIN\" >/dev/null 2>&1; then\n")
	fmt.Fprintf(&b, "  echo \"lefthook is required on PATH to run hook %s (%s)\" >&2\n", stage, lefthookInstallHint)
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	fmt.Fprintf(&b, "export LEFTHOOK_CONFIG=%s\n", shellSingleQuote(configPath))
	fmt.Fprintf(&b, "exec \"$LEFTHOOK_BIN\" run %s \"$@\"\n", shellSingleQuote(stage))
	return []byte(b.String())
}

func isLefthookHookFile(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte("lefthook")) || bytes.Contains(data, []byte(managedHookMarker))
}

func isLefthookPolicyShimActive(ctx context.Context, dir string, stages []string, configPath string) bool {
	if len(stages) == 0 || !gitx.Exists(configPath) {
		return false
	}
	hooksDir, err := commonGitHooksDir(ctx, dir)
	if err != nil {
		return false
	}
	markerLine := []byte("# config: " + configPath)
	for _, stage := range stages {
		data, rerr := os.ReadFile(filepath.Join(hooksDir, stage))
		if rerr != nil || !bytes.Contains(data, []byte(managedHookMarker)) || !bytes.Contains(data, markerLine) {
			return false
		}
	}
	return true
}

func isStandaloneLefthookActive(ctx context.Context, dir string, stages []string) bool {
	if len(stages) == 0 {
		return false
	}
	hooksDir, err := commonGitHooksDir(ctx, dir)
	if err != nil {
		return false
	}
	for _, stage := range stages {
		if !isLefthookHookFile(filepath.Join(hooksDir, stage)) {
			return false
		}
	}
	return true
}

func installLefthookPolicy(
	ctx context.Context,
	policyCtx HookPolicyContext,
	r workspace.Repository,
	matched []manifest.HookPolicy,
	opts HooksInstallOptions,
) (RepoHookInstallResult, error) {
	policyNames, configFiles := policyConfigFiles(policyCtx, matched, r.Dir)
	stages, err := extractLefthookStages(configFiles)
	if err != nil {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthookPolicy,
			Status:   hookStatusFailed,
			Policies: policyNames,
			Reason:   err.Error(),
		}, err
	}
	if len(stages) == 0 {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthookPolicy,
			Status:   hookStatusSkipped,
			Policies: policyNames,
			Reason:   "matched policies declare no Git hook stages",
		}, nil
	}

	configPath, err := SynthesizedLefthookPath(policyCtx.Root, r.Path)
	if err != nil {
		return RepoHookInstallResult{Path: r.Path, Provider: hookProviderLefthookPolicy, Status: hookStatusFailed, Policies: policyNames, Reason: err.Error()}, err
	}
	renderedCfg, err := renderSynthesizedLefthook(policyCtx.Root, r.Path, policyNames, configFiles)
	if err != nil {
		return RepoHookInstallResult{Path: r.Path, Provider: hookProviderLefthookPolicy, Status: hookStatusFailed, Policies: policyNames, Reason: err.Error()}, err
	}

	changed := false
	if existingCfg, rerr := os.ReadFile(configPath); rerr != nil || !bytes.Equal(existingCfg, renderedCfg) {
		changed = true
		if !opts.DryRun {
			if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
				return RepoHookInstallResult{Path: r.Path, Provider: hookProviderLefthookPolicy, Status: hookStatusFailed, Policies: policyNames, Reason: err.Error()}, err
			}
			if err := gitx.AtomicWriteFile(configPath, renderedCfg, 0o600); err != nil {
				return RepoHookInstallResult{Path: r.Path, Provider: hookProviderLefthookPolicy, Status: hookStatusFailed, Policies: policyNames, Reason: err.Error()}, err
			}
		}
	}

	shimStatus, reason, err := installCustomHookShims(ctx, r.Dir, stages, opts, func(stage string) []byte {
		return renderLefthookPolicyShim(stage, configPath)
	})
	if err != nil || shimStatus == hookStatusSkipped {
		return RepoHookInstallResult{
			Path:       r.Path,
			Provider:   hookProviderLefthookPolicy,
			Status:     shimStatus,
			Stages:     stages,
			Policies:   policyNames,
			ConfigFile: configPath,
			Reason:     reason,
		}, err
	}
	finalStatus := shimStatus
	if changed && finalStatus == hookStatusUnchanged {
		finalStatus = hookStatusInstalled
	}
	if _, binErr := lefthookBinary(); binErr != nil && reason == "" {
		reason = "warning: " + binErr.Error()
	}
	return RepoHookInstallResult{
		Path:       r.Path,
		Provider:   hookProviderLefthookPolicy,
		Status:     finalStatus,
		Stages:     stages,
		Policies:   policyNames,
		ConfigFile: configPath,
		Reason:     reason,
	}, nil
}

func installStandaloneLefthook(ctx context.Context, r workspace.Repository, st RepoHookStatus, opts HooksInstallOptions) (RepoHookInstallResult, error) {
	if st.Active && !opts.Force {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthook,
			Status:   hookStatusUnchanged,
			Stages:   st.Stages,
		}, nil
	}
	bin, err := lefthookBinary()
	if err != nil {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthook,
			Status:   hookStatusFailed,
			Stages:   st.Stages,
			Reason:   err.Error(),
		}, err
	}
	if opts.DryRun {
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthook,
			Status:   hookStatusInstalled,
			Stages:   st.Stages,
		}, nil
	}
	args := []string{"install"}
	if opts.Force {
		args = append(args, "--force")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = r.Dir
	cmd.Env = gitx.CleanGitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return RepoHookInstallResult{
			Path:     r.Path,
			Provider: hookProviderLefthook,
			Status:   hookStatusFailed,
			Stages:   st.Stages,
			Reason:   msg,
		}, fmt.Errorf("%s: lefthook install: %w (%s)", r.Path, err, msg)
	}
	return RepoHookInstallResult{
		Path:     r.Path,
		Provider: hookProviderLefthook,
		Status:   hookStatusInstalled,
		Stages:   st.Stages,
	}, nil
}

func extractConfigFromHookFile(file string) string {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		cfg, ok := strings.CutPrefix(line, "# config: ")
		if !ok {
			continue
		}
		cfg = strings.TrimSpace(cfg)
		if cfg != "" && gitx.Exists(cfg) {
			return cfg
		}
	}
	return ""
}

func findConfigInHooksDir(hooksDir string) string {
	entries, err := os.ReadDir(hooksDir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if cfg := extractConfigFromHookFile(filepath.Join(hooksDir, e.Name())); cfg != "" {
			return cfg
		}
	}
	return ""
}

func resolveLefthookConfigForRepoRun(ctx context.Context, repoDir string) string {
	if hooksDir, err := commonGitHooksDir(ctx, repoDir); err == nil {
		if cfg := findConfigInHooksDir(hooksDir); cfg != "" {
			return cfg
		}
	}
	return findRepoLefthookConfig(repoDir)
}

func runLefthookStage(ctx context.Context, repoDir, stage, configPath string, hookArgs []string, opts HookRunOptions) (HookRunReport, error) {
	rep := HookRunReport{
		Stage:   stage,
		Dir:     repoDir,
		DryRun:  opts.DryRun,
		Success: true,
	}
	if strings.TrimSpace(os.Getenv("LEFTHOOK")) == "0" {
		rep.Steps = []HookStepResult{{Name: hookProviderLefthook, Status: hookStatusSkipped, Error: "skipped via LEFTHOOK=0"}}
		return rep, nil
	}
	bin, err := lefthookBinary()
	if err != nil {
		rep.Success = false
		rep.Steps = []HookStepResult{{Name: hookProviderLefthook, Status: hookStatusFailed, ExitCode: -1, Error: err.Error()}}
		return rep, err
	}
	argv := append([]string{bin, "run", stage}, hookArgs...)
	if opts.DryRun {
		rep.Steps = []HookStepResult{{Name: hookProviderLefthook, Status: "planned", Command: argv}}
		return rep, nil
	}
	stepCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		stepCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	started := time.Now()
	cmd := exec.CommandContext(stepCtx, argv[0], argv[1:]...) //nolint:gosec // executes lefthook binary resolved from PATH or explicit env
	cmd.Dir = repoDir
	env := gitx.CleanGitEnv()
	if configPath != "" {
		env = append(env, "LEFTHOOK_CONFIG="+configPath)
	}
	cmd.Env = env
	cmd.WaitDelay = time.Second
	stdout := &limitedBuffer{limit: MaxExecOutputBytes}
	stderr := &limitedBuffer{limit: MaxExecOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()
	step := HookStepResult{
		Name:       hookProviderLefthook,
		Command:    argv,
		DurationMs: time.Since(started).Milliseconds(),
		Stdout:     stdout.buf.String(),
		Stderr:     stderr.buf.String(),
	}
	if runErr == nil {
		step.Status = hookStatusSucceeded
		rep.Steps = []HookStepResult{step}
		return rep, nil
	}
	step.Status = hookStatusFailed
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		step.ExitCode = exitErr.ExitCode()
	} else {
		step.ExitCode = -1
	}
	step.Error = runErr.Error()
	rep.Success = false
	rep.Steps = []HookStepResult{step}
	return rep, fmt.Errorf("lefthook %s failed (exit %d)", stage, step.ExitCode)
}

func mergeYAMLValues(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(src))
	}
	for k, v := range src {
		if k == "extends" {
			continue
		}
		srcMap, srcIsMap := v.(map[string]any)
		dstMap, dstIsMap := dst[k].(map[string]any)
		if srcIsMap && dstIsMap {
			dst[k] = mergeYAMLValues(dstMap, srcMap)
			continue
		}
		dst[k] = v
	}
	return dst
}

func loadMergedLefthookYAML(file string, visited map[string]bool) (map[string]any, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	if visited[abs] {
		return nil, nil
	}
	visited[abs] = true

	data, err := os.ReadFile(filepath.Clean(abs))
	if err != nil {
		return nil, fmt.Errorf("read lefthook config %s: %w", abs, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse lefthook config %s: %w", abs, err)
	}
	merged := map[string]any{}
	if ext, ok := doc["extends"]; ok {
		for _, rel := range toStringSlice(ext) {
			child := rel
			if !filepath.IsAbs(child) {
				child = filepath.Join(filepath.Dir(abs), filepath.FromSlash(rel))
			}
			childMap, cerr := loadMergedLefthookYAML(child, visited)
			if cerr != nil {
				return nil, cerr
			}
			merged = mergeYAMLValues(merged, childMap)
		}
	}
	return mergeYAMLValues(merged, doc), nil
}

// ExportRepoLefthook materializes all workspace hookPolicies matching r (plus r's own lefthook.yml if present)
// into a single standalone lefthook.yml.
func ExportRepoLefthook(policyCtx HookPolicyContext, r workspace.Repository, opts HookExportOptions) (HookExportReport, error) {
	if r.Missing {
		return HookExportReport{}, fmt.Errorf("repository %q is missing checkout", r.Path)
	}
	matched := MatchHookPolicies(policyCtx, r)
	policyNames, files := policyConfigFiles(policyCtx, matched, r.Dir)
	if len(files) == 0 {
		return HookExportReport{}, fmt.Errorf("no workspace hookPolicies or local lefthook config match %q", r.Path)
	}
	visited := map[string]bool{}
	merged := map[string]any{}
	for _, f := range files {
		part, err := loadMergedLefthookYAML(f, visited)
		if err != nil {
			return HookExportReport{}, err
		}
		merged = mergeYAMLValues(merged, part)
	}
	stages := make([]string, 0)
	for k := range merged {
		if knownGitHookStages[k] {
			stages = append(stages, k)
		}
	}
	sort.Strings(stages)
	raw, err := yaml.Marshal(merged)
	if err != nil {
		return HookExportReport{}, err
	}
	var b strings.Builder
	b.WriteString("# Generated by `agent-repos hooks export` (standalone lefthook configuration)\n")
	if len(policyNames) > 0 {
		fmt.Fprintf(&b, "# Source policies: %s\n", strings.Join(policyNames, ", "))
	}
	b.Write(raw)
	content := b.String()

	target := filepath.Join(r.Dir, "lefthook.yml")
	rep := HookExportReport{
		Repo:     r.Path,
		Target:   target,
		DryRun:   opts.DryRun,
		Policies: policyNames,
		Stages:   stages,
		Content:  content,
	}
	if opts.Write {
		if gitx.Exists(target) && !opts.Force {
			return rep, fmt.Errorf("%s already exists (pass --force to overwrite)", target)
		}
		if !opts.DryRun {
			if err := gitx.AtomicWriteFile(target, []byte(content), 0o644); err != nil {
				return rep, err
			}
			rep.Written = true
		}
	}
	return rep, nil
}

// RenderHookExportReport prints a HookExportReport as JSON, status message (when --write), or YAML content.
func RenderHookExportReport(l i18n.Language, out io.Writer, rep HookExportReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.Written {
		fmt.Fprintf(out, l.T("hooks.export_written"), rep.Repo, rep.Target)
		return nil
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.T("hooks.export_dry_run"), rep.Repo, rep.Target)
	}
	_, err := io.WriteString(out, rep.Content)
	return err
}

func isMergeOrRebaseInProgress(ctx context.Context, dir string) bool {
	gitDir, err := gitx.GitContext(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return false
	}
	base := strings.TrimSpace(gitDir)
	for _, marker := range []string{"MERGE_HEAD", "REBASE_HEAD", "rebase-merge", "rebase-apply"} {
		if gitx.Exists(filepath.Join(base, marker)) {
			return true
		}
	}
	return false
}
