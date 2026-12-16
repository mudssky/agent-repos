package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runWithErr(dir string, args ...string) (string, error) {
	c := command()
	c.SetArgs(append([]string{"-C", dir}, args...))
	var buf bytes.Buffer
	c.SetOut(&buf)
	err := c.Execute()
	return buf.String(), err
}

func TestExecutionReportPartialPushFailure(t *testing.T) {
	d := setup(t)
	rootSrc := seed(t, d, "root-src")
	libSrc := seed(t, d, "lib-src")
	rootRemote := filepath.Join(d, "root-remote.git")
	libRemote := filepath.Join(d, "lib-remote.git")
	mustGit(t, d, "clone", "--bare", rootSrc, rootRemote)
	mustGit(t, d, "clone", "--bare", libSrc, libRemote)

	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootRemote, root)
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  lib: {url: '"+libRemote+"', branch: main}\n")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore", "repos.yaml")
	mustGit(t, root, "commit", "-qm", "setup")
	mustGit(t, root, "push")

	lib := filepath.Join(root, "lib")
	stage(t, lib, "data", "lib-change")
	stage(t, root, "data", "root-change")

	// Advance rootRemote independently so pushing root fails (non-fast-forward) after lib pushes cleanly.
	other := filepath.Join(d, "other")
	mustGit(t, d, "clone", rootRemote, other)
	advance(t, other, "remote-conflict")
	mustGit(t, other, "push")

	out, err := runWithErr(root, "commit", "--push", "-m", "deliver both", "--json")
	if err == nil {
		t.Fatalf("expected root push failure, got nil\n%s", out)
	}
	if !isReportedError(err) {
		t.Fatalf("expected reportedError in --json mode, got %T: %v", err, err)
	}
	var rep executionReport
	if uerr := json.Unmarshal([]byte(out), &rep); uerr != nil {
		t.Fatalf("unmarshal report: %v\n%s", uerr, out)
	}
	if rep.Success || rep.Error == "" {
		t.Fatalf("expected failed report with error: %+v", rep)
	}

	libHead := mustGit(t, lib, "rev-parse", "HEAD")
	rootHead := mustGit(t, root, "rev-parse", "HEAD")

	// Expect: lib commit succeeded (with SHA), root commit succeeded (with SHA), lib push succeeded, root push failed.
	wantSteps := []struct {
		path, op, status, commit string
	}{
		{"lib", "commit", "succeeded", libHead},
		{".", "commit", "succeeded", rootHead},
		{"lib", "push", "succeeded", ""},
		{".", "push", "failed", ""},
	}
	if len(rep.Results) < len(wantSteps) {
		t.Fatalf("expected at least %d results, got %+v", len(wantSteps), rep.Results)
	}
	for i, w := range wantSteps {
		got := rep.Results[i]
		if got.Path != w.path || got.Operation != w.op || got.Status != w.status || (w.commit != "" && got.Commit != w.commit) {
			t.Fatalf("step %d: got %+v, want %+v", i, got, w)
		}
	}
}

func TestExecutionReportPartialCommitFailureAndNotRun(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	childSrc := seed(t, d, "child-src")
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  child: {url: '"+childSrc+"', branch: main}\n")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore", "repos.yaml")
	mustGit(t, root, "commit", "-qm", "setup")

	child := filepath.Join(root, "child")
	stage(t, child, "data", "child-commit")
	stage(t, root, "data", "root-commit")

	// Fail root's commit via a pre-commit hook after child commits successfully.
	hookDir := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hookDir, 0755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hookDir, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'hook rejected' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}

	out, err := runWithErr(root, "commit", "-m", "partial commit", "--json")
	if err == nil {
		t.Fatalf("expected root commit hook failure, got nil\n%s", out)
	}
	var rep executionReport
	if uerr := json.Unmarshal([]byte(out), &rep); uerr != nil {
		t.Fatalf("unmarshal report: %v\n%s", uerr, out)
	}
	childHead := mustGit(t, child, "rev-parse", "HEAD")
	if len(rep.Results) != 2 ||
		rep.Results[0].Path != "child" || rep.Results[0].Status != "succeeded" || rep.Results[0].Commit != childHead ||
		rep.Results[1].Path != "." || rep.Results[1].Status != "failed" {
		t.Fatalf("unexpected partial commit results: %+v", rep.Results)
	}
}

