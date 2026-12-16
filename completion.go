package main

import (
	"context"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

func completionRoot(cmd *cobra.Command) (string, error) {
	flags := cmd.Root().PersistentFlags()
	dir, _ := flags.GetString("directory")
	return resolveWorkspaceRoot(dir, flags.Changed("directory"))
}

func completeSelectors(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	root, err := completionRoot(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	w, err := discoverWithConcurrency(context.Background(), root, false, defaultLocalConcurrency())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	prefix := ""
	match := toComplete
	if strings.HasPrefix(toComplete, "!") {
		prefix = "!"
		match = toComplete[1:]
	}
	var cands []string
	groups := make([]string, 0, len(w.groups))
	for name := range w.groups {
		groups = append(groups, "@"+name)
	}
	sort.Strings(groups)
	for _, g := range groups {
		if strings.HasPrefix(g, match) {
			cands = append(cands, prefix+g)
		}
	}
	for _, r := range w.repos {
		if strings.HasPrefix(r.Path, match) {
			cands = append(cands, prefix+r.Path)
		}
	}
	return cands, cobra.ShellCompDirectiveNoFileComp
}

func completeRunArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return completeSelectors(cmd, args[1:], toComplete)
	}
	root, err := completionRoot(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	rec, _ := cmd.Flags().GetBool("recursive")
	var repos []repository
	if rec {
		w, err := discoverWithConcurrency(context.Background(), root, false, defaultLocalConcurrency())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		repos = w.repos
	} else {
		repos = []repository{{Path: ".", dir: root}}
	}
	entries, err := listScriptsInRepos(context.Background(), repos, defaultLocalConcurrency())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	seen := map[string]bool{}
	var cands []string
	for _, e := range entries {
		if seen[e.Name] || !strings.HasPrefix(e.Name, toComplete) {
			continue
		}
		seen[e.Name] = true
		if e.Desc != "" {
			cands = append(cands, e.Name+"\t"+e.Desc)
		} else {
			cands = append(cands, e.Name)
		}
	}
	sort.Strings(cands)
	return cands, cobra.ShellCompDirectiveNoFileComp
}

func completeMoveArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	root, err := completionRoot(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	m, err := loadManifest(root)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var cands []string
	for rel := range m.Repos {
		if strings.HasPrefix(rel, toComplete) {
			cands = append(cands, rel)
		}
	}
	sort.Strings(cands)
	return cands, cobra.ShellCompDirectiveNoFileComp
}
