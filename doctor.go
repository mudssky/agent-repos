package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// doctorCheck 表示单条只读体检结果。
type doctorCheck struct {
	Category string `json:"category"` // env, workspace, config, agent, manifest, gitignore, repo
	Status   string `json:"status"`   // ok, warn, error
	Path     string `json:"path,omitempty"`
	Summary  string `json:"summary"`
	Hint     string `json:"hint,omitempty"`
}

// doctorReport 汇总整个工作区与运行环境的体检结论。
type doctorReport struct {
	Root     string        `json:"root"`
	OK       bool          `json:"ok"`
	Errors   int           `json:"errors"`
	Warnings int           `json:"warnings"`
	Passed   int           `json:"passed"`
	Checks   []doctorCheck `json:"checks"`
}

func (r *doctorReport) add(c doctorCheck) {
	r.Checks = append(r.Checks, c)
	switch c.Status {
	case "ok":
		r.Passed++
	case "warn":
		r.Warnings++
	case "error":
		r.Errors++
	}
}

// hasAnchoredIgnoreLine 检查父仓 .gitignore 是否已包含独立 clone 所需的锚定忽略规则 /<rel>/。
func hasAnchoredIgnoreLine(parentDir, rel string) (bool, error) {
	file := filepath.Join(parentDir, ".gitignore")
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("unsafe .gitignore")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	rule := "/" + rel + "/"
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(line, "\r") == rule {
			return true, nil
		}
	}
	return false, nil
}

