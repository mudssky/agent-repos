package ops

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
)

type worktreeKind string

const (
	worktreeInside  worktreeKind = "inside"
	worktreeOutside worktreeKind = "outside"
	worktreeMissing worktreeKind = "missing"
	gitFilePrefix                = "gitdir:"
)

type linkedWorktree struct {
	id         string
	kind       worktreeKind
	oldPath    string
	newPath    string
	gitdirFile string
	oldGitdir  string
}

type repoWorktreeUnit struct {
	repoRelPath string
	gitDirRel   string
	worktrees   []linkedWorktree
}

type relocationPlan struct {
	units            []repoWorktreeUnit
	submoduleCount   int
	insideWorktrees  int
	outsideWorktrees int
	warnings         []string
}

func (p *relocationPlan) needsRepair() bool {
	if p == nil {
		return false
	}
	return p.insideWorktrees > 0 || p.outsideWorktrees > 0
}

// inspectComplexRelocation validates a repository tree for `--with-worktrees` relocation,
// collecting relative-path submodules and inside/outside linked worktrees that must be repaired.
func inspectComplexRelocation(src, dst string) (*relocationPlan, error) {
	gitDir := filepath.Join(src, ".git")
	for _, p := range []string{"objects/info/alternates", "commondir", "index.lock"} {
		if !absent(filepath.Join(gitDir, p)) {
			return nil, fmt.Errorf("manual review: .git/%s", p)
		}
	}
	if _, err := gitx.Git(src, "config", "--get", "core.worktree"); !gitx.NoMatch(err) {
		return nil, errors.New("explicit core.worktree")
	}

	plan := &relocationPlan{
		units: []repoWorktreeUnit{{repoRelPath: "", gitDirRel: ".git"}},
	}
	if err := scanSourceCheckouts(src, gitDir, plan); err != nil {
		return nil, err
	}
	for i := range plan.units {
		if err := collectUnitWorktrees(src, dst, &plan.units[i], plan); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// scanSourceCheckouts walks src to classify every nested `.git` entry:
// relative submodules of src, in-tree linked worktrees of src/submodules,
// or self-contained nested repositories. Any checkout linked to an external gitdir is rejected.
func scanSourceCheckouts(src, rootGitDir string, plan *relocationPlan) error {
	modulesRoot := filepath.Join(rootGitDir, "modules")
	seenGitDirs := map[string]bool{rootGitDir: true}

	return filepath.WalkDir(src, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == rootGitDir {
			return filepath.SkipDir
		}
		if !strings.EqualFold(d.Name(), ".git") {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink .git requires manual review: %s", relDisplay(src, name))
		}
		if d.IsDir() {
			return validateNestedGitDir(src, name, plan)
		}
		return classifyNestedGitFile(src, rootGitDir, modulesRoot, name, seenGitDirs, plan)
	})
}

func validateNestedGitDir(src, nestedGitDir string, plan *relocationPlan) error {
	nestedRepo := filepath.Dir(nestedGitDir)
	rel := relDisplay(src, nestedRepo)
	for _, p := range []string{"worktrees", "modules", "objects/info/alternates", "commondir", "index.lock"} {
		if !absent(filepath.Join(nestedGitDir, p)) {
			return fmt.Errorf("nested checkout %s has .git/%s; manual review required", rel, p)
		}
	}
	if _, err := gitx.Git(nestedRepo, "config", "--get", "core.worktree"); !gitx.NoMatch(err) {
		return fmt.Errorf("nested checkout %s sets explicit core.worktree", rel)
	}
	plan.warnings = append(plan.warnings, fmt.Sprintf("nested self-contained repository %q will move with parent", rel))
	return filepath.SkipDir
}

func classifyNestedGitFile(src, rootGitDir, modulesRoot, gitFile string, seenGitDirs map[string]bool, plan *relocationPlan) error {
	rawTarget, err := readGitFileTarget(gitFile)
	if err != nil {
		return err
	}
	checkoutDir := filepath.Dir(gitFile)
	resolvedTarget := resolveGitFilePath(checkoutDir, rawTarget)

	// Reject any gitfile pointing outside src/.git (for example, a linked worktree owned by an external repo).
	if !isWithinDir(rootGitDir, resolvedTarget) {
		return fmt.Errorf("linked checkout %s points outside source repository", relDisplay(src, checkoutDir))
	}

	// Linked worktree living inside src, owned by root or one of its submodules.
	if isWorktreeMetaPath(rootGitDir, resolvedTarget) {
		if _, err := os.Stat(resolvedTarget); err != nil {
			return fmt.Errorf("broken in-tree worktree %s: %w", relDisplay(src, checkoutDir), err)
		}
		return nil
	}

	// Relative-path submodule owned by src/.git/modules/**.
	if isWithinDir(modulesRoot, resolvedTarget) {
		return registerRelativeSubmodule(src, checkoutDir, rawTarget, resolvedTarget, seenGitDirs, plan)
	}

	return fmt.Errorf("unsupported nested gitfile at %s", relDisplay(src, checkoutDir))
}

func registerRelativeSubmodule(src, checkoutDir, rawTarget, resolvedTarget string, seenGitDirs map[string]bool, plan *relocationPlan) error {
	if filepath.IsAbs(rawTarget) {
		return fmt.Errorf("submodule %s uses absolute gitdir path", relDisplay(src, checkoutDir))
	}
	if err := validateRelativeSubmodule(src, checkoutDir, resolvedTarget); err != nil {
		return err
	}
	if seenGitDirs[resolvedTarget] {
		return nil
	}
	seenGitDirs[resolvedTarget] = true
	repoRel, err := filepath.Rel(src, checkoutDir)
	if err != nil {
		return err
	}
	gitRel, err := filepath.Rel(src, resolvedTarget)
	if err != nil {
		return err
	}
	plan.units = append(plan.units, repoWorktreeUnit{
		repoRelPath: repoRel,
		gitDirRel:   gitRel,
	})
	plan.submoduleCount++
	return nil
}

func validateRelativeSubmodule(src, checkoutDir, moduleGitDir string) error {
	info, err := os.Lstat(moduleGitDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("submodule %s missing module gitdir", relDisplay(src, checkoutDir))
	}
	for _, p := range []string{"objects/info/alternates", "commondir", "index.lock"} {
		if !absent(filepath.Join(moduleGitDir, p)) {
			return fmt.Errorf("submodule %s has .git/%s; manual review required", relDisplay(src, checkoutDir), p)
		}
	}
	cw, err := gitx.Git(checkoutDir, "--git-dir", moduleGitDir, "config", "--get", "core.worktree")
	if err != nil {
		return fmt.Errorf("submodule %s missing core.worktree", relDisplay(src, checkoutDir))
	}
	if filepath.IsAbs(cw) {
		return fmt.Errorf("submodule %s uses absolute core.worktree", relDisplay(src, checkoutDir))
	}
	wantDir := filepath.Clean(filepath.Join(moduleGitDir, cw))
	if !sameCleanPath(wantDir, checkoutDir) {
		return fmt.Errorf("submodule %s core.worktree mismatch", relDisplay(src, checkoutDir))
	}
	return nil
}

func collectUnitWorktrees(src, dst string, unit *repoWorktreeUnit, plan *relocationPlan) error {
	unitGitDir := filepath.Join(src, unit.gitDirRel)
	wtRoot := filepath.Join(unitGitDir, "worktrees")
	entries, err := os.ReadDir(wtRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		wt, err := inspectWorktreeEntry(src, dst, unitGitDir, entry.Name(), plan)
		if err != nil {
			return err
		}
		unit.worktrees = append(unit.worktrees, wt)
	}
	return nil
}

func inspectWorktreeEntry(src, dst, unitGitDir, id string, plan *relocationPlan) (linkedWorktree, error) {
	metaDir := filepath.Join(unitGitDir, "worktrees", id)
	if !absent(filepath.Join(metaDir, "index.lock")) {
		return linkedWorktree{}, fmt.Errorf("worktree %q has active index.lock", id)
	}
	gitdirRel := filepath.Join("worktrees", id, "gitdir")
	gitdirPath := filepath.Join(unitGitDir, gitdirRel)
	rawBytes, err := os.ReadFile(gitdirPath)
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("read worktree %q gitdir: %w", id, err)
	}
	rawTarget := strings.TrimSpace(string(rawBytes))
	if rawTarget == "" {
		return linkedWorktree{}, fmt.Errorf("worktree %q has empty gitdir", id)
	}
	wtGitFile := rawTarget
	if !filepath.IsAbs(wtGitFile) {
		wtGitFile = filepath.Clean(filepath.Join(metaDir, wtGitFile))
	}
	wtDir := filepath.Dir(wtGitFile)
	wt := linkedWorktree{
		id:         id,
		oldPath:    wtDir,
		gitdirFile: gitdirRel,
		oldGitdir:  string(rawBytes),
	}

	info, statErr := os.Lstat(wtDir) //nolint:gosec // wtDir comes from local Git worktree metadata
	if errors.Is(statErr, fs.ErrNotExist) {
		wt.kind = worktreeMissing
		plan.warnings = append(plan.warnings, fmt.Sprintf("missing/prunable worktree %q (%s) skipped during repair", id, wtDir))
		return wt, nil
	}
	if statErr != nil {
		return linkedWorktree{}, fmt.Errorf("stat worktree %q: %w", id, statErr)
	}
	if !info.IsDir() {
		return linkedWorktree{}, fmt.Errorf("worktree %q path is not a directory", id)
	}

	resolvedWTDir, err := filepath.EvalSymlinks(wtDir)
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("resolve worktree %q: %w", id, err)
	}
	wt.oldPath = resolvedWTDir
	if err := validateWorktreeBacklink(resolvedWTDir, metaDir, id); err != nil {
		return linkedWorktree{}, err
	}

	if isWithinDir(src, resolvedWTDir) {
		relFromSrc, err := filepath.Rel(src, resolvedWTDir)
		if err != nil {
			return linkedWorktree{}, err
		}
		wt.kind = worktreeInside
		wt.newPath = filepath.Join(dst, relFromSrc)
		plan.insideWorktrees++
	} else {
		wt.kind = worktreeOutside
		wt.newPath = resolvedWTDir
		plan.outsideWorktrees++
	}
	return wt, nil
}

