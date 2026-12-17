package manifest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SharedPreferences flattens only sections allowed to participate in preference resolution.
func (m Manifest) SharedPreferences() map[string]string {
	values := map[string]string{}
	for section, entries := range map[string]map[string]string{"ui": m.UI, "exec": m.Exec} {
		for k, v := range entries {
			values[section+"."+k] = v
		}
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
	"sync.fetchOnStart": {"false", "true"},
}

// ValidateSharedPreference limits tracked files to non-executable preferences.
// In particular, a checkout must not enable fetching or change log retention.
func ValidateSharedPreference(key, value string) error {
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
