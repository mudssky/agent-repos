package workspace

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
)

// Choice represents a recommended or available menu/plan action.
type Choice struct {
	Action string
	Label  string
}

// PlanScope records the selectors and filters used to compute a plan or dry-run.
type PlanScope struct {
	Selectors      []string `json:"selectors,omitempty"`
	Exact          bool     `json:"exact,omitempty"`
	Since          string   `json:"since,omitempty"`
	Dirty          bool     `json:"dirty,omitempty"`
	Clean          bool     `json:"clean,omitempty"`
	Staged         bool     `json:"staged,omitempty"`
	Behind         bool     `json:"behind,omitempty"`
	Ahead          bool     `json:"ahead,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Remote         string   `json:"remote,omitempty"`
	Tag            string   `json:"tag,omitempty"`
	WholeWorkspace bool     `json:"wholeWorkspace"`
}

// PlanSideEffects summarizes what an action will read or modify.
type PlanSideEffects struct {
	Network          bool `json:"network"`
	WritesWorktree   bool `json:"writesWorktree"`
	WritesRefs       bool `json:"writesRefs"`
	InvokesCommand   bool `json:"invokesCommand"`
	UpdatesSnapshots bool `json:"updatesSnapshots"`
	Pushes           bool `json:"pushes"`
}

// PlanTarget represents one repository targeted by an action plan.
type PlanTarget struct {
	Path        string   `json:"path"`
	Operation   string   `json:"operation"`
	Order       int      `json:"order"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Effects     []string `json:"effects,omitempty"`
}

// PlanIssue records a blocked or skipped repository in an action plan.
type PlanIssue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// PointerDiffs reports existing and predicted submodule pointer differences.
type PointerDiffs struct {
	Existing  []string `json:"existing,omitempty"`
	Predicted []string `json:"predicted,omitempty"`
}

// ActionPlan is the detailed deterministic plan for one candidate action.
type ActionPlan struct {
	Action             string          `json:"action"`
	Available          bool            `json:"available"`
	Recommended        bool            `json:"recommended,omitempty"`
	Order              string          `json:"order,omitempty"`
	OrderReason        string          `json:"orderReason,omitempty"`
	CLI                []string        `json:"cli,omitempty"`
	CLISupported       bool            `json:"cliSupported"`
	CLIGap             string          `json:"cliGap,omitempty"`
	SideEffects        PlanSideEffects `json:"sideEffects"`
	Targets            []PlanTarget    `json:"targets,omitempty"`
	Blocked            []PlanIssue     `json:"blocked,omitempty"`
	Skipped            []PlanIssue     `json:"skipped,omitempty"`
	PointerDifferences *PointerDiffs   `json:"pointerDifferences,omitempty"`
	Notes              []string        `json:"notes,omitempty"`
}

// DryRunDocument is the JSON output for `sync|commit|push --dry-run --json`.
type DryRunDocument struct {
	DryRun           bool              `json:"dryRun"`
	Source           string            `json:"source"`
	SourceNote       string            `json:"sourceNote"`
	Scope            PlanScope         `json:"scope"`
	StateFingerprint string            `json:"stateFingerprint"`
	RepoFingerprints map[string]string `json:"repoFingerprints"`
	Plan             ActionPlan        `json:"plan"`
	Repositories     []Repository      `json:"repositories"`
	Skipped          []string          `json:"skipped"`
}

// PlanDocument is the JSON output for `agent-repos plan --json`.
type PlanDocument struct {
	Source             string            `json:"source"`
	SourceNote         string            `json:"sourceNote"`
	Scope              PlanScope         `json:"scope"`
	StateFingerprint   string            `json:"stateFingerprint"`
	RepoFingerprints   map[string]string `json:"repoFingerprints"`
	Recommended        string            `json:"recommended"`
	Actions            []string          `json:"actions"`
	Plans              []ActionPlan      `json:"plans"`
	PointerDifferences *PointerDiffs     `json:"pointerDifferences,omitempty"`
	Repositories       []Repository      `json:"repositories"`
	SyncBlockers       map[string]string `json:"syncBlockers"`
	Skipped            []string          `json:"skipped"`
}

