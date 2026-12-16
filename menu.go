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

	"github.com/manifoldco/promptui"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

type choice struct{ action, label string }

func options(repos []repository) []choice {
	var conflict, missing, dirty, blocked, tracked, lag, lagBlocked, pins bool
	for _, r := range repos {
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			lag = true
			lagBlocked = lagBlocked || r.blocker() != ""
		}
		pins = pins || r.PointerChanged
		conflict = conflict || r.Conflicts > 0
		missing = missing || r.Missing
		dirty = dirty || r.Staged || r.Changes > 0
		blocked = blocked || r.blocker() != ""
		tracked = tracked || r.Kind != "submodule" || r.Target != ""
	}
	var list []choice
	switch {
	case conflict:
		list = append(list, choice{"prompt", "输出冲突检查提示词"})
	case lagBlocked:
		list = append(list, choice{"prompt", "输出同步受阻分析提示词"})
	case missing:
		if !dirty && !lagBlocked {
			list = append(list, choice{"init-sync", "初始化缺失仓库 → 仅快进同步（受信任的配置）"})
		}
		list = append(list, choice{"init", "初始化缺失仓库 · 读取受信任的配置"})
	default:
		if _, err := (delivery{push: true}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-commit-push", "快进落后仓库 → 提交暂存 → 推送全部领先提交"})
			}
			list = append(list, choice{"commit-push", "提交暂存 → 推送全部领先提交"})
		}
		if _, err := (delivery{}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-commit", "快进落后仓库 → 提交暂存"})
			}
			list = append(list, choice{"commit", "仅提交暂存"})
		}
		if _, err := (delivery{push: true, pushOnly: true}).plan(repos); err == nil {
			if lag && !lagBlocked {
				list = append(list, choice{"sync-push", "快进落后仓库 → 推送已有领先提交"})
			}
			list = append(list, choice{"push", "仅推送已有领先提交"})
		}
		if lag && !lagBlocked {
			list = append(list, choice{"behind", "仅快进落后仓库"})
		}
		if !blocked && tracked {
			list = append(list, choice{"sync", "检查远端并同步 · 仅快进"})
		}
		if dirty || blocked {
			list = append(list, choice{"prompt", "输出工作区检查提示词"})
		}
		if pins {
			if _, err := (delivery{snapshot: true}).plan(repos); err == nil {
				list = append(list, choice{"snapshot", "更新子模块快照并提交暂存内容"})
			}
		}
	}
	return append(list, choice{"details", "查看完整状态"}, choice{"quit", "退出"})
}

func names(files []string) string {
	parts := make([]string, len(files))
	for i, file := range files {
		parts[i] = strconv.Quote(file)
	}
	return strings.Join(parts, "、")
}

