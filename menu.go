package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

type choice struct{ action, label string }

func (l language) options(repos []repository) []choice {
	var conflict, missing, dirty, blocked, tracked, lag, lagBlocked, pins bool
	for _, r := range repos {
		if r.isLazyUncloned() {
			continue
		}
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			lag = true
			lagBlocked = lagBlocked || r.blocker() != ""
		}
		pins = pins || r.PointerChanged
		conflict = conflict || r.Conflicts > 0
		missing = missing || (r.Missing && r.Kind != "linked")
		dirty = dirty || r.Staged || r.Changes > 0
		blocked = blocked || r.blocker() != ""
		tracked = tracked || r.Kind != "submodule" || r.Target != ""
	}
	var list []choice
	switch {
	case conflict:
		list = append(list, choice{"prompt", l.t("menu.opt.prompt_conflict")})
	case lagBlocked:
		list = append(list, choice{"prompt", l.t("menu.opt.prompt_blocked_sync")})
	case missing:
		if !dirty && !lagBlocked {
			list = append(list, choice{"init-sync", l.t("menu.opt.init_sync")})
		}
		list = append(list, choice{"init", l.t("menu.opt.init")})
	default:
		if _, err := (delivery{push: true}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-commit-push", l.t("menu.opt.sync_commit_push")})
			}
			list = append(list, choice{"commit-push", l.t("menu.opt.commit_push")})
		}
		if _, err := (delivery{}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-commit", l.t("menu.opt.sync_commit")})
			}
			list = append(list, choice{"commit", l.t("menu.opt.commit")})
		}
		if _, err := (delivery{push: true, pushOnly: true}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-push", l.t("menu.opt.sync_push")})
			}
			list = append(list, choice{"push", l.t("menu.opt.push")})
		}
		if lag && !lagBlocked {
			list = append(list, choice{"behind", l.t("menu.opt.behind")})
		}
		if !blocked && tracked {
			list = append(list, choice{"sync", l.t("menu.opt.sync")})
		}
		if dirty || blocked {
			list = append(list, choice{"prompt", l.t("menu.opt.prompt_workspace")})
		}
		if pins {
			if _, err := (delivery{snapshot: true}).plan(repos); err == nil {
				list = append(list, choice{"snapshot", l.t("menu.opt.snapshot")})
			}
		}
	}
	return append(list, choice{"details", l.t("menu.opt.details")}, choice{"quit", l.t("menu.opt.quit")})
}

func names(files []string) string {
	parts := make([]string, len(files))
	for i, file := range files {
		parts[i] = strconv.Quote(file)
	}
	return strings.Join(parts, "、")
}

type summaryRow struct {
	name   string
	branch string
	state  string
	repo   repository
}

type summary struct {
	title, counts string
	rows          []summaryRow
	pins          []string
	lazy          []string
}

