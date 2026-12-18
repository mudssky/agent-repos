package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
)

// Delivery holds commit, snapshot, sync-first, and push options for cross-repo delivery.
type Delivery struct {
	Agent          *config.AgentConfig
	Note           string
	Message        string
	Push           bool
	Snapshot       bool
	SyncFirst      bool
	PushOnly       bool
	NetConcurrency int
	Observer       BatchObserver
}

// Change describes a single planned repository commit/push step in children-first order.
type Change struct {
	Repo   Repository
	Links  []Repository
	Commit bool
}

// CanPush reports whether r has a matching origin upstream and is ready to push.
func (r Repository) CanPush() bool {
	if r.IsDirLink() {
		return false
	}
	return r.Branch != "" && r.Branch != "(detached)" && r.Upstream == "origin/"+r.Branch && r.Behind == 0 && (r.Target == "" || r.Branch == r.Target)
}

// Plan builds the children-first commit/push change list without mutating any repository.
// Only a selected direct parent can record a new gitlink.
func (d Delivery) Plan(repos []Repository) ([]Change, error) {
	if d.SyncFirst && d.Snapshot {
		return nil, errors.New("sync and review the new child revisions before recording snapshots")
	}
	pending := map[string][]Repository{}
	var changes []Change
	for _, r := range slices.Backward(repos) {
		if r.IsDirLink() {
			continue
		}
		if r.IsScanDeferred() || r.HasInspectProblem() {
			return nil, fmt.Errorf("%s: incomplete scan (%s); refusing delivery", r.Path, r.Blocker())
		}
		if r.Operation != "" {
			return nil, fmt.Errorf("%s: finish %s first", r.Path, r.Operation)
		}
		if r.Conflicts > 0 {
			return nil, fmt.Errorf("%s: unresolved conflicts", r.Path)
		}
		links := pending[r.Path]
		commit := !d.PushOnly && (r.Staged || len(links) > 0)
		if d.Snapshot && r.Kind == "submodule" && (r.PointerChanged || commit) {
			pending[r.parent] = append(pending[r.parent], r)
		}
		if !commit && (!d.Push || r.Ahead <= 0) {
			continue
		}
		if r.Branch == "" || r.Branch == "(detached)" || (r.Target != "" && r.Target != r.Branch) || r.Behind > 0 {
			return nil, fmt.Errorf("%s: review branch and upstream before delivery", r.Path)
		}
		if d.Push && !r.CanPush() {
			return nil, fmt.Errorf("%s: expected same-name origin upstream", r.Path)
		}
		for _, child := range links {
			if slices.Contains(r.StagedFiles, child.rel) {
				return nil, fmt.Errorf("%s: refusing to replace staged snapshot", child.Path)
			}
		}
		changes = append(changes, Change{Repo: r, Links: links, Commit: commit})
	}
	if !d.PushOnly && !slices.ContainsFunc(changes, func(c Change) bool { return c.Commit }) {
		return nil, errors.New("no staged changes or selected snapshots")
	}
	if len(changes) == 0 {
		return nil, errors.New("no commits ahead of upstream")
	}
	return changes, nil
}

