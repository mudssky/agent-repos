package config

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/runstate"
)

// LocalName is the untracked workspace-local configuration filename.
const (
	LocalName     = "agent-repos.local.yaml"
	keyLogsKeep   = "logs.keep"
	keyLogsMaxAge = "logs.maxAge"
)

//go:embed agent-repos.local.example.yaml
var localTemplate []byte

// Keys lists all supported configuration keys for config get/set/unset.
var Keys = []string{"model", "commitCommand", "resolveCommand", "commitPrompt", "resolvePrompt", "syncPrompt", "sync.fetchOnStart", "exec.concurrency", keyLogsKeep, keyLogsMaxAge, "ui.language", "ui.style", "ui.theme", "ui.icons", "ui.columns"}

// Preferences maps enum preference keys to their allowed values (first value is default).
var Preferences = map[string][]string{
	"ui.style":          {"dashboard", "compact", "plain"},
	"ui.theme":          {"auto", "light", "dark", "mono"},
	"ui.language":       {"auto", "zh-CN", "en"},
	"ui.icons":          {"auto", "nerdfont", "unicode", "ascii"},
	"sync.fetchOnStart": {"false", "true"},
}

// ValidatePref checks whether value is valid for key.
func ValidatePref(key, value string) error {
	if key == "ui.columns" {
		return manifest.ValidateColumns(value)
	}
	if key == "exec.concurrency" {
		v := strings.TrimSpace(value)
		if v == "" || v == "auto" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 32 {
			return fmt.Errorf("%s: expected auto or integer between 1 and 32", key)
		}
		return nil
	}
	if key == keyLogsKeep {
		v := strings.TrimSpace(value)
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			return fmt.Errorf("%s: expected integer between 1 and 500", key)
		}
		return nil
	}
	if key == keyLogsMaxAge {
		if _, err := runstate.ParseMaxAge(value); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		return nil
	}
	if allowed, ok := Preferences[key]; ok && value != "" && !slices.Contains(allowed, value) {
		return fmt.Errorf("%s: expected %s", key, strings.Join(allowed, ", "))
	}
	return nil
}

// ExecConcurrency returns the configured default concurrency for `exec` and `run -r`,
// falling back to gitx.DefaultExecConcurrency() when unset or set to "auto".
func ExecConcurrency(root string) int {
	if values, err := Settings(root); err == nil {
		if raw := strings.TrimSpace(values["exec.concurrency"]); raw != "" && raw != "auto" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 32 {
				return n
			}
		}
	}
	return gitx.DefaultExecConcurrency()
}

// LogRetention returns the configured retention policy for exec/run checkpoints and job logs.
func LogRetention(root string) runstate.RetentionPolicy {
	policy := runstate.RetentionPolicy{
		Keep:   runstate.DefaultKeepRuns,
		MaxAge: runstate.DefaultMaxAge,
	}
	values, err := Settings(root)
	if err != nil {
		return policy
	}
	if raw := strings.TrimSpace(values[keyLogsKeep]); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n >= 1 && n <= 500 {
			policy.Keep = n
		}
	}
	if raw := strings.TrimSpace(values[keyLogsMaxAge]); raw != "" {
		if d, perr := runstate.ParseMaxAge(raw); perr == nil {
			policy.MaxAge = d
		}
	}
	return policy
}

// GlobalConfigPath resolves the user-level global configuration file path.
func GlobalConfigPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGENT_REPOS_CONFIG")); override != "" {
		return filepath.Abs(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "agent-repos", "config.yaml"), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "agent-repos", "config.yaml"), nil
}

// GlobalConfig reads and validates the user-level global configuration file.
func GlobalConfig() (*yaml.Node, map[string]string, string, error) {
	file, err := GlobalConfigPath()
	if err != nil {
		return nil, map[string]string{}, "", err
	}
	doc, values, err := readConfigFile(file, "", false)
	return doc, values, file, err
}

// LocalConfig reads and validates the untracked workspace-local configuration file.
// Commands and model selection must not come from a tracked checkout.
func LocalConfig(root string) (*yaml.Node, map[string]string, error) {
	file := filepath.Join(root, LocalName)
	return readConfigFile(file, root, true)
}

