package cli

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/view"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func completionRoot(cmd *cobra.Command) (string, error) {
	flags := cmd.Root().PersistentFlags()
	dir, _ := flags.GetString("directory")
	top, _ := flags.GetBool("top")
	noParent, _ := flags.GetBool("no-parent")
	root, err := workspace.ResolveBoundedRoot(dir, flags.Changed("directory"), top, noParent)
	if err == nil && (cmd.Name() == "mv" || cmd.Name() == runAction) {
		if boundary, berr := view.Boundary(root); berr != nil || boundary != "" {
			return "", errors.New("not supported in a view")
		}
	}
	return root, err
}

func completeSelectors(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	root, err := completionRoot(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	w, err := workspace.DiscoverManifestOnly(context.Background(), root, gitx.DefaultLocalConcurrency())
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
	groups := make([]string, 0, len(w.Groups))
	for name := range w.Groups {
		groups = append(groups, "@"+name)
	}
	sort.Strings(groups)
	for _, g := range groups {
		if strings.HasPrefix(g, match) {
			cands = append(cands, prefix+g)
		}
	}
	for _, r := range w.Repos {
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
	var repos []workspace.Repository
	if rec {
		w, err := workspace.DiscoverManifestOnly(context.Background(), root, gitx.DefaultLocalConcurrency())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		repos = w.Repos
	} else {
		repos = []workspace.Repository{{Path: ".", Dir: root}}
	}
	entries, err := ops.ListScriptsInRepos(context.Background(), repos, gitx.DefaultLocalConcurrency())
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
	m, err := manifest.Load(root)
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

func completeLinksArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		var subs []string
		for _, sub := range []string{"apply", doctorAction, viewList, "remove", "scan"} {
			if strings.HasPrefix(sub, toComplete) {
				subs = append(subs, sub)
			}
		}
		return subs, cobra.ShellCompDirectiveNoFileComp
	}
	root, err := completionRoot(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	m, err := manifest.Load(root)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var cands []string
	for key := range m.LinkTemplates {
		if strings.HasPrefix(key, toComplete) {
			cands = append(cands, key)
		}
	}
	sort.Strings(cands)
	return cands, cobra.ShellCompDirectiveNoFileComp
}
