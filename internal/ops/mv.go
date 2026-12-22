package ops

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

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// MoveOptions controls `agent-repos mv` execution mode.
type MoveOptions struct {
	DryRun bool
	Drop   bool
}

// MoveReport summarizes the planned or applied changes of `agent-repos mv`.
type MoveReport struct {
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

// verifySafeToDrop ensures a local repository has no uncommitted changes, conflicts,
// active Git operations, or unpushed commits before removing its local checkout.
func verifySafeToDrop(dir, rel string) error {
	r := workspace.Repository{Dir: dir, Path: rel, Kind: "clone"}
	if err := r.Inspect(); err != nil {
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
		refs, err := gitx.Git(dir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/remotes")
		if err != nil || strings.TrimSpace(refs) == "" {
			return fmt.Errorf("%s: refusing to drop checkout; HEAD is not pushed to any remote", rel)
		}
	}
	return nil
}

func replaceGitignoreRule(lines []string, oldRule, newRule string) []string {
	var outLines []string
	seenNew := false
	for _, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		switch trimmed {
		case oldRule:
			if !seenNew {
				outLines = append(outLines, newRule)
				seenNew = true
			}
		case newRule:
			if !seenNew {
				outLines = append(outLines, line)
				seenNew = true
			}
		default:
			outLines = append(outLines, line)
		}
	}
	return outLines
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
	for _, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		if trimmed == newRule {
			hasNew = true
		}
		if trimmed == oldRule {
			replaced = true
		}
	}

	var outLines []string
	if replaced {
		outLines = replaceGitignoreRule(lines, oldRule, newRule)
		trailingNL = true
	} else {
		outLines = append(outLines, lines...)
		if !hasNew {
			outLines = append(outLines, newRule)
			trailingNL = true
		}
	}

	out := strings.Join(outLines, "\n")
	if trailingNL || len(outLines) > 0 {
		out += "\n"
	}
	return []byte(out), out != raw, nil
}

func validateMoveTargets(src, dst string, m manifest.Manifest, subs map[string]manifest.Child, manifestFile string) (manifest.Declaration, error) {
	if _, isSub := subs[src]; isSub {
		return manifest.Declaration{}, fmt.Errorf("%q is a Git submodule; mv only supports %s clone entries", src, manifest.ManifestName)
	}
	decl, ok := m.Repos[src]
	if !ok {
		return manifest.Declaration{}, fmt.Errorf("%q is not declared in %s", src, manifestFile)
	}
	if _, existsDst := m.Repos[dst]; existsDst {
		return manifest.Declaration{}, fmt.Errorf("destination %q already exists in %s", dst, manifest.ManifestName)
	}
	if _, isSub := subs[dst]; isSub {
		return manifest.Declaration{}, fmt.Errorf("destination %q already belongs to .gitmodules", dst)
	}
	for other := range m.Repos {
		if other != src && (strings.HasPrefix(dst, other+"/") || strings.HasPrefix(other, dst+"/")) {
			return manifest.Declaration{}, fmt.Errorf("destination %q conflicts with repository %q", dst, other)
		}
	}
	for other := range subs {
		if strings.HasPrefix(dst, other+"/") || strings.HasPrefix(other, dst+"/") {
			return manifest.Declaration{}, fmt.Errorf("destination %q conflicts with submodule %q", dst, other)
		}
	}
	return decl, nil
}

func rewriteManifestForMove(manifestFile, src, dst string, decl manifest.Declaration) ([]byte, string, []string, bool, error) {
	rawYAML, err := os.ReadFile(manifestFile)
	if err != nil {
		return nil, "", nil, false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		return nil, "", nil, false, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, "", nil, false, fmt.Errorf("%s: unexpected YAML root", manifestFile)
	}
	rootMap := doc.Content[0]
	preservedRepo, err := renameRepoNode(rootMap, manifestFile, src, dst, decl)
	if err != nil {
		return nil, "", nil, false, err
	}
	updatedGroups := rewriteGroupReferences(rootMap, src, dst)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, "", nil, false, err
	}
	if err := enc.Close(); err != nil {
		return nil, "", nil, false, err
	}
	newYAML := buf.Bytes()

	var checkManifest manifest.Manifest
	dec := yaml.NewDecoder(bytes.NewReader(newYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&checkManifest); err != nil {
		return nil, "", nil, false, fmt.Errorf("rewritten %s failed validation: %w", manifest.ManifestName, err)
	}
	lazyAfter := checkManifest.IsLazyPath(dst)
	if newDecl, ok := checkManifest.Repos[dst]; ok && newDecl.Lazy != nil {
		lazyAfter = *newDecl.Lazy
	}
	return newYAML, preservedRepo, updatedGroups, lazyAfter, nil
}

func renameRepoNode(rootMap *yaml.Node, manifestFile, src, dst string, decl manifest.Declaration) (string, error) {
	reposNode := manifest.FindMappingNode(rootMap, "repos")
	if reposNode == nil || reposNode.Kind != yaml.MappingNode {
		return "", fmt.Errorf("%s: missing repos mapping", manifestFile)
	}
	for i := 0; i < len(reposNode.Content); i += 2 {
		kNode, vNode := reposNode.Content[i], reposNode.Content[i+1]
		if kNode.Value != src {
			continue
		}
		kNode.Value = dst
		if decl.URL == "" && decl.Repo == "" && path.Base(src) != path.Base(dst) {
			preservedRepo := path.Base(src)
			if vNode.Kind != yaml.MappingNode {
				vNode.Kind = yaml.MappingNode
				vNode.Tag = yamlTagMap
				vNode.Value = ""
				vNode.Content = nil
			}
			manifest.MappingValue(vNode, "repo").SetString(preservedRepo)
			return preservedRepo, nil
		}
		return "", nil
	}
	return "", fmt.Errorf("%q not found under repos in %s", src, manifestFile)
}

