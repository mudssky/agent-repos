package ops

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
)

const (
	latestAPI = "https://api.github.com/repos/mudssky/agent-repos/releases/latest"
	downloads = "https://github.com/mudssky/agent-repos/releases/download/"
)

var stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Version holds the active CLI version; main injects it via SetVersion before running.
var Version = "dev"

// SetVersion initializes Version from build ldflags or Go module build info.
func SetVersion(v string) {
	if v != "" {
		Version = v
	}
	if Version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok && stableTag.MatchString(info.Main.Version) {
		Version = info.Main.Version
	}
}

// ReleaseAsset describes a single downloadable binary asset from a GitHub release.
type ReleaseAsset struct {
	Name   string
	Size   int64
	Digest string
}

// Release represents GitHub's latest release metadata.
type Release struct {
	Tag        string `json:"tag_name"`
	Draft      bool
	Prerelease bool
	Assets     []ReleaseAsset
}

// BinaryName returns the release asset filename for the current OS and architecture.
func BinaryName() string {
	name := "agent-repos_" + runtime.GOOS + "_" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// Newer reports whether rel is newer than the current Version.
func (rel Release) Newer() bool {
	return Version == "dev" || goversion.Compare("go"+strings.TrimPrefix(rel.Tag, "v"), "go"+strings.TrimPrefix(Version, "v")) > 0
}

// LatestRelease fetches the latest stable GitHub release metadata.
func LatestRelease(client *http.Client) (Release, error) {
	var rel Release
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

// UpdateNotice returns a newer release tag when running a stable release and cache allows checking.
// Check only from the interactive menu; network failures never block Git work.
func UpdateNotice() string {
	if !stableTag.MatchString(Version) || os.Getenv("AGENT_REPOS_UPDATE_CHECK") == "0" {
		return ""
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(cache, "agent-repos", "latest")
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) < 24*time.Hour {
		data, _ := os.ReadFile(path)
		rel := Release{Tag: string(data)}
		if stableTag.MatchString(rel.Tag) && rel.Newer() {
			return rel.Tag
		}
		return ""
	}
	rel, err := LatestRelease(&http.Client{Timeout: 3 * time.Second})
	if err != nil {
		return ""
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = os.WriteFile(path, []byte(rel.Tag), 0o600)
	}
	if rel.Newer() {
		return rel.Tag
	}
	return ""
}

// Install downloads, SHA-256 verifies, and atomically replaces target executable with rel.
func (rel Release) Install(client *http.Client, target string) error {
	for _, a := range rel.Assets {
		if a.Name != BinaryName() {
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
	return fmt.Errorf("no GitHub release asset for %s", BinaryName())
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
