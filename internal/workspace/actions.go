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
	return r.Branch != "" && r.Branch != branchDetached && r.Upstream == "origin/"+r.Branch && r.Behind == 0 && (r.Target == "" || r.Branch == r.Target)
}

func validateDeliveryRepoPreconditions(r Repository) error {
	if r.IsScanDeferred() || r.HasInspectProblem() {
		return fmt.Errorf("%s: incomplete scan (%s); refusing delivery", r.Path, r.Blocker())
	}
	if r.Operation != "" {
		return fmt.Errorf("%s: finish %s first", r.Path, r.Operation)
	}
	if r.Conflicts > 0 {
		return fmt.Errorf("%s: unresolved conflicts", r.Path)
	}
	return nil
}

func (d Delivery) validateDeliveryTarget(r Repository, links []Repository) error {
	if r.Branch == "" || r.Branch == branchDetached || (r.Target != "" && r.Target != r.Branch) || r.Behind > 0 {
		return fmt.Errorf("%s: review branch and upstream before delivery", r.Path)
	}
	if d.Push && !r.CanPush() {
		return fmt.Errorf("%s: expected same-name origin upstream", r.Path)
	}
	for _, child := range links {
		if slices.Contains(r.StagedFiles, child.rel) {
			return fmt.Errorf("%s: refusing to replace staged snapshot", child.Path)
		}
	}
	return nil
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
		if d.PushOnly && (r.Missing || r.Ahead <= 0) {
			continue
		}
		if err := validateDeliveryRepoPreconditions(r); err != nil {
			return nil, err
		}
		links := pending[r.Path]
		commit := !d.PushOnly && (r.Staged || len(links) > 0)
		if d.Snapshot && r.Kind == kindSubmodule && (r.PointerChanged || commit) {
			pending[r.parent] = append(pending[r.parent], r)
		}
		if !commit && (!d.Push || r.Ahead <= 0) {
			continue
		}
		if err := d.validateDeliveryTarget(r, links); err != nil {
			return nil, err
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

// RecheckForPush verifies that HEAD, branch, upstream, and conflict/operation state have not
// drifted before pushing commits, without failing on unrelated staged index edits.
func (r Repository) RecheckForPush() error {
	current := Repository{Path: r.Path, Dir: r.Dir, URL: r.URL}
	if err := current.Inspect(); err != nil {
		return err
	}
	if current.Head != r.Head || current.Branch != r.Branch || current.Upstream != r.Upstream || current.Conflicts != 0 || current.Behind > 0 {
		return fmt.Errorf("%s: branch or head changed; review status", r.Path)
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
		return PhasePush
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
		return PhaseCommit
	}
}

// Execute runs the delivery plan on repos.
func (d Delivery) Execute(repos []Repository) error {
	_, err := d.ExecuteWithReport(repos)
	return err
}

func appendNotRunCommits(report *ExecutionReport, changes []Change, from int) {
	for _, rem := range changes[from:] {
		if !rem.Commit {
			continue
		}
		op := PhaseCommit
		if len(rem.Links) > 0 {
			op = "snapshot+commit"
		}
		report.Results = append(report.Results, RepoResult{
			Path: rem.Repo.Path, Operation: op, Status: "not_run", BeforeHead: rem.Repo.Head,
		})
	}
}

func (d Delivery) appendNotRunPushes(report *ExecutionReport, changes []Change, from int) {
	if !d.Push {
		return
	}
	for _, rem := range changes[from:] {
		report.Results = append(report.Results, RepoResult{
			Path: rem.Repo.Path, Operation: PhasePush, Status: "not_run", BeforeHead: rem.Repo.Head,
		})
	}
}

func (d Delivery) recheckChanges(report *ExecutionReport, changes []Change) error {
	for i, c := range changes {
		err := c.Repo.Recheck()
		if err == nil {
			continue
		}
		op := PhaseCommit
		if !c.Commit {
			op = PhasePush
		}
		report.Results = append(report.Results, RepoResult{
			Path: c.Repo.Path, Operation: op, Status: "failed", BeforeHead: c.Repo.Head, Error: err.Error(),
		})
		appendNotRunCommits(report, changes, i+1)
		d.appendNotRunPushes(report, changes, 0)
		report.Error = err.Error()
		return err
	}
	return nil
}

func (d Delivery) runSyncFirstPhase(report *ExecutionReport, repos []Repository, changes []Change) error {
	if !d.SyncFirst {
		return nil
	}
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
		appendNotRunCommits(report, changes, 0)
		d.appendNotRunPushes(report, changes, 0)
		report.Error = err.Error()
		return err
	}
	return nil
}

func stageSnapshotLinks(r *Repository, links []Repository, heads map[string]string) error {
	for _, child := range links {
		head := child.Head
		if newHead, ok := heads[child.Path]; ok {
			head = newHead
		}
		tip, err := gitx.Git(child.Dir, "rev-parse", "HEAD")
		if err != nil || tip != head {
			return fmt.Errorf("%s: child changed before snapshot", child.Path)
		}
		if _, err := gitx.Git(r.Dir, "update-index", "--cacheinfo", "160000", head, child.rel); err != nil {
			return err
		}
	}
	return nil
}

func (d Delivery) resolveCommitMessage(r *Repository, links []Repository) (string, error) {
	if d.Agent == nil {
		return d.Message, nil
	}
	if len(links) > 0 {
		current := Repository{Dir: r.Dir, Path: r.Path, URL: r.URL}
		if err := current.Inspect(); err != nil {
			return "", err
		}
		if current.Head != r.Head || current.Branch != r.Branch || current.Conflicts > 0 || len(current.StagedFiles) != len(r.StagedFiles)+len(links) {
			return "", fmt.Errorf("%s: review snapshot changes", r.Path)
		}
		r.index, r.StagedFiles = current.index, current.StagedFiles
	}
	message, err := GenerateTitle(*d.Agent, *r, d.Note)
	if err != nil {
		return "", fmt.Errorf("%s: %w", r.Path, err)
	}
	return message, nil
}

func (d Delivery) commitSingleChange(r *Repository, links []Repository, heads map[string]string) (string, error) {
	if err := r.Recheck(); err != nil {
		return "", err
	}
	if err := stageSnapshotLinks(r, links, heads); err != nil {
		return "", err
	}
	message, err := d.resolveCommitMessage(r, links)
	if err != nil {
		return "", err
	}
	if _, err := gitx.Git(r.Dir, "commit", "-m", message); err != nil {
		return "", err
	}
	return gitx.Git(r.Dir, "rev-parse", "HEAD")
}

func (d Delivery) runCommitPhase(report *ExecutionReport, changes []Change) error {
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
		op := PhaseCommit
		if len(c.Links) > 0 {
			op = "snapshot+commit"
		}
		started := time.Now()
		EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseCommit, Total: commitTotal, RepoPath: r.Path, Operation: op})
		beforeHead := r.Head
		newHead, stepErr := d.commitSingleChange(r, c.Links, heads)
		if stepErr != nil {
			EmitBatchEvent(d.Observer, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseCommit, Total: commitTotal,
				RepoPath: r.Path, Operation: op, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: op, Status: "failed", BeforeHead: beforeHead, Error: stepErr.Error(),
			})
			appendNotRunCommits(report, changes, i+1)
			d.appendNotRunPushes(report, changes, 0)
			report.Error = stepErr.Error()
			return stepErr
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
	return nil
}

