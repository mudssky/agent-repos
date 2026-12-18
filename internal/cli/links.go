package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/links"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	linksAction  = "links"
	doctorAction = "doctor"
	treeAction   = "tree"
)

func bindLinks(cmd *cobra.Command, dry, all *bool) {
	cmd.Use = "links [list [--all] | scan | apply [--dry-run] | doctor | remove [--all] [--dry-run]] [key ...]"
	cmd.Example = "  agent-repos links list --all\n" +
		"  agent-repos links scan\n" +
		"  agent-repos links apply --dry-run\n" +
		"  agent-repos links apply\n" +
		"  agent-repos links doctor --json\n" +
		"  agent-repos links remove live/agent-config/codex-config --dry-run"
	cmd.Args = cobra.ArbitraryArgs
	cmd.ValidArgsFunction = completeLinksArgs
	cmd.Flags().BoolVar(dry, "dry-run", false, "preview link activation or removal without modifying disk or state")
	cmd.Flags().BoolVar(all, "all", false, "include inactive/missing entries (list) or remove all active bindings (remove)")
}

func wrapLinksReportedErr(err error, asJSON bool) error {
	if asJSON {
		return workspace.ReportedError{Err: err}
	}
	return err
}

func runLinksApplyCLI(out io.Writer, root string, keys []string, dryRun, asJSON bool, env links.RuntimeEnv) error {
	rep, err := links.Apply(root, keys, dryRun, env)
	if err != nil {
		return err
	}
	if err := renderLinksApply(out, rep, asJSON); err != nil {
		return err
	}
	if !rep.Success {
		return wrapLinksReportedErr(errors.New("one or more runtime links had conflicts or errors"), asJSON)
	}
	return nil
}

func runLinksDoctorCLI(out io.Writer, root string, keys []string, asJSON bool, env links.RuntimeEnv) error {
	rep, err := links.Doctor(root, keys, env)
	if err != nil {
		return err
	}
	if err := renderLinksDoctor(out, rep, asJSON); err != nil {
		return err
	}
	if !rep.OK {
		return wrapLinksReportedErr(errors.New("links doctor found errors"), asJSON)
	}
	return nil
}

func runLinksRemoveCLI(out io.Writer, root string, keys []string, all, dryRun, asJSON bool, env links.RuntimeEnv) error {
	if !all && len(keys) == 0 {
		return errors.New("usage: agent-repos links remove <key...> [--dry-run] or --all")
	}
	rep, err := links.Remove(root, keys, all, dryRun, env)
	if err != nil {
		return err
	}
	if err := renderLinksRemove(out, rep, asJSON); err != nil {
		return err
	}
	if !rep.Success {
		return wrapLinksReportedErr(errors.New("one or more runtime links could not be removed safely"), asJSON)
	}
	return nil
}

func runLinksCLI(cmd *cobra.Command, root string, args []string, dryRun, all, asJSON bool) error {
	sub := viewList
	var keys []string
	if len(args) > 0 {
		sub = args[0]
		keys = args[1:]
	}
	env := links.DefaultRuntimeEnv()
	out := cmd.OutOrStdout()

	switch sub {
	case viewList, "ls":
		entries, err := links.List(root, keys, all, env)
		if err != nil {
			return err
		}
		return renderLinksList(out, entries, asJSON)
	case "scan":
		rep, err := links.Scan(root, keys, env)
		if err != nil {
			return err
		}
		return renderLinksScan(out, rep, asJSON)
	case "apply":
		return runLinksApplyCLI(out, root, keys, dryRun, asJSON, env)
	case doctorAction:
		return runLinksDoctorCLI(out, root, keys, asJSON, env)
	case "remove", "rm":
		return runLinksRemoveCLI(out, root, keys, all, dryRun, asJSON, env)
	default:
		return fmt.Errorf("unknown links action %q (expected: list, scan, apply, doctor, remove)", sub)
	}
}

func writeIndentedJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func renderLinksList(out io.Writer, entries []links.ListEntry, asJSON bool) error {
	if asJSON {
		if entries == nil {
			entries = []links.ListEntry{}
		}
		return writeIndentedJSON(out, entries)
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "No runtime links found (use --all to inspect inactive or missing templates).")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tKIND\tSTATUS\tLAYER\tPOLICY\tTARGET\tDETAIL")
	for _, e := range entries {
		kind := e.Kind
		if kind == "" {
			kind = "repo"
		}
		target := e.RealPath
		if target == "" {
			target = e.ResolvedPath
		}
		if target == "" {
			target = "-"
		}
		layer := e.HitLayer
		if layer == "" {
			layer = "-"
		}
		policy := e.Policy
		if policy == "" {
			policy = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Key, kind, e.Status, layer, policy, target, e.Reason)
	}
	return tw.Flush()
}

func renderLinksScan(out io.Writer, rep links.ScanReport, asJSON bool) error {
	if asJSON {
		if rep.Entries == nil {
			rep.Entries = []links.ListEntry{}
		}
		return writeIndentedJSON(out, rep)
	}
	return renderLinksList(out, rep.Entries, false)
}

func renderLinksApply(out io.Writer, rep links.ApplyReport, asJSON bool) error {
	if asJSON {
		if rep.Items == nil {
			rep.Items = []links.ApplyItem{}
		}
		return writeIndentedJSON(out, rep)
	}
	if rep.DryRun {
		fmt.Fprintln(out, "Dry-run preview (no files or state modified):")
	}
	if len(rep.Items) == 0 {
		fmt.Fprintln(out, "No linkTemplates declared in workspace.")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tACTION\tLAYER\tMOUNT\tTARGET\tDETAIL")
	for _, it := range rep.Items {
		target := it.RealPath
		if target == "" {
			target = it.ResolvedPath
		}
		if target == "" {
			target = "-"
		}
		mount := it.MountKind
		if mount == "" {
			mount = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", it.Key, it.Action, it.HitLayer, mount, target, it.Reason)
	}
	return tw.Flush()
}

func renderLinksRemove(out io.Writer, rep links.RemoveReport, asJSON bool) error {
	if asJSON {
		if rep.Items == nil {
			rep.Items = []links.RemoveItem{}
		}
		return writeIndentedJSON(out, rep)
	}
	if rep.DryRun {
		fmt.Fprintln(out, "Dry-run preview (no files or state modified):")
	}
	if len(rep.Items) == 0 {
		fmt.Fprintln(out, "No active runtime links to remove.")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tACTION\tTARGET\tDETAIL")
	for _, it := range rep.Items {
		target := it.BoundRealPath
		if target == "" {
			target = "-"
		}
		detail := it.Reason
		if detail == "" && it.MountRemoved {
			detail = "directory link removed"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Key, it.Action, target, detail)
	}
	return tw.Flush()
}

func renderLinksDoctor(out io.Writer, rep links.DoctorReport, asJSON bool) error {
	if asJSON {
		if rep.Entries == nil {
			rep.Entries = []links.ListEntry{}
		}
		if rep.Issues == nil {
			rep.Issues = []links.DoctorIssue{}
		}
		return writeIndentedJSON(out, rep)
	}
	if err := renderLinksList(out, rep.Entries, false); err != nil {
		return err
	}
	if len(rep.Issues) == 0 {
		fmt.Fprintln(out, "✓ All runtime link checks passed.")
		return nil
	}
	fmt.Fprintln(out)
	for _, iss := range rep.Issues {
		mark := "!"
		if iss.Severity == "error" {
			mark = "✗"
		}
		prefix := iss.Code
		if iss.Key != "" {
			prefix = iss.Key + " (" + iss.Code + ")"
		}
		fmt.Fprintf(out, "  %s %s: %s\n", mark, prefix, iss.Message)
		if strings.TrimSpace(iss.Hint) != "" {
			fmt.Fprintf(out, "      hint: %s\n", iss.Hint)
		}
	}
	return nil
}
