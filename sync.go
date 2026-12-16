package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"
)

func (r repository) detachedModule() bool {
	return r.Kind == "submodule" && r.Branch == "(detached)" && r.Target != ""
}

func (r repository) blocker() string {
	switch {
	case r.Missing:
		return "missing checkout; run init"
	case r.Conflicts > 0:
		return "unresolved conflicts"
	case r.Operation != "":
		return "finish " + r.Operation + " first"
	case r.Staged || r.Changes > 0:
		return "local changes"
	case r.Target == ".":
		return "cannot inherit a detached parent branch"
	case r.detachedModule() || (r.Kind == "submodule" && r.Target == ""):
		return ""
	case r.Branch == "" || r.Branch == "(detached)":
		return "detached HEAD; switch to a tracking branch"
	case r.Target != "" && r.Target != r.Branch:
		return "expected branch " + r.Target
	case r.Upstream != "origin/"+r.Branch:
		return "expected origin tracking branch"
	case r.Ahead > 0 && r.Behind > 0:
		return "diverged history"
	}
	return ""
}

// Inspect both the detached checkout and the intended branch. An unpublished
// commit on either one must not be lost when resuming branch-based development.
func (r repository) plan() (string, error) {
	branch := r.Branch
	if r.detachedModule() {
		branch = r.Target
	}
	upstream := "refs/remotes/origin/" + branch
	ref := "refs/heads/" + branch + ":" + upstream
	if _, err := git(r.dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
		return "", err
	}
	target, err := git(r.dir, "rev-parse", "--verify", upstream+"^{commit}")
	if err != nil {
		return "", err
	}
	if r.detachedModule() {
		if _, err := git(r.dir, "merge-base", "--is-ancestor", r.Head, target); err != nil {
			return "", errors.New("detached HEAD has unpublished or unrelated commits")
		}
		local := "refs/heads/" + branch
		current, err := git(r.dir, "for-each-ref", "--format=%(refname)", "--count=1", local)
		if err != nil {
			return "", err
		}
		if current == local {
			if _, err := git(r.dir, "merge-base", "--is-ancestor", local, target); err != nil {
				return "", errors.New("configured branch has unpublished commits")
			}
			tracking, err := git(r.dir, "for-each-ref", "--format=%(upstream)", "--count=1", local)
			if err != nil || tracking != upstream {
				return "", errors.New("configured branch must track origin/" + branch)
			}
		}
		return target, nil
	}
	base, err := git(r.dir, "merge-base", r.Head, target)
	switch {
	case err != nil:
		return "", errors.New("unrelated history")
	case base == target:
		return "", nil // Already current or ahead.
	case base != r.Head:
		return "", errors.New("diverged history")
	}
	return target, nil
}

// Preflight all selected repositories before moving any branch. Merge the
// exact object inspected, never a ref updated by a background fetch.
func syncRepos(repos []repository) error {
	var problems []error
	targets := map[string]string{}
	for _, r := range repos {
		if why := r.blocker(); why != "" {
			problems = append(problems, fmt.Errorf("%s: %s", r.Path, why))
			continue
		}
		// Without a configured branch, a submodule follows the parent's pin.
		if r.Kind == "submodule" && r.Target == "" {
			continue
		}
		target, err := r.plan()
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", r.Path, err))
			continue
		}
		if target != "" {
			targets[r.Path] = target
		}
	}
	if err := errors.Join(problems...); err != nil {
		return err
	}
	// Children first, so a parent update cannot redirect a later child operation.
	for i := len(repos) - 1; i >= 0; i-- {
		r := repos[i]
		target, ok := targets[r.Path]
		if !ok {
			continue
		}
		now := repository{dir: r.dir, Path: r.Path, Kind: r.Kind, url: r.url, Target: r.Target}
		if err := now.inspect(); err != nil {
			return err
		}
		if now.Head != r.Head || now.Branch != r.Branch || now.blocker() != "" {
			return fmt.Errorf("%s changed during sync; inspect status", r.Path)
		}
		if r.detachedModule() {
			ref := "refs/remotes/origin/" + r.Target
			tip, err := git(r.dir, "rev-parse", ref)
			if err != nil || tip != target {
				return fmt.Errorf("%s: origin moved; retry sync", r.Path)
			}
			args := []string{"checkout", "--no-recurse-submodules", "--no-overwrite-ignore", "--no-guess"}
			_, err = git(r.dir, "show-ref", "--verify", "--quiet", "refs/heads/"+r.Target)
			switch {
			case noMatch(err):
				args = append(args, "--track", "-b", r.Target, ref)
			case err != nil:
				return err
			default:
				args = append(args, r.Target, "--")
			}
			if _, err := git(r.dir, args...); err != nil {
				return err
			}
			if branch, err := git(r.dir, "branch", "--show-current"); err != nil || branch != r.Target {
				return fmt.Errorf("%s: expected branch %s after checkout", r.Path, r.Target)
			}
		}
		if _, err := git(r.dir, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", target); err != nil {
			return err
		}
	}
	return nil
}

// Restore direct gitlinks first, then inspect the newly checked-out child's
// own configuration. Never traverse a skipped module or a manifest-only clone.
func restorePins(dir string, depth int) error {
	if depth > 16 {
		return errors.New("submodule recursion limit reached")
	}
	if err := checkout(dir); err != nil {
		return err
	}
	children, err := (manifest{}).children(dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if c.skip {
			continue
		}
		pin, err := indexPin(dir, c)
		if err != nil {
			return err
		}
		childDir := filepath.Join(dir, c.path)
		if !exists(filepath.Join(childDir, ".git")) {
			if err := initialize(dir, c); err != nil {
				return err
			}
		} else {
			r := repository{dir: childDir, Path: c.path}
			if err := r.inspect(); err != nil {
				return err
			}
			if r.Head != pin {
				if r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "" {
					return fmt.Errorf("%s: refusing to replace local changes", childDir)
				}
				if r.Branch == "(detached)" {
					refs, err := git(childDir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/heads", "refs/remotes", "refs/tags")
					if err != nil || refs == "" {
						return fmt.Errorf("%s: preserve detached HEAD on a branch before restoring", childDir)
					}
				}
				if _, err := git(dir, "submodule", "update", "--checkout", "--", c.path); err != nil {
					return err
				}
			}
		}
		if err := restorePins(childDir, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func canRefresh(r repository) bool {
	return !r.Missing && r.Conflicts == 0 && r.Operation == "" && r.Upstream == "origin/"+r.Branch
}

// Fetch independent tracking refs without moving worktrees or blocking on a password prompt.
func refresh(repos []repository) error {
	return refreshContext(context.Background(), repos)
}

func refreshContext(parent context.Context, repos []repository) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	failures := make([]error, len(repos))
	for i, r := range repos {
		if !canRefresh(r) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			ref := "refs/heads/" + r.Branch + ":refs/remotes/origin/" + r.Branch
			if _, err := gitContext(ctx, r.dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
				failures[i] = fmt.Errorf("%s: %w", r.Path, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(failures...)
}

func syncBehind(repos []repository) error {
	var behind []repository
	for _, r := range repos {
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			behind = append(behind, r)
		}
	}
	return syncRepos(behind)
}
