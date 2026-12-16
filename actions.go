package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type delivery struct {
	agent                               *agentConfig
	note                                string
	message                             string
	push, snapshot, syncFirst, pushOnly bool
	netConcurrency                      int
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
		if r.Operation != "" {
			return nil, fmt.Errorf("%s: finish %s first", r.Path, r.Operation)
		}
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
	if current.Operation != "" {
		return fmt.Errorf("%s: finish %s first", r.Path, current.Operation)
	}
	return nil
}

func (d delivery) actionName() string {
	switch {
	case d.pushOnly && d.syncFirst:
		return "push --sync-first"
	case d.pushOnly:
		return "push"
	case d.snapshot && d.push:
		return "commit --snapshot --push"
	case d.snapshot:
		return "commit --snapshot"
	case d.syncFirst && d.push:
		return "commit --sync-first --push"
	case d.syncFirst:
		return "commit --sync-first"
	case d.push:
		return "commit --push"
	default:
		return "commit"
	}
}

func (d delivery) execute(repos []repository) error {
	_, err := d.executeWithReport(repos)
	return err
}

func (d delivery) executeWithReport(repos []repository) (executionReport, error) {
	report := executionReport{Action: d.actionName(), Results: []repoResult{}}
	if !d.pushOnly && d.agent == nil && strings.TrimSpace(d.message) == "" {
		err := errors.New("supply a commit message with -m")
		report.Error = err.Error()
		return report, err
	}
	changes, err := d.plan(repos)
	if err != nil {
		report.Error = err.Error()
		return report, err
	}
	planned := map[string]bool{}
	for _, c := range changes {
		planned[c.repo.Path] = true
	}
	appendNotRunCommits := func(from int) {
		for _, rem := range changes[from:] {
			if rem.commit {
				op := "commit"
				if len(rem.links) > 0 {
					op = "snapshot+commit"
				}
				report.Results = append(report.Results, repoResult{
					Path: rem.repo.Path, Operation: op, Status: "not_run", BeforeHead: rem.repo.Head,
				})
			}
		}
	}
	appendNotRunPushes := func(from int) {
		if !d.push {
			return
		}
		for _, rem := range changes[from:] {
			report.Results = append(report.Results, repoResult{
				Path: rem.repo.Path, Operation: "push", Status: "not_run", BeforeHead: rem.repo.Head,
			})
		}
	}

	for i, c := range changes {
		if err := c.repo.recheck(); err != nil {
			op := "commit"
			if !c.commit {
				op = "push"
			}
			report.Results = append(report.Results, repoResult{
				Path: c.repo.Path, Operation: op, Status: "failed", BeforeHead: c.repo.Head, Error: err.Error(),
			})
			appendNotRunCommits(i + 1)
			appendNotRunPushes(0)
			report.Error = err.Error()
			return report, err
		}
	}
	if d.syncFirst {
		netLimit := d.netConcurrency
		if netLimit <= 0 {
			netLimit = defaultNetworkConcurrency()
		}
		syncRep, err := syncBehindWithOptions(context.Background(), repos, netLimit)
		for _, res := range syncRep.Results {
			if res.Status != "skipped" {
				report.Results = append(report.Results, res)
			}
		}
		if err != nil {
			appendNotRunCommits(0)
			appendNotRunPushes(0)
			report.Error = err.Error()
			return report, err
		}
	}
	heads := map[string]string{}
	for i := range changes {
		c := &changes[i]
		r := &c.repo
		if !c.commit {
			continue
		}
		op := "commit"
		if len(c.links) > 0 {
			op = "snapshot+commit"
		}
		beforeHead := r.Head
		var stepErr error
		if err := r.recheck(); err != nil {
			stepErr = err
		}
		if stepErr == nil {
			for _, child := range c.links {
				head := child.Head
				if newHead, ok := heads[child.Path]; ok {
					head = newHead
				}
				tip, err := git(child.dir, "rev-parse", "HEAD")
				if err != nil || tip != head {
					stepErr = fmt.Errorf("%s: child changed before snapshot", child.Path)
					break
				}
				if _, err := git(r.dir, "update-index", "--cacheinfo", "160000", head, child.rel); err != nil {
					stepErr = err
					break
				}
			}
		}
		message := d.message
		if stepErr == nil && d.agent != nil {
			if len(c.links) > 0 {
				current := repository{dir: r.dir, Path: r.Path, url: r.url}
				if err := current.inspect(); err != nil {
					stepErr = err
				} else if current.Head != r.Head || current.Branch != r.Branch || current.Conflicts > 0 || len(current.StagedFiles) != len(r.StagedFiles)+len(c.links) {
					stepErr = fmt.Errorf("%s: review snapshot changes", r.Path)
				} else {
					r.index, r.StagedFiles = current.index, current.StagedFiles
				}
			}
			if stepErr == nil {
				message, stepErr = d.agent.title(*r, d.note)
				if stepErr != nil {
					stepErr = fmt.Errorf("%s: %w", r.Path, stepErr)
				}
			}
		}
		var newHead string
		if stepErr == nil {
			if _, err := git(r.dir, "commit", "-m", message); err != nil {
				stepErr = err
			} else if head, err := git(r.dir, "rev-parse", "HEAD"); err != nil {
				stepErr = err
			} else {
				newHead = head
			}
		}
		if stepErr != nil {
			report.Results = append(report.Results, repoResult{
				Path: r.Path, Operation: op, Status: "failed", BeforeHead: beforeHead, Error: stepErr.Error(),
			})
			appendNotRunCommits(i + 1)
			appendNotRunPushes(0)
			report.Error = stepErr.Error()
			return report, stepErr
		}
		heads[r.Path] = newHead
		r.Head = newHead
		r.index = ""
		report.Results = append(report.Results, repoResult{
			Path: r.Path, Operation: op, Status: "succeeded", BeforeHead: beforeHead, AfterHead: newHead, Commit: newHead,
		})
	}
	if d.push {
		for i, c := range changes {
			r := c.repo
			var stepErr error
			if err := r.recheck(); err != nil {
				stepErr = err
			} else if _, err := git(r.dir, "push", "--no-follow-tags", "--recurse-submodules=check", "origin", r.Head+":refs/heads/"+r.Branch); err != nil {
				stepErr = err
			}
			if stepErr != nil {
				report.Results = append(report.Results, repoResult{
					Path: r.Path, Operation: "push", Status: "failed", BeforeHead: r.Head, Error: stepErr.Error(),
				})
				appendNotRunPushes(i + 1)
				report.Error = stepErr.Error()
				return report, stepErr
			}
			report.Results = append(report.Results, repoResult{
				Path: r.Path, Operation: "push", Status: "succeeded", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	for _, r := range repos {
		if !planned[r.Path] {
			report.Results = append(report.Results, repoResult{
				Path: r.Path, Operation: report.Action, Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	report.Success = true
	return report, nil
}
