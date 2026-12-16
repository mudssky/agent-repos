package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	goversion "go/version"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const latestAPI = "https://api.github.com/repos/mudssky/agent-repos/releases/latest"
const downloads = "https://github.com/mudssky/agent-repos/releases/download/"

var stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Release builds set version via -ldflags. Go installs provide the module version.
func init() {
	if version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok && stableTag.MatchString(info.Main.Version) {
		version = info.Main.Version
	}
}

type asset struct {
	Name   string
	Size   int64
	Digest string
}
type release struct {
	Tag        string `json:"tag_name"`
	Draft      bool
	Prerelease bool
	Assets     []asset
}

func binaryName() string {
	name := "agent-repos_" + runtime.GOOS + "_" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func (rel release) newer() bool {
	return version == "dev" || goversion.Compare("go"+strings.TrimPrefix(rel.Tag, "v"), "go"+strings.TrimPrefix(version, "v")) > 0
}

func latest(client *http.Client) (release, error) {
	var rel release
	resp, err := client.Get(latestAPI)
	if err != nil {
		return rel, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return rel, fmt.Errorf("GitHub release check: %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return rel, err
	}
	if rel.Draft || rel.Prerelease || !stableTag.MatchString(rel.Tag) {
		return rel, errors.New("expected a stable release")
	}
	return rel, nil
}

// Check only from the interactive menu. Network failures must not block Git work.
func updateNotice() string {
	if !stableTag.MatchString(version) || os.Getenv("AGENT_REPOS_UPDATE_CHECK") == "0" {
		return ""
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(cache, "agent-repos", "latest")
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) < 24*time.Hour {
		data, _ := os.ReadFile(path)
		rel := release{Tag: string(data)}
		if stableTag.MatchString(rel.Tag) && rel.newer() {
			return rel.Tag
		}
		return ""
	}
	rel, err := latest(&http.Client{Timeout: 3 * time.Second})
	if err != nil {
		return ""
	}
	if os.MkdirAll(filepath.Dir(path), 0700) == nil {
		_ = os.WriteFile(path, []byte(rel.Tag), 0600)
	}
	if rel.newer() {
		return rel.Tag
	}
	return ""
}

func (rel release) install(client *http.Client, target string) error {
	for _, a := range rel.Assets {
		if a.Name != binaryName() {
			continue
		}
		if a.Size <= 0 || a.Size > 100<<20 || !strings.HasPrefix(a.Digest, "sha256:") {
			return errors.New("invalid release asset metadata")
		}
		resp, err := client.Get(downloads + rel.Tag + "/" + a.Name)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("release download: %s", resp.Status)
		}
		f, err := os.CreateTemp(filepath.Dir(target), ".agent-repos-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(resp.Body, a.Size+1))
		if err := errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
			return err
		}
		if n != a.Size || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != a.Digest {
			return errors.New("release size or SHA-256 mismatch")
		}
		info, err := os.Stat(target)
		if err != nil {
			return err
		}
		if err := os.Chmod(f.Name(), info.Mode().Perm()); err != nil {
			return err
		}
		return replaceExecutable(f.Name(), target)
	}
	return fmt.Errorf("no GitHub release asset for %s", binaryName())
}

func replaceExecutable(next, target string) error {
	backup := target + ".previous"
	// Windows cannot replace a running executable. Restore it if the second move fails.
	if runtime.GOOS == "windows" {
		if err := os.Rename(target, backup); err != nil {
			return err
		}
		if err := os.Rename(next, target); err != nil {
			return errors.Join(err, os.Rename(backup, target))
		}
		return nil
	}
	if err := os.Link(target, next+".old"); err != nil {
		return err
	}
	defer os.Remove(next + ".old")
	if err := os.Rename(next+".old", backup); err != nil {
		return err
	}
	return os.Rename(next, target)
}

func updateCommand() *cobra.Command {
	var check bool
	cmd := &cobra.Command{Use: "update", Short: "Check or install the latest stable GitHub release", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		rel, err := latest(&http.Client{Timeout: 20 * time.Second})
		if err != nil {
			return err
		}
		install := !check && rel.newer()
		if install {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			target, err := filepath.EvalSymlinks(exe)
			if err != nil {
				return err
			}
			if err := rel.install(&http.Client{Timeout: 15 * time.Minute}, target); err != nil {
				return err
			}
		}
		l := commandLanguage(cmd)
		out := cmd.OutOrStdout()
		if jsonMode, _ := cmd.Flags().GetBool("json"); jsonMode {
			return json.NewEncoder(out).Encode(map[string]any{"current": version, "latest": rel.Tag, "updated": install, "available": rel.newer() && !install})
		}
		switch {
		case install:
			fmt.Fprintf(out, l.text("Updated %s → %s. Previous executable saved as .previous.\n", "已更新 %s → %s，旧版已保存为 .previous。\n"), version, rel.Tag)
		case rel.newer():
			fmt.Fprintf(out, l.text("Update available: %s → %s. Run agent-repos update.\n", "发现更新 %s → %s。运行 agent-repos update 安装。\n"), version, rel.Tag)
		default:
			fmt.Fprintf(out, l.text("agent-repos %s is up to date.\n", "agent-repos %s 已是最新版本。\n"), version)
		}
		return nil
	}}
	cmd.Flags().BoolVar(&check, "check", false, "check only, without installing")
	return cmd
}