func (l language) summarize(w *workspace, filenames, upstreams bool) summary {
	var pins, lazy []string
	var lines []summaryRow
	var conflicts, staged, changed, behind, ahead int
	for _, r := range w.repos {
		if r.isLazyUncloned() {
			lazy = append(lazy, r.Path)
			continue
		}
		var state []string
		if r.Missing {
			state = append(state, l.t("common.missing"))
		}
		if r.Conflicts > 0 {
			conflicts += r.Conflicts
			if filenames {
				state = append(state, l.t("common.prefix_conflict")+names(r.ConflictFiles))
			} else {
				state = append(state, l.tf("common.conflicts_count", r.Conflicts))
			}
		}
		if r.Operation != "" {
			state = append(state, l.t("common.prefix_in_progress")+r.Operation)
		}
		if r.Staged {
			staged += len(r.StagedFiles)
			if filenames {
				state = append(state, l.t("common.prefix_staged")+names(r.StagedFiles))
			} else {
				state = append(state, l.tf("common.staged_count", len(r.StagedFiles)))
			}
		}
		if r.Changes > 0 {
			changed++
			state = append(state, l.tf("common.changed_count", r.Changes))
		}
		if filenames && len(r.UnstagedFiles) > 0 {
			state = append(state, l.t("common.prefix_unstaged")+names(r.UnstagedFiles))
		}
		if filenames && len(r.UntrackedFiles) > 0 {
			state = append(state, l.t("common.prefix_untracked")+names(r.UntrackedFiles))
		}
		if r.Ahead > 0 && r.Behind > 0 {
			state = append(state, l.t("common.diverged"))
		}
		if r.Ahead > 0 {
			ahead++
			state = append(state, fmt.Sprintf("↑%d", r.Ahead))
		}
		if r.Behind > 0 {
			behind++
			state = append(state, fmt.Sprintf("↓%d", r.Behind))
		}
		if r.Operation == "" && !r.Missing && !r.Staged && r.Changes == 0 && r.Conflicts == 0 {
			if reason := r.blocker(); reason != "" && reason != "diverged history" {
				state = append(state, l.reason(reason))
			}
		}
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
		if upstreams && r.Upstream != "" {
			state = append(state, r.Upstream)
		}
		if len(state) > 0 {
			name := r.Path
			if name == "." {
				name = l.t("common.root")
			}
			lines = append(lines, summaryRow{name: name, branch: r.Branch, state: strings.Join(state, " · "), repo: r})
		}
	}
	source := l.t("menu.source.local")
	if w.refreshed {
		source = l.t("menu.source.refreshed")
	}
	return summary{
		title:  l.tf("menu.summary.title", len(w.repos), source),
		counts: l.tf("menu.summary.counts", conflicts, staged, changed, ahead, behind),
		rows:   lines, pins: pins, lazy: lazy,
	}
}

func (l language) overview(out io.Writer, w *workspace, verbose bool) error {
	return l.overviewWithOptions(out, w, verbose, displayOptions{})
}

