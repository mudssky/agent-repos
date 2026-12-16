package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type delivery struct {
	agent                               *agentConfig
	note                                string
	message                             string
	push, snapshot, syncFirst, pushOnly bool
}

type change struct {
	repo   repository
	links  []repository
	commit bool
}

func (r repository) canPush() bool {
	return r.Branch != "" && r.Branch != "(detached)" && r.Upstream == "origin/"+r.Branch && r.Behind == 0 && (r.Target == "" || r.Branch == r.Target)
}

// Walk children first. Only a selected direct parent can record a new gitlink.
func (d delivery) plan(repos []repository) ([]change, error) {
	if d.syncFirst && d.snapshot {
		return nil, errors.New("sync and review the new child revisions before recording snapshots")
	}
	pending := map[string][]repository{}
	var changes []change
	for i := len(repos) - 1; i >= 0; i-- {
		r := repos[i]
		if r.Conflicts > 0 {
			return nil, fmt.Errorf("%s: unresolved conflicts", r.Path)
		}
		links := pending[r.Path]
		commit := !d.pushOnly && (r.Staged || len(links) > 0)
		if d.snapshot && r.Kind == "submodule" && (r.PointerChanged || commit) {
			pending[r.parent] = append(pending[r.parent], r)
		}
		if !commit && !(d.push && r.Ahead > 0) {
			continue
		}
		if r.Branch == "" || r.Branch == "(detached)" || (r.Target != "" && r.Target != r.Branch) || r.Behind > 0 {
			return nil, fmt.Errorf("%s: review branch and upstream before delivery", r.Path)
		}
		if d.push && !r.canPush() {
			return nil, fmt.Errorf("%s: expected same-name origin upstream", r.Path)
		}
		for _, child := range links {
			if slices.Contains(r.StagedFiles, child.rel) {
				return nil, fmt.Errorf("%s: refusing to replace staged snapshot", child.Path)
			}
		}
		changes = append(changes, change{r, links, commit})
	}
	if !d.pushOnly && !slices.ContainsFunc(changes, func(c change) bool { return c.commit }) {
		return nil, errors.New("no staged changes or selected snapshots")
	}
	if len(changes) == 0 {
		return nil, errors.New("no commits ahead of upstream")
	}
	return changes, nil
}

func (r repository) recheck() error {
	current := repository{Path: r.Path, dir: r.dir, url: r.url}
	if err := current.inspect(); err != nil {
		return err
	}
	if current.Head != r.Head || current.Branch != r.Branch || current.Upstream != r.Upstream || current.index != r.index || current.Conflicts != 0 || current.Behind > 0 {
		return fmt.Errorf("%s: branch or index changed; review status", r.Path)
	}
	dir, err := git(r.dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	for _, name := range []string{"MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if exists(filepath.Join(dir, name)) {
			return fmt.Errorf("%s: finish the current Git operation first", r.Path)
		}
	}
	return nil
}

func (d delivery) execute(repos []repository) error {
	if !d.pushOnly && d.agent == nil && strings.TrimSpace(d.message) == "" {
		return errors.New("supply a commit message with -m")
	}
	changes, err := d.plan(repos)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if err := c.repo.recheck(); err != nil {
			return err
		}
	}
	if d.syncFirst {
		var clean []repository
		for _, r := range repos {
			if r.Behind > 0 {
				if r.Kind == "submodule" && r.Target == "" {
					continue
				}
				clean = append(clean, r)
			}
		}
		if err := syncRepos(clean); err != nil {
			return err
		}
	}
	heads := map[string]string{}
	for i := range changes {
		c := &changes[i]
		r := &c.repo
		if !c.commit {
			continue
		}
		if err := r.recheck(); err != nil {
			return err
		}
		for _, child := range c.links {
			head := child.Head
			if newHead, ok := heads[child.Path]; ok {
				head = newHead
			}
			tip, err := git(child.dir, "rev-parse", "HEAD")
			if err != nil || tip != head {
				return fmt.Errorf("%s: child changed before snapshot", child.Path)
			}
			if _, err := git(r.dir, "update-index", "--cacheinfo", "160000", head, child.rel); err != nil {
				return err
			}
		}
		message := d.message
		if d.agent != nil {
			if len(c.links) > 0 {
				current := repository{dir: r.dir, Path: r.Path, url: r.url}
				if err := current.inspect(); err != nil {
					return err
				}
				if current.Head != r.Head || current.Branch != r.Branch || current.Conflicts > 0 || len(current.StagedFiles) != len(r.StagedFiles)+len(c.links) {
					return fmt.Errorf("%s: review snapshot changes", r.Path)
				}
				r.index, r.StagedFiles = current.index, current.StagedFiles
			}
			message, err = d.agent.title(*r, d.note)
			if err != nil {
				return fmt.Errorf("%s: %w", r.Path, err)
			}
		}
		if _, err := git(r.dir, "commit", "-m", message); err != nil {
			return err
		}
		head, err := git(r.dir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		heads[r.Path] = head
		r.Head = head
		r.index = ""
	}
	if d.push {
		for _, c := range changes {
			r := c.repo
			if err := r.recheck(); err != nil {
				return err
			}
			if _, err := git(r.dir, "push", "--no-follow-tags", "--recurse-submodules=check", "origin", r.Head+":refs/heads/"+r.Branch); err != nil {
				return err
			}
		}
	}
	return nil
}
