package config

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

// Resolved holds validated runtime settings. Raw command arguments stay private.
type Resolved struct {
	View            ViewSettings
	Context         ContextSettings
	Concurrency     int
	ScanConcurrency int
	ScanTimeout     time.Duration
	ScanCacheTTL    time.Duration
	Retention       runstate.RetentionPolicy
	values          map[string]string
	history         map[string][]layer
}

type layer struct {
	Source string `json:"source"`
	Value  string `json:"value"`
}

// ViewSettings contains creation defaults. Existing views use their stored locations.
type ViewSettings struct{ BaseDir, ParentMode, BranchTemplate string }

// ContextSettings contains default truncation bounds for `agent-repos context`.
// Zero disables the corresponding cap.
type ContextSettings struct {
	MaxInstructionChars int
	MaxSkills           int
	MaxSkillDescChars   int
}

//nolint:gosec // envKeys maps config keys to environment variable names, not credentials.
var envKeys = map[string]string{
	keyViewBase:                   "AGENT_REPOS_VIEW_BASE_DIR",
	keyViewMode:                   "AGENT_REPOS_VIEW_PARENT_MODE",
	keyViewBranch:                 "AGENT_REPOS_VIEW_BRANCH_TEMPLATE",
	"ui.language":                 "AGENT_REPOS_LANG",
	"ui.style":                    "AGENT_REPOS_UI_STYLE",
	"ui.theme":                    "AGENT_REPOS_UI_THEME",
	"ui.icons":                    "AGENT_REPOS_ICONS",
	"ui.columns":                  "AGENT_REPOS_UI_COLUMNS",
	"ui.showMissing":              "AGENT_REPOS_UI_SHOW_MISSING",
	"ui.showClean":                "AGENT_REPOS_UI_SHOW_CLEAN",
	"ui.progress":                 "AGENT_REPOS_UI_PROGRESS",
	keyMaxTokens:                  "AGENT_REPOS_MAX_TOKENS",
	keyContextMaxInstructionChars: EnvContextMaxInstructionChars,
	keyContextMaxSkills:           EnvContextMaxSkills,
	keyContextMaxSkillDescChars:   EnvContextMaxSkillDescChars,
	keyScanTimeout:                EnvScanTimeout,
	keyScanConcurrency:            EnvScanConcurrency,
	keyScanCacheTTL:               EnvScanCacheTTL,
	keyConcurrency:                "AGENT_REPOS_EXEC_CONCURRENCY",
	keyLogsKeep:                   "AGENT_REPOS_LOGS_KEEP",
	keyLogsMaxAge:                 "AGENT_REPOS_LOGS_MAX_AGE",
	"sync.fetchOnStart":           "AGENT_REPOS_SYNC_FETCH_ON_START",
	"sync.mode":                   "AGENT_REPOS_SYNC_MODE",
	"sync.missing":                "AGENT_REPOS_SYNC_MISSING",
	"sync.push":                   "AGENT_REPOS_SYNC_PUSH",
	keyCloneRecursive:             EnvCloneRecursive,
	keyTelemetryEnabled:           "AGENT_REPOS_TELEMETRY",
	keyTelemetryDir:               "AGENT_REPOS_TELEMETRY_DIR",
}

func defaults() map[string]string {
	base := "~/.local/share/agent-repos/views"
	if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
		base = filepath.Join(data, "agent-repos", "views")
	}
	values := map[string]string{
		keyViewBase:                   base,
		keyViewMode:                   "directory",
		keyViewBranch:                 "view/{name}",
		"ui.columns":                  prefAuto,
		keyScanTimeout:                DefaultScanTimeout.String(),
		keyScanConcurrency:            prefAuto,
		keyScanCacheTTL:               "0",
		keyConcurrency:                prefAuto,
		keyLogsKeep:                   strconv.Itoa(runstate.DefaultKeepRuns),
		keyLogsMaxAge:                 "14d",
		keyTelemetryEnabled:           "true",
		keyTelemetryDir:               "",
		keyMaxTokens:                  "",
		keyContextMaxInstructionChars: strconv.Itoa(DefaultContextMaxInstructionChars),
		keyContextMaxSkills:           strconv.Itoa(DefaultContextMaxSkills),
		keyContextMaxSkillDescChars:   strconv.Itoa(DefaultContextMaxSkillDescChars),
	}
	for key, choices := range Preferences {
		values[key] = choices[0]
	}
	return values
}

func (r *Resolved) add(key, source, value string) {
	if key == keyConcurrency || key == keyScanConcurrency || key == keyScanCacheTTL || key == keyLogsKeep || key == keyScanTimeout ||
		key == keyContextMaxInstructionChars || key == keyContextMaxSkills || key == keyContextMaxSkillDescChars {
		value = strings.TrimSpace(value)
	}
	if value == "" && source != "default" {
		return
	}
	r.values[key] = value
	// Redact before collecting history, including values that lose precedence.
	if !strings.Contains(key, ".") && value != "" && value != "manual" && value != "pi" {
		value = "[redacted]"
	}
	r.history[key] = append(r.history[key], layer{source, value})
}

