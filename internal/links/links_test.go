package links

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/manifest"
)

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestResolveRuleCrossPlatformAndPriority(t *testing.T) {
	tpl := manifest.LinkTemplate{
		Path: manifest.LinkPathSpec{
			Default: "${XDG_CONFIG_HOME}/demo",
			Linux:   "~/.demo-linux",
			Darwin:  "~/Library/Application Support/demo",
			Windows: "${APPDATA}/demo",
		},
		Tags: []string{"runtime"},
	}

	// 1. Linux selects platform:linux and expands ~.
	linuxEnv := RuntimeEnv{
		GOOS:      "linux",
		HomeDir:   "/home/alice",
		LookupEnv: mapLookup(map[string]string{"HOME": "/home/alice"}),
	}
	rLinux := ResolveRule("live/demo", tpl, nil, linuxEnv)
	if rLinux.ResolveErr != nil || rLinux.HitLayer != "platform:linux" || rLinux.ResolvedPath != "/home/alice/.demo-linux" {
		t.Fatalf("unexpected linux resolution: %+v", rLinux)
	}
	if !rLinux.Mount || rLinux.Policy != manifest.LinkPolicyExplicit {
		t.Fatalf("expected default mount=true and policy=explicit, got mount=%v policy=%q", rLinux.Mount, rLinux.Policy)
	}

	// 2. macOS selects platform:darwin.
	darwinEnv := RuntimeEnv{
		GOOS:      "darwin",
		HomeDir:   "/Users/alice",
		LookupEnv: mapLookup(map[string]string{"HOME": "/Users/alice"}),
	}
	rDarwin := ResolveRule("live/demo", tpl, nil, darwinEnv)
	if rDarwin.ResolveErr != nil || rDarwin.HitLayer != "platform:darwin" || rDarwin.ResolvedPath != "/Users/alice/Library/Application Support/demo" {
		t.Fatalf("unexpected darwin resolution: %+v", rDarwin)
	}

	// 3. Windows selects platform:windows and expands ${APPDATA}.
	winEnv := RuntimeEnv{
		GOOS:    "windows",
		HomeDir: `C:\Users\alice`,
		LookupEnv: mapLookup(map[string]string{
			"USERPROFILE":  `C:\Users\alice`,
			"APPDATA":      `C:\Users\alice\AppData\Roaming`,
			"LOCALAPPDATA": `C:\Users\alice\AppData\Local`,
		}),
	}
	rWin := ResolveRule("live/demo", tpl, nil, winEnv)
	if rWin.ResolveErr != nil || rWin.HitLayer != "platform:windows" || rWin.ResolvedPath != `C:\Users\alice\AppData\Roaming\demo` {
		t.Fatalf("unexpected windows resolution: %+v", rWin)
	}

	// 4. Default path falls back to XDG_CONFIG_HOME default (~/.config) when env var is unset,
	//    and honors explicit XDG_CONFIG_HOME when set.
	defaultOnly := manifest.LinkTemplate{Path: manifest.LinkPathSpec{Default: "${XDG_CONFIG_HOME}/tool"}}
	rDefaultFallback := ResolveRule("live/tool", defaultOnly, nil, linuxEnv)
	if rDefaultFallback.ResolveErr != nil || rDefaultFallback.HitLayer != HitLayerDefault || rDefaultFallback.ResolvedPath != "/home/alice/.config/tool" {
		t.Fatalf("expected XDG_CONFIG_HOME fallback to ~/.config/tool, got %+v", rDefaultFallback)
	}
	customXDG := RuntimeEnv{
		GOOS:      "linux",
		HomeDir:   "/home/alice",
		LookupEnv: mapLookup(map[string]string{"HOME": "/home/alice", "XDG_CONFIG_HOME": "/srv/xdg-config"}),
	}
	rCustomXDG := ResolveRule("live/tool", defaultOnly, nil, customXDG)
	if rCustomXDG.ResolveErr != nil || rCustomXDG.ResolvedPath != "/srv/xdg-config/tool" {
		t.Fatalf("expected explicit XDG_CONFIG_HOME to win, got %+v", rCustomXDG)
	}

	// 5. Local override wins over platform path, and changes rule fingerprint.
	ov := &config.LinkOverride{
		Key:  "live/demo",
		Path: "/opt/custom/demo",
	}
	rOv := ResolveRule("live/demo", tpl, ov, linuxEnv)
	if rOv.ResolveErr != nil || rOv.HitLayer != HitLayerOverride || rOv.ResolvedPath != "/opt/custom/demo" {
		t.Fatalf("expected local override to win, got %+v", rOv)
	}
	if rOv.RuleFingerprint == rLinux.RuleFingerprint {
		t.Fatalf("expected fingerprint to change when local override changes path")
	}

	// 6. Local disabled wins over everything (including override path).
	f := false
	ovDisabled := &config.LinkOverride{
		Key:     "live/demo",
		Enabled: &f,
		Path:    "/opt/custom/demo",
	}
	rDis := ResolveRule("live/demo", tpl, ovDisabled, linuxEnv)
	if !rDis.Disabled || rDis.HitLayer != HitLayerOverrideDisabled {
		t.Fatalf("expected disabled override to take highest priority, got %+v", rDis)
	}

	// 7. Platform without declared path and without default yields HitLayerNone.
	linuxOnly := manifest.LinkTemplate{Path: manifest.LinkPathSpec{Linux: "~/.only-linux"}}
	rNone := ResolveRule("live/only-linux", linuxOnly, nil, darwinEnv)
	if rNone.HitLayer != HitLayerNone || rNone.ResolvedPath != "" {
		t.Fatalf("expected HitLayerNone on undeclared platform, got %+v", rNone)
	}
}