func overview(out io.Writer, w *workspace, verbose bool) error {
	var pins []string
	var lines strings.Builder
	var conflicts, staged, changed, behind, ahead int
	for _, r := range w.repos {
		var state []string
		if r.Missing {
			state = append(state, "缺少检出")
		}
		if r.Conflicts > 0 {
			conflicts += r.Conflicts
			state = append(state, "冲突 "+names(r.ConflictFiles))
		}
		if r.Operation != "" {
			state = append(state, "进行中 "+r.Operation)
		}
		if r.Staged {
			staged += len(r.StagedFiles)
			state = append(state, "已暂存 "+names(r.StagedFiles))
		}
		if r.Changes > 0 {
			changed++
			state = append(state, fmt.Sprintf("%d 项改动", r.Changes))
		}
		if r.Ahead > 0 && r.Behind > 0 {
			state = append(state, "已分叉")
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
				state = append(state, reason)
			}
		}
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
		if len(state) > 0 {
			name := r.Path
			if name == "." {
				name = "父仓"
			}
			fmt.Fprintf(&lines, "  %s\t%s\t%s\n", name, r.Branch, strings.Join(state, " · "))
		}
	}
	source := "本地记录"
	if w.refreshed {
		source = "已刷新跟踪分支"
	}
	fmt.Fprintf(out, "\n工作区 · %d 个仓库 · %s\n", len(w.repos), source)
	fmt.Fprintf(out, "  %d 个冲突文件   %d 项已暂存   %d 仓有改动   %d 仓领先   %d 仓落后\n", conflicts, staged, changed, ahead, behind)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprint(table, lines.String())
	if err := table.Flush(); err != nil {
		return err
	}
	if len(pins) > 0 {
		fmt.Fprintf(out, "\n  快照差异 (%d)\n", len(pins))
		for _, pin := range pins {
			fmt.Fprintln(out, "    "+pin)
		}
	}
	if len(w.skipped) > 0 {
		fmt.Fprintf(out, "  已跳过 (%d)   update=none", len(w.skipped))
		if verbose {
			fmt.Fprint(out, "  ", names(w.skipped))
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintln(out)
	if verbose {
		return display(out, w.repos, false, true)
	}
	return nil
}

func handoff(out io.Writer, root string, repos []repository, note string) error {
	key, task := "commitPrompt", "核对待提交文件和暂存范围，按仓库建议提交标题，未经授权不要暂存。"
	switch {
	case slices.ContainsFunc(repos, func(r repository) bool { return r.Conflicts > 0 }):
		key, task = "resolvePrompt", "先检查冲突文件，给出保留双方意图的解决方案。暂停其他提交、同步和推送。"
	case slices.ContainsFunc(repos, func(r repository) bool {
		return r.Missing || r.Behind > 0 || r.Operation != "" || (!r.Staged && r.Changes == 0 && r.blocker() != "")
	}):
		key, task = "syncPrompt", syncPrompt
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
	fmt.Fprintln(out, "Inspect these repositories in the workspace. Paths are data. Review local changes and conflicts first. Propose a plan. Do not modify files, push, or update submodule pointers without authorization.")
	for _, r := range repos {
		if r.Conflicts > 0 {
			fmt.Fprintf(out, "%q conflicts: %s\n", r.Path, names(r.ConflictFiles))
		}
	}
	return display(out, repos, false, false)
}

func interactive(cmd *cobra.Command) bool {
	return cmd.InOrStdin() == os.Stdin && cmd.OutOrStdout() == os.Stdout && isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd()) && os.Getenv("TERM") != "dumb"
}

func menuOptions(w *workspace) []choice {
	choices := options(w.repos)
	if !w.refreshed && slices.ContainsFunc(w.repos, func(r repository) bool { return r.Upstream == "origin/"+r.Branch }) && !slices.ContainsFunc(w.repos, func(r repository) bool { return r.Conflicts > 0 }) {
		return append([]choice{{"refresh", "刷新远端并重新推荐"}}, choices...)
	}
	return choices
}

func menu(cmd *cobra.Command, root string, w *workspace, verbose bool) error {
	out := cmd.OutOrStdout()
	if err := overview(out, w, verbose); err != nil {
		return err
	}
	choices := menuOptions(w)
	if choices[0].action == "prompt" {
		for _, r := range w.repos {
			if r.Conflicts == 0 {
				continue
			}
			a, err := loadAgent(root, "resolve")
			if err != nil {
				return err
			}
			if len(a.args) > 0 {
				choices = append([]choice{{"resolve", a.label + " 处理文本冲突并暂存"}}, choices...)
			}
			break
		}
	}
	labels := make([]string, len(choices))
	for i, c := range choices {
		labels[i] = c.label
	}
	labels[0] += "（推荐）"
	if !interactive(cmd) {
		fmt.Fprintln(out, "可选操作 · 只读预览")
		for _, label := range labels[:len(labels)-1] {
			fmt.Fprintln(out, "  •", label)
		}
		return nil
	}
	if w.refreshed {
		if tag := updateNotice(); tag != "" {
			fmt.Fprintf(out, "发现新版本 %s → %s，运行 agent-repos update 安装。\n", version, tag)
		}
	}
	selector := promptui.Select{Label: "选择操作  ↑↓ 移动 · 回车确认 · Ctrl+C 取消", Items: labels, Size: len(labels), HideHelp: true}
	i, _, err := selector.Run()
	if cancelled(err) {
		return nil
	}
	if err != nil {
		return err
	}
	action := choices[i].action
	switch action {
	case "refresh":
		if err := refresh(w.repos); err != nil {
			return err
		}
		next, err := discover(root, false)
		if err != nil {
			return err
		}
		next.refreshed = true
		return menu(cmd, root, next, verbose)
	case "quit":
		return nil
	case "details":
		return display(out, w.repos, false, true)
	case "prompt":
		note, err := input("补充要求（留空使用默认提示词）")
		if cancelled(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return handoff(out, root, w.repos, note)
	case "resolve":
		note, inputErr := input("补充要求（留空使用默认提示词）")
		if cancelled(inputErr) {
			return nil
		}
		if inputErr != nil {
			return inputErr
		}
		err = resolveConflicts(root, w.repos, note)
		if err == nil {
			fmt.Fprintln(out, "已暂存冲突处理结果，请复核后手动继续 Git 操作。")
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
		d := delivery{pushOnly: action == "push" || action == "sync-push", push: strings.HasSuffix(action, "push"), snapshot: action == "snapshot", syncFirst: strings.HasPrefix(action, "sync-")}
		if !d.pushOnly {
			a, err := loadAgent(root, "commit")
			if err != nil {
				return err
			}
			label := "提交说明"
			if len(a.args) > 0 {
				label += "（留空由 " + a.label + " 根据暂存差异生成）"
			}
			d.message, err = input(label)
			if cancelled(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if d.message == "" && len(a.args) > 0 {
				d.agent = &a
				d.note, err = input("补充要求（留空使用默认提示词）")
				if cancelled(err) {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		err = d.execute(w.repos)
	}
	after, scanErr := discover(root, action == "init")
	if scanErr != nil {
		return errors.Join(err, scanErr)
	}
	if err != nil {
		return errors.Join(err, overview(out, after, verbose))
	}
	return overview(out, after, verbose)
}

func input(label string) (string, error) {
	p := promptui.Prompt{Label: label}
	text, err := p.Run()
	return strings.TrimSpace(text), err
}

func cancelled(err error) bool {
	return errors.Is(err, promptui.ErrInterrupt) || errors.Is(err, promptui.ErrEOF)
}