func validateWorktreeBacklink(wtDir, expectedMetaDir, id string) error {
	gitFile := filepath.Join(wtDir, ".git")
	info, err := os.Lstat(gitFile) //nolint:gosec // wtDir is validated and symlink-resolved from local Git metadata
	if err != nil {
		return fmt.Errorf("worktree %q missing .git file: %w", id, err)
	}
	if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("worktree %q .git must be a regular file", id)
	}
	rawTarget, err := readGitFileTarget(gitFile)
	if err != nil {
		return fmt.Errorf("worktree %q: %w", id, err)
	}
	backTarget := resolveGitFilePath(wtDir, rawTarget)
	if !sameRealPath(backTarget, expectedMetaDir) {
		return fmt.Errorf("worktree %q .git backlink mismatch", id)
	}
	return nil
}

func (p *relocationPlan) repair(dst string) ([]string, error) {
	var repaired []string
	for _, unit := range p.units {
		if len(unit.worktrees) == 0 {
			continue
		}
		dstRepo := dst
		if unit.repoRelPath != "" {
			dstRepo = filepath.Join(dst, unit.repoRelPath)
		}
		dstGitDir := filepath.Join(dst, unit.gitDirRel)

		var paths []string
		for _, wt := range unit.worktrees {
			switch wt.kind {
			case worktreeInside:
				// Both main gitdir and in-tree worktree moved together, so update the gitdir
				// pointer first before invoking `git worktree repair` to sync both sides.
				gitdirFile := filepath.Join(dstGitDir, wt.gitdirFile)
				content := filepath.Join(wt.newPath, ".git") + "\n"
				if err := writeFileAtomic(gitdirFile, content); err != nil {
					return repaired, fmt.Errorf("update in-tree worktree %q gitdir: %w", wt.id, err)
				}
				paths = append(paths, wt.newPath)
			case worktreeOutside:
				paths = append(paths, wt.newPath)
			case worktreeMissing:
				continue
			}
		}
		if len(paths) == 0 {
			continue
		}
		args := append([]string{"worktree", "repair"}, paths...)
		if _, err := gitx.Git(dstRepo, args...); err != nil {
			return repaired, fmt.Errorf("git worktree repair in %q: %w", dstRepo, err)
		}
		for _, wtPath := range paths {
			if err := verifyWorktreeCommonDir(wtPath, dstGitDir); err != nil {
				return repaired, err
			}
			repaired = append(repaired, wtPath)
		}
	}
	return repaired, nil
}