const (
	// LocalSourceNote reminds callers that local plans use local tracking refs without fetching.
	LocalSourceNote    = "based on local tracking refs; remote fast-forward availability is not guaranteed without fetch"
	childrenFirstNote  = "children run before parents so parent updates or commits cannot redirect or outpace child operations"
	noImplicitStageMsg = "submodule pointer differences are reported separately and never staged automatically"
	dirLinkSkipReason  = "directory link (non-Git)"
)

const (
	cliBinaryName        = "agent-repos"
	actionPromptName     = "prompt"
	commitMsgPlaceholder = "<message>"
)

type workspaceOptionFlags struct {
	conflict      bool
	missing       bool
	hasCheckedOut bool
	dirty         bool
	blocked       bool
	tracked       bool
	lag           bool
	lagBlocked    bool
	pins          bool
}

func summarizeWorkspaceFlags(repos []Repository) workspaceOptionFlags {
	var f workspaceOptionFlags
	for _, r := range repos {
		if r.IsLazyUncloned() || r.IsDirLink() {
			continue
		}
		if r.Missing && r.Kind != kindLinked {
			f.missing = true
			continue
		}
		f.hasCheckedOut = true
		if r.Behind > 0 && (r.Kind != kindSubmodule || r.Target != "") {
			f.lag = true
			f.lagBlocked = f.lagBlocked || r.Blocker() != ""
		}
		f.pins = f.pins || r.PointerChanged
		f.conflict = f.conflict || r.Conflicts > 0
		f.dirty = f.dirty || r.Staged || r.Changes > 0
		f.blocked = f.blocked || r.Blocker() != ""
		f.tracked = f.tracked || r.Kind != kindSubmodule || r.Target != ""
	}
	return f
}

func buildDefaultChoices(l i18n.Language, repos []Repository, f workspaceOptionFlags) []Choice {
	var list []Choice
	if _, err := (Delivery{Push: true}).Plan(repos); err == nil {
		if f.lag && !f.lagBlocked {
			list = append(list, Choice{"sync-commit-push", l.T("menu.opt.sync_commit_push")})
		}
		list = append(list, Choice{"commit-push", l.T("menu.opt.commit_push")})
	}
	if _, err := (Delivery{}).Plan(repos); err == nil {
		if f.lag && !f.lagBlocked {
			list = append(list, Choice{"sync-commit", l.T("menu.opt.sync_commit")})
		}
		list = append(list, Choice{PhaseCommit, l.T("menu.opt.commit")})
	}
	if _, err := (Delivery{Push: true, PushOnly: true}).Plan(repos); err == nil {
		if f.lag && !f.lagBlocked {
			list = append(list, Choice{"sync-push", l.T("menu.opt.sync_push")})
		}
		list = append(list, Choice{PhasePush, l.T("menu.opt.push")})
	}
	if f.lag && !f.lagBlocked {
		list = append(list, Choice{"behind", l.T("menu.opt.behind")})
	}
	if !f.blocked && f.tracked {
		list = append(list, Choice{actionSyncName, l.T("menu.opt.sync")})
	}
	if f.dirty || f.blocked {
		list = append(list, Choice{actionPromptName, l.T("menu.opt.prompt_workspace")})
	}
	if f.pins {
		if _, err := (Delivery{Snapshot: true}).Plan(repos); err == nil {
			list = append(list, Choice{"snapshot", l.T("menu.opt.snapshot")})
		}
	}
	if f.missing {
		list = append(list, Choice{PhaseInit, l.T("menu.opt.init")})
	}
	return list
}

// Options computes the ordered menu/plan choices for repos.
func Options(l i18n.Language, repos []Repository) []Choice {
	if len(IncompleteRepos(repos)) > 0 {
		// Partial scan results must not expose write, sync, or delivery actions.
		return []Choice{
			{"details", l.T("menu.opt.details")},
			{"quit", l.T("menu.opt.quit")},
		}
	}
	f := summarizeWorkspaceFlags(repos)
	var list []Choice
	switch {
	case f.conflict:
		list = append(list, Choice{actionPromptName, l.T("menu.opt.prompt_conflict")})
	case f.lagBlocked:
		list = append(list, Choice{actionPromptName, l.T("menu.opt.prompt_blocked_sync")})
	case f.missing && !f.hasCheckedOut:
		if !f.dirty && !f.lagBlocked {
			list = append(list, Choice{"init-sync", l.T("menu.opt.init_sync")})
		}
		list = append(list, Choice{PhaseInit, l.T("menu.opt.init")})
	default:
		list = buildDefaultChoices(l, repos, f)
	}
	return append(list, Choice{"details", l.T("menu.opt.details")}, Choice{"quit", l.T("menu.opt.quit")})
}