func (l language) overviewWithOptions(out io.Writer, w *workspace, verbose bool, opts displayOptions) error {
	s := l.summarize(w, true, false)
	cols := resolveColumns(opts.Columns, w.repos)
	showRemote := slices.Contains(cols, "remote")
	iconMode := resolveIconMode(opts.Icons, out, opts.Plain)
	fmt.Fprintf(out, "\n%s\n  %s\n", s.title, s.counts)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, row := range s.rows {
		if showRemote {
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", row.name, formatRemoteCell(row.repo, iconMode), row.branch, row.state)
		} else {
			fmt.Fprintf(table, "  %s\t%s\t%s\n", row.name, row.branch, row.state)
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	pins := s.pins
	if len(pins) > 0 {
		fmt.Fprintf(out, l.t("menu.overview.snapshots"), len(pins))
		for _, pin := range pins {
			fmt.Fprintln(out, "    "+pin)
		}
	}
	if len(s.lazy) > 0 {
		fmt.Fprintf(out, l.t("menu.overview.lazy"), len(s.lazy))
		if verbose {
			fmt.Fprint(out, "  ", names(s.lazy))
		}
		fmt.Fprintln(out)
	}
	if len(w.skipped) > 0 {
		fmt.Fprintf(out, l.t("menu.overview.skipped"), len(w.skipped))
		if verbose {
			fmt.Fprint(out, "  ", names(w.skipped))
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out)
	if verbose {
		opts.ShowAll = true
		return l.displayWithOptions(out, w.repos, false, true, opts)
	}
	return nil
}

func (l language) handoff(out io.Writer, root string, repos []repository, note string) error {
	key, task := "commitPrompt", l.t("handoff.commit")
	switch {
	case slices.ContainsFunc(repos, func(r repository) bool { return r.Conflicts > 0 }):
		key, task = "resolvePrompt", l.t("handoff.resolve")
	case slices.ContainsFunc(repos, func(r repository) bool {
		return (!r.isLazyUncloned() && r.Missing) || r.Behind > 0 || r.Operation != "" || (!r.Staged && r.Changes == 0 && r.blocker() != "")
	}):
		key, task = "syncPrompt", l.t("handoff.sync")
	}
	values, err := settings(root)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, task)
	if extra := values[key]; extra != "" {
		fmt.Fprintln(out, extra)
	}
	if note != "" {
		fmt.Fprintln(out, note)
	}
	fmt.Fprintln(out, l.t("handoff.guard"))
	for _, r := range repos {
		if r.Conflicts > 0 {
			fmt.Fprintf(out, l.t("handoff.conflicts_line"), r.Path, names(r.ConflictFiles))
		}
	}
	return l.display(out, repos, false, false)
}

func interactive(cmd *cobra.Command) bool {
	plain, _ := cmd.Flags().GetBool("plain")
	return !plain && cmd.InOrStdin() == os.Stdin && cmd.OutOrStdout() == os.Stdout && isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd()) && os.Getenv("TERM") != "dumb"
}

func (l language) recommend(root string, w *workspace, includeResolve bool) ([]choice, error) {
	choices := l.options(w.repos)
	if !w.refreshed && slices.ContainsFunc(w.repos, canRefresh) {
		at := len(choices) - 2
		if choices[0].action == "sync" {
			at = 0
		}
		choices = slices.Insert(choices, at, choice{"refresh", l.t("menu.opt.refresh")})
	}
	if includeResolve && choices[0].action == "prompt" {
		for _, r := range w.repos {
			if r.Conflicts == 0 {
				continue
			}
			a, err := loadAgent(root, "resolve")
			if err != nil {
				return nil, err
			}
			if len(a.args) > 0 {
				choices = append([]choice{{"resolve", a.label + l.t("menu.opt.resolve_suffix")}}, choices...)
			}
			break
		}
	}
	return choices, nil
}

func (l language) preview(out io.Writer, w *workspace, choices []choice, verbose, asJSON bool) error {
	return l.renderPlan(out, w, choices, planScope{WholeWorkspace: true}, verbose, asJSON)
}

func menu(cmd *cobra.Command, root string, w *workspace, verbose, noFetch bool) error {
	l := commandLanguage(cmd)
	out := cmd.OutOrStdout()
	choices, err := l.recommend(root, w, true)
	if err != nil {
		return err
	}
	prefs, err := settings(root)
	if err != nil {
		return err
	}
	m := &dashboard{cmd: cmd, root: root, l: l, w: w, choices: choices, verbose: verbose, noFetch: noFetch, prefs: prefs, width: 80, height: 24}
	for _, name := range []string{"style", "theme"} {
		if err := validatePref("ui."+name, m.appearance(name)); err != nil {
			return err
		}
	}
	if !interactive(cmd) || m.appearance("style") == "plain" {
		return l.preview(out, w, choices, verbose, false)
	}
	if _, err = tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return err
	}
	if m.err != nil {
		return m.err
	}
	action := m.action
	w, l = m.w, m.l
	switch action {
	case "plain":
		return l.preview(out, w, m.choices, verbose, false)
	case "", "quit":
		return nil
	case "details":
		return l.overview(out, w, true)
	case "prompt":
		return l.handoff(out, root, w.repos, m.d.note)
	case "resolve":
		err = resolveConflicts(root, w.repos, m.d.note)
		if err == nil {
			fmt.Fprintln(out, l.t("display.resolutions_staged"))
		}
	case "behind":
		err = syncBehind(w.repos)
	case "init-sync":
		var ready *workspace
		ready, err = discover(root, true)
		if err == nil {
			err = syncRepos(ready.repos)
		}
	case "sync":
		err = syncRepos(w.repos)
	case "init":
		// discover below initializes the missing checkouts.
	default:
		err = m.d.execute(w.repos)
	}
	after, scanErr := discover(root, action == "init")
	if scanErr != nil {
		return errors.Join(err, scanErr)
	}
	if err != nil {
		return errors.Join(err, l.overview(out, after, verbose))
	}
	return l.overview(out, after, verbose)
}
