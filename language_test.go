package main

import (
	"strings"
	"testing"
)

func TestLanguageSelection(t *testing.T) {
	root := seed(t, setup(t), "workspace")
	run(t, root, "config", "set", "ui.language", "zh-CN")
	for _, args := range [][]string{{"--help"}, {"help", "sync"}, {"menu", "--help"}, {"commit", "--help"}, {"config", "-h"}, {"update", "--help"}} {
		got := run(t, root, args...)
		if !strings.Contains(got, "用法") || !strings.Contains(got, "界面语言") {
			t.Fatal(got)
		}
	}
	if got := run(t, root, "status"); !strings.Contains(got, "状态") {
		t.Fatal(got)
	}
	t.Setenv("AGENT_REPOS_LANG", "en")
	if got := run(t, root, "--help"); !strings.Contains(got, "Available Commands") {
		t.Fatal(got)
	}
	if got := run(t, root, "--lang=zh-CN", "commit", "--help"); !strings.Contains(got, "手动提交说明") {
		t.Fatal(got)
	}
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	if got := run(t, root, "--lang", "auto", "status"); !strings.Contains(got, "无上游") {
		t.Fatal(got)
	}
	if run(t, root, "--lang", "zh-CN", "status", "--json") != run(t, root, "--lang", "en", "status", "--json") {
		t.Fatal("localized machine output")
	}
	if err := editConfig(root, []string{"set", "ui.language", "no-such-language"}); err == nil {
		t.Fatal("invalid language accepted")
	}
}