// Recommend enriches Options with refresh and (when includeResolve is true) external resolve actions.
func Recommend(l i18n.Language, root string, w *Workspace, includeResolve bool) ([]Choice, error) {
	choices := Options(l, w.Repos)
	if !w.Refreshed && slices.ContainsFunc(w.Repos, CanRefresh) {
		at := len(choices) - 2
		if choices[0].Action == "sync" {
			at = 0
		}
		choices = slices.Insert(choices, at, Choice{"refresh", l.T("menu.opt.refresh")})
	}
	if includeResolve && choices[0].Action == "prompt" {
		for _, r := range w.Repos {
			if r.Conflicts == 0 {
				continue
			}
			a, err := config.LoadAgent(root, "resolve")
			if err != nil {
				return nil, err
			}
			if len(a.Args) > 0 {
				choices = append([]Choice{{"resolve", a.Label + l.T("menu.opt.resolve_suffix")}}, choices...)
			}
			break
		}
	}
	return choices, nil
}

func scopeCLIArgs(scope PlanScope) []string {
	if scope.WholeWorkspace {
		return nil
	}
	rf := Filter{
		Exact:  scope.Exact,
		Since:  scope.Since,
		Dirty:  scope.Dirty,
		Clean:  scope.Clean,
		Staged: scope.Staged,
		Behind: scope.Behind,
		Ahead:  scope.Ahead,
		Branch: scope.Branch,
		Kind:   scope.Kind,
		Remote: scope.Remote,
		Tag:    scope.Tag,
	}
	args := rf.CLIFlags()
	return append(args, scope.Selectors...)
}

func appendUniqueArgs(base, extra []string) []string {
	out := append([]string(nil), base...)
	hasBehind := slices.Contains(out, "--behind")
	for _, a := range extra {
		if a == "--behind" && hasBehind {
			continue
		}
		out = append(out, a)
	}
	return out
}

func existingPointers(repos []Repository) []string {
	var existing []string
	for _, r := range repos {
		if r.PointerChanged {
			existing = append(existing, r.Path)
		}
	}
	return existing
}

func makePointerDiffs(repos []Repository, moving map[string]bool) *PointerDiffs {
	existing := existingPointers(repos)
	var predicted []string
	for _, r := range repos {
		if moving[r.Path] && r.Kind == kindSubmodule && !r.PointerChanged {
			predicted = append(predicted, r.Path)
		}
	}
	if len(existing) == 0 && len(predicted) == 0 {
		return nil
	}
	return &PointerDiffs{Existing: existing, Predicted: predicted}
}

func appendWorkspaceSkipped(p *ActionPlan, w *Workspace) {
	for _, skip := range w.Skipped {
		p.Skipped = append(p.Skipped, PlanIssue{Path: skip, Reason: "update=none"})
	}
}

