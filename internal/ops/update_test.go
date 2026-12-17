package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestReleaseUpdate(t *testing.T) {
	old := Version
	Version = "v0.9.3"
	defer func() { Version = old }()
	data := "verified binary"
	tag := "v0.10.0"
	payload := data
	client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.String() {
		case latestAPI:
			body = fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"size":%d,"digest":"sha256:%x"}]}`, tag, BinaryName(), len(data), sha256.Sum256([]byte(data)))
		case downloads + tag + "/" + BinaryName():
			body = payload
		default:
			t.Fatal(req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	rel, err := LatestRelease(client)
	if err != nil || !rel.Newer() {
		t.Fatal(rel, err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "agent-repos")
	if err := os.WriteFile(target, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"truncated", data + "!", strings.Repeat("x", len(data))} {
		payload = bad
		if err := rel.Install(client, target); err == nil {
			t.Fatal("accepted bad download")
		}
		if b, _ := os.ReadFile(target); string(b) != "original" {
			t.Fatal("damaged current version")
		}
	}
	payload = data
	if err := rel.Install(client, target); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{target: data, target + ".previous": "original"} {
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatal(file, err)
		}
	}
	for _, tag = range []string{"v0.9.3", "v0.9.2", "v0.9.3-beta.1", "v01.2.3", "../bad"} {
		rel, err = LatestRelease(client)
		if stableTag.MatchString(tag) {
			if err != nil || rel.Newer() {
				t.Fatalf("downgrade %s", tag)
			}
		} else if err == nil {
			t.Fatalf("bad tag %s", tag)
		}
	}
}

func TestUpdateNotice(t *testing.T) {
	old := Version
	Version = "v0.1.0"
	defer func() { Version = old }()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LocalAppData", dir)
	cache, err := os.UserCacheDir()
	if err != nil || !strings.HasPrefix(cache, dir) {
		t.Skip("no isolated cache")
	}
	if err := os.MkdirAll(filepath.Join(cache, "agent-repos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "agent-repos", "latest"), []byte("v1.0.0"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_REPOS_UPDATE_CHECK", "1")
	if got := UpdateNotice(); got != "v1.0.0" {
		t.Fatal(got)
	}
	t.Setenv("AGENT_REPOS_UPDATE_CHECK", "0")
	if got := UpdateNotice(); got != "" {
		t.Fatal(got)
	}
}

func TestDetectInstallSource(t *testing.T) {
	t.Setenv("HOMEBREW_CELLAR", "")
	t.Setenv("HOMEBREW_PREFIX", "")
	t.Setenv("SCOOP", "")
	t.Setenv("SCOOP_GLOBAL", "")

	cases := []struct {
		name string
		path string
		want InstallSource
	}{
		{name: "apple silicon homebrew", path: "/opt/homebrew/Cellar/agent-repos/0.8.0/bin/agent-repos", want: InstallSourceHomebrew},
		{name: "intel mac homebrew", path: "/usr/local/Cellar/agent-repos/0.8.0/bin/agent-repos", want: InstallSourceHomebrew},
		{name: "linuxbrew", path: "/home/linuxbrew/.linuxbrew/Cellar/agent-repos/0.8.0/bin/agent-repos", want: InstallSourceHomebrew},
		{name: "windows scoop user", path: `C:\Users\alice\scoop\apps\agent-repos\0.8.0\agent-repos.exe`, want: InstallSourceScoop},
		{name: "windows scoop global", path: `C:\ProgramData\scoop\apps\agent-repos\current\agent-repos.exe`, want: InstallSourceScoop},
		{name: "standalone local bin", path: "/home/alice/.local/bin/agent-repos", want: InstallSourceStandalone},
		{name: "empty path", path: "", want: InstallSourceStandalone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectInstallSource(tc.path); got != tc.want {
				t.Fatalf("DetectInstallSource(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}

	t.Setenv("HOMEBREW_CELLAR", "/custom/hb-cellar")
	if got := DetectInstallSource("/custom/hb-cellar/agent-repos/0.8.0/bin/agent-repos"); got != InstallSourceHomebrew {
		t.Fatalf("custom HOMEBREW_CELLAR detection failed: got %q", got)
	}

	t.Setenv("SCOOP", `D:\Tools\MyScoop`)
	if got := DetectInstallSource(`D:\Tools\MyScoop\apps\agent-repos\0.8.0\agent-repos.exe`); got != InstallSourceScoop {
		t.Fatalf("custom SCOOP detection failed: got %q", got)
	}
}

func TestLatestReleaseHeadersTokenAndRateLimitFallback(t *testing.T) {
	old := Version
	Version = "v0.8.0"
	defer func() { Version = old }()

	// 1. Authenticated request sends User-Agent, Accept, and Bearer token to api.github.com only.
	t.Setenv("GITHUB_TOKEN", "ghs_test_secret_token")
	t.Setenv("GH_TOKEN", "")
	var gotUA, gotAccept, gotAuth string
	authClient := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		gotUA = req.Header.Get("User-Agent")
		gotAccept = req.Header.Get("Accept")
		gotAuth = req.Header.Get("Authorization")
		body := fmt.Sprintf(`{"tag_name":"v0.9.0","assets":[{"name":%q,"size":3,"digest":"sha256:%x"}]}`, BinaryName(), sha256.Sum256([]byte("abc")))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	rel, err := LatestRelease(authClient)
	if err != nil || rel.Tag != "v0.9.0" {
		t.Fatalf("authenticated LatestRelease failed: rel=%+v err=%v", rel, err)
	}
	if !strings.HasPrefix(gotUA, "agent-repos/") || gotAccept != "application/vnd.github+json" || gotAuth != "Bearer ghs_test_secret_token" {
		t.Fatalf("unexpected headers: ua=%q accept=%q auth=%q", gotUA, gotAccept, gotAuth)
	}

	// 2. Verify cross-host redirect strips Authorization header.
	var redirectedAuth string
	redirClient := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case githubAPIHost:
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://objects.githubusercontent.com/release.json"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		case "objects.githubusercontent.com":
			redirectedAuth = req.Header.Get("Authorization")
			body := fmt.Sprintf(`{"tag_name":"v0.9.0","assets":[{"name":%q,"size":3,"digest":"sha256:%x"}]}`, BinaryName(), sha256.Sum256([]byte("abc")))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		default:
			t.Fatalf("unexpected host %s", req.URL.Host)
			return nil, nil
		}
	})}
	if _, err := LatestRelease(redirClient); err != nil {
		t.Fatalf("redirected LatestRelease failed: %v", err)
	}
	if redirectedAuth != "" {
		t.Fatalf("Authorization header leaked across hosts: %q", redirectedAuth)
	}

	// 3. Unauthenticated 403 / 429 rate-limit falls back to public web redirect + SHA256SUMS + verified Install.
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	binData := "new verified binary via checksums fallback"
	binSum := fmt.Sprintf("%x", sha256.Sum256([]byte(binData)))
	checksumsBody := fmt.Sprintf("%s  %s\n%s  other_file.tar.gz\n", binSum, BinaryName(), strings.Repeat("a", 64))

	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		downloadPayload := binData
		fallbackClient := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case latestAPI:
				return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d Rate Limited", status), Body: io.NopCloser(strings.NewReader("rate limit"))}, nil
			case latestWebURL:
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://github.com/mudssky/agent-repos/releases/tag/v0.9.0"}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			case downloads + "v0.9.0/" + checksumsAsset:
				if req.Header.Get("Authorization") != "" {
					t.Fatalf("checksums download must not carry Authorization")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(checksumsBody))}, nil
			case downloads + "v0.9.0/" + BinaryName():
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(downloadPayload))}, nil
			default:
				t.Fatalf("unexpected URL: %s", req.URL.String())
				return nil, nil
			}
		})}

		gotRel, err := LatestRelease(fallbackClient)
		if err != nil || gotRel.Tag != "v0.9.0" {
			t.Fatalf("status %d fallback failed: rel=%+v err=%v", status, gotRel, err)
		}

		dir := t.TempDir()
		target := filepath.Join(dir, "agent-repos")
		if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}

		// Tampered download must still be rejected by SHA256SUMS digest.
		downloadPayload = "tampered-binary"
		if err := gotRel.Install(fallbackClient, target); err == nil {
			t.Fatalf("fallback install accepted tampered binary")
		}
		if b, _ := os.ReadFile(target); string(b) != "old-binary" {
			t.Fatalf("failed fallback install corrupted original binary")
		}

		// Matching download succeeds cleanly and preserves .previous.
		downloadPayload = binData
		if err := gotRel.Install(fallbackClient, target); err != nil {
			t.Fatalf("fallback install failed: %v", err)
		}
		if b, _ := os.ReadFile(target); string(b) != binData {
			t.Fatalf("unexpected installed binary: %q", string(b))
		}
		if b, _ := os.ReadFile(target + ".previous"); string(b) != "old-binary" {
			t.Fatalf("unexpected .previous backup: %q", string(b))
		}
	}
}

func TestRunManagedUpdateHomebrewAndScoop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub tests run on Unix")
	}

	// Missing brew must refuse and never fall back to overwriting Cellar.
	_, err := RunManagedUpdate(context.Background(), ManagedUpdateOptions{
		Source: InstallSourceHomebrew,
		LookPath: func(string) (string, error) {
			return "", os.ErrNotExist
		},
	})
	if err == nil || !strings.Contains(err.Error(), "brew upgrade") {
		t.Fatalf("expected helpful missing-brew error, got %v", err)
	}

	// 1. Homebrew with existing tap git dir: refreshes tap via git pull and runs brew upgrade with HOMEBREW_NO_AUTO_UPDATE=1.
	base := t.TempDir()
	remoteTap := filepath.Join(base, "tap-remote")
	localTap := filepath.Join(base, "tap-local")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	if err := os.MkdirAll(remoteTap, 0o750); err != nil {
		t.Fatal(err)
	}
	mustRunGit(t, remoteTap, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(remoteTap, "agent-repos.rb"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRunGit(t, remoteTap, "add", "agent-repos.rb")
	mustRunGit(t, remoteTap, "commit", "-qm", "init")
	mustRunGit(t, base, "clone", "-q", remoteTap, localTap)

	brewLog := filepath.Join(base, "brew.log")
	fakeBrew := filepath.Join(base, "brew")
	brewScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--repo" ]; then
  echo %q
  exit 0
fi
echo "AUTO_UPDATE=${HOMEBREW_NO_AUTO_UPDATE} ARGS=$*" >> %q
echo "upgraded via fake brew"
`, localTap, brewLog)
	if err := os.WriteFile(fakeBrew, []byte(brewScript), 0o755); err != nil {
		t.Fatal(err)
	}

	var outBuf, errBuf bytes.Buffer
	cmds, err := RunManagedUpdate(context.Background(), ManagedUpdateOptions{
		Source: InstallSourceHomebrew,
		Stdout: &outBuf,
		Stderr: &errBuf,
		LookPath: func(name string) (string, error) {
			if name == "brew" {
				return fakeBrew, nil
			}
			return "", os.ErrNotExist
		},
	})
	if err != nil {
		t.Fatalf("RunManagedUpdate homebrew failed: %v", err)
	}
	if len(cmds) != 2 || !strings.Contains(cmds[0], "pull --ff-only") || !strings.Contains(cmds[1], "HOMEBREW_NO_AUTO_UPDATE=1") {
		t.Fatalf("unexpected homebrew commands: %v", cmds)
	}
	if !strings.Contains(outBuf.String(), "upgraded via fake brew") {
		t.Fatalf("expected passthrough stdout from brew, got %q", outBuf.String())
	}
	logBytes, err := os.ReadFile(brewLog)
	if err != nil || !strings.Contains(string(logBytes), "AUTO_UPDATE=1 ARGS=upgrade mudssky/tap/agent-repos") {
		t.Fatalf("unexpected brew invocation log: %q (%v)", string(logBytes), err)
	}

	// 2. Homebrew fallback when tap repo is unavailable: runs brew update + brew upgrade.
	brewLog2 := filepath.Join(base, "brew2.log")
	fakeBrew2 := filepath.Join(base, "brew2")
	brewScript2 := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--repo" ]; then
  exit 1