func TestExpectStateDriftGuardAndSafeRetry(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	childSrc := seed(t, d, "child-src")
	write(t, root, "repos.yaml", "version: 1\nrepos:\n  child: {url: '"+childSrc+"', branch: main}\n")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore", "repos.yaml")
	mustGit(t, root, "commit", "-qm", "setup")

	child := filepath.Join(root, "child")
	stage(t, child, "data", "v1")
	stage(t, root, "data", "r1")

	var doc planDocument
	if err := json.Unmarshal([]byte(run(t, root, "plan", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.StateFingerprint == "" || doc.RepoFingerprints["."] == "" || doc.RepoFingerprints["child"] == "" {
		t.Fatalf("missing fingerprints in plan: %+v", doc)
	}

	// Simulate staged change added after planning -> both workspace fingerprint and per-repo fingerprint must block.
	stage(t, child, "extra", "unexpected staged file")
	rootHeadBefore := mustGit(t, root, "rev-parse", "HEAD")
	childHeadBefore := mustGit(t, child, "rev-parse", "HEAD")

	out, err := runWithErr(root, "commit", "-m", "should block", "--expect-state", "child="+doc.RepoFingerprints["child"], "--expect-state", ".="+doc.RepoFingerprints["."], "--json")
	if err == nil || !strings.Contains(err.Error(), "child") {
		t.Fatalf("expected drift error mentioning child, got err=%v out=%s", err, out)
	}
	var driftRep executionReport
	if uerr := json.Unmarshal([]byte(out), &driftRep); uerr != nil {
		t.Fatalf("unmarshal drift report: %v\n%s", uerr, out)
	}
	if len(driftRep.Drift) != 1 || driftRep.Drift[0].Path != "child" {
		t.Fatalf("expected drift on child only, got %+v", driftRep.Drift)
	}
	if mustGit(t, root, "rev-parse", "HEAD") != rootHeadBefore || mustGit(t, child, "rev-parse", "HEAD") != childHeadBefore {
		t.Fatal("drift guard allowed commit")
	}

	// Also verify whole-workspace fp1 token rejects drift.
	if _, err := runWithErr(root, "commit", "-m", "should block fp1", "--expect-state", doc.StateFingerprint); err == nil {
		t.Fatal("expected fp1 drift guard to block")
	}

	// Re-plan to pick up the new fingerprints, then execute cleanly with --expect-state.
	var doc2 planDocument
	if err := json.Unmarshal([]byte(run(t, root, "plan", "--json")), &doc2); err != nil {
		t.Fatal(err)
	}
	out2, err := runWithErr(root, "commit", "-m", "safe retry", "--expect-state", doc2.StateFingerprint, "--json")
	if err != nil {
		t.Fatalf("expected safe retry to succeed: %v\n%s", err, out2)
	}
	var okRep executionReport
	if uerr := json.Unmarshal([]byte(out2), &okRep); uerr != nil {
		t.Fatalf("unmarshal ok report: %v\n%s", uerr, out2)
	}
	if !okRep.Success || len(okRep.Results) != 2 || okRep.Results[0].Status != "succeeded" || okRep.Results[1].Status != "succeeded" {
		t.Fatalf("unexpected retry report: %+v", okRep)
	}

	// Reusing the old fingerprint immediately after commit prevents duplicate execution.
	if _, err := runWithErr(root, "commit", "-m", "dup", "--expect-state", doc2.StateFingerprint); err == nil {
		t.Fatal("expected stale fingerprint after commit to be rejected")
	}
}