func planSyncAction(p *ActionPlan, w *Workspace, scopeArgs []string, skipSyncExplicit bool) {
	p.CLISupported = true
	p.CLI = append([]string{cliBinaryName, actionSyncName}, scopeArgs...)
	p.SideEffects = PlanSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
	p.Order = "children-first"
	p.OrderReason = childrenFirstNote
	moving := map[string]bool{}
	hasTracked := false
	order := 0
	for _, r := range slices.Backward(w.Repos) {
		switch {
		case r.IsLazyUncloned():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "lazy (not cloned)"})
		case r.IsDirLink():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: dirLinkSkipReason})
		case skipSyncExplicit && r.IsSyncExplicit():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "sync: explicit"})
		case r.Missing && r.Kind != kindLinked:
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "missing checkout"})
		case r.Blocker() != "":
			p.Blocked = append(p.Blocked, PlanIssue{Path: r.Path, Reason: r.Blocker()})
		case r.Kind == kindSubmodule && r.Target == "":
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "pinned submodule"})
		default:
			hasTracked = true
			if r.Behind > 0 || r.DetachedModule() {
				order++
				moving[r.Path] = true
				effects := []string{"fast-forward to tracked upstream (verified against remote on execution)"}
				if r.DetachedModule() {
					effects = append(effects, "attach configured branch "+r.Target)
				}
				if r.Kind == kindSubmodule && !r.PointerChanged {
					effects = append(effects, "expected to create submodule pointer difference in parent; not staged")
				}
				p.Targets = append(p.Targets, PlanTarget{
					Path: r.Path, Operation: "fast-forward", Order: order, Effects: effects,
				})
			} else {
				p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "up to date locally (fetch may discover remote commits)"})
			}
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Blocked) == 0 && hasTracked
	p.PointerDifferences = makePointerDiffs(w.Repos, moving)
	p.Notes = []string{LocalSourceNote, noImplicitStageMsg}
}

func planBehindAction(p *ActionPlan, w *Workspace, scopeArgs []string, skipSyncExplicit bool) {
	p.CLISupported = true
	p.CLI = appendUniqueArgs([]string{cliBinaryName, actionSyncName, "--behind"}, scopeArgs)
	p.SideEffects = PlanSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
	p.Order = "children-first"
	p.OrderReason = childrenFirstNote
	moving := map[string]bool{}
	order := 0
	for _, r := range slices.Backward(w.Repos) {
		if skipSyncExplicit && r.IsSyncExplicit() {
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "sync: explicit"})
			continue
		}
		if r.Behind > 0 && (r.Kind != kindSubmodule || r.Target != "") {
			if why := r.Blocker(); why != "" {
				p.Blocked = append(p.Blocked, PlanIssue{Path: r.Path, Reason: why})
				continue
			}
			order++
			moving[r.Path] = true
			effects := []string{fmt.Sprintf("fast-forward %d commit(s) behind local tracking ref", r.Behind)}
			if r.DetachedModule() {
				effects = append(effects, "attach configured branch "+r.Target)
			}
			if r.Kind == kindSubmodule && !r.PointerChanged {
				effects = append(effects, "expected to create submodule pointer difference in parent; not staged")
			}
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "fast-forward", Order: order, Effects: effects,
			})
			continue
		}
		switch {
		case r.IsLazyUncloned():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "lazy (not cloned)"})
		case r.IsDirLink():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: dirLinkSkipReason})
		case r.Kind == kindSubmodule && r.Target == "":
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "pinned submodule"})
		case r.Blocker() != "":
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "not behind; untouched (" + r.Blocker() + ")"})
		default:
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "not behind locally"})
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0
	p.PointerDifferences = makePointerDiffs(w.Repos, moving)
	p.Notes = []string{LocalSourceNote, noImplicitStageMsg}
}

func planRefreshAction(p *ActionPlan, w *Workspace, scopeArgs []string, skipSyncExplicit bool) {
	p.CLISupported = true
	p.CLI = append([]string{cliBinaryName, "status", "--fetch"}, scopeArgs...)
	p.SideEffects = PlanSideEffects{Network: true, WritesRefs: true}
	p.Order = "parallel-fetch"
	p.OrderReason = "remote-tracking refs are fetched independently without touching worktrees"
	order := 0
	for _, r := range w.Repos {
		if skipSyncExplicit && r.IsSyncExplicit() {
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "sync: explicit"})
			continue
		}
		if CanRefresh(r) {
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path:      r.Path,
				Operation: "fetch",
				Order:     order,
				Effects:   []string{"update remote-tracking ref " + r.Upstream + " without moving HEAD"},
			})
			continue
		}
		why := r.Blocker()
		if r.IsDirLink() && why == "" {
			why = dirLinkSkipReason
		} else if why == "" {
			why = "no same-name origin tracking branch"
		}
		p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: why})
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Targets) > 0
}

