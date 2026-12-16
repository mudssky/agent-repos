package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestReleaseUpdate(t *testing.T) {
	old := version
	version = "v0.9.3"
	defer func() { version = old }()
	data := "verified binary"
	tag := "v0.10.0"
	payload := data
	client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.String() {
		case latestAPI:
			body = fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"size":%d,"digest":"sha256:%x"}]}`, tag, binaryName(), len(data), sha256.Sum256([]byte(data)))
		case downloads + tag + "/" + binaryName():
			body = payload
		default:
			t.Fatal(req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	rel, err := latest(client)
	if err != nil || !rel.newer() {
		t.Fatal(rel, err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "agent-repos")
	if err := os.WriteFile(target, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"truncated", data + "!", strings.Repeat("x", len(data))} {
		payload = bad
		if err := rel.install(client, target); err == nil {
			t.Fatal("accepted bad download")
		}
		if b, _ := os.ReadFile(target); string(b) != "original" {
			t.Fatal("damaged current version")
		}
	}
	payload = data
	if err := rel.install(client, target); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{target: data, target + ".previous": "original"} {
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatal(file, err)
		}
	}
	for _, tag = range []string{"v0.9.3", "v0.9.2", "v0.9.3-beta.1", "v01.2.3", "../bad"} {
		rel, err = latest(client)
		if stableTag.MatchString(tag) {
			if err != nil || rel.newer() {
				t.Fatalf("downgrade %s", tag)
			}
		} else if err == nil {
			t.Fatalf("bad tag %s", tag)
		}
	}
}

func TestUpdateNotice(t *testing.T) {
	old := version
	version = "v0.1.0"
	defer func() { version = old }()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LocalAppData", dir)
	cache, err := os.UserCacheDir()
	if err != nil || !strings.HasPrefix(cache, dir) {
		t.Skip("no isolated cache")
	}
	if err := os.MkdirAll(filepath.Join(cache, "agent-repos"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(cache, "agent-repos"), "latest", "v1.0.0")
	t.Setenv("AGENT_REPOS_UPDATE_CHECK", "1")
	if got := updateNotice(); got != "v1.0.0" {
		t.Fatal(got)
	}
	t.Setenv("AGENT_REPOS_UPDATE_CHECK", "0")
	if got := updateNotice(); got != "" {
		t.Fatal(got)
	}
}
