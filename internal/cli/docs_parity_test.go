package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mudssky/agent-repos/internal/i18n"
)

// TestCLIDocsAndLocalesParity enforces that every public top-level command is documented in
// README.md, README.zh-CN.md, and the bilingual website command reference, and that every
// public CLI flag has matching en and zh-CN locale descriptions.
func TestCLIDocsAndLocalesParity(t *testing.T) {
	t.Parallel()
	root := NewCommand()
	repoRoot := filepath.Join("..", "..")

	docPaths := []string{
		filepath.Join(repoRoot, "README.md"),
		filepath.Join(repoRoot, "README.zh-CN.md"),
		filepath.Join(repoRoot, "website", "src", "content", "docs", "reference", "commands.md"),
		filepath.Join(repoRoot, "website", "src", "content", "docs", "zh-cn", "reference", "commands.md"),
	}
	docs := make(map[string]string, len(docPaths))
	for _, p := range docPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read doc %s: %v", p, err)
		}
		docs[p] = string(data)
	}

	skipBuiltin := map[string]bool{
		"help":       true,
		"completion": true,
	}

	for _, cmd := range root.Commands() {
		name := cmd.Name()
		if cmd.Hidden || skipBuiltin[name] {
			continue
		}
		needle := "agent-repos " + name
		for path, body := range docs {
			if !strings.Contains(body, needle) {
				t.Errorf("command %q missing from %s (expected substring %q)", name, path, needle)
			}
		}
	}

	enFlags := i18n.Locales["en"].Flags
	zhFlags := i18n.Locales["zh-CN"].Flags

	var walkFlags func(c *cobra.Command)
	walkFlags = func(c *cobra.Command) {
		if c.Hidden || skipBuiltin[c.Name()] {
			return
		}
		check := func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" || f.Name == "version" {
				return
			}
			if _, ok := enFlags[f.Name]; !ok {
				t.Errorf("command %q flag --%s missing from en.yaml flags", c.CommandPath(), f.Name)
			}
			if _, ok := zhFlags[f.Name]; !ok {
				t.Errorf("command %q flag --%s missing from zh-CN.yaml flags", c.CommandPath(), f.Name)
			}
		}
		c.Flags().VisitAll(check)
		c.PersistentFlags().VisitAll(check)
		for _, sub := range c.Commands() {
			walkFlags(sub)
		}
	}
	walkFlags(root)
}
