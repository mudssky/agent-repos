package ops

import "testing"

func TestParseCloneURLAndTargetPath(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		mode         string
		wantPlatform string
		wantOwner    string
		wantRepo     string
		wantPath     string
	}{
		{
			name:         "github https ref",
			raw:          "https://github.com/kenn-io/agentsview.git",
			mode:         CloneModeRef,
			wantPlatform: "github",
			wantOwner:    "kenn-io",
			wantRepo:     "agentsview",
			wantPath:     "reference/github/kenn-io/agentsview",
		},
		{
			name:         "github scp fork",
			raw:          "git@github.com:mudssky/agent-repos.git",
			mode:         CloneModeFork,
			wantPlatform: "github",
			wantOwner:    "mudssky",
			wantRepo:     "agent-repos",
			wantPath:     "forks/agent-repos",
		},
		{
			name:         "codeberg https ref",
			raw:          "https://codeberg.org/forgejo/forgejo",
			mode:         CloneModeRef,
			wantPlatform: "codeberg",
			wantOwner:    "forgejo",
			wantRepo:     "forgejo",
			wantPath:     "reference/codeberg/forgejo/forgejo",
		},
		{
			name:         "gitlab nested group ref",
			raw:          "https://gitlab.com/org/sub/my-lib.git",
			mode:         CloneModeRef,
			wantPlatform: "gitlab",
			wantOwner:    "org/sub",
			wantRepo:     "my-lib",
			wantPath:     "reference/gitlab/org/sub/my-lib",
		},
		{
			name:         "custom ssh host ref",
			raw:          "ssh://git@git.internal:32222/mudssky/sitehub.git",
			mode:         CloneModeRef,
			wantPlatform: "git.internal",
			wantOwner:    "mudssky",
			wantRepo:     "sitehub",
			wantPath:     "reference/git.internal/mudssky/sitehub",
		},
		{
			name:         "huggingface https ref",
			raw:          "https://huggingface.co/deepseek-ai/DeepSeek-V3",
			mode:         CloneModeRef,
			wantPlatform: "huggingface",
			wantOwner:    "deepseek-ai",
			wantRepo:     "DeepSeek-V3",
			wantPath:     "reference/huggingface/deepseek-ai/DeepSeek-V3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseCloneURL(tc.raw)
			if err != nil {
				t.Fatalf("ParseCloneURL(%q) unexpected error: %v", tc.raw, err)
			}
			if parsed.Platform != tc.wantPlatform || parsed.Owner != tc.wantOwner || parsed.Repo != tc.wantRepo {
				t.Fatalf("ParseCloneURL(%q) = %+v, want platform=%q owner=%q repo=%q",
					tc.raw, parsed, tc.wantPlatform, tc.wantOwner, tc.wantRepo)
			}
			gotPath, err := ResolveCloneTargetPath(parsed, tc.mode, "")
			if err != nil {
				t.Fatalf("ResolveCloneTargetPath error: %v", err)
			}
			if gotPath != tc.wantPath {
				t.Fatalf("ResolveCloneTargetPath = %q, want %q", gotPath, tc.wantPath)
			}
		})
	}
}

func TestParseCloneURLRejectsUnsafeInputs(t *testing.T) {
	bad := []string{
		"",
		"-uhttps://github.com/a/b",
		"ftp://example.com/a/b.git",
		"https://github.com/../escape.git",
		"not-a-url",
	}
	for _, raw := range bad {
		if _, err := ParseCloneURL(raw); err == nil {
			t.Fatalf("expected ParseCloneURL(%q) to fail", raw)
		}
	}
}