// LocalLink describes an external local repository mounted via untracked agent-repos.local.yaml.
// Links are strictly local and never written to shared agent-repos.yaml or .gitignore.
type LocalLink struct {
	Key    string   // Virtual workspace-relative display/selector path (e.g. "external/other-repo")
	Dir    string   // Resolved absolute filesystem path on this machine
	Branch string   // Optional expected branch
	Remote string   // Optional remote alias/label override
	Desc   string   // Optional description
	Tags   []string // Optional tags
}

func expandHomePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, filepath.FromSlash(p[2:])), nil
	}
	return p, nil
}

func validateLinkKey(key string) error {
	if strings.IndexFunc(key, unicode.IsControl) >= 0 || !filepath.IsLocal(key) || path.Clean(key) != key || key == "." || strings.ContainsAny(key, "\\:*?[]\x00\r\n\t") || strings.HasPrefix(key, "@") || strings.HasPrefix(key, "!") {
		return fmt.Errorf("unsafe link key %q", key)
	}
	for part := range strings.SplitSeq(key, "/") {
		if strings.EqualFold(part, ".git") || strings.TrimSpace(part) != part {
			return fmt.Errorf("unsafe link key segment %q", part)
		}
	}
	return nil
}

func parseLinksNode(file string, node *yaml.Node) ([]LocalLink, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: links must be a mapping", file)
	}
	seen := map[string]bool{}
	var links []LocalLink
	for i := 0; i < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		key := strings.TrimSpace(kNode.Value)
		if err := validateLinkKey(key); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s: duplicate link %q", file, key)
		}
		seen[key] = true

		var rawPath, branch, remote, desc string
		var tags []string
		switch vNode.Kind {
		case yaml.ScalarNode:
			if vNode.Tag != "!!str" || strings.TrimSpace(vNode.Value) == "" {
				return nil, fmt.Errorf("%s: link %q must specify an absolute path", file, key)
			}
			rawPath = vNode.Value
		case yaml.MappingNode:
			fieldSeen := map[string]bool{}
			for j := 0; j < len(vNode.Content); j += 2 {
				fk, fv := vNode.Content[j].Value, vNode.Content[j+1]
				if fieldSeen[fk] {
					return nil, fmt.Errorf("%s: link %q duplicate field %q", file, key, fk)
				}
				fieldSeen[fk] = true
				if fk == "tags" {
					if fv.Kind != yaml.SequenceNode {
						return nil, fmt.Errorf("%s: link %q field %q must be a string list", file, key, fk)
					}
					for _, item := range fv.Content {
						if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
							return nil, fmt.Errorf("%s: link %q tags must contain strings", file, key)
						}
						if err := manifest.ValidateTag(item.Value); err != nil {
							return nil, fmt.Errorf("%s: link %q: %w", file, key, err)
						}
						tags = append(tags, item.Value)
					}
					continue
				}
				if fv.Kind != yaml.ScalarNode || fv.Tag != "!!str" {
					return nil, fmt.Errorf("%s: link %q field %q must be a string", file, key, fk)
				}
				switch fk {
				case "path":
					rawPath = fv.Value
				case "branch":
					branch = strings.TrimSpace(fv.Value)
				case "remote":
					remote = strings.TrimSpace(fv.Value)
				case "desc":
					desc = strings.TrimSpace(fv.Value)
				default:
					return nil, fmt.Errorf("%s: link %q unknown field %q", file, key, fk)
				}
			}
		default:
			return nil, fmt.Errorf("%s: link %q must be a path string or mapping", file, key)
		}

		expanded, err := expandHomePath(rawPath)
		if err != nil {
			return nil, fmt.Errorf("%s: link %q: %w", file, key, err)
		}
		if !filepath.IsAbs(expanded) {
			return nil, fmt.Errorf("%s: link %q path %q must be an absolute path", file, key, rawPath)
		}
		links = append(links, LocalLink{
			Key:    key,
			Dir:    filepath.Clean(expanded),
			Branch: branch,
			Remote: remote,
			Desc:   desc,
			Tags:   manifest.MergeTags(tags),
		})
	}
	sort.Slice(links, func(i, j int) bool { return links[i].Key < links[j].Key })
	return links, nil
}

