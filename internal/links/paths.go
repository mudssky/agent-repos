package links

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// RuntimeEnv abstracts OS and environment lookup so platform path selection and
// safe variable expansion can be unit-tested deterministically across OSes.
type RuntimeEnv struct {
	GOOS      string
	HomeDir   string
	LookupEnv func(string) (string, bool)
}

// DefaultRuntimeEnv returns the live host RuntimeEnv.
func DefaultRuntimeEnv() RuntimeEnv {
	home, _ := os.UserHomeDir()
	return RuntimeEnv{
		GOOS:      runtime.GOOS,
		HomeDir:   home,
		LookupEnv: os.LookupEnv,
	}
}

func (e RuntimeEnv) normalized() RuntimeEnv {
	if e.GOOS == "" {
		e.GOOS = runtime.GOOS
	}
	if e.LookupEnv == nil {
		e.LookupEnv = os.LookupEnv
	}
	if e.HomeDir == "" {
		if h, ok := e.LookupEnv("HOME"); ok && strings.TrimSpace(h) != "" && e.GOOS != osWindows {
			e.HomeDir = h
		} else if h, ok := e.LookupEnv("USERPROFILE"); ok && strings.TrimSpace(h) != "" && e.GOOS == osWindows {
			e.HomeDir = h
		} else {
			e.HomeDir, _ = os.UserHomeDir()
		}
	}
	return e
}

// ResolvedRule holds the merged template + local override metadata and expanded target path
// prior to touching the filesystem.
type ResolvedRule struct {
	Key             string
	Kind            string
	Template        manifest.LinkTemplate
	Override        *config.LinkOverride
	Disabled        bool
	HitLayer        string
	RawPath         string
	ResolvedPath    string
	Mount           bool
	Policy          string
	Branch          string
	Remote          string
	Desc            string
	Tags            []string
	RuleFingerprint string
	ResolveErr      error
}

func applyOverrideMetadata(rule *ResolvedRule, tpl manifest.LinkTemplate, ov *config.LinkOverride) bool {
	if ov == nil {
		return false
	}
	if ov.Mount != nil {
		rule.Mount = *ov.Mount
	}
	if ov.Policy != "" {
		rule.Policy = ov.Policy
	}
	if ov.Branch != "" {
		rule.Branch = ov.Branch
	}
	if ov.Remote != "" {
		rule.Remote = ov.Remote
	}
	if ov.Desc != "" {
		rule.Desc = ov.Desc
	}
	if len(ov.Tags) > 0 {
		rule.Tags = manifest.MergeTags(tpl.Tags, ov.Tags)
	}
	return ov.Enabled != nil && !*ov.Enabled
}

// ResolveRule computes the effective rule for key under env following priority:
// local disabled -> local override path -> current platform path -> generic default.
// Only the winning path has ~ and allowlisted ${VAR} tokens expanded (never via shell).
func ResolveRule(key string, tpl manifest.LinkTemplate, ov *config.LinkOverride, env RuntimeEnv) ResolvedRule {
	env = env.normalized()
	rule := ResolvedRule{
		Key:      key,
		Kind:     tpl.EffectiveKind(),
		Template: tpl,
		Override: ov,
		Mount:    tpl.EffectiveMount(),
		Policy:   tpl.EffectivePolicy(),
		Branch:   tpl.Branch,
		Remote:   tpl.Remote,
		Desc:     tpl.Desc,
		Tags:     manifest.MergeTags(tpl.Tags),
	}
	if applyOverrideMetadata(&rule, tpl, ov) {
		rule.Disabled = true
		rule.HitLayer = HitLayerOverrideDisabled
		rule.RuleFingerprint = computeRuleFingerprint(rule, env.GOOS)
		return rule
	}
	if rule.Kind == manifest.LinkKindDir && (rule.Branch != "" || rule.Remote != "") {
		rule.ResolveErr = errors.New("branch and remote cannot be set on kind: dir links")
	}

	switch {
	case ov != nil && ov.Path != "":
		rule.HitLayer = HitLayerOverride
		rule.RawPath = ov.Path
	case tpl.Path.ForOS(env.GOOS) != "":
		rule.HitLayer = "platform:" + env.GOOS
		rule.RawPath = tpl.Path.ForOS(env.GOOS)
	case tpl.Path.Default != "":
		rule.HitLayer = HitLayerDefault
		rule.RawPath = tpl.Path.Default
	default:
		rule.HitLayer = HitLayerNone
		rule.RuleFingerprint = computeRuleFingerprint(rule, env.GOOS)
		return rule
	}

	expanded, err := ExpandLinkPath(rule.RawPath, env)
	if err != nil {
		if rule.ResolveErr == nil {
			rule.ResolveErr = err
		}
	} else {
		rule.ResolvedPath = expanded
	}
	rule.RuleFingerprint = computeRuleFingerprint(rule, env.GOOS)
	return rule
}

