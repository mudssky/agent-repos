package i18n

import (
	"embed"
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed locales/*.yaml
var localeFiles embed.FS

// DiagnosticRule matches an error substring to a localized user-facing hint.
type DiagnosticRule struct {
	Match string `yaml:"match"`
	Hint  string `yaml:"hint"`
}

// DiagnosticLocale holds the default diagnostic header and ordered matching rules.
type DiagnosticLocale struct {
	Default string           `yaml:"default"`
	Rules   []DiagnosticRule `yaml:"rules"`
}

// LocaleBundle holds all localized strings for one language.
type LocaleBundle struct {
	Commands    map[string]string `yaml:"commands"`
	Flags       map[string]string `yaml:"flags"`
	Reasons     map[string]string `yaml:"reasons"`
	Diagnostics DiagnosticLocale  `yaml:"diagnostics"`
	Messages    map[string]string `yaml:"messages"`
}

// Locales contains the embedded locale bundles indexed by canonical Language.
var Locales = mustLoadLocales()

func mustLoadLocales() map[Language]LocaleBundle {
	out := map[Language]LocaleBundle{}
	for _, lang := range []Language{"en", "zh-CN"} {
		data, err := localeFiles.ReadFile("locales/" + string(lang) + ".yaml")
		if err != nil {
			panic(fmt.Sprintf("read embedded locale %s: %v", lang, err))
		}
		var b LocaleBundle
		if err := yaml.Unmarshal(data, &b); err != nil {
			panic(fmt.Sprintf("parse embedded locale %s: %v", lang, err))
		}
		out[lang] = b
	}
	return out
}

// Language represents an active UI locale ("en" or "zh-CN").
type Language string

// Resolve converts a language setting or system locale into a supported Language.
func Resolve(value string) Language {
	if value == "" || value == "auto" {
		for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			if v := os.Getenv(k); v != "" {
				value = v
				break
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(value), "zh") {
		return "zh-CN"
	}
	return "en"
}

// Bundle returns the LocaleBundle for l, falling back to English.
func (l Language) Bundle() LocaleBundle {
	if b, ok := Locales[l]; ok {
		return b
	}
	return Locales["en"]
}

// T looks up a message key with fallback to English and finally the raw key.
func (l Language) T(key string) string {
	if v, ok := l.Bundle().Messages[key]; ok && v != "" {
		return v
	}
	if v, ok := Locales["en"].Messages[key]; ok && v != "" {
		return v
	}
	return key
}

// Tf formats a localized message key with fmt.Sprintf.
func (l Language) Tf(key string, args ...any) string {
	return fmt.Sprintf(l.T(key), args...)
}

// CommandDesc returns the localized description for a Cobra command name.
func (l Language) CommandDesc(name string) string {
	if v, ok := l.Bundle().Commands[name]; ok && v != "" {
		return v
	}
	return Locales["en"].Commands[name]
}

// FlagDesc returns the localized description for a Cobra flag name.
func (l Language) FlagDesc(name string) string {
	if v, ok := l.Bundle().Flags[name]; ok && v != "" {
		return v
	}
	return Locales["en"].Flags[name]
}

// Reason translates a canonical English blocker reason when running in zh-CN.
func (l Language) Reason(why string) string {
	if l != "zh-CN" {
		return why
	}
	reasons := l.Bundle().Reasons
	if v, ok := reasons[why]; ok {
		return v
	}
	if branch, ok := strings.CutPrefix(why, "expected branch "); ok {
		if prefix, ok := reasons["expected branch "]; ok {
			return prefix + branch
		}
	}
	return why
}

// Diagnostic prefixes an error with a localized actionable hint while keeping concise error context.
func (l Language) Diagnostic(err error) string {
	diag := l.Bundle().Diagnostics
	msg := err.Error()
	for _, rule := range diag.Rules {
		if strings.Contains(msg, rule.Match) {
			return rule.Hint + "\n" + msg
		}
	}
	if l == "zh-CN" && diag.Default != "" {
		return diag.Default + "\n" + msg
	}
	return msg
}