func TestExpandLinkPathSecurityAndErrors(t *testing.T) {
	linuxEnv := RuntimeEnv{
		GOOS:      "linux",
		HomeDir:   "/home/bob",
		LookupEnv: mapLookup(map[string]string{"HOME": "/home/bob"}),
	}
	winEnv := RuntimeEnv{
		GOOS:      "windows",
		HomeDir:   `C:\Users\bob`,
		LookupEnv: mapLookup(map[string]string{"USERPROFILE": `C:\Users\bob`}),
	}

	badCases := []struct {
		name string
		raw  string
		env  RuntimeEnv
		want string
	}{
		{name: "disallowed var", raw: "${SECRET_TOKEN}/repo", env: linuxEnv, want: "not in the allowed list"},
		{name: "bare dollar shell syntax", raw: "$HOME/repo", env: linuxEnv, want: "unsupported variable syntax"},
		{name: "unclosed var", raw: "${HOME/repo", env: linuxEnv, want: "unclosed variable"},
		{name: "relative path", raw: "./relative/repo", env: linuxEnv, want: "non-absolute"},
		{name: "missing APPDATA", raw: "${APPDATA}/demo", env: winEnv, want: "APPDATA"},
		{name: "windows UNC backslash", raw: `\\server\share\repo`, env: winEnv, want: "UNC"},
		{name: "windows UNC slash", raw: `//server/share/repo`, env: winEnv, want: "UNC"},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ExpandLinkPath(tc.raw, tc.env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ExpandLinkPath(%q) = (%q, %v), want error containing %q", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestRenderManagedExcludesAndPruneEmptyParents(t *testing.T) {
	initial := "# user custom ignore\n*.tmp\n"
	withTwo := renderManagedExcludes(initial, []string{"live/b", "live/a", "live/a"})
	wantTwo := "# user custom ignore\n*.tmp\n\n" +
		excludeBeginMarker + "\n" +
		"/live/a\n" +
		"/live/b\n" +
		excludeEndMarker + "\n"
	if withTwo != wantTwo {
		t.Fatalf("unexpected exclude block:\ngot:\n%s\nwant:\n%s", withTwo, wantTwo)
	}
	// Idempotent re-render.
	if again := renderManagedExcludes(withTwo, []string{"live/a", "live/b"}); again != withTwo {
		t.Fatalf("expected idempotent exclude render, got:\n%s", again)
	}
	// Clearing managed keys removes only the managed block and preserves user lines.
	cleared := renderManagedExcludes(withTwo, nil)
	if cleared != "# user custom ignore\n*.tmp\n" {
		t.Fatalf("expected user lines preserved after clearing managed block, got:\n%q", cleared)
	}

	// pruneEmptyParentDirs removes empty intermediate dirs without touching workspace root or sibling files.
	root := t.TempDir()
	nested := filepath.Join(root, "live", "agent-config", "codex-config")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	pruneEmptyParentDirs(root, nested)
	if _, err := os.Stat(filepath.Join(root, "live")); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent directory 'live' to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("workspace root must remain intact: %v", err)
	}

	// Non-empty sibling directory stops pruning safely.
	keepDir := filepath.Join(root, "live", "agent-config")
	if err := os.MkdirAll(keepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "live", "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	pruneEmptyParentDirs(root, filepath.Join(keepDir, "codex-config"))
	if _, err := os.Stat(keepDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty agent-config dir removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "live", "keep.txt")); err != nil {
		t.Fatalf("expected sibling file preserved: %v", err)
	}
}

func TestResolveRuleKindDirAndOverrideValidation(t *testing.T) {
	env := RuntimeEnv{
		GOOS:      "linux",
		HomeDir:   "/home/alice",
		LookupEnv: mapLookup(map[string]string{"HOME": "/home/alice"}),
	}
	repoTpl := manifest.LinkTemplate{
		Path: manifest.LinkPathSpec{Default: "~/.agents"},
	}
	dirTpl := manifest.LinkTemplate{
		Kind: manifest.LinkKindDir,
		Path: manifest.LinkPathSpec{Default: "~/.agents"},
	}

	rRepo := ResolveRule("live/dot_agents", repoTpl, nil, env)
	rDir := ResolveRule("live/dot_agents", dirTpl, nil, env)
	if rRepo.Kind != manifest.LinkKindRepo {
		t.Fatalf("expected default kind=repo, got %q", rRepo.Kind)
	}
	if rDir.Kind != manifest.LinkKindDir || rDir.ResolveErr != nil {
		t.Fatalf("expected kind=dir with nil ResolveErr, got %+v", rDir)
	}
	if rRepo.RuleFingerprint == rDir.RuleFingerprint {
		t.Fatalf("expected kind=dir to produce a distinct rule fingerprint from kind=repo")
	}

	// linkOverrides must not inject branch/remote onto a kind: dir template.
	badOv := &config.LinkOverride{
		Key:    "live/dot_agents",
		Branch: "main",
	}
	rBad := ResolveRule("live/dot_agents", dirTpl, badOv, env)
	if rBad.ResolveErr == nil || !strings.Contains(rBad.ResolveErr.Error(), "kind: dir") {
		t.Fatalf("expected ResolveErr when override sets branch on kind: dir, got %+v", rBad)
	}
}
