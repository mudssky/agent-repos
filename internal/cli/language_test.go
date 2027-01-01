package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestLanguageSelection(t *testing.T) {
	root := seed(t, setup(t), "workspace")
	run(t, root, "config", "set", "ui.language", "zh-CN")
	for _, args := range [][]string{{"--help"}, {"help", "sync"}, {"menu", "--help"}, {"commit", "--help"}, {"config", "-h"}, {"update", "--help"}} {
		got := run(t, root, args...)
		if !strings.Contains(got, "用法") || !strings.Contains(got, "界面语言") {
			t.Fatal(got)
		}
	}
	if got := run(t, root, "status"); !strings.Contains(got, "状态") {
		t.Fatal(got)
	}
	t.Setenv("AGENT_REPOS_LANG", "en")
	if got := run(t, root, "--help"); !strings.Contains(got, "Available Commands") {
		t.Fatal(got)
	}
	if got := run(t, root, "--lang=zh-CN", "commit", "--help"); !strings.Contains(got, "手动提交说明") {
		t.Fatal(got)
	}
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	if got := run(t, root, "--lang", "auto", "status"); !strings.Contains(got, "无上游") {
		t.Fatal(got)
	}
	if run(t, root, "--lang", "zh-CN", "status", "--json") != run(t, root, "--lang", "en", "status", "--json") {
		t.Fatal("localized machine output")
	}
	if err := config.EditConfig(root, []string{"set", "ui.language", "no-such-language"}); err == nil {
		t.Fatal("invalid language accepted")
	}
}

func formatVerbs(s string) []string {
	re := regexp.MustCompile(`%[%#\-\+ .\d]*[a-zA-Z]`)
	var out []string
	for _, m := range re.FindAllString(s, -1) {
		if m == "%%" {
			continue
		}
		out = append(out, m)
	}
	return out
}

func TestLocaleCompletenessAndCobraCoverage(t *testing.T) {
	t.Parallel()
	en := i18n.Locales["en"]
	zh := i18n.Locales["zh-CN"]

	checkMaps := func(section string, a, b map[string]string) {
		t.Helper()
		for k, v := range a {
			if strings.TrimSpace(v) == "" {
				t.Errorf("en.%s[%q] is empty", section, k)
			}
			bv, ok := b[k]
			if !ok || strings.TrimSpace(bv) == "" {
				t.Errorf("zh-CN.%s[%q] missing or empty", section, k)
				continue
			}
			if !reflect.DeepEqual(formatVerbs(v), formatVerbs(bv)) {
				t.Errorf("%s[%q] format verbs mismatch: en=%v zh=%v", section, k, formatVerbs(v), formatVerbs(bv))
			}
		}
		for k := range b {
			if _, ok := a[k]; !ok {
				t.Errorf("en.%s[%q] missing (present in zh-CN)", section, k)
			}
		}
	}

	checkMaps("commands", en.Commands, zh.Commands)
	checkMaps("flags", en.Flags, zh.Flags)
	checkMaps("reasons", en.Reasons, zh.Reasons)
	checkMaps("messages", en.Messages, zh.Messages)

	if len(en.Diagnostics.Rules) == 0 || len(en.Diagnostics.Rules) != len(zh.Diagnostics.Rules) {
		t.Fatalf("diagnostics rules length mismatch: en=%d zh=%d", len(en.Diagnostics.Rules), len(zh.Diagnostics.Rules))
	}

	// Verify every visible Cobra command and flag is covered in both locales.
	root := NewCommand()
	root.InitDefaultHelpCmd()
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden {
			return
		}
		c.InitDefaultHelpFlag()
		if _, ok := en.Commands[c.Name()]; !ok {
			t.Errorf("command %q missing in locales/en.yaml", c.Name())
		}
		if _, ok := zh.Commands[c.Name()]; !ok {
			t.Errorf("command %q missing in locales/zh-CN.yaml", c.Name())
		}
		checkFlags := func(fs *pflag.FlagSet) {
			fs.VisitAll(func(f *pflag.Flag) {
				if f.Hidden {
					return
				}
				if _, ok := en.Flags[f.Name]; !ok {
					t.Errorf("flag --%s (on %s) missing in locales/en.yaml", f.Name, c.Name())
				}
				if _, ok := zh.Flags[f.Name]; !ok {
					t.Errorf("flag --%s (on %s) missing in locales/zh-CN.yaml", f.Name, c.Name())
				}
			})
		}
		checkFlags(c.LocalFlags())
		checkFlags(c.PersistentFlags())
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)

	// Static check: no inline .text() left in source, and every .T()/.Tf() key exists.
	keyRef := regexp.MustCompile(`\.Tf?\("([^"]+)"`)
	var files []string
	err := filepath.WalkDir(filepath.Join("..", ".."), func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".fernflow" || d.Name() == "dist" || d.Name() == "openwiki") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if strings.Contains(text, ".text(") {
			t.Errorf("%s still contains inline .text() call; move text to locales/*.yaml", f)
		}
		for _, m := range keyRef.FindAllStringSubmatch(text, -1) {
			key := m[1]
			if _, ok := en.Messages[key]; !ok {
				t.Errorf("%s references unknown locale key %q", f, key)
			}
		}
	}
}
