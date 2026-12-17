package ops

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	goversion "go/version"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

const (
	latestAPI        = "https://api.github.com/repos/mudssky/agent-repos/releases/latest"
	latestWebURL     = "https://github.com/mudssky/agent-repos/releases/latest"
	downloads        = "https://github.com/mudssky/agent-repos/releases/download/"
	checksumsAsset   = "SHA256SUMS"
	githubAPIHost    = "api.github.com"
	maxAssetBytes    = int64(100 << 20)
	maxMetadataBytes = int64(1 << 20)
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
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

// Release represents GitHub's latest release metadata.
type Release struct {
	Tag        string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []ReleaseAsset `json:"assets"`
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

func updateUserAgent() string {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = "dev"
	}
	return "agent-repos/" + v
}

func githubAPIToken() string {
	for _, key := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if tok := strings.TrimSpace(os.Getenv(key)); tok != "" {
			return tok
		}
	}
	return ""
}

func cloneClientForAPI(base *http.Client) *http.Client {
	c := *base
	prevRedirect := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// Never forward GitHub API credentials across hosts (e.g. CDN / S3 redirects).
		if !strings.EqualFold(req.URL.Host, githubAPIHost) {
			req.Header.Del("Authorization")
		}
		if prevRedirect != nil {
			return prevRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}

func newGitHubAPIRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", updateUserAgent())
	req.Header.Set("Accept", "application/vnd.github+json")
	if u, err := url.Parse(rawURL); err == nil && strings.EqualFold(u.Host, githubAPIHost) {
		if tok := githubAPIToken(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	return req, nil
}

func newPublicDownloadRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", updateUserAgent())
	return req, nil
}

// LatestRelease fetches the latest stable GitHub release metadata.
func LatestRelease(client *http.Client) (Release, error) {
	return LatestReleaseContext(context.Background(), client)
}

// LatestReleaseContext fetches the latest stable GitHub release metadata honoring ctx.
// When GITHUB_TOKEN or GH_TOKEN is present it authenticates against api.github.com;
// if the API responds with 403/429 rate-limiting it falls back to the public web
// redirect plus SHA256SUMS verification without weakening digest checks.
func LatestReleaseContext(ctx context.Context, client *http.Client) (Release, error) {
	var rel Release
	req, err := newGitHubAPIRequest(ctx, latestAPI)
	if err != nil {
		return rel, err
	}
	resp, err := cloneClientForAPI(client).Do(req)
	if err != nil {
		return rel, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return latestReleaseFromWeb(ctx, client)
	}
	if resp.StatusCode != http.StatusOK {
		return rel, fmt.Errorf("GitHub release check: %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMetadataBytes)).Decode(&rel); err != nil {
		return rel, err
	}
	if rel.Draft || rel.Prerelease || !stableTag.MatchString(rel.Tag) {
		return rel, errors.New("expected a stable release")
	}
	return rel, nil
}

func latestReleaseFromWeb(ctx context.Context, base *http.Client) (Release, error) {
	noRedirect := *base
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := newPublicDownloadRequest(ctx, latestWebURL)
	if err != nil {
		return Release{}, err
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()

	tag, err := extractTagFromRedirect(resp)
	if err != nil {
		return Release{}, err
	}
	assets, err := fetchChecksumsAssets(ctx, base, tag)
	if err != nil {
		return Release{}, err
	}
	return Release{Tag: tag, Assets: assets}, nil
}

func extractTagFromRedirect(resp *http.Response) (string, error) {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("GitHub release fallback check: %s", resp.Status)
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return "", errors.New("GitHub release fallback missing redirect location")
	}
	const marker = "/releases/tag/"
	idx := strings.LastIndex(loc, marker)
	if idx < 0 {
		return "", fmt.Errorf("unexpected release redirect location: %s", loc)
	}
	tag := loc[idx+len(marker):]
	if q := strings.IndexAny(tag, "?#/"); q >= 0 {
		tag = tag[:q]
	}
	if !stableTag.MatchString(tag) {
		return "", errors.New("expected a stable release")
	}
	return tag, nil
}

func fetchChecksumsAssets(ctx context.Context, client *http.Client, tag string) ([]ReleaseAsset, error) {
	req, err := newPublicDownloadRequest(ctx, downloads+tag+"/"+checksumsAsset)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release checksums download: %s", resp.Status)
	}
	return parseSHA256Sums(io.LimitReader(resp.Body, maxMetadataBytes))
}

func parseSHA256Sums(r io.Reader) ([]ReleaseAsset, error) {
	var assets []ReleaseAsset
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if !isValidSHA256Hex(sum) || name == "" {
			continue
		}
		assets = append(assets, ReleaseAsset{
			Name:   name,
			Digest: "sha256:" + sum,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, errors.New("release SHA256SUMS contains no valid digests")
	}
	return assets, nil
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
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
	return rel.InstallContext(context.Background(), client, target)
}

// InstallContext downloads, SHA-256 verifies, and atomically replaces target executable with rel.
func (rel Release) InstallContext(ctx context.Context, client *http.Client, target string) error {
	for _, a := range rel.Assets {
		if a.Name != BinaryName() {
			continue
		}
		return rel.installAsset(ctx, client, a, target)
	}
	return fmt.Errorf("no GitHub release asset for %s", BinaryName())
}

func (rel Release) installAsset(ctx context.Context, client *http.Client, a ReleaseAsset, target string) error {
	digestHex, ok := strings.CutPrefix(strings.ToLower(a.Digest), "sha256:")
	if a.Size < 0 || a.Size > maxAssetBytes || !ok || !isValidSHA256Hex(digestHex) {
		return errors.New("invalid release asset metadata")
	}
	req, err := newPublicDownloadRequest(ctx, downloads+rel.Tag+"/"+a.Name)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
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

	limit := maxAssetBytes
	if a.Size > 0 {
		limit = a.Size
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(resp.Body, limit+1))
	if err := errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if n <= 0 || (a.Size > 0 && n != a.Size) || n > maxAssetBytes || hex.EncodeToString(hash.Sum(nil)) != digestHex {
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