// ExpandLinkPath expands a leading ~ and strictly allowlisted ${VAR} tokens on raw without
// invoking any shell, then verifies the result is an absolute non-UNC path.
func ExpandLinkPath(raw string, env RuntimeEnv) (string, error) {
	env = env.normalized()
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("link path is empty")
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return "", fmt.Errorf("link path %q contains invalid control characters", raw)
	}
	expanded, err := expandAllowedVars(p, env)
	if err != nil {
		return "", err
	}
	expanded, err = expandLeadingHome(expanded, env)
	if err != nil {
		return "", err
	}
	if isWindowsUNCPath(expanded) {
		return "", fmt.Errorf("UNC network path %q is not supported for local runtime links", expanded)
	}
	if !isAbsForOS(expanded, env.GOOS) {
		return "", fmt.Errorf("link path %q resolved to non-absolute path %q", raw, expanded)
	}
	return cleanForOS(expanded, env.GOOS), nil
}

func expandLeadingHome(p string, env RuntimeEnv) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p, nil
	}
	if strings.TrimSpace(env.HomeDir) == "" {
		return "", errors.New("cannot expand ~: user home directory is unavailable")
	}
	if p == "~" {
		return env.HomeDir, nil
	}
	rest := p[2:]
	if env.GOOS == osWindows {
		return strings.TrimRight(env.HomeDir, `\/`) + `\` + strings.ReplaceAll(rest, "/", `\`), nil
	}
	return filepath.Join(env.HomeDir, filepath.FromSlash(rest)), nil
}

func expandAllowedVars(p string, env RuntimeEnv) (string, error) {
	var b strings.Builder
	for i := 0; i < len(p); {
		if p[i] != '$' {
			b.WriteByte(p[i])
			i++
			continue
		}
		if i+1 >= len(p) || p[i+1] != '{' {
			return "", fmt.Errorf("unsupported variable syntax in %q (use allowlisted ${VAR} syntax)", p)
		}
		end := strings.IndexByte(p[i+2:], '}')
		if end < 0 {
			return "", fmt.Errorf("unclosed variable expression in %q", p)
		}
		name := p[i+2 : i+2+end]
		val, err := resolveAllowedVar(name, env)
		if err != nil {
			return "", err
		}
		b.WriteString(val)
		i += 2 + end + 1
	}
	return b.String(), nil
}

func resolveAllowedVar(name string, env RuntimeEnv) (string, error) {
	lookup := func(k string) string {
		if v, ok := env.LookupEnv(k); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	switch name {
	case "HOME":
		if v := lookup("HOME"); v != "" {
			return v, nil
		}
		if env.HomeDir != "" {
			return env.HomeDir, nil
		}
		return "", errors.New("path variable ${HOME} is not set")
	case "XDG_CONFIG_HOME":
		if v := lookup("XDG_CONFIG_HOME"); v != "" {
			return v, nil
		}
		if env.HomeDir != "" {
			return joinForOS(env.GOOS, env.HomeDir, ".config"), nil
		}
		return "", errors.New("path variable ${XDG_CONFIG_HOME} is not set and home directory is unavailable")
	case "XDG_DATA_HOME":
		if v := lookup("XDG_DATA_HOME"); v != "" {
			return v, nil
		}
		if env.HomeDir != "" {
			return joinForOS(env.GOOS, env.HomeDir, ".local", "share"), nil
		}
		return "", errors.New("path variable ${XDG_DATA_HOME} is not set and home directory is unavailable")
	case "XDG_STATE_HOME":
		if v := lookup("XDG_STATE_HOME"); v != "" {
			return v, nil
		}
		if env.HomeDir != "" {
			return joinForOS(env.GOOS, env.HomeDir, ".local", "state"), nil
		}
		return "", errors.New("path variable ${XDG_STATE_HOME} is not set and home directory is unavailable")
	case "USERPROFILE":
		if v := lookup("USERPROFILE"); v != "" {
			return v, nil
		}
		if env.GOOS == osWindows && env.HomeDir != "" {
			return env.HomeDir, nil
		}
		return "", errors.New("path variable ${USERPROFILE} is not set")
	case "APPDATA", "LOCALAPPDATA":
		if v := lookup(name); v != "" {
			return v, nil
		}
		return "", fmt.Errorf("path variable ${%s} is not set", name)
	default:
		return "", fmt.Errorf("path variable ${%s} is not in the allowed list", name)
	}
}

func isWindowsUNCPath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

func isAbsForOS(p, goos string) bool {
	if goos == osWindows {
		if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return true
		}
		return false
	}
	return strings.HasPrefix(p, "/")
}

func cleanForOS(p, goos string) string {
	if goos == osWindows {
		norm := strings.ReplaceAll(p, "/", `\`)
		// Preserve drive root like C:\ while cleaning repeated separators.
		for strings.Contains(norm, `\\`) {
			norm = strings.ReplaceAll(norm, `\\`, `\`)
		}
		if len(norm) > 3 {
			norm = strings.TrimRight(norm, `\`)
		}
		return norm
	}
	return filepath.Clean(p)
}

func joinForOS(goos string, parts ...string) string {
	if goos == osWindows {
		var cleaned []string
		for _, p := range parts {
			if p == "" {
				continue
			}
			cleaned = append(cleaned, strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`))
		}
		return strings.Join(cleaned, `\`)
	}
	return filepath.Join(parts...)
}

type fingerprintPayload struct {
	Key          string   `json:"key"`
	Kind         string   `json:"kind,omitempty"`
	GOOS         string   `json:"goos"`
	TplDefault   string   `json:"tplDefault,omitempty"`
	TplLinux     string   `json:"tplLinux,omitempty"`
	TplDarwin    string   `json:"tplDarwin,omitempty"`
	TplWindows   string   `json:"tplWindows,omitempty"`
	OverridePath string   `json:"overridePath,omitempty"`
	Disabled     bool     `json:"disabled"`
	HitLayer     string   `json:"hitLayer"`
	RawPath      string   `json:"rawPath"`
	ResolvedPath string   `json:"resolvedPath"`
	Mount        bool     `json:"mount"`
	Policy       string   `json:"policy"`
	Branch       string   `json:"branch,omitempty"`
	Remote       string   `json:"remote,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

func computeRuleFingerprint(r ResolvedRule, goos string) string {
	ovPath := ""
	if r.Override != nil {
		ovPath = r.Override.Path
	}
	kind := ""
	if r.Kind != "" && r.Kind != manifest.LinkKindRepo {
		kind = r.Kind
	}
	payload := fingerprintPayload{
		Key:          r.Key,
		Kind:         kind,
		GOOS:         goos,
		TplDefault:   r.Template.Path.Default,
		TplLinux:     r.Template.Path.Linux,
		TplDarwin:    r.Template.Path.Darwin,
		TplWindows:   r.Template.Path.Windows,
		OverridePath: ovPath,
		Disabled:     r.Disabled,
		HitLayer:     r.HitLayer,
		RawPath:      r.RawPath,
		ResolvedPath: r.ResolvedPath,
		Mount:        r.Mount,
		Policy:       r.Policy,
		Branch:       r.Branch,
		Remote:       r.Remote,
		Tags:         r.Tags,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		b = []byte(r.Key + "|" + goos + "|" + r.HitLayer + "|" + r.ResolvedPath)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}
