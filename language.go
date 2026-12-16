package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type language string

func (l language) text(en, zh string) string {
	if l == "zh-CN" {
		return zh
	}
	return en
}

// Help runs before Cobra's pre-run hooks and must also work outside a repository.
func commandLanguage(cmd *cobra.Command) language {
	flags := cmd.Root().PersistentFlags()
	value, _ := flags.GetString("lang")
	if value == "" {
		value = os.Getenv("AGENT_REPOS_LANG")
	}
	if value == "" {
		root, _ := flags.GetString("directory")
		if _, cfg, err := localConfig(root); err == nil {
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

var zhCommands = map[string]string{
	"agent-repos": "面向人与编程 Agent 的多仓 Git 工作区控制面，默认只读输出工作区概览",
	"plan":        "只读查看推荐操作及同步受阻原因，支持 --json",
	"menu":        "打开交互式快捷操作菜单（同步、提交、推送与冲突辅助）",
	"status":      "查看本地状态，可用 --fetch 刷新跟踪分支",
	"tree":        "按目录层级查看仓库和分支",
	"init":        "按受信任的清单初始化缺失仓库与子模块",
	"sync":        "获取远端更新，只快进干净的跟踪分支",
	"config":      "查看或编辑工作区根目录的 repos.local.yaml",
	"auto":        "调用已配置的外部 Agent CLI 优先处理文本冲突，否则提交暂存内容，不推送",
	"commit":      "仅提交暂存内容，可显式更新快照或推送",
	"push":        "推送已有的领先提交，先子仓后父仓",
	"exec":        "在选中仓库中受控并发执行命令，按仓归拢输出",
	"run":         "列出或执行 repos.yaml 中声明的命名脚本（默认根仓，-r 跨仓多态并发）",
	"workspace":   "输出 VS Code 多根工作区配置",
	"prompt":      "生成供 Agent 只读检查的提示词",
	"update":      "检查或安装 GitHub 最新稳定版",
	"help":        "查看指定命令的帮助",
}
var zhFlags = map[string]string{
	"directory": "工作区根目录", "json": "输出机器可读的 JSON", "verbose": "显示上游分支和跳过的仓库",
	"style": "界面风格，可选 dashboard、compact、plain", "theme": "配色，可选 auto、light、dark、mono",
	"plain": "禁用交互菜单及自动检查",
	"lang":  "界面语言，可选 auto、zh-CN、en", "no-fetch": "跳过自动刷新和版本检查", "version": "显示版本",
	"note": "本次额外的 Agent 要求", "agent": "调用已配置的 commitCommand 根据各仓暂存差异生成提交说明", "message": "手动提交说明",
	"push": "提交后推送全部选中仓库的领先提交", "snapshot": "在选中的父仓记录子模块指针变化", "sync-first": "提交前先快进其他干净的落后仓库",
	"fetch": "先刷新 origin 跟踪分支，再显示状态", "init": "同步前先初始化缺失仓库", "locked": "按父仓索引恢复子模块版本，不拉取分支", "behind": "仅快进已落后的干净跟踪分支",
	"exact": "精确匹配仓库路径，不递归选中子仓", "files": "包含未暂存和未跟踪文件路径",
	"since":  "仅筛选指定时间窗口内有提交的活跃仓库（如 30d、2w、2026-11-16）",
	"dirty":  "仅筛选有本地改动、暂存或冲突的仓库",
	"clean":  "仅筛选工作树干净的仓库",
	"staged": "仅筛选存在已暂存内容的仓库",
	"ahead":  "仅筛选领先上游的仓库",
	"branch": "仅筛选分支匹配指定名称或通配符的仓库",
	"kind":   "仅筛选指定来源类型的仓库（root、clone、submodule）",
	"expect-state": "要求与 plan --json 的状态指纹一致，防止执行前状态漂移",
	"concurrency":  "覆盖并发 worker 上限（1-32；默认按操作类型使用安全上限）",
	"timeout":      "单仓命令超时时间（如 2m、30s；0 表示不限时）",
	"fail-fast":    "首个仓库失败后取消其余未完成仓库",
	"stream":       "按 [仓库] 前缀实时逐行流式输出（与 --json 互斥）",
	"recursive":    "跨选中仓库受控并发执行各仓同名脚本（类似 pnpm -r）",
	"dry-run":      "只读预演命中的仓库与命令，不实际执行",
	"check":        "只检查更新，不安装", "help": "显示帮助",
}

func installHelp(root *cobra.Command) {
	original := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if commandLanguage(cmd) != "zh-CN" {
			original(cmd, args)
			return
		}
		out := cmd.OutOrStdout()
		cmd.InitDefaultHelpFlag()
		fmt.Fprintln(out, zhCommands[cmd.Name()])
		fmt.Fprintln(out, "\n用法")
		fmt.Fprintln(out, " ", strings.NewReplacer("[flags]", "[选项]", "[path|@group ...]", "[路径|@分组 ...]", "[path|@group]", "[路径|@分组]").Replace(cmd.UseLine()))
		if cmd.HasAvailableSubCommands() {
			fmt.Fprintln(out, " ", cmd.CommandPath(), "[命令] [选项]\n\n可用命令")
			for _, sub := range cmd.Commands() {
				if !sub.Hidden {
					fmt.Fprintf(out, "  %-12s %s\n", sub.Name(), zhCommands[sub.Name()])
				}
			}
		}
		for _, group := range []struct {
			name  string
			flags *pflag.FlagSet
		}{{"选项", cmd.LocalFlags()}, {"全局选项", cmd.InheritedFlags()}} {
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
				fmt.Fprintf(out, "  %-24s %s\n", label, zhFlags[f.Name])
			})
		}
		if cmd.HasExample() {
			fmt.Fprintln(out, "\n示例\n"+cmd.Example)
		}
		if cmd == root {
			fmt.Fprintln(out, "\n运行 agent-repos [命令] --help 查看详细用法。")
		}
	})
}