func planInitAction(p *ActionPlan, action string, w *Workspace) {
	p.CLISupported = true
	if action == PhaseInit {
		p.CLI = []string{cliBinaryName, PhaseInit}
	} else {
		p.CLI = []string{cliBinaryName, actionSyncName, "--init"}
	}
	p.SideEffects = PlanSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
	p.Order = "parents-first-init"
	p.OrderReason = "initialize parent checkouts before nested manifests or submodules"
	order := 0
	for _, r := range w.Repos {
		switch {
		case r.IsLazyUncloned():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "lazy (not cloned)"})
		case r.IsDirLink():
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: dirLinkSkipReason})
		case r.Kind == kindLinked && r.Missing:
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "linked repository is not cloned by init"})
		case r.Missing:
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: PhaseInit, Order: order,
				Effects: []string{"clone or initialize checkout from trusted manifest"},
			})
		case action == "init-sync":
			switch {
			case r.Blocker() != "":
				p.Blocked = append(p.Blocked, PlanIssue{Path: r.Path, Reason: r.Blocker()})
			case r.Kind == kindSubmodule && r.Target == "":
				p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "pinned submodule"})
			case r.Behind > 0 || r.DetachedModule():
				order++
				p.Targets = append(p.Targets, PlanTarget{
					Path: r.Path, Operation: "fast-forward", Order: order,
					Effects: []string{"fast-forward after initialization"},
				})
			}
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0
}

func planLockedAction(p *ActionPlan, w *Workspace) {
	p.CLISupported = true
	p.CLI = []string{cliBinaryName, actionSyncName, "--locked"}
	p.SideEffects = PlanSideEffects{WritesWorktree: true, WritesRefs: true}
	p.Order = "parents-first-restore"
	p.OrderReason = "restore direct submodule gitlinks from parent index recursively"
	order := 0
	for _, r := range w.Repos {
		switch {
		case r.Kind != kindSubmodule:
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "not a submodule"})
		case r.Missing:
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "restore-pin", Order: order,
				Effects: []string{"initialize missing submodule at indexed commit"},
			})
		case !r.PointerChanged:
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "already at indexed commit"})
		case r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "":
			p.Blocked = append(p.Blocked, PlanIssue{Path: r.Path, Reason: reasonLocalChanges})
		default:
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "restore-pin", Order: order,
				Effects: []string{"checkout indexed commit without fetching branches"},
			})
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0
	p.Notes = []string{"restores submodules to indexed commits only; manifest clones are untouched"}
}

func deliveryActionCLI(action string, scopeArgs []string) []string {
	switch action {
	case PhaseCommit:
		return append([]string{cliBinaryName, PhaseCommit, "-m", commitMsgPlaceholder}, scopeArgs...)
	case "commit-push":
		return append([]string{cliBinaryName, PhaseCommit, "-m", commitMsgPlaceholder, "--push"}, scopeArgs...)
	case "sync-commit":
		return append([]string{cliBinaryName, PhaseCommit, "-m", commitMsgPlaceholder, "--sync-first"}, scopeArgs...)
	case "sync-commit-push":
		return append([]string{cliBinaryName, PhaseCommit, "-m", commitMsgPlaceholder, "--sync-first", "--push"}, scopeArgs...)
	case PhasePush:
		return append([]string{cliBinaryName, PhasePush}, scopeArgs...)
	case "sync-push":
		return append([]string{cliBinaryName, PhasePush, "--sync-first"}, scopeArgs...)
	case "snapshot":
		return append([]string{cliBinaryName, PhaseCommit, "--snapshot", "-m", commitMsgPlaceholder}, scopeArgs...)
	case "snapshot-push":
		return append([]string{cliBinaryName, PhaseCommit, "--snapshot", "-m", commitMsgPlaceholder, "--push"}, scopeArgs...)
	default:
		return nil
	}
}

func appendDeliveryTargets(p *ActionPlan, d Delivery, changes []Change, order *int, touched map[string]bool) {
	for _, c := range changes {
		*order++
		touched[c.Repo.Path] = true
		op := PhasePush
		var effects []string
		if c.Commit && d.Push {
			op = "commit+push"
		} else if c.Commit {
			op = PhaseCommit
		}
		if len(c.Links) > 0 {
			var linkPaths []string
			for _, child := range c.Links {
				linkPaths = append(linkPaths, child.Path)
			}
			effects = append(effects, "record submodule snapshot(s): "+strings.Join(linkPaths, ", "))
		}
		if c.Repo.Staged {
			effects = append(effects, fmt.Sprintf("commit %d staged file(s) only", len(c.Repo.StagedFiles)))
		}
		if d.Push {
			effects = append(effects, "push existing and new ahead commits to "+c.Repo.Upstream)
		}
		p.Targets = append(p.Targets, PlanTarget{
			Path: c.Repo.Path, Operation: op, Order: *order, Effects: effects,
		})
	}
}