func (d Delivery) runPushPhase(report *ExecutionReport, changes []Change) error {
	if !d.Push {
		return nil
	}
	if len(changes) > 0 {
		EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventPhase, Phase: PhasePush, Total: len(changes)})
	}
	for i, c := range changes {
		r := c.Repo
		started := time.Now()
		EmitBatchEvent(d.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhasePush, Total: len(changes), RepoPath: r.Path, Operation: opPush})
		stepErr := r.RecheckForPush()
		if stepErr == nil {
			pushCtx, cancel := withNetworkTimeout(context.Background())
			_, stepErr = gitx.GitContext(pushCtx, r.Dir, "push", "--no-follow-tags", "--recurse-submodules=check", "origin", r.Head+":refs/heads/"+r.Branch)
			cancel()
		}
		if stepErr != nil {
			EmitBatchEvent(d.Observer, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhasePush, Total: len(changes),
				RepoPath: r.Path, Operation: opPush, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: PhasePush, Status: "failed", BeforeHead: r.Head, Error: stepErr.Error(),
			})
			d.appendNotRunPushes(report, changes, i+1)
			report.Error = stepErr.Error()
			return stepErr
		}
		EmitBatchEvent(d.Observer, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhasePush, Total: len(changes),
			RepoPath: r.Path, Operation: opPush, Status: resultStatusSucceeded,
			Duration: time.Since(started), Highlight: true,
		})
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: PhasePush, Status: "succeeded", BeforeHead: r.Head, AfterHead: r.Head,
		})
	}
	return nil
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
	if err := d.recheckChanges(&report, changes); err != nil {
		return report, err
	}
	if err := d.runSyncFirstPhase(&report, repos, changes); err != nil {
		return report, err
	}
	if err := d.runCommitPhase(&report, changes); err != nil {
		return report, err
	}
	if err := d.runPushPhase(&report, changes); err != nil {
		return report, err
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