// LoadLocalLinks reads validated cross-directory external links from the workspace's
// untracked repos.local.yaml. Returns nil when repos.local.yaml does not exist.
func LoadLocalLinks(root string) ([]LocalLink, error) {
	file := filepath.Join(root, LocalName)
	if !gitx.Exists(file) {
		return nil, nil
	}
	doc, _, err := LocalConfig(root)
	if err != nil {
		return nil, err
	}
	node := manifest.FindMappingNode(doc.Content[0], "links")
	if node == nil {
		return nil, nil
	}
	return parseLinksNode(file, node)
}

func readConfigFile(file, gitRoot string, requireUntracked bool) (*yaml.Node, map[string]string, error) {
	data := localTemplate
	info, err := os.Lstat(file)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, nil, fmt.Errorf("unsafe %s", file)
		}
		if requireUntracked && gitRoot != "" {
			tracked, err := gitx.Git(gitRoot, "ls-files", "--stage", "--", LocalName)
			if err != nil {
				return nil, nil, err
			}
			if tracked != "" {
				return nil, nil, fmt.Errorf("%s must be untracked", file)
			}
		}
		data, err = os.ReadFile(file)
		if err != nil {
			return nil, nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, nil, err
	}
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s: expected one mapping", file)
	}
	values := map[string]string{}
	fields := doc.Content[0].Content
	sections := map[string]bool{}
	for i := 0; i < len(fields); i += 2 {
		key, value := fields[i].Value, fields[i+1]
		if key == "sync" || key == "exec" || key == "logs" || key == "ui" {
			if sections[key] || value.Kind != yaml.MappingNode {
				return nil, nil, fmt.Errorf("%s: expected one %s mapping", file, key)
			}
			sections[key] = true
			for j := 0; j < len(value.Content); j += 2 {
				k, v := key+"."+value.Content[j].Value, value.Content[j+1]
				_, known := Preferences[k]
				if k == "ui.columns" || k == "exec.concurrency" || k == keyLogsKeep || k == keyLogsMaxAge {
					known = true
				}
				if _, seen := values[k]; seen || !known || v.Kind != yaml.ScalarNode {
					return nil, nil, fmt.Errorf("%s: unknown or duplicate preference %q", file, k)
				}
				if err := ValidatePref(k, v.Value); err != nil {
					return nil, nil, err
				}
				values[k] = v.Value
			}
			continue
		}
		if key == "links" {
			if !requireUntracked {
				return nil, nil, fmt.Errorf("%s: links is only supported in workspace %s", file, LocalName)
			}
			if sections[key] {
				return nil, nil, fmt.Errorf("%s: duplicate key %q", file, key)
			}
			sections[key] = true
			if _, err := parseLinksNode(file, value); err != nil {
				return nil, nil, err
			}
			continue
		}
		if _, seen := values[key]; seen || strings.Contains(key, ".") || !slices.Contains(Keys, key) {
			return nil, nil, fmt.Errorf("%s: unknown or duplicate key %q", file, key)
		}
		switch {
		case value.Kind == yaml.ScalarNode && value.Tag == "!!null":
			values[key] = ""
		case value.Kind == yaml.ScalarNode && value.Tag == "!!str":
			values[key] = value.Value
		case value.Kind == yaml.SequenceNode && strings.HasSuffix(key, "Command"):
			var args []string
			for _, arg := range value.Content {
				if arg.Kind != yaml.ScalarNode || arg.Tag != "!!str" {
					return nil, nil, fmt.Errorf("%s: expected string arguments", key)
				}
				args = append(args, arg.Value)
			}
			b, _ := json.Marshal(args)
			values[key] = string(b)
		default:
			return nil, nil, fmt.Errorf("%s: invalid value for %s", file, key)
		}
	}
	return &doc, values, nil
}