func planDeliveryAction(p *ActionPlan, action string, w *Workspace, scopeArgs []string) {
	d := Delivery{
		PushOnly:  action == PhasePush || action == "sync-push",
		Push:      strings.HasSuffix(action, PhasePush),
		Snapshot:  strings.HasPrefix(action, "snapshot"),
		SyncFirst: strings.HasPrefix(action, "sync-"),
	}
	p.CLISupported = true
	p.CLI = deliveryActionCLI(action, scopeArgs)
	p.SideEffects = PlanSideEffects{
		Network:          d.SyncFirst || d.Push,
		WritesWorktree:   d.SyncFirst,
		WritesRefs:       true,
		UpdatesSnapshots: d.Snapshot,
		Pushes:           d.Push,
	}
	p.Order = "children-first"
	p.OrderReason = childrenFirstNote

	moving := map[string]bool{}
	touched := map[string]bool{}
	order := 0
	if d.SyncFirst {
		for _, r := range slices.Backward(w.Repos) {
			if r.Behind <= 0 || (r.Kind == kindSubmodule && r.Target == "") {
				continue
			}
			if why := r.Blocker(); why != "" {
				p.Blocked = append(p.Blocked, PlanIssue{Path: r.Path, Reason: why})
				continue
			}
			order++
			moving[r.Path] = true
			touched[r.Path] = true
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "fast-forward", Order: order,
				Effects: []string{fmt.Sprintf("fast-forward %d commit(s) before delivery", r.Behind)},
			})
		}
	}
	if changes, err := d.Plan(w.Repos); err != nil {
		p.Available = false
		p.Notes = append(p.Notes, err.Error())
	} else {
		appendDeliveryTargets(p, d, changes, &order, touched)
	}
	for _, r := range w.Repos {
		if !touched[r.Path] {
			p.Skipped = append(p.Skipped, PlanIssue{Path: r.Path, Reason: "no staged changes or ahead commits for this action"})
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = p.Available && len(p.Blocked) == 0 && len(p.Targets) > 0
	p.PointerDifferences = makePointerDiffs(w.Repos, moving)
	if !d.Snapshot {
		p.Notes = append(p.Notes, noImplicitStageMsg)
	}
	if d.Push {
		p.Notes = append(p.Notes, "explicit push authorization required; pushes include existing ahead commits")
	}
}

func planPromptAction(p *ActionPlan, w *Workspace, scopeArgs []string) {
	p.CLISupported = true
	p.CLI = append([]string{cliBinaryName, actionPromptName}, scopeArgs...)
	p.Order = "workspace-order"
	order := 0
	for _, r := range w.Repos {
		if r.Conflicts > 0 || r.Missing || r.Staged || r.Changes > 0 || r.Behind > 0 || r.Blocker() != "" {
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "review", Order: order,
				Effects: []string{"include in read-only handoff prompt"},
			})
		}
	}
	appendWorkspaceSkipped(p, w)
	p.PointerDifferences = makePointerDiffs(w.Repos, nil)
	p.Notes = []string{"read-only handoff; does not modify files, refs, or invoke external commands"}
}

func planResolveAction(p *ActionPlan, w *Workspace) {
	p.CLISupported = false
	p.CLIGap = "interactive menu action; configure resolveCommand and run 'agent-repos auto' or resolve conflicts manually"
	p.SideEffects = PlanSideEffects{WritesWorktree: true, InvokesCommand: true}
	p.Order = "workspace-order"
	order := 0
	for _, r := range w.Repos {
		if r.Conflicts > 0 {
			order++
			p.Targets = append(p.Targets, PlanTarget{
				Path: r.Path, Operation: "resolve-conflicts", Order: order,
				Effects: []string{fmt.Sprintf("resolve and stage %d conflicted text file(s)", r.Conflicts)},
			})
		}
	}
	appendWorkspaceSkipped(p, w)
	p.Available = len(p.Targets) > 0
}