func loadLocalGitReposConfigContext(ctx context.Context, root string) (map[string]string, error) {
	result := map[string]string{}
	data, err := gitx.GitReadContext(ctx, root, "config", "--local", "--no-includes", "-z", "--get-regexp", `^repos\.`)
	if gitx.NoMatch(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for record := range strings.SplitSeq(strings.TrimSuffix(data, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		k, v, ok := strings.Cut(record, "\n")
		if !ok {
			continue
		}
		// git config lowercases section and key names; map back case-insensitively below.
		if name, trimmed := strings.CutPrefix(strings.ToLower(k), "repos."); trimmed {
			result[name] = v
		}
	}
	return result, nil
}

func (r *Resolved) loadFilesContext(ctx context.Context, root string) error {
	_, global, _, err := GlobalConfigContext(ctx)
	if err != nil {
		return err
	}
	var m manifest.Manifest
	var local map[string]string
	if root != "" {
		m, err = manifest.Load(root)
		if err != nil {
			return err
		}
		_, local, err = LocalConfigContext(ctx, root)
		if err != nil {
			return err
		}
	}
	shared := m.SharedPreferences()
	if m.Clone.Recursive != nil {
		shared[keyCloneRecursive] = strconv.FormatBool(*m.Clone.Recursive)
	}
	var gitReposCfg map[string]string
	if root != "" && gitx.Exists(filepath.Join(root, ".git")) {
		gitReposCfg, err = loadLocalGitReposConfigContext(ctx, root)
		if err != nil {
			return err
		}
	}
	for _, key := range Keys {
		// Keep the historical Agent order: shared prompt < global < Git < local.
		r.add(key, "project", m.Agent[key])
		r.add(key, "global", global[key])
		r.add(key, "project", shared[key])
		if gitReposCfg != nil && !strings.Contains(key, ".") {
			r.add(key, "git", gitReposCfg[strings.ToLower(key)])
		}
		r.add(key, "local", local[key])
	}
	return nil
}

// Value returns the effective resolved string value for key.
func (r *Resolved) Value(key string) string {
	return r.values[key]
}

// Resolve merges configured keys, not whole files. Empty root selects global
// defaults only; only flags explicitly supplied by the caller belong in flags.
func Resolve(root string, flags map[string]string) (Resolved, error) {
	return ResolveContext(context.Background(), root, flags)
}

// ResolveContext is the context-aware variant of Resolve.
func ResolveContext(ctx context.Context, root string, flags map[string]string) (Resolved, error) {
	r := Resolved{values: map[string]string{}, history: map[string][]layer{}}
	base := defaults()
	for _, key := range Keys {
		r.add(key, "default", base[key])
	}
	if err := r.loadFilesContext(ctx, root); err != nil {
		return Resolved{}, err
	}
	if root != "" {
		for key, name := range envKeys {
			value := os.Getenv(name)
			if err := ValidatePref(key, value); err != nil {
				return Resolved{}, fmt.Errorf("%s: %w", name, err)
			}
			r.add(key, "env", value)
		}
		for key, value := range flags {
			if _, ok := envKeys[key]; !ok {
				return Resolved{}, fmt.Errorf("unknown preference: %s", key)
			}
			if err := ValidatePref(key, value); err != nil {
				return Resolved{}, err
			}
			r.add(key, "flag", value)
		}
	}
	r.View = ViewSettings{BaseDir: r.values[keyViewBase], ParentMode: r.values[keyViewMode], BranchTemplate: r.values[keyViewBranch]}
	r.Context = ContextSettings{
		MaxInstructionChars: parseContextInt(r.values[keyContextMaxInstructionChars], DefaultContextMaxInstructionChars),
		MaxSkills:           parseContextInt(r.values[keyContextMaxSkills], DefaultContextMaxSkills),
		MaxSkillDescChars:   parseContextInt(r.values[keyContextMaxSkillDescChars], DefaultContextMaxSkillDescChars),
	}
	r.Concurrency = gitx.DefaultExecConcurrency()
	if v := r.values[keyConcurrency]; v != prefAuto {
		r.Concurrency, _ = strconv.Atoi(v)
	}
	r.ScanConcurrency, _ = ParseScanConcurrency(r.values[keyScanConcurrency])
	r.ScanTimeout, _ = ParseScanTimeout(r.values[keyScanTimeout])
	r.ScanCacheTTL, _ = ParseScanCacheTTL(r.values[keyScanCacheTTL])
	r.Retention.Keep, _ = strconv.Atoi(r.values[keyLogsKeep])
	r.Retention.MaxAge, _ = runstate.ParseMaxAge(r.values[keyLogsMaxAge])
	return r, nil
}

type explanation struct {
	Key string `json:"key"`
	layer
	Layers []layer `json:"layers,omitempty"`
}

// Query prints safe, low-to-high precedence traces without executing Agent commands.
func Query(out io.Writer, root string, args []string, flags map[string]string, asJSON bool) error {
	keys := Keys
	switch {
	case args[0] == "list" && len(args) == 1:
	case (args[0] == "get" || args[0] == "explain") && len(args) == 2 && slices.Contains(Keys, args[1]):
		keys = args[1:]
	default:
		return fmt.Errorf("expected config list, get KEY or explain KEY (known keys: %s)", strings.Join(Keys, ", "))
	}
	r, err := Resolve(root, flags)
	if err != nil {
		return err
	}
	entries := make([]explanation, 0, len(keys))
	for _, key := range keys {
		trace := r.history[key]
		e := explanation{Key: key, layer: trace[len(trace)-1]}
		if args[0] == "explain" {
			e.Layers = trace
		}
		entries = append(entries, e)
	}
	if asJSON {
		if args[0] == "list" {
			return json.NewEncoder(out).Encode(entries)
		}
		return json.NewEncoder(out).Encode(entries[0])
	}
	for _, e := range entries {
		if args[0] == "get" {
			fmt.Fprintln(out, e.Value)
			continue
		}
		fmt.Fprintf(out, "%s = %s (%s)\n", e.Key, e.Value, e.Source)
		for _, item := range e.Layers {
			fmt.Fprintf(out, "  %-10s %s\n", item.Source, item.Value)
		}
	}
	return nil
}

func parseContextInt(raw string, fallback int) int {
	v := strings.TrimSpace(raw)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}