fi
echo "ARGS=$*" >> %q
`, brewLog2)
	if err := os.WriteFile(fakeBrew2, []byte(brewScript2), 0o755); err != nil {
		t.Fatal(err)
	}
	cmds2, err := RunManagedUpdate(context.Background(), ManagedUpdateOptions{
		Source:  InstallSourceHomebrew,
		Capture: true,
		LookPath: func(name string) (string, error) {
			if name == "brew" {
				return fakeBrew2, nil
			}
			return "", os.ErrNotExist
		},
	})
	if err != nil {
		t.Fatalf("RunManagedUpdate homebrew fallback failed: %v", err)
	}
	if len(cmds2) != 2 || cmds2[0] != "brew update" || cmds2[1] != "brew upgrade "+homebrewFormulaName {
		t.Fatalf("unexpected fallback homebrew commands: %v", cmds2)
	}

	// 3. Scoop delegation runs scoop update + scoop update agent-repos and propagates non-zero exit.
	scoopLog := filepath.Join(base, "scoop.log")
	fakeScoop := filepath.Join(base, "scoop")
	scoopScript := fmt.Sprintf(`#!/bin/sh
echo "ARGS=$*" >> %q
if [ "$2" = "agent-repos" ]; then
  echo "scoop boom" >&2
  exit 2
fi
`, scoopLog)
	if err := os.WriteFile(fakeScoop, []byte(scoopScript), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = RunManagedUpdate(context.Background(), ManagedUpdateOptions{
		Source:  InstallSourceScoop,
		Capture: true,
		LookPath: func(name string) (string, error) {
			if name == "scoop" {
				return fakeScoop, nil
			}
			return "", os.ErrNotExist
		},
	})
	if err == nil || !strings.Contains(err.Error(), "scoop boom") {
		t.Fatalf("expected scoop non-zero error with captured stderr, got %v", err)
	}
}

func mustRunGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}