func (p *relocationPlan) rollback(src, dst string) error {
	if err := renameExclusive(dst, src); err != nil {
		return fmt.Errorf("rename back to source failed: %w", err)
	}
	var errs []error
	for _, unit := range p.units {
		if len(unit.worktrees) == 0 {
			continue
		}
		srcRepo := src
		if unit.repoRelPath != "" {
			srcRepo = filepath.Join(src, unit.repoRelPath)
		}
		srcGitDir := filepath.Join(src, unit.gitDirRel)
		var paths []string
		for _, wt := range unit.worktrees {
			switch wt.kind {
			case worktreeInside:
				gitdirFile := filepath.Join(srcGitDir, wt.gitdirFile)
				if err := writeFileAtomic(gitdirFile, wt.oldGitdir); err != nil {
					errs = append(errs, err)
				}
				paths = append(paths, wt.oldPath)
			case worktreeOutside:
				paths = append(paths, wt.oldPath)
			case worktreeMissing:
				continue
			}
		}
		if len(paths) > 0 {
			args := append([]string{"worktree", "repair"}, paths...)
			if _, err := gitx.Git(srcRepo, args...); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func verifyWorktreeCommonDir(wtPath, wantGitDir string) error {
	commonDir, err := gitx.Git(wtPath, "rev-parse", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("verify worktree %q common dir: %w", wtPath, err)
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(wtPath, commonDir)
	}
	if !sameRealPath(commonDir, wantGitDir) {
		return fmt.Errorf("worktree %q common dir points to %q, expected %q", wtPath, commonDir, wantGitDir)
	}
	return nil
}

func readGitFileTarget(gitFile string) (string, error) {
	data, err := os.ReadFile(gitFile) //nolint:gosec // gitFile is validated before reading
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(strings.ToLower(line), gitFilePrefix) {
		return "", fmt.Errorf("invalid .git file %q", gitFile)
	}
	target := strings.TrimSpace(line[len(gitFilePrefix):])
	if target == "" {
		return "", fmt.Errorf("empty gitdir in %q", gitFile)
	}
	return target, nil
}

func resolveGitFilePath(baseDir, rawTarget string) string {
	if filepath.IsAbs(rawTarget) {
		return filepath.Clean(rawTarget)
	}
	return filepath.Clean(filepath.Join(baseDir, rawTarget))
}

func isWorktreeMetaPath(rootGitDir, target string) bool {
	rel, err := filepath.Rel(rootGitDir, target)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	// Either "worktrees/<id>" or "modules/.../worktrees/<id>".
	return len(parts) >= 2 && parts[len(parts)-2] == "worktrees"
}

func isWithinDir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func sameCleanPath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

func sameRealPath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil {
		return filepath.Clean(ra) == filepath.Clean(rb)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func relDisplay(base, target string) string {
	if rel, err := filepath.Rel(base, target); err == nil {
		return filepath.ToSlash(rel)
	}
	return target
}

func writeFileAtomic(path, content string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".agent-repos-wt-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
