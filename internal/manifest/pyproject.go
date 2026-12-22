package manifest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/mudssky/agent-repos/internal/gitx"
)

// PyprojectMeta holds optional agent-repos metadata and scripts extracted from pyproject.toml.
// Priority order for a Python repository is:
//  1. agent-repos.yaml / .agent-repos.yaml
//  2. pyproject.toml [tool.agent-repos] (or [tool.agent_repos])
//  3. pyproject.toml [project].description (fallback only) and [tool.poe.tasks]
type PyprojectMeta struct {
	ExplicitDesc    string
	FallbackDesc    string
	Tags            []string
	ExplicitScripts map[string]ScriptSpec
	FallbackScripts map[string]ScriptSpec
}

type rawPyprojectTOML struct {
	Project struct {
		Description string `toml:"description"`
	} `toml:"project"`
	Tool struct {
		AgentRepos      *rawPyprojectAgentRepos `toml:"agent-repos"`
		AgentReposUnder *rawPyprojectAgentRepos `toml:"agent_repos"`
		Poe             *struct {
			Tasks map[string]any `toml:"tasks"`
		} `toml:"poe"`
	} `toml:"tool"`
}

type rawPyprojectAgentRepos struct {
	Desc    string         `toml:"desc"`
	Tags    []string       `toml:"tags"`
	Scripts map[string]any `toml:"scripts"`
}

func isValidScriptName(name string) bool {
	return strings.TrimSpace(name) != "" &&
		strings.IndexFunc(name, unicode.IsSpace) < 0 &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func toStringSlice(raw any) ([]string, bool) {
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func parseTOMLScriptTable(v map[string]any) (ScriptSpec, error) {
	var spec ScriptSpec
	if desc, ok := v["desc"].(string); ok {
		spec.Desc = strings.TrimSpace(desc)
	}
	if scopeRaw, exists := v["scope"]; exists {
		scope, ok := toStringSlice(scopeRaw)
		if !ok {
			return spec, errors.New("script scope must be a string array")
		}
		spec.Scope = scope
	}
	if ff, ok := v["failFast"].(bool); ok {
		spec.FailFast = ff
	} else if ff, ok := v["fail_fast"].(bool); ok {
		spec.FailFast = ff
	}
	if rawC, exists := v["concurrency"]; exists {
		ci, ok := rawC.(int64)
		if !ok || ci < 1 || ci > 32 {
			return spec, fmt.Errorf("invalid script concurrency %v (expected 1-32)", rawC)
		}
		spec.Concurrency = int(ci)
	}
	if ts, ok := v["timeout"].(string); ok && strings.TrimSpace(ts) != "" {
		d, err := time.ParseDuration(ts)
		if err != nil || d < 0 {
			return spec, fmt.Errorf("invalid script timeout %q", ts)
		}
		spec.Timeout = d
	}
	cmdRaw, exists := v["cmd"]
	if !exists {
		return spec, errors.New("script table requires cmd")
	}
	return applyTOMLScriptCmd(spec, cmdRaw)
}

func applyTOMLScriptCmd(spec ScriptSpec, cmdRaw any) (ScriptSpec, error) {
	switch cv := cmdRaw.(type) {
	case string:
		if strings.TrimSpace(cv) == "" {
			return spec, errors.New("script cmd cannot be empty")
		}
		spec.Shell = cv
		return spec, nil
	case []any:
		args, ok := toStringSlice(cv)
		if !ok || len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return spec, errors.New("script cmd array must contain non-empty strings")
		}
		spec.Args = args
		return spec, nil
	default:
		return spec, errors.New("script cmd must be a string or string array")
	}
}

func parseTOMLScriptSpec(raw any) (ScriptSpec, error) {
	var spec ScriptSpec
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return spec, errors.New("script shell cannot be empty")
		}
		spec.Shell = v
		return spec, nil
	case []any:
		args, ok := toStringSlice(v)
		if !ok || len(args) == 0 || strings.TrimSpace(args[0]) == "" {
			return spec, errors.New("script command array must contain non-empty strings")
		}
		spec.Args = args
		return spec, nil
	case map[string]any:
		return parseTOMLScriptTable(v)
	default:
		return spec, errors.New("script must be a string, string array, or table")
	}
}

func detectPoeCommand(dir, taskName string) []string {
	switch {
	case gitx.Exists(filepath.Join(dir, "uv.lock")):
		return []string{"uv", "run", "poe", taskName}
	case gitx.Exists(filepath.Join(dir, "poetry.lock")):
		return []string{"poetry", "run", "poe", taskName}
	default:
		return []string{"poe", taskName}
	}
}

func describePoeTask(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if help, ok := v["help"].(string); ok && strings.TrimSpace(help) != "" {
			return strings.TrimSpace(help)
		}
		if cmd, ok := v["cmd"].(string); ok && strings.TrimSpace(cmd) != "" {
			return strings.TrimSpace(cmd)
		}
		if shell, ok := v["shell"].(string); ok && strings.TrimSpace(shell) != "" {
			return strings.TrimSpace(shell)
		}
	}
	return ""
}

// LoadPyprojectTOML reads optional metadata and runnable scripts from dir/pyproject.toml.
// Missing or malformed pyproject.toml files return a zero struct without error so non-Python
// or partially edited repositories never break workspace discovery.
func LoadPyprojectTOML(dir string) PyprojectMeta {
	file := filepath.Join(dir, "pyproject.toml")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return PyprojectMeta{}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return PyprojectMeta{}
	}
	var raw rawPyprojectTOML
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return PyprojectMeta{}
	}

	meta := PyprojectMeta{
		FallbackDesc:    strings.TrimSpace(raw.Project.Description),
		ExplicitScripts: map[string]ScriptSpec{},
		FallbackScripts: map[string]ScriptSpec{},
	}

	if raw.Tool.Poe != nil {
		for name, taskRaw := range raw.Tool.Poe.Tasks {
			if !isValidScriptName(name) {
				continue
			}
			desc := "[pyproject.toml/poe]"
			if detail := describePoeTask(taskRaw); detail != "" {
				desc += " " + detail
			}
			meta.FallbackScripts[name] = ScriptSpec{
				Desc: desc,
				Args: detectPoeCommand(dir, name),
			}
		}
	}

	cfg := raw.Tool.AgentRepos
	if cfg == nil {
		cfg = raw.Tool.AgentReposUnder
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
			if spec, err := parseTOMLScriptSpec(rawSpec); err == nil {
				meta.ExplicitScripts[name] = spec
			}
		}
	}
	return meta
}