// runDoctor 对当前环境、配置、工作区清单及各仓库状态执行非短路只读体检。
func runDoctor(ctx context.Context, root string, localLimit int) doctorReport {
	rep := doctorReport{Root: root, Checks: []doctorCheck{}}

	// 1. 检查系统 Git 可用性与版本。
	if ver, err := gitContext(ctx, ".", "--version"); err != nil {
		rep.add(doctorCheck{
			Category: "env", Status: "error",
			Summary: "git is unavailable: " + err.Error(),
			Hint:    "install Git and ensure it is on PATH",
		})
	} else {
		rep.add(doctorCheck{Category: "env", Status: "ok", Summary: strings.TrimSpace(ver)})
	}

	// 2. 检查工作区根目录是否为合法 Git 工作树。
	isGitRoot := false
	if err := checkout(root); err != nil {
		rep.add(doctorCheck{
			Category: "workspace", Status: "error", Path: ".",
			Summary: err.Error(),
			Hint:    "run inside a Git workspace or specify -C <directory>",
		})
	} else {
		isGitRoot = true
		rep.add(doctorCheck{Category: "workspace", Status: "ok", Path: ".", Summary: "Git workspace root: " + root})
	}

	// 3. 检查用户级全局配置与工作区本机配置（互不短路）。
	if _, _, gf, err := globalConfig(); err != nil {
		rep.add(doctorCheck{
			Category: "config", Status: "error", Path: gf,
			Summary: "invalid global config: " + err.Error(),
			Hint:    "fix or recreate global config via 'agent-repos config --global'",
		})
	} else if gf != "" && exists(gf) {
		rep.add(doctorCheck{Category: "config", Status: "ok", Path: gf, Summary: "global config valid"})
	}

	if isGitRoot {
		localPath := filepath.Join(root, localName)
		if _, _, err := localConfig(root); err != nil {
			rep.add(doctorCheck{
				Category: "config", Status: "error", Path: localName,
				Summary: err.Error(),
				Hint:    "ensure repos.local.yaml is untracked, a regular file, and valid YAML",
			})
		} else if exists(localPath) {
			rep.add(doctorCheck{Category: "config", Status: "ok", Path: localName, Summary: "workspace local config valid and untracked"})
		}

		// 4. 检查已配置的外部 Agent CLI 命令是否在 PATH 中可执行。
		if values, err := settings(root); err == nil {
			for _, act := range []string{"commit", "resolve"} {
				a, aerr := configuredAgent(values, act)
				if aerr != nil {
					rep.add(doctorCheck{
						Category: "agent", Status: "error", Path: localName,
						Summary: act + "Command: " + aerr.Error(),
						Hint:    "set to manual, pi, or a valid JSON argument array",
					})
					continue
				}
				if len(a.args) == 0 {
					continue
				}
				if _, lookErr := exec.LookPath(a.args[0]); lookErr != nil {
					rep.add(doctorCheck{
						Category: "agent", Status: "error", Path: localName,
						Summary: fmt.Sprintf("%sCommand executable %q not found on PATH", act, a.args[0]),
						Hint:    fmt.Sprintf("install %q or run 'agent-repos config set %sCommand manual'", a.args[0], act),
					})
				} else {
					rep.add(doctorCheck{
						Category: "agent", Status: "ok", Path: localName,
						Summary: fmt.Sprintf("%sCommand ready (%s)", act, a.label),
					})
				}
			}
		}

		// 5. 发现工作区并逐仓检查清单、.gitignore 锚定规则与 Git 健康度。
		w, err := discoverWithConcurrency(ctx, root, false, localLimit)
		if err != nil {
			rep.add(doctorCheck{
				Category: "manifest", Status: "error", Path: ".",
				Summary: err.Error(),
				Hint:    "fix repos.yaml, .gitmodules, or mismatched origin URLs",
			})
		} else {
			repoIssues := 0
			for _, r := range w.repos {
				// 校验直接子独立 clone 在父仓 .gitignore 中是否存在锚定忽略规则。
				if !r.Missing {
					if m, merr := loadManifest(r.dir); merr == nil {
						for rel, decl := range m.Repos {
							isLazy := m.isLazyPath(rel)
							if decl.Lazy != nil {
								isLazy = *decl.Lazy
							}
							if isLazy && !exists(filepath.Join(r.dir, filepath.FromSlash(rel), ".git")) {
								continue
							}
							ok, ierr := hasAnchoredIgnoreLine(r.dir, rel)
							if ierr != nil {
								repoIssues++
								rep.add(doctorCheck{
									Category: "gitignore", Status: "error", Path: r.Path,
									Summary: fmt.Sprintf("%s: %v", rel, ierr),
									Hint:    "ensure .gitignore is a regular file",
								})
							} else if !ok {
								repoIssues++
								rep.add(doctorCheck{
									Category: "gitignore", Status: "warn", Path: r.Path,
									Summary: fmt.Sprintf("missing anchored .gitignore rule /%s/", rel),
									Hint:    "run 'agent-repos init' or add /" + rel + "/ to .gitignore",
								})
							}
						}
					}
				}
				if r.isLazyUncloned() {
					continue
				}
				if r.Missing {
					repoIssues++
					rep.add(doctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: "missing checkout",
						Hint:    "run 'agent-repos init' on a trusted workspace",
					})
					continue
				}
				if r.Conflicts > 0 {
					repoIssues++
					rep.add(doctorCheck{
						Category: "repo", Status: "error", Path: r.Path,
						Summary: fmt.Sprintf("%d unresolved conflict(s)", r.Conflicts),
						Hint:    "resolve conflicts and stage the fixed files before syncing or committing",
					})
				}
				if r.Operation != "" {
					repoIssues++
					rep.add(doctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: "Git operation in progress: " + r.Operation,
						Hint:    "finish or abort the in-progress Git operation",
					})
				}
				if r.Ahead > 0 && r.Behind > 0 {
					repoIssues++
					rep.add(doctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: fmt.Sprintf("diverged history (↑%d ↓%d)", r.Ahead, r.Behind),
						Hint:    "reconcile with rebase or merge manually",
					})
				}
				if r.Branch == "(detached)" && !(r.Kind == "submodule" && r.Target == "") {
					repoIssues++
					rep.add(doctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: "detached HEAD",
						Hint:    "switch to a tracking branch before syncing or committing",
					})
				} else if r.Kind != "submodule" || r.Target != "" {
					if r.Branch != "(detached)" && r.Upstream != "origin/"+r.Branch {
						repoIssues++
						rep.add(doctorCheck{
							Category: "repo", Status: "warn", Path: r.Path,
							Summary: fmt.Sprintf("upstream %q does not track origin/%s", r.Upstream, r.Branch),
							Hint:    fmt.Sprintf("configure tracking branch origin/%s", r.Branch),
						})
					}
					if r.Target != "" && r.Target != "." && r.Branch != "(detached)" && r.Branch != r.Target {
						repoIssues++
						rep.add(doctorCheck{
							Category: "repo", Status: "warn", Path: r.Path,
							Summary: fmt.Sprintf("on branch %q, expected %q", r.Branch, r.Target),
							Hint:    "switch to branch " + r.Target,
						})
					}
				}
			}
			if repoIssues == 0 {
				rep.add(doctorCheck{
					Category: "repo", Status: "ok", Path: ".",
					Summary: fmt.Sprintf("all %d discovered repositories are healthy", len(w.repos)),
				})
			}
			// 检测工作区下未在 repos.yaml 或 .gitmodules 登记的本地 .git 仓库（只读提醒）。
			if unmanaged, uerr := scanUnmanagedRepos(root); uerr == nil {
				for _, u := range unmanaged {
					rep.add(doctorCheck{
						Category: "unmanaged", Status: "warn", Path: u.Path,
						Summary: "unmanaged local Git repository not declared in repos.yaml or .gitmodules",
						Hint:    "run 'agent-repos adopt --dry-run' to adopt it, or remove temporary checkouts",
					})
				}
			}
		}
	}

	rep.OK = rep.Errors == 0
	return rep
}

func (l language) renderDoctorReport(out io.Writer, rep doctorReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Fprintf(out, l.t("doctor.header"), rep.Root)
	for _, c := range rep.Checks {
		mark := "✓"
		switch c.Status {
		case "warn":
			mark = "!"
		case "error":
			mark = "✗"
		}
		loc := c.Category
		if c.Path != "" {
			loc += " " + c.Path
		}
		fmt.Fprintf(out, "  %s [%-16s] %s\n", mark, loc, c.Summary)
		if c.Hint != "" && c.Status != "ok" {
			fmt.Fprintf(out, "      %s: %s\n", l.t("doctor.hint"), c.Hint)
		}
	}
	fmt.Fprintf(out, l.t("doctor.summary"), rep.Passed, rep.Warnings, rep.Errors)
	return nil
}
