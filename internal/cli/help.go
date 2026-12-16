package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/mudssky/agent-repos/internal/ui"
)

func installHelp(root *cobra.Command) {
	original := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		l := ui.CommandLanguage(cmd)
		if l != "zh-CN" {
			original(cmd, args)
			return
		}
		out := cmd.OutOrStdout()
		cmd.InitDefaultHelpFlag()
		fmt.Fprintln(out, l.CommandDesc(cmd.Name()))
		fmt.Fprintln(out, "\n"+l.T("help.usage"))
		fmt.Fprintln(out, " ", strings.NewReplacer("[flags]", "[选项]", "[path|@group ...]", "[路径|@分组 ...]", "[path|@group]", "[路径|@分组]").Replace(cmd.UseLine()))
		if cmd.HasAvailableSubCommands() {
			fmt.Fprintln(out, " ", cmd.CommandPath(), "[命令] [选项]\n\n"+l.T("help.available_commands"))
			for _, sub := range cmd.Commands() {
				if !sub.Hidden {
					fmt.Fprintf(out, "  %-12s %s\n", sub.Name(), l.CommandDesc(sub.Name()))
				}
			}
		}
		for _, group := range []struct {
			name  string
			flags *pflag.FlagSet
		}{{l.T("help.flags"), cmd.LocalFlags()}, {l.T("help.global_flags"), cmd.InheritedFlags()}} {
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
				fmt.Fprintf(out, "  %-24s %s\n", label, l.FlagDesc(f.Name))
			})
		}
		if cmd.HasExample() {
			fmt.Fprintln(out, "\n"+l.T("help.examples")+"\n"+cmd.Example)
		}
		if cmd == root {
			fmt.Fprintln(out, "\n"+l.T("help.more_info"))
		}
	})
}
