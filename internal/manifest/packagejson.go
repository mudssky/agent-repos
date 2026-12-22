package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
)

// PackageJSONMeta holds optional agent-repos metadata and scripts extracted from package.json.
// Priority order for a repository is:
//  1. agent-repos.yaml / .agent-repos.yaml
//  2. package.json "agentRepos" (or "agent-repos") object
//  3. package.json top-level "description" (fallback only) and "scripts" (via detected package manager)
type PackageJSONMeta struct {
	ExplicitDesc    string
	FallbackDesc    string
	Tags            []string
	ExplicitScripts map[string]ScriptSpec
	FallbackScripts map[string]ScriptSpec
	Scripts         map[string]ScriptSpec
	PkgManager      string
}

type rawPackageJSON struct {
	Description    string            `json:"description"`
	PackageManager string            `json:"packageManager"`
	Scripts        map[string]string `json:"scripts"`
	AgentRepos     *rawAgentReposObj `json:"agentRepos"`
	AgentReposDash *rawAgentReposObj `json:"agent-repos"`
}

type rawAgentReposObj struct {
	Desc    string                     `json:"desc"`
	Tags    []string                   `json:"tags"`
	Scripts map[string]json.RawMessage `json:"scripts"`
}

// DetectPackageManager infers the Node package manager for dir from lockfiles or packageManager field.
func DetectPackageManager(dir, pkgManagerField string) string {
	pm := strings.ToLower(strings.TrimSpace(pkgManagerField))
	switch {
	case strings.HasPrefix(pm, "pnpm@") || pm == "pnpm":
		return "pnpm"
	case strings.HasPrefix(pm, "yarn@") || pm == "yarn":
		return "yarn"
	case strings.HasPrefix(pm, "bun@") || pm == "bun":
		return "bun"
	case strings.HasPrefix(pm, "npm@") || pm == "npm":
		return "npm"
	}
	switch {
	case gitx.Exists(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm"
	case gitx.Exists(filepath.Join(dir, "yarn.lock")):
		return "yarn"
	case gitx.Exists(filepath.Join(dir, "bun.lock")) || gitx.Exists(filepath.Join(dir, "bun.lockb")):
		return "bun"
	default:
		return "npm"
	}
}

func parseJSONScriptObject(raw json.RawMessage) (ScriptSpec, error) {
	var spec ScriptSpec
	var obj struct {
		Desc        string          `json:"desc"`
		Cmd         json.RawMessage `json:"cmd"`
		Scope       []string        `json:"scope"`
		Timeout     string          `json:"timeout"`
		FailFast    bool            `json:"failFast"`
		Concurrency int             `json:"concurrency"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return spec, err
	}
	spec.Desc = strings.TrimSpace(obj.Desc)
	spec.Scope = obj.Scope
	spec.FailFast = obj.FailFast
	if obj.Concurrency < 0 || obj.Concurrency > 32 {
		return spec, fmt.Errorf("invalid script concurrency %d (expected 1-32)", obj.Concurrency)
	}
	spec.Concurrency = obj.Concurrency
	if obj.Timeout != "" {
		d, err := time.ParseDuration(obj.Timeout)
		if err != nil || d < 0 {
			return spec, fmt.Errorf("invalid script timeout %q", obj.Timeout)
		}
		spec.Timeout = d
	}
	cmdTrim := strings.TrimSpace(string(obj.Cmd))
	if cmdTrim == "" || cmdTrim == "null" {
		return spec, errors.New("script object requires cmd")
	}
	switch cmdTrim[0] {
	case '"':
		if err := json.Unmarshal(obj.Cmd, &spec.Shell); err != nil || strings.TrimSpace(spec.Shell) == "" {
			return spec, errors.New("script cmd must be a non-empty string or string array")
		}
	case '[':
		if err := json.Unmarshal(obj.Cmd, &spec.Args); err != nil || len(spec.Args) == 0 || strings.TrimSpace(spec.Args[0]) == "" {
			return spec, errors.New("script cmd array cannot be empty")
		}
	default:
		return spec, errors.New("script cmd must be a string or string array")
	}
	return spec, nil
}

func parseJSONScriptSpec(raw json.RawMessage) (ScriptSpec, error) {
	var spec ScriptSpec
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return spec, errors.New("script must be a non-empty string, string array, or object")
	}
	switch trimmed[0] {
	case '"':
		var shell string
		if err := json.Unmarshal(raw, &shell); err != nil {
			return spec, err
		}
		if strings.TrimSpace(shell) == "" {
			return spec, errors.New("script shell cannot be empty")
		}
		spec.Shell = shell
		return spec, nil
	case '[':
		var args []string
		if err := json.Unmarshal(raw, &args); err != nil {
			return spec, err
		}
		if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return spec, errors.New("script command array cannot be empty")
		}
		spec.Args = args
		return spec, nil
	case '{':
		return parseJSONScriptObject(raw)
	default:
		return spec, errors.New("script must be a string, string array, or object")
	}
}

// LoadPackageJSON reads optional metadata and runnable scripts from dir/package.json.
// Missing or malformed package.json files return a zero struct without error so non-Node
// or partially edited repositories never break workspace discovery.
func LoadPackageJSON(dir string) PackageJSONMeta {
	file := filepath.Join(dir, "package.json")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return PackageJSONMeta{}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return PackageJSONMeta{}
	}
	var raw rawPackageJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return PackageJSONMeta{}
	}

	pm := DetectPackageManager(dir, raw.PackageManager)
	meta := PackageJSONMeta{
		FallbackDesc:    strings.TrimSpace(raw.Description),
		ExplicitScripts: map[string]ScriptSpec{},
		FallbackScripts: map[string]ScriptSpec{},
		Scripts:         map[string]ScriptSpec{},
		PkgManager:      pm,
	}
	for name, cmdStr := range raw.Scripts {
		if !isValidScriptName(name) {
			continue
		}
		spec := ScriptSpec{
			Desc: "[package.json] " + strings.TrimSpace(cmdStr),
			Args: []string{pm, "run", name},
		}
		meta.FallbackScripts[name] = spec
		meta.Scripts[name] = spec
	}

	cfg := raw.AgentRepos
	if cfg == nil {
		cfg = raw.AgentReposDash
	}
	if cfg != nil {
		meta.ExplicitDesc = strings.TrimSpace(cfg.Desc)
		var validTags []string
		for _, tag := range cfg.Tags {
			if ValidateTag(tag) == nil {
				validTags = append(validTags, tag)
			}
		}
		meta.Tags = MergeTags(validTags)
		for name, rawSpec := range cfg.Scripts {
			if !isValidScriptName(name) {
				continue
			}
			if spec, err := parseJSONScriptSpec(rawSpec); err == nil {
				meta.ExplicitScripts[name] = spec
				meta.Scripts[name] = spec
			}
		}
	}
	return meta
}

// EffectiveScripts returns the merged runnable scripts for dir, with priority:
//  1. agent-repos.yaml / .agent-repos.yaml
//  2. package.json#agentRepos and pyproject.toml#[tool.agent-repos]
//  3. package.json#scripts and pyproject.toml#[tool.poe.tasks]
func EffectiveScripts(dir string) (map[string]ScriptSpec, error) {
	m, err := Load(dir)
	if err != nil {
		return nil, err
	}
	pkg := LoadPackageJSON(dir)
	py := LoadPyprojectTOML(dir)
	out := make(map[string]ScriptSpec, len(py.FallbackScripts)+len(pkg.FallbackScripts)+len(py.ExplicitScripts)+len(pkg.ExplicitScripts)+len(m.Scripts))
	maps.Copy(out, py.FallbackScripts)
	maps.Copy(out, pkg.FallbackScripts)
	maps.Copy(out, py.ExplicitScripts)
	maps.Copy(out, pkg.ExplicitScripts)
	maps.Copy(out, m.Scripts)
	return out, nil
}