func rewriteGroupReferences(rootMap *yaml.Node, src, dst string) []string {
	groupsNode := manifest.FindMappingNode(rootMap, "groups")
	if groupsNode == nil || groupsNode.Kind != yaml.MappingNode {
		return nil
	}
	var updatedGroups []string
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
	return updatedGroups
}

func applyMoveFiles(root, manifestFile, srcAbs, dstAbs string, rep MoveReport, newYAML, newGitignore []byte) error {
	movedOnDisk := false
	if rep.MovedDir {
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o750); err != nil {
			return err
		}
		if err := os.Rename(srcAbs, dstAbs); err != nil {
			return err
		}
		movedOnDisk = true
	}
	if err := gitx.AtomicWriteFile(manifestFile, newYAML, 0o644); err != nil {
		if movedOnDisk {
			_ = os.Rename(dstAbs, srcAbs)
		}
		return err
	}
	if rep.GitignoreUpdated {
		if err := gitx.AtomicWriteFile(filepath.Join(root, ".gitignore"), newGitignore, 0o644); err != nil {
			return err
		}
	}
	if rep.DroppedLocal {
		return os.RemoveAll(srcAbs)
	}
	return nil
}

// RunMoveRepo moves a manifest-declared clone repository to a new relative path,
// atomically updating repos.yaml (including preserving remote repo name and group
// references) and .gitignore, and optionally safely dropping the local checkout.
func RunMoveRepo(root, rawSrc, rawDst string, opts MoveOptions) (MoveReport, error) {
	if err := gitx.Checkout(root); err != nil {
		return MoveReport{}, err
	}
	src := workspace.NormalizeSelector(rawSrc)
	dst := workspace.NormalizeSelector(rawDst)
	if src == "" || src == "." || strings.HasPrefix(src, "@") {
		return MoveReport{}, fmt.Errorf("invalid source repository path %q", rawSrc)
	}
	if dst == "" || dst == "." || strings.HasPrefix(dst, "@") {
		return MoveReport{}, fmt.Errorf("invalid destination repository path %q", rawDst)
	}
	if src == dst {
		return MoveReport{}, fmt.Errorf("source and destination paths are identical: %q", src)
	}
	if err := manifest.CheckPath(root, dst); err != nil {
		return MoveReport{}, err
	}

	manifestFile := manifest.ResolvePath(root)
	if manifestFile == "" {
		return MoveReport{}, fmt.Errorf("no %s found in %s", manifest.ManifestName, root)
	}
	m, err := manifest.Load(root)
	if err != nil {
		return MoveReport{}, err
	}
	subs, err := manifest.Submodules(root)
	if err != nil {
		return MoveReport{}, err
	}
	decl, err := validateMoveTargets(src, dst, m, subs, manifestFile)
	if err != nil {
		return MoveReport{}, err
	}

	srcAbs := filepath.Join(root, filepath.FromSlash(src))
	dstAbs := filepath.Join(root, filepath.FromSlash(dst))
	localExisted := gitx.Exists(srcAbs)
	if !opts.Drop && localExisted && gitx.Exists(dstAbs) {
		return MoveReport{}, fmt.Errorf("destination directory %q already exists on disk", dst)
	}
	if opts.Drop && localExisted {
		if err := verifySafeToDrop(srcAbs, src); err != nil {
			return MoveReport{}, err
		}
	}

	newYAML, preservedRepo, updatedGroups, lazyAfter, err := rewriteManifestForMove(manifestFile, src, dst, decl)
	if err != nil {
		return MoveReport{}, err
	}
	newGitignore, gitignoreChanged, err := rewriteGitignorePath(root, src, dst)
	if err != nil {
		return MoveReport{}, err
	}

	rep := MoveReport{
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
	if err := applyMoveFiles(root, manifestFile, srcAbs, dstAbs, rep, newYAML, newGitignore); err != nil {
		return MoveReport{}, err
	}
	return rep, nil
}

// RenderMoveReport writes a MoveReport in JSON or human-readable format.
func RenderMoveReport(l i18n.Language, out io.Writer, rep MoveReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(out, l.T("mv.dry_run_header"), rep.Source, rep.Destination)
	} else {
		fmt.Fprintf(out, l.T("mv.done_header"), rep.Source, rep.Destination)
	}
	switch {
	case rep.MovedDir:
		fmt.Fprintf(out, "  - %s\n", l.Tf("mv.step.move_dir", rep.Source, rep.Destination))
	case rep.DroppedLocal:
		fmt.Fprintf(out, "  - %s\n", l.Tf("mv.step.drop_dir", rep.Source))
	default:
		fmt.Fprintf(out, "  - %s\n", l.T("mv.step.config_only"))
	}
	if rep.PreservedRepoName != "" {
		fmt.Fprintf(out, "  - %s\n", l.Tf("mv.step.preserve_repo", rep.PreservedRepoName))
	}
	if len(rep.UpdatedGroups) > 0 {
		fmt.Fprintf(out, "  - %s\n", l.Tf("mv.step.groups", strings.Join(rep.UpdatedGroups, ", ")))
	}
	if rep.GitignoreUpdated {
		fmt.Fprintf(out, "  - %s\n", l.Tf("mv.step.gitignore", rep.Source, rep.Destination))
	}
	if rep.LazyAfterMove {
		fmt.Fprintf(out, "  - %s\n", l.T("mv.step.lazy"))
	}
	return nil
}