func (l language) reason(why string) string {
	if l != "zh-CN" {
		return why
	}
	switch why {
	case "local changes":
		return "本地有改动"
	case "unresolved conflicts":
		return "存在未解决的冲突"
	case "missing checkout; run init":
		return "缺少仓库，请先初始化"
	case "diverged history":
		return "分支已分叉"
	case "expected origin tracking branch":
		return "未跟踪 origin 同名分支"
	case "cannot inherit a detached parent branch":
		return "父仓处于分离头状态，无法继承分支"
	case "detached HEAD; switch to a tracking branch":
		return "请切换到跟踪分支"
	}
	if branch, ok := strings.CutPrefix(why, "expected branch "); ok {
		return "预期分支 " + branch
	}
	return why
}

func (l language) diagnostic(err error) string {
	if l != "zh-CN" {
		return err.Error()
	}
	// Preserve Git's original diagnostic, including its exact path and reference.
	hint := "操作失败"
	for _, item := range [][2]string{
		{"no repositories match", "没有匹配的仓库"}, {"local changes", "请先处理本地修改"}, {"diverged", "分支已分叉，需要人工整合"}, {"unresolved conflicts", "请先处理冲突"},
		{"state drift detected", "执行前检测到仓库状态变化，请重新查看 plan 再执行"},
		{"no commitCommand configured", "未配置 commitCommand，请使用 commit -m 或在 repos.local.yaml 中配置外部命令"},
		{"no resolveCommand configured", "未配置 resolveCommand，请使用 prompt 或在 repos.local.yaml 中配置外部命令"},
		{"origin", "请检查远端和跟踪分支"}, {"no staged changes", "没有待提交的暂存内容"}, {"commit message", "请用 -m 指定提交说明或使用 --agent"},
		{"unknown command", "未知命令，请运行 agent-repos --help"}, {"unknown flag", "未知选项"}, {"already exists", "配置文件已存在"}, {"must be untracked", "请勿将本机配置加入版本控制"},
		{"not a git repository", "请在 Git 工作区根目录运行，或使用 -C 指定目录"}, {"invalid", "请检查参数与配置"}, {"--lang", "语言应为 auto、zh-CN 或 en"},
	} {
		if strings.Contains(err.Error(), item[0]) {
			hint = item[1]
			break
		}
	}
	return hint + "\n" + err.Error()
}
