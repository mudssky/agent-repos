package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// TestDoctorHealthyAndMultiIssueWorkspace 验证健康工作区通过，以及多问题工作区非短路全量检出。
func TestDoctorHealthyAndMultiIssueWorkspace(t *testing.T) {
	t.Parallel()
	d := setup(t)
	rootSrc := seed(t, d, "root-src")
	apiSrc := seed(t, d, "api-src")
	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootSrc, root)
	write(t, root, "agent-repos.yaml", fmt.Sprintf("version: 1\nrepos:\n  apps/api: {url: %q, branch: main}\n", apiSrc))
	run(t, root, "init")

	// 1. 健康工作区应通过且无错误/警告。
	var healthy ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &healthy); err != nil {
		t.Fatal(err)
	}
	if !healthy.OK || healthy.Errors != 0 || healthy.Warnings != 0 {
		t.Fatalf("expected healthy doctor report, got %+v", healthy)
	}

	// 2. 同时制造多个问题：缺失 .gitignore 锚定规则、游离 HEAD、无效外部命令可执行文件。
	if err := os.Remove(filepath.Join(root, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, filepath.Join(root, "apps", "api"), "switch", "--detach")
	run(t, root, "config", "set", "commitCommand", `["definitely-not-a-real-binary-xyz"]`)

	out, err := runWithErr(root, "doctor", "--json")
	if err == nil || !workspace.IsReportedError(err) {
		t.Fatalf("expected non-zero reportedError when doctor finds errors, got %T %v\n%s", err, err, out)
	}
	var bad ops.DoctorReport
	if uerr := json.Unmarshal([]byte(out), &bad); uerr != nil {
		t.Fatalf("unmarshal bad doctor report: %v\n%s", uerr, out)
	}
	if bad.OK || bad.Errors < 1 || bad.Warnings < 2 {
		t.Fatalf("expected non-short-circuiting errors and warnings, got %+v", bad)
	}

	var sawMissingIgnore, sawDetached, sawMissingBin bool
	for _, c := range bad.Checks {
		if c.Category == "gitignore" && c.Status == "warn" {
			sawMissingIgnore = true
		}
		if c.Category == "repo" && c.Path == "apps/api" && strings.Contains(c.Summary, "detached") {
			sawDetached = true
		}
		if c.Category == "agent" && c.Status == "error" && strings.Contains(c.Summary, "definitely-not-a-real-binary-xyz") {
			sawMissingBin = true
		}
	}
	if !sawMissingIgnore || !sawDetached || !sawMissingBin {
		t.Fatalf("doctor missed expected findings: ignore=%v detached=%v bin=%v\n%+v", sawMissingIgnore, sawDetached, sawMissingBin, bad.Checks)
	}

	// 3. 文本模式应能清晰输出体检汇总且不修改文件。
	textOut, _ := runWithErr(root, "doctor", "--lang", "zh-CN")
	if !strings.Contains(textOut, "工作区体检") || !strings.Contains(textOut, "体检汇总") {
		t.Fatalf("unexpected Chinese doctor text:\n%s", textOut)
	}
	if gitx.Exists(filepath.Join(root, ".gitignore")) {
		t.Fatal("doctor must be strictly read-only")
	}
}
