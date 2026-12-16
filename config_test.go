package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalAndSharedAgentSettings(t *testing.T) {
	root := seed(t, setup(t), "root")
	write(t, root, "repos.yaml", "version: 1\nagent:\n  commitPrompt: project\n  resolvePrompt: shared\n")
	mustGit(t, root, "add", "repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	mustGit(t, root, "config", "repos.commitPrompt", "legacy")
	run(t, root, "config", "init")
	if got := mustGit(t, root, "status", "--porcelain"); got != "" {
		t.Fatal(got)
	}
	if err := editConfig(root, []string{"init"}); err == nil {
		t.Fatal("overwrote config")
	}
	run(t, root, "config", "set", "commitPrompt", "local")
	a, err := loadAgent(root, "commit")
	if err != nil || a.prompt != "local" {
		t.Fatalf("%+v %v", a, err)
	}
	if got := mustGit(t, root, "config", "--get", "repos.commitPrompt"); got != "legacy" {
		t.Fatal(got)
	}
	run(t, root, "config", "unset", "commitPrompt")
	a, err = loadAgent(root, "commit")
	if err != nil || a.prompt != "legacy" {
		t.Fatalf("%+v %v", a, err)
	}
	mustGit(t, root, "config", "--unset", "repos.commitPrompt")
	write(t, root, localName, "model: local/other\ncommitCommand: [tool, --input]\n")
	a, err = loadAgent(root, "commit")
	if err != nil || a.prompt != "project" || strings.Join(a.args, " ") != "tool --input" {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = loadAgent(root, "resolve")
	if err != nil || a.prompt != "shared" || a.args != nil {
		t.Fatal(a, err)
	}
}

func TestConfigBoundaries(t *testing.T) {
	root := seed(t, setup(t), "root")
	write(t, root, "repos.yaml", "version: 1\nagent: {commitCommand: unsafe}\n")
	if _, err := loadAgent(root, "commit"); err == nil {
		t.Fatal("executables in shared manifest")
	}
	write(t, root, "repos.yaml", "version: 1\n")
	for _, data := range []string{"unknown: value", "model: a\nmodel: b", "model: a\n---\nmodel: b", "commitCommand: [tool, 2]"} {
		write(t, root, localName, data)
		if _, err := loadAgent(root, "commit"); err == nil {
			t.Fatal(data)
		}
	}
	write(t, root, localName, "commitCommand: [tool]\n")
	mustGit(t, root, "add", "-f", localName)
	if _, err := loadAgent(root, "commit"); err == nil {
		t.Fatal("loaded tracked commands")
	}
	mustGit(t, root, "rm", "-f", localName)
	if err := os.Symlink("repos.yaml", filepath.Join(root, localName)); err == nil {
		if err := editConfig(root, []string{"set", "model", "new"}); err == nil {
			t.Fatal("wrote through symlink")
		}
	}
}
