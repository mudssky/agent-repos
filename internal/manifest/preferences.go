package manifest

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// SharedPreferences flattens only sections allowed to participate in preference resolution.
func (m Manifest) SharedPreferences() map[string]string {
	values := map[string]string{}
	for section, entries := range map[string]map[string]string{
		"ui":   m.UI,
		"exec": m.Exec,
		"view": m.View,
	} {
		for k, v := range entries {
			values[section+"."+k] = v
		}
	}
	if m.Context.MaxInstructionChars.Set {
		values["context.maxInstructionChars"] = strconv.Itoa(m.Context.MaxInstructionChars.Value)
	}
	if m.Context.MaxSkills.Set {
		values["context.maxSkills"] = strconv.Itoa(m.Context.MaxSkills.Value)
	}
	if m.Context.MaxSkillDescChars.Set {
		values["context.maxSkillDescChars"] = strconv.Itoa(m.Context.MaxSkillDescChars.Value)
	}
	return values
}

const autoPreference = "auto"

// Preferences maps enum preference keys to their allowed values (first value is default).
var Preferences = map[string][]string{
	"ui.style":          {"dashboard", "compact", "plain"},
	"ui.theme":          {autoPreference, "light", "dark", "mono"},
	"ui.language":       {autoPreference, "zh-CN", "en"},
	"ui.icons":          {autoPreference, "nerdfont", "unicode", "ascii"},
	"ui.showMissing":    {"summary", "all", "hide"},
	"ui.showClean":      {"all", "summary", "hide"},
	"ui.progress":       {"stream", "bar", "log", "off"},
	"sync.fetchOnStart": {"false", "true"},
	"sync.mode":         {"best-effort", "strict"},
	"sync.missing":      {"skip", "fail"},
	"sync.push":         {"true", "false"},
	"clone.recursive":   {"false", "true"},
}

// ValidateSharedPreference limits tracked files to non-executable preferences.
// In particular, a checkout must not enable fetching or change log retention.
func ValidateSharedPreference(key, value string) error {
	switch key {
	case "view.parentMode":
		if value != "" && value != "directory" && value != "worktree" {
			return errors.New("view.parentMode: expected directory or worktree")
		}
		return nil
	case "view.baseDir":
		if value != "" && ((!filepath.IsAbs(value) && !strings.HasPrefix(value, "~/")) || strings.IndexFunc(value, unicode.IsControl) >= 0) {
			return errors.New("view.baseDir: expected absolute or home-relative path")
		}
		return nil
	case "view.branchTemplate":
		if strings.ContainsAny(strings.ReplaceAll(value, "{name}", ""), "{}") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("view.branchTemplate: only {name} is supported")
		}
		return nil
	}
	if strings.HasPrefix(key, "context.") {
		return validateContextSharedPreference(key, value)
	}
	if !strings.HasPrefix(key, "ui.") && !strings.HasPrefix(key, "exec.") {
		return fmt.Errorf("not a shared preference: %s", key)
	}
	if key == "ui.columns" {
		return ValidateColumns(value)
	}
	if key == "exec.concurrency" {
		v := strings.TrimSpace(value)
		if v == "" || v == autoPreference {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 32 {
			return fmt.Errorf("%s: expected auto or integer between 1 and 32", key)
		}
		return nil
	}
	allowed, ok := Preferences[key]
	if !ok || (value != "" && !slices.Contains(allowed, value)) {
		return fmt.Errorf("unknown preference or invalid value for %s", key)
	}
	return nil
}

func validateContextSharedPreference(key, value string) error {
	switch key {
	case "context.maxInstructionChars", "context.maxSkills", "context.maxSkillDescChars":
		v := strings.TrimSpace(value)
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("%s: expected non-negative integer (0 disables truncation)", key)
		}
		return nil
	default:
		return fmt.Errorf("unknown preference or invalid value for %s", key)
	}
}
