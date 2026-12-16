package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type mvOptions struct {
	DryRun bool
	Drop   bool
}

type mvReport struct {
	DryRun            bool     `json:"dryRun"`
	Source            string   `json:"source"`
	Destination       string   `json:"destination"`
	LocalExisted      bool     `json:"localExisted"`
	MovedDir          bool     `json:"movedDir"`
	DroppedLocal      bool     `json:"droppedLocal,omitempty"`
	PreservedRepoName string   `json:"preservedRepoName,omitempty"`
	UpdatedGroups     []string `json:"updatedGroups,omitempty"`
	GitignoreUpdated  bool     `json:"gitignoreUpdated"`
	LazyAfterMove     bool     `json:"lazyAfterMove"`
}

func atomicWriteFile(file string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(file)
	tmp, err := os.CreateTemp(dir, ".agent-repos-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, file)
}

// verifySafeToDrop ensures a local repository has no uncommitted changes, conflicts,
// active Git operations, or unpushed commits before removing its local checkout.
func verifySafeToDrop(dir, rel string) error {
	r := repository{dir: dir, Path: rel, Kind: "clone"}
	if err := r.inspect(); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if r.Conflicts > 0 {
		return fmt.Errorf("%s: refusing to drop checkout with %d unresolved conflict(s)", rel, r.Conflicts)
	}
	if r.Operation != "" {
		return fmt.Errorf("%s: refusing to drop checkout with %s in progress", rel, r.Operation)
	}
	if r.Staged || r.Changes > 0 {
		return fmt.Errorf("%s: refusing to drop checkout with local changes", rel)
	}
	if r.Ahead > 0 {
		return fmt.Errorf("%s: refusing to drop checkout with %d unpushed commit(s)", rel, r.Ahead)
	}
	if r.Head != "" && r.Upstream == "" {
		// Verify HEAD is reachable from at least one remote-tracking ref.
		refs, err := git(dir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/remotes")
		if err != nil || strings.TrimSpace(refs) == "" {
			return fmt.Errorf("%s: refusing to drop checkout; HEAD is not pushed to any remote", rel)
		}
	}
	return nil
}

func rewriteGitignorePath(parentDir, oldRel, newRel string) ([]byte, bool, error) {
	file := filepath.Join(parentDir, ".gitignore")
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return nil, false, errors.New("unsafe .gitignore")
	}
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	oldRule := "/" + oldRel + "/"
	newRule := "/" + newRel + "/"

	raw := string(data)
	trailingNL := strings.HasSuffix(raw, "\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	}

	replaced := false
	hasNew := false
	for i, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		if trimmed == newRule {
			hasNew = true
		}
		if trimmed == oldRule {
			if hasNew {
				// Avoid duplicate rule if newRule already exists.
				lines[i] = ""
			} else {
				lines[i] = newRule
				hasNew = true
			}
			replaced = true
		}
	}
	// Remove blank markers introduced when deduplicating an existing newRule.
	var outLines []string
	for i, line := range lines {
		if replaced && line == "" && i < len(lines) && strings.TrimSuffix(lines[i], "\r") == "" && hasNew {
			// Only drop lines we cleared above (checked cleanly below via separate pass).
		}
		outLines = append(outLines, line)
	}
	if !replaced && !hasNew {
		outLines = append(outLines, newRule)
		trailingNL = true
	}
	// Re-run clean deduplication pass when both oldRule and newRule existed originally.
	if replaced {
		var clean []string
		seenNew := false
		for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
			trimmed := strings.TrimSuffix(line, "\r")
			if trimmed == oldRule {
				if !seenNew {
					clean = append(clean, newRule)
					seenNew = true
				}
				continue
			}
			if trimmed == newRule {
				if !seenNew {
					clean = append(clean, line)
					seenNew = true
				}
				continue
			}
			clean = append(clean, line)
		}
		outLines = clean
		trailingNL = true
	}

	out := strings.Join(outLines, "\n")
	if trailingNL || len(outLines) > 0 {
		out += "\n"
	}
	changed := out != raw
	return []byte(out), changed, nil
}