// BuildActionPlan computes the deterministic ActionPlan for a single action ID.
func BuildActionPlan(action string, w *Workspace, scope PlanScope, recommended bool) ActionPlan {
	p := ActionPlan{
		Action:      action,
		Available:   true,
		Recommended: recommended,
	}
	scopeArgs := scopeCLIArgs(scope)
	skipSyncExplicit := !HasExplicitTargetSelector(scope.Selectors, scope.Exact)

	switch action {
	case actionSyncName:
		planSyncAction(&p, w, scopeArgs, skipSyncExplicit)
	case "behind":
		planBehindAction(&p, w, scopeArgs, skipSyncExplicit)
	case "refresh":
		planRefreshAction(&p, w, scopeArgs, skipSyncExplicit)
	case PhaseInit, "init-sync":
		planInitAction(&p, action, w)
	case "locked":
		planLockedAction(&p, w)
	case PhaseCommit, "commit-push", "sync-commit", "sync-commit-push", PhasePush, "sync-push", "snapshot", "snapshot-push":
		planDeliveryAction(&p, action, w, scopeArgs)
	case actionPromptName:
		planPromptAction(&p, w, scopeArgs)
	case "resolve":
		planResolveAction(&p, w)

	default:
		p.CLISupported = false
		p.CLIGap = "menu-only action without a direct CLI equivalent"
		p.Available = false
	}

	return p
}

// BuildPlanDocument builds the full PlanDocument from choices and scope.
func BuildPlanDocument(w *Workspace, choices []Choice, scope PlanScope) PlanDocument {
	actions := choices
	if len(choices) >= 2 && choices[len(choices)-1].Action == "quit" && choices[len(choices)-2].Action == "details" {
		actions = choices[:len(choices)-2]
	}
	ids := make([]string, len(actions))
	for i, c := range actions {
		ids[i] = c.Action
	}
	recommended := ""
	if len(ids) > 0 {
		recommended = ids[0]
	}
	skipSyncExplicit := !HasExplicitTargetSelector(scope.Selectors, scope.Exact)
	blocked := map[string]string{}
	hasTracked := false
	for _, r := range w.Repos {
		if r.Missing && r.Kind != kindLinked {
			continue
		}
		if skipSyncExplicit && r.IsSyncExplicit() {
			continue
		}
		if why := r.Blocker(); why != "" {
			blocked[r.Path] = why
		}
		if r.Kind != "submodule" || r.Target != "" {
			hasTracked = true
		}
	}

	repoFPs := RepoFingerprintMap(w.Repos)
	plans := make([]ActionPlan, 0, len(actions)+1)
	hasSync := false
	for i, c := range actions {
		if c.Action == "sync" {
			hasSync = true
		}
		ap := BuildActionPlan(c.Action, w, scope, i == 0)
		for j := range ap.Targets {
			ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
		}
		plans = append(plans, ap)
	}
	// Include full sync assessment when blocked so callers can compare full sync vs behind-only sync.
	if !hasSync && hasTracked && len(blocked) > 0 {
		ap := BuildActionPlan("sync", w, scope, false)
		for j := range ap.Targets {
			ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
		}
		plans = append(plans, ap)
	}

	return PlanDocument{
		Source:             "local",
		SourceNote:         LocalSourceNote,
		Scope:              scope,
		StateFingerprint:   WorkspaceFingerprint(w.Repos),
		RepoFingerprints:   repoFPs,
		Recommended:        recommended,
		Actions:            ids,
		Plans:              plans,
		PointerDifferences: makePointerDiffs(w.Repos, nil),
		Repositories:       w.Repos,
		SyncBlockers:       blocked,
		Skipped:            append([]string{}, w.Skipped...),
	}
}

// FormatCLI formats an argv slice into a readable command line preview string.
func FormatCLI(args []string) string {
	parts := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"'") {
			parts[i] = fmt.Sprintf("%q", a)
		} else {
			parts[i] = a
		}
	}
	return strings.Join(parts, " ")
}
