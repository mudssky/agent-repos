package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"go.yaml.in/yaml/v3"
)

//go:embed locales/*.yaml
var localeFiles embed.FS

type diagnosticRule struct {
	Match string `yaml:"match"`
	Hint  string `yaml:"hint"`
}

type diagnosticLocale struct {
	Default string           `yaml:"default"`
	Rules   []diagnosticRule `yaml:"rules"`
}

type localeBundle struct {
	Commands    map[string]string `yaml:"commands"`
	Flags       map[string]string `yaml:"flags"`
	Reasons     map[string]string `yaml:"reasons"`
	Diagnostics diagnosticLocale  `yaml:"diagnostics"`
	Messages    map[string]string `yaml:"messages"`
}

var locales = mustLoadLocales()

func mustLoadLocales() map[language]localeBundle {
	out := map[language]localeBundle{}
	for _, lang := range []language{"en", "zh-CN"} {
		data, err := localeFiles.ReadFile("locales/" + string(lang) + ".yaml")
		if err != nil {
			panic(fmt.Sprintf("read embedded locale %s: %v", lang, err))
		}
		var b localeBundle
		if err := yaml.Unmarshal(data, &b); err != nil {
			panic(fmt.Sprintf("parse embedded locale %s: %v", lang, err))
		}
		out[lang] = b
	}
	return out
}

type language string

func (l language) bundle() localeBundle {
	if b, ok := locales[l]; ok {
		return b
	}
	return locales["en"]
}

func (l language) t(key string) string {
	if v, ok := l.bundle().Messages[key]; ok && v != "" {
		return v
	}
	if v, ok := locales["en"].Messages[key]; ok && v != "" {
		return v
	}
	return key
}

func (l language) tf(key string, args ...any) string {
	return fmt.Sprintf(l.t(key), args...)
}

func (l language) commandDesc(name string) string {
	if v, ok := l.bundle().Commands[name]; ok && v != "" {
		return v
	}
	return locales["en"].Commands[name]
}

func (l language) flagDesc(name string) string {
	if v, ok := l.bundle().Flags[name]; ok && v != "" {
		return v
	}
	return locales["en"].Flags[name]
}

// Help runs before Cobra's pre-run hooks and must also work outside a repository.
func commandLanguage(cmd *cobra.Command) language {
	flags := cmd.Root().PersistentFlags()
	value, _ := flags.GetString("lang")
	if value == "" {
		value = os.Getenv("AGENT_REPOS_LANG")
	}
	if value == "" {
		dir, _ := flags.GetString("directory")
		if root, err := resolveWorkspaceRoot(dir, flags.Changed("directory")); err == nil && exists(filepath.Join(root, localName)) {
			if _, cfg, err := localConfig(root); err == nil {
				value = cfg["ui.language"]
			}
		}
	}
	if value == "" {
		if _, cfg, gf, err := globalConfig(); err == nil && gf != "" && exists(gf) {
			value = cfg["ui.language"]
		}
	}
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

func installHelp(root *cobra.Command) {
	original := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		l := commandLanguage(cmd)
		if l != "zh-CN" {
			original(cmd, args)
			return
		}
		out := cmd.OutOrStdout()
		cmd.InitDefaultHelpFlag()
		fmt.Fprintln(out, l.commandDesc(cmd.Name()))
		fmt.Fprintln(out, "\n"+l.t("help.usage"))
		fmt.Fprintln(out, " ", strings.NewReplacer("[flags]", "[选项]", "[path|@group ...]", "[路径|@分组 ...]", "[path|@group]", "[路径|@分组]").Replace(cmd.UseLine()))
		if cmd.HasAvailableSubCommands() {
			fmt.Fprintln(out, " ", cmd.CommandPath(), "[命令] [选项]\n\n"+l.t("help.available_commands"))
			for _, sub := range cmd.Commands() {
				if !sub.Hidden {
					fmt.Fprintf(out, "  %-12s %s\n", sub.Name(), l.commandDesc(sub.Name()))
				}
			}
		}
		for _, group := range []struct {
			name  string
			flags *pflag.FlagSet
		}{{l.t("help.flags"), cmd.LocalFlags()}, {l.t("help.global_flags"), cmd.InheritedFlags()}} {
			if !group.flags.HasAvailableFlags() {
				continue
			}
			fmt.Fprintln(out, "\n"+group.name)
			group.flags.VisitAll(func(f *pflag.Flag) {
				if f.Hidden {
					return
				}
				label := "    --" + f.Name
				if f.Shorthand != "" {
					label = "-" + f.Shorthand + ", --" + f.Name
				}
				if f.Value.Type() == "string" {
					label += " <值>"
				}
				fmt.Fprintf(out, "  %-24s %s\n", label, l.flagDesc(f.Name))
			})
		}
		if cmd.HasExample() {
			fmt.Fprintln(out, "\n"+l.t("help.examples")+"\n"+cmd.Example)
		}
		if cmd == root {
			fmt.Fprintln(out, "\n"+l.t("help.more_info"))
		}
	})
}

func (l language) reason(why string) string {
	if l != "zh-CN" {
		return why
	}
	reasons := l.bundle().Reasons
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

func (l language) diagnostic(err error) string {
	if l != "zh-CN" {
		return err.Error()
	}
	// Preserve Git's original diagnostic, including its exact path and reference.
	diag := l.bundle().Diagnostics
	hint := diag.Default
	for _, rule := range diag.Rules {
		if strings.Contains(err.Error(), rule.Match) {
			hint = rule.Hint
			break
		}
	}
	return hint + "\n" + err.Error()
}
