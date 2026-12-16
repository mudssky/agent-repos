package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const localName = "repos.local.yaml"

//go:embed repos.local.example.yaml
var localTemplate []byte

var keys = []string{"model", "commitCommand", "resolveCommand", "commitPrompt", "resolvePrompt", "syncPrompt", "sync.fetchOnStart", "ui.language", "ui.style", "ui.theme"}
var preferences = map[string][]string{
	"ui.style":          {"dashboard", "compact", "plain"},
	"ui.theme":          {"auto", "light", "dark", "mono"},
	"ui.language":       {"auto", "zh-CN", "en"},
	"sync.fetchOnStart": {"false", "true"},
}

func validatePref(key, value string) error {
	if allowed, ok := preferences[key]; ok && value != "" && !slices.Contains(allowed, value) {
		return fmt.Errorf("%s: expected %s", key, strings.Join(allowed, ", "))
	}
	return nil
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	v := new(yaml.Node)
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// Commands and model selection must not come from a checkout.
func localConfig(root string) (*yaml.Node, map[string]string, error) {
	file := filepath.Join(root, localName)
	data := localTemplate
	info, err := os.Lstat(file)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, nil, fmt.Errorf("unsafe %s", file)
		}
		tracked, err := git(root, "ls-files", "--stage", "--", localName)
		if err != nil {
			return nil, nil, err
		}
		if tracked != "" {
			return nil, nil, fmt.Errorf("%s must be untracked", file)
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
	if dec.Decode(new(any)) != io.EOF || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("%s: expected one mapping", file)
	}
	values := map[string]string{}
	fields := doc.Content[0].Content
	sections := map[string]bool{}
	for i := 0; i < len(fields); i += 2 {
		key, value := fields[i].Value, fields[i+1]
		if key == "sync" || key == "ui" {
			if sections[key] || value.Kind != yaml.MappingNode {
				return nil, nil, fmt.Errorf("%s: expected one %s mapping", file, key)
			}
			sections[key] = true
			for j := 0; j < len(value.Content); j += 2 {
				k, v := key+"."+value.Content[j].Value, value.Content[j+1]
				_, known := preferences[k]
				if _, seen := values[k]; seen || !known || v.Kind != yaml.ScalarNode {
					return nil, nil, fmt.Errorf("%s: unknown or duplicate preference %q", file, k)
				}
				if err := validatePref(k, v.Value); err != nil {
					return nil, nil, err
				}
				values[k] = v.Value
			}
			continue
		}
		if _, seen := values[key]; seen || strings.Contains(key, ".") || !slices.Contains(keys, key) {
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

func settings(root string) (map[string]string, error) {
	_, values, err := localConfig(root)
	if err != nil {
		return nil, err
	}
	m, err := loadManifest(root)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if values[key] != "" {
			continue
		}
		if allowed, ok := preferences[key]; ok {
			values[key] = allowed[0]
			continue
		}
		old, err := git(root, "config", "--local", "--no-includes", "--default", "", "--get", "repos."+key)
		if err != nil {
			return nil, err
		}
		values[key] = old
		if old == "" {
			values[key] = m.Agent[key]
		}
	}
	return values, nil
}

func ignoreLocalConfig(root string) error {
	file, err := git(root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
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
	rule := "/" + localName
	if slices.Contains(strings.Split(string(data), "\n"), rule) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, "\n"+rule)
	return errors.Join(err, f.Close())
}

func editConfig(root string, args []string) error {
	doc, _, err := localConfig(root)
	if err != nil {
		return err
	}
	file := filepath.Join(root, localName)
	if len(args) == 1 && args[0] == "init" {
		if exists(file) {
			return fmt.Errorf("%s already exists", file)
		}
	} else {
		if len(args) < 2 || !slices.Contains(keys, args[1]) || !(args[0] == "set" && len(args) == 3 || args[0] == "unset" && len(args) == 2) {
			return fmt.Errorf("expected config init, set KEY VALUE or unset KEY, keys: %s", strings.Join(keys, ", "))
		}
		key := args[1]
		mapping := doc.Content[0]
		field := key
		if group, name, nested := strings.Cut(key, "."); nested {
			mapping = mappingValue(mapping, group)
			mapping.Kind, mapping.Tag = yaml.MappingNode, "!!map"
			field = name
		}
		value := mappingValue(mapping, field)
		*value = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", LineComment: value.LineComment}
		if args[0] == "set" {
			text := args[2]
			if strings.TrimSpace(text) == "" {
				return errors.New("use config unset to clear a setting")
			}
			if strings.HasSuffix(key, "Command") {
				if _, err := makeAgent(key, text, "", ""); err != nil {
					return err
				}
			}
			if key == "model" {
				if _, err := makeAgent(key, "pi", text, ""); err != nil {
					return err
				}
			}
			if err := validatePref(key, text); err != nil {
				return err
			}
			value.SetString(text)
			if key == "sync.fetchOnStart" {
				value.Tag = "!!bool"
				value.Style = 0
			}
		}
	}
	if err := ignoreLocalConfig(root); err != nil {
		return err
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(root, ".repos-local-*")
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