// runMoveRepo moves a manifest-declared clone repository to a new relative path,
// atomically updating repos.yaml (including preserving remote repo name and group
// references) and .gitignore, and optionally safely dropping the local checkout.
func runMoveRepo(root, rawSrc, rawDst string, opts mvOptions) (mvReport, error) {
	if err := checkout(root); err != nil {
		return mvReport{}, err
	}
	src := normalizeSelector(rawSrc)
	dst := normalizeSelector(rawDst)
	if src == "" || src == "." || strings.HasPrefix(src, "@") {
		return mvReport{}, fmt.Errorf("invalid source repository path %q", rawSrc)
	}
	if dst == "" || dst == "." || strings.HasPrefix(dst, "@") {
		return mvReport{}, fmt.Errorf("invalid destination repository path %q", rawDst)
	}
	if src == dst {
		return mvReport{}, fmt.Errorf("source and destination paths are identical: %q", src)
	}
	if err := checkPath(root, dst); err != nil {
		return mvReport{}, err
	}

	manifestFile := filepath.Join(root, "repos.yaml")
	if !exists(manifestFile) {
		return mvReport{}, fmt.Errorf("no repos.yaml found in %s", root)
	}
	m, err := loadManifest(root)
	if err != nil {
		return mvReport{}, err
	}
	subs, err := submodules(root)
	if err != nil {
		return mvReport{}, err
	}
	if _, isSub := subs[src]; isSub {
		return mvReport{}, fmt.Errorf("%q is a Git submodule; mv only supports repos.yaml clone entries", src)
	}
	decl, ok := m.Repos[src]
	if !ok {
		return mvReport{}, fmt.Errorf("%q is not declared in %s", src, manifestFile)
	}
	if _, existsDst := m.Repos[dst]; existsDst {
		return mvReport{}, fmt.Errorf("destination %q already exists in repos.yaml", dst)
	}
	if _, isSub := subs[dst]; isSub {
		return mvReport{}, fmt.Errorf("destination %q already belongs to .gitmodules", dst)
	}

	// Ensure destination does not nest inside or wrap another declared repository.
	for other := range m.Repos {
		if other == src {
			continue
		}
		if strings.HasPrefix(dst, other+"/") || strings.HasPrefix(other, dst+"/") {
			return mvReport{}, fmt.Errorf("destination %q conflicts with repository %q", dst, other)
		}
	}
	for other := range subs {
		if strings.HasPrefix(dst, other+"/") || strings.HasPrefix(other, dst+"/") {
			return mvReport{}, fmt.Errorf("destination %q conflicts with submodule %q", dst, other)
		}
	}

	srcAbs := filepath.Join(root, filepath.FromSlash(src))
	dstAbs := filepath.Join(root, filepath.FromSlash(dst))
	localExisted := exists(srcAbs)
	if !opts.Drop && localExisted && exists(dstAbs) {
		return mvReport{}, fmt.Errorf("destination directory %q already exists on disk", dst)
	}

	if opts.Drop && localExisted {
		if err := verifySafeToDrop(srcAbs, src); err != nil {
			return mvReport{}, err
		}
	}

	// Edit repos.yaml via yaml.Node to preserve user comments and key order.
	rawYAML, err := os.ReadFile(manifestFile)
	if err != nil {
		return mvReport{}, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		return mvReport{}, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return mvReport{}, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]

	preservedRepo := ""
	reposNode := findMappingNode(rootMap, "repos")
	if reposNode == nil || reposNode.Kind != yaml.MappingNode {
		return mvReport{}, fmt.Errorf("%s: missing repos mapping", manifestFile)
	}
	foundKey := false
	for i := 0; i < len(reposNode.Content); i += 2 {
		kNode, vNode := reposNode.Content[i], reposNode.Content[i+1]
		if kNode.Value != src {
			continue
		}
		foundKey = true
		kNode.Value = dst
		// Preserve implicit remote repo name when the path basename changes.
		if decl.URL == "" && decl.Repo == "" && path.Base(src) != path.Base(dst) {
			preservedRepo = path.Base(src)
			if vNode.Kind != yaml.MappingNode {
				vNode.Kind = yaml.MappingNode
				vNode.Tag = "!!map"
				vNode.Value = ""
				vNode.Content = nil
			}
			rn := mappingValue(vNode, "repo")
			rn.SetString(preservedRepo)
		}
		break
	}
	if !foundKey {
		return mvReport{}, fmt.Errorf("%q not found under repos in %s", src, manifestFile)
	}

	var updatedGroups []string
	if groupsNode := findMappingNode(rootMap, "groups"); groupsNode != nil && groupsNode.Kind == yaml.MappingNode {
		for i := 0; i < len(groupsNode.Content); i += 2 {
			gName := groupsNode.Content[i].Value
			gSeq := groupsNode.Content[i+1]
			if gSeq.Kind != yaml.SequenceNode {
				continue
			}
			touched := false
			for _, item := range gSeq.Content {
				if item.Kind == yaml.ScalarNode && item.Value == src {
					item.Value = dst
					touched = true
				}
			}
			if touched {
				updatedGroups = append(updatedGroups, gName)
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return mvReport{}, err
	}
	if err := enc.Close(); err != nil {
		return mvReport{}, err
	}
	newYAML := buf.Bytes()

	// Validate rewritten manifest in memory before touching disk.
	var checkManifest manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkManifest); err != nil {
		return mvReport{}, fmt.Errorf("rewritten repos.yaml failed validation: %w", err)
	}
	lazyAfter := checkManifest.isLazyPath(dst)
	if newDecl, ok := checkManifest.Repos[dst]; ok && newDecl.Lazy != nil {
		lazyAfter = *newDecl.Lazy
	}

	newGitignore, gitignoreChanged, err := rewriteGitignorePath(root, src, dst)
	if err != nil {
		return mvReport{}, err
	}

	rep := mvReport{
		DryRun:            opts.DryRun,
		Source:            src,
		Destination:       dst,
		LocalExisted:      localExisted,
		MovedDir:          localExisted && !opts.Drop,
		DroppedLocal:      localExisted && opts.Drop,
		PreservedRepoName: preservedRepo,
		UpdatedGroups:     updatedGroups,
		GitignoreUpdated:  gitignoreChanged,
		LazyAfterMove:     lazyAfter,
	}

	if opts.DryRun {
		return rep, nil
	}

	// Perform filesystem move first so we can roll back cleanly if config write fails.
	movedOnDisk := false
	if rep.MovedDir {
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0755); err != nil {
			return mvReport{}, err
		}
		if err := os.Rename(srcAbs, dstAbs); err != nil {
			return mvReport{}, err
		}
		movedOnDisk = true
	}

	if err := atomicWriteFile(manifestFile, newYAML, 0644); err != nil {
		if movedOnDisk {
			_ = os.Rename(dstAbs, srcAbs)
		}
		return mvReport{}, err
	}
	if gitignoreChanged {
		if err := atomicWriteFile(filepath.Join(root, ".gitignore"), newGitignore, 0644); err != nil {
			return mvReport{}, err
		}
	}
	if rep.DroppedLocal {
		if err := os.RemoveAll(srcAbs); err != nil {
			return mvReport{}, err
		}
	}
	return rep, nil
}

func findMappingNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func (l language) renderMoveReport(out io.Writer, rep mvReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.t("mv.dry_run_header"), rep.Source, rep.Destination)
	} else {
		fmt.Fprintf(out, l.t("mv.done_header"), rep.Source, rep.Destination)
	}
	if rep.MovedDir {
		fmt.Fprintf(out, "  - %s\n", l.tf("mv.step.move_dir", rep.Source, rep.Destination))
	} else if rep.DroppedLocal {
		fmt.Fprintf(out, "  - %s\n", l.tf("mv.step.drop_dir", rep.Source))
	} else {
		fmt.Fprintf(out, "  - %s\n", l.t("mv.step.config_only"))
	}
	if rep.PreservedRepoName != "" {
		fmt.Fprintf(out, "  - %s\n", l.tf("mv.step.preserve_repo", rep.PreservedRepoName))
	}
	if len(rep.UpdatedGroups) > 0 {
		fmt.Fprintf(out, "  - %s\n", l.tf("mv.step.groups", strings.Join(rep.UpdatedGroups, ", ")))
	}
	if rep.GitignoreUpdated {
		fmt.Fprintf(out, "  - %s\n", l.tf("mv.step.gitignore", rep.Source, rep.Destination))
	}
	if rep.LazyAfterMove {
		fmt.Fprintf(out, "  - %s\n", l.t("mv.step.lazy"))
	}
	return nil
}