// Recheck verifies that HEAD, branch, upstream, staged index, and conflict state have not drifted.
func (r Repository) Recheck() error {
	current := Repository{Path: r.Path, Dir: r.Dir, URL: r.URL}
	if err := current.Inspect(); err != nil {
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

// GenerateTitle invokes a configured external agent CLI to generate a single-line commit title.
func GenerateTitle(a config.AgentConfig, r Repository, note string) (string, error) {
	if slices.ContainsFunc(r.StagedFiles, config.Sensitive.MatchString) {
		return "", errors.New("sensitive staged path; review and commit manually")
	}
	diff, err := gitx.Git(r.Dir, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=none", "--no-renames")
	if err != nil {
		return "", err
	}
	if diff == "" || len(diff) > config.MaxInput || !utf8.ValidString(diff) {
		return "", errors.New("empty, oversized or non-UTF-8 diff; commit manually")
	}
	if err := r.Recheck(); err != nil {
		return "", err
	}
	title, err := a.Ask(r.Dir, config.TitlePrompt, note, diff)
	if err != nil {
		return "", err
	}
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 200 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return "", errors.New("expected one commit title of at most 200 characters")
	}
	return title, r.Recheck()
}

func (d Delivery) actionName() string {
	switch {
	case d.PushOnly && d.SyncFirst:
		return "push --sync-first"
	case d.PushOnly:
		return "push"
	case d.Snapshot && d.Push:
		return "commit --snapshot --push"
	case d.Snapshot:
		return "commit --snapshot"
	case d.SyncFirst && d.Push:
		return "commit --sync-first --push"
	case d.SyncFirst:
		return "commit --sync-first"
	case d.Push:
		return "commit --push"
	default:
		return "commit"
	}
}

// Execute runs the delivery plan on repos.
func (d Delivery) Execute(repos []Repository) error {
	_, err := d.ExecuteWithReport(repos)
	return err
}

// ExecuteWithReport runs the delivery plan serially children-first and returns a structured report.
func (d Delivery) ExecuteWithReport(repos []Repository) (ExecutionReport, error) {
	report := ExecutionReport{Action: d.actionName(), Results: []RepoResult{}}
	if !d.PushOnly && d.Agent == nil && strings.TrimSpace(d.Message) == "" {
		err := errors.New("supply a commit message with -m")
		report.Error = err.Error()
		return report, err
	}
	changes, err := d.Plan(repos)
	if err != nil {
		report.Error = err.Error()
		return report, err
	}
	planned := map[string]bool{}
	for _, c := range changes {
		planned[c.Repo.Path] = true
	}
	appendNotRunCommits := func(from int) {
		for _, rem := range changes[from:] {
			if rem.Commit {
				op := "commit"
				if len(rem.Links) > 0 {
					op = "snapshot+commit"
				}
				report.Results = append(report.Results, RepoResult{
					Path: rem.Repo.Path, Operation: op, Status: "not_run", BeforeHead: rem.Repo.Head,
				})
			}
		}
	}
	appendNotRunPushes := func(from int) {
		if !d.Push {
			return
		}
		for _, rem := range changes[from:] {
			report.Results = append(report.Results, RepoResult{
				Path: rem.Repo.Path, Operation: "push", Status: "not_run", BeforeHead: rem.Repo.Head,
			})
		}
	}

	for i, c := range changes {
		if err := c.Repo.Recheck(); err != nil {
			op := "commit"
			if !c.Commit {
				op = "push"
			}
			report.Results = append(report.Results, RepoResult{
				Path: c.Repo.Path, Operation: op, Status: "failed", BeforeHead: c.Repo.Head, Error: err.Error(),
			})
			appendNotRunCommits(i + 1)
			appendNotRunPushes(0)
			report.Error = err.Error()
			return report, err
		}
	}
	if d.SyncFirst {
		netLimit := d.NetConcurrency
		if netLimit <= 0 {
			netLimit = gitx.DefaultNetworkConcurrency()
		}
		syncRep, err := SyncBehindWithObserver(context.Background(), repos, netLimit, d.Observer)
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
	commitTotal := 0
	for _, c := range changes {
		if c.Commit {
			commitTotal++
		}
	}
	if commitTotal > 0 {
		EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventPhase, Phase: PhaseCommit, Total: commitTotal})
	}
	heads := map[string]string{}
	for i := range changes {
		c := &changes[i]
		r := &c.Repo
		if !c.Commit {
			continue
		}
		op := "commit"
		if len(c.Links) > 0 {
			op = "snapshot+commit"
		}
		started := time.Now()
		EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseCommit, Total: commitTotal, RepoPath: r.Path, Operation: op})
		beforeHead := r.Head
		var stepErr error
		if err := r.Recheck(); err != nil {
			stepErr = err
		}
		if stepErr == nil {
			for _, child := range c.Links {
				head := child.Head
				if newHead, ok := heads[child.Path]; ok {
					head = newHead
				}
				tip, err := gitx.Git(child.Dir, "rev-parse", "HEAD")
				if err != nil || tip != head {
					stepErr = fmt.Errorf("%s: child changed before snapshot", child.Path)
					break
				}
				if _, err := gitx.Git(r.Dir, "update-index", "--cacheinfo", "160000", head, child.rel); err != nil {
					stepErr = err
					break
				}
			}
		}
		message := d.Message
		if stepErr == nil && d.Agent != nil {
			if len(c.Links) > 0 {
				current := Repository{Dir: r.Dir, Path: r.Path, URL: r.URL}
				if err := current.Inspect(); err != nil {
					stepErr = err
				} else if current.Head != r.Head || current.Branch != r.Branch || current.Conflicts > 0 || len(current.StagedFiles) != len(r.StagedFiles)+len(c.Links) {
					stepErr = fmt.Errorf("%s: review snapshot changes", r.Path)
				} else {
					r.index, r.StagedFiles = current.index, current.StagedFiles
				}
			}
			if stepErr == nil {
				message, stepErr = GenerateTitle(*d.Agent, *r, d.Note)
				if stepErr != nil {
					stepErr = fmt.Errorf("%s: %w", r.Path, stepErr)
				}
			}
		}
		var newHead string
		if stepErr == nil {
			if _, err := gitx.Git(r.Dir, "commit", "-m", message); err != nil {
				stepErr = err
			} else if head, err := gitx.Git(r.Dir, "rev-parse", "HEAD"); err != nil {
				stepErr = err
			} else {
				newHead = head
			}
		}
		if stepErr != nil {
			EmitBatchEvent(d.Observer, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseCommit, Total: commitTotal,
				RepoPath: r.Path, Operation: op, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: op, Status: "failed", BeforeHead: beforeHead, Error: stepErr.Error(),
			})
			appendNotRunCommits(i + 1)
			appendNotRunPushes(0)
			report.Error = stepErr.Error()
			return report, stepErr
		}
		EmitBatchEvent(d.Observer, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhaseCommit, Total: commitTotal,
			RepoPath: r.Path, Operation: op, Status: resultStatusSucceeded, Detail: ShortSHA(newHead),
			Duration: time.Since(started), Highlight: true,
		})
		heads[r.Path] = newHead
		r.Head = newHead
		r.index = ""
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: op, Status: "succeeded", BeforeHead: beforeHead, AfterHead: newHead, Commit: newHead,
		})
	}
	if d.Push {
		if len(changes) > 0 {
			EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventPhase, Phase: PhasePush, Total: len(changes)})
		}
		for i, c := range changes {
			r := c.Repo
			started := time.Now()
			EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhasePush, Total: len(changes), RepoPath: r.Path, Operation: opPush})
			var stepErr error
			if err := r.Recheck(); err != nil {
				stepErr = err
			} else {
				pushCtx, cancel := withNetworkTimeout(context.Background())
				_, pushErr := gitx.GitContext(pushCtx, r.Dir, "push", "--no-follow-tags", "--recurse-submodules=check", "origin", r.Head+":refs/heads/"+r.Branch)
				cancel()
				if pushErr != nil {
					stepErr = pushErr
				}
			}
			if stepErr != nil {
				EmitBatchEvent(d.Observer, BatchEvent{
					Kind: BatchEventItemDone, Phase: PhasePush, Total: len(changes),
					RepoPath: r.Path, Operation: opPush, Status: resultStatusFailed, Detail: stepErr.Error(),
					Duration: time.Since(started), Highlight: true,
				})
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: "push", Status: "failed", BeforeHead: r.Head, Error: stepErr.Error(),
				})
				appendNotRunPushes(i + 1)
				report.Error = stepErr.Error()
				return report, stepErr
			}
			EmitBatchEvent(d.Observer, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhasePush, Total: len(changes),
				RepoPath: r.Path, Operation: opPush, Status: resultStatusSucceeded,
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: "push", Status: "succeeded", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	for _, r := range repos {
		if !planned[r.Path] {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: report.Action, Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	report.Success = true
	return report, nil
}