// Settings merges workspace-local config, legacy git config, global user config, and shared manifest prompts.
func Settings(root string) (map[string]string, error) {
	_, values, err := LocalConfig(root)
	if err != nil {
		return nil, err
	}
	localExists := gitx.Exists(filepath.Join(root, LocalName))
	_, globalValues, globalFile, err := GlobalConfig()
	if err != nil {
		return nil, err
	}
	globalExists := globalFile != "" && gitx.Exists(globalFile)
	m, err := manifest.Load(root)
	if err != nil {
		return nil, err
	}
	for _, key := range Keys {
		if key == "ui.columns" || key == "exec.concurrency" {
			if !localExists && globalExists && globalValues[key] != "" {
				values[key] = globalValues[key]
			}
			if values[key] == "" {
				values[key] = "auto"
			}
			continue
		}
		if key == keyLogsKeep || key == keyLogsMaxAge {
			if !localExists && globalExists && globalValues[key] != "" {
				values[key] = globalValues[key]
			}
			if values[key] == "" {
				if key == keyLogsKeep {
					values[key] = strconv.Itoa(runstate.DefaultKeepRuns)
				} else {
					values[key] = "14d"
				}
			}
			continue
		}
		if allowed, ok := Preferences[key]; ok {
			// When repos.local.yaml does not exist, readConfigFile parses localTemplate defaults;
			// allow an existing user global config to supply defaults before falling back.
			if !localExists && globalExists && globalValues[key] != "" {
				values[key] = globalValues[key]
			}
			if values[key] == "" {
				values[key] = allowed[0]
			}
			continue
		}
		if values[key] != "" {
			continue
		}
		old, err := gitx.Git(root, "config", "--local", "--no-includes", "--default", "", "--get", "repos."+key)
		if err != nil {
			return nil, err
		}
		values[key] = old
		if values[key] == "" && globalExists {
			values[key] = globalValues[key]
		}
		if values[key] == "" {
			values[key] = m.Agent[key]
		}
	}
	return values, nil
}

func ignoreLocalConfig(root string) error {
	file, err := gitx.Git(root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return errors.New("unsafe Git info/exclude")
	}
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	rule := "/" + LocalName
	if slices.Contains(strings.Split(string(data), "\n"), rule) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, "\n"+rule)
	return errors.Join(err, f.Close())
}

// EditConfig edits workspace-local repos.local.yaml (init, set KEY VALUE, or unset KEY).
func EditConfig(root string, args []string) error {
	return editConfigFile(filepath.Join(root, LocalName), root, true, args)
}

// EditGlobalConfig edits user-level global config.yaml.
func EditGlobalConfig(args []string) error {
	file, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	return editConfigFile(file, "", false, args)
}

func editConfigFile(file, gitRoot string, isLocal bool, args []string) error {
	doc, _, err := readConfigFile(file, gitRoot, isLocal)
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "init" {
		if gitx.Exists(file) {
			return fmt.Errorf("%s already exists", file)
		}
	} else {
		if len(args) < 2 || !slices.Contains(Keys, args[1]) || ((args[0] != "set" || len(args) != 3) && (args[0] != "unset" || len(args) != 2)) {
			return fmt.Errorf("expected config init, set KEY VALUE or unset KEY, keys: %s", strings.Join(Keys, ", "))
		}
		key := args[1]
		mapping := doc.Content[0]
		field := key
		if group, name, nested := strings.Cut(key, "."); nested {
			mapping = manifest.MappingValue(mapping, group)
			mapping.Kind, mapping.Tag = yaml.MappingNode, "!!map"
			field = name
		}
		value := manifest.MappingValue(mapping, field)
		*value = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", LineComment: value.LineComment}
		if args[0] == "set" {
			text := args[2]
			if strings.TrimSpace(text) == "" {
				return errors.New("use config unset to clear a setting")
			}
			if strings.HasSuffix(key, "Command") {
				if _, err := MakeAgent(key, text, "", ""); err != nil {
					return err
				}
			}
			if key == "model" {
				if _, err := MakeAgent(key, "pi", text, ""); err != nil {
					return err
				}
			}
			if err := ValidatePref(key, text); err != nil {
				return err
			}
			value.SetString(text)
			if key == "sync.fetchOnStart" {
				value.Tag = "!!bool"
				value.Style = 0
			}
		}
	}
	if isLocal {
		if err := ignoreLocalConfig(gitRoot); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".agent-repos-cfg-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
