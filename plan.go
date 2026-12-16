package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type planScope struct {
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
	WholeWorkspace bool     `json:"wholeWorkspace"`
}

type planSideEffects struct {
	Network          bool `json:"network"`
	WritesWorktree   bool `json:"writesWorktree"`
	WritesRefs       bool `json:"writesRefs"`
	InvokesCommand   bool `json:"invokesCommand"`
	UpdatesSnapshots bool `json:"updatesSnapshots"`
	Pushes           bool `json:"pushes"`
}

type planTarget struct {
	Path        string   `json:"path"`
	Operation   string   `json:"operation"`
	Order       int      `json:"order"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Effects     []string `json:"effects,omitempty"`
}

type planIssue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type pointerDiffs struct {
	Existing  []string `json:"existing,omitempty"`
	Predicted []string `json:"predicted,omitempty"`
}

type actionPlan struct {
	Action             string          `json:"action"`
	Available          bool            `json:"available"`
	Recommended        bool            `json:"recommended,omitempty"`
	Order              string          `json:"order,omitempty"`
	OrderReason        string          `json:"orderReason,omitempty"`
	CLI                []string        `json:"cli,omitempty"`
	CLISupported       bool            `json:"cliSupported"`
	CLIGap             string          `json:"cliGap,omitempty"`
	SideEffects        planSideEffects `json:"sideEffects"`
	Targets            []planTarget    `json:"targets,omitempty"`
	Blocked            []planIssue     `json:"blocked,omitempty"`
	Skipped            []planIssue     `json:"skipped,omitempty"`
	PointerDifferences *pointerDiffs   `json:"pointerDifferences,omitempty"`
	Notes              []string        `json:"notes,omitempty"`
}

type dryRunDocument struct {
	DryRun           bool              `json:"dryRun"`
	Source           string            `json:"source"`
	SourceNote       string            `json:"sourceNote"`
	Scope            planScope         `json:"scope"`
	StateFingerprint string            `json:"stateFingerprint"`
	RepoFingerprints map[string]string `json:"repoFingerprints"`
	Plan             actionPlan        `json:"plan"`
	Repositories     []repository      `json:"repositories"`
	Skipped          []string          `json:"skipped"`
}

type planDocument struct {
	Source             string            `json:"source"`
	SourceNote         string            `json:"sourceNote"`
	Scope              planScope         `json:"scope"`
	StateFingerprint   string            `json:"stateFingerprint"`
	RepoFingerprints   map[string]string `json:"repoFingerprints"`
	Recommended        string            `json:"recommended"`
	Actions            []string          `json:"actions"`
	Plans              []actionPlan      `json:"plans"`
	PointerDifferences *pointerDiffs     `json:"pointerDifferences,omitempty"`
	Repositories       []repository      `json:"repositories"`
	SyncBlockers       map[string]string `json:"syncBlockers"`
	Skipped            []string          `json:"skipped"`
}

const (
	localSourceNote    = "based on local tracking refs; remote fast-forward availability is not guaranteed without fetch"
	childrenFirstNote  = "children run before parents so parent updates or commits cannot redirect or outpace child operations"
	noImplicitStageMsg = "submodule pointer differences are reported separately and never staged automatically"
)

func scopeCLIArgs(scope planScope) []string {
	if scope.WholeWorkspace {
		return nil
	}
	rf := repoFilter{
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
	}
	args := rf.cliFlags()
	return append(args, scope.Selectors...)
}

func appendUniqueArgs(base, extra []string) []string {
	out := append([]string(nil), base...)
	hasBehind := false
	for _, a := range out {
		if a == "--behind" {
			hasBehind = true
			break
		}
	}
	for _, a := range extra {
		if a == "--behind" && hasBehind {
			continue
		}
		out = append(out, a)
	}
	return out
}

func existingPointers(repos []repository) []string {
	var existing []string
	for _, r := range repos {
		if r.PointerChanged {
			existing = append(existing, r.Path)
		}
	}
	return existing
}

func makePointerDiffs(repos []repository, moving map[string]bool) *pointerDiffs {
	existing := existingPointers(repos)
	var predicted []string
	for _, r := range repos {
		if moving[r.Path] && r.Kind == "submodule" && !r.PointerChanged {
			predicted = append(predicted, r.Path)
		}
	}
	if len(existing) == 0 && len(predicted) == 0 {
		return nil
	}
	return &pointerDiffs{Existing: existing, Predicted: predicted}
}

func buildActionPlan(action string, w *workspace, scope planScope, recommended bool) actionPlan {
	p := actionPlan{
		Action:      action,
		Available:   true,
		Recommended: recommended,
	}
	scopeArgs := scopeCLIArgs(scope)
	addWorkspaceSkipped := func() {
		for _, skip := range w.skipped {
			p.Skipped = append(p.Skipped, planIssue{Path: skip, Reason: "update=none"})
		}
	}

	switch action {
	case "sync":
		p.CLISupported = true
		p.CLI = append([]string{"agent-repos", "sync"}, scopeArgs...)
		p.SideEffects = planSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
		p.Order = "children-first"
		p.OrderReason = childrenFirstNote
		moving := map[string]bool{}
		hasTracked := false
		order := 0
		for i := len(w.repos) - 1; i >= 0; i-- {
			r := w.repos[i]
			if r.isLazyUncloned() {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "lazy (not cloned)"})
				continue
			}
			if why := r.blocker(); why != "" {
				p.Blocked = append(p.Blocked, planIssue{Path: r.Path, Reason: why})
				continue
			}
			if r.Kind == "submodule" && r.Target == "" {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "pinned submodule"})
				continue
			}
			hasTracked = true
			if r.Behind > 0 || r.detachedModule() {
				order++
				moving[r.Path] = true
				effects := []string{"fast-forward to tracked upstream (verified against remote on execution)"}
				if r.detachedModule() {
					effects = append(effects, "attach configured branch "+r.Target)
				}
				if r.Kind == "submodule" && !r.PointerChanged {
					effects = append(effects, "expected to create submodule pointer difference in parent; not staged")
				}
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "fast-forward",
					Order:     order,
					Effects:   effects,
				})
			} else {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "up to date locally (fetch may discover remote commits)"})
			}
		}
		addWorkspaceSkipped()
		p.Available = len(p.Blocked) == 0 && hasTracked
		p.PointerDifferences = makePointerDiffs(w.repos, moving)
		p.Notes = []string{localSourceNote, noImplicitStageMsg}

	case "behind":
		p.CLISupported = true
		p.CLI = appendUniqueArgs([]string{"agent-repos", "sync", "--behind"}, scopeArgs)
		p.SideEffects = planSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
		p.Order = "children-first"
		p.OrderReason = childrenFirstNote
		moving := map[string]bool{}
		order := 0
		for i := len(w.repos) - 1; i >= 0; i-- {
			r := w.repos[i]
			if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
				if why := r.blocker(); why != "" {
					p.Blocked = append(p.Blocked, planIssue{Path: r.Path, Reason: why})
					continue
				}
				order++
				moving[r.Path] = true
				effects := []string{fmt.Sprintf("fast-forward %d commit(s) behind local tracking ref", r.Behind)}
				if r.detachedModule() {
					effects = append(effects, "attach configured branch "+r.Target)
				}
				if r.Kind == "submodule" && !r.PointerChanged {
					effects = append(effects, "expected to create submodule pointer difference in parent; not staged")
				}
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "fast-forward",
					Order:     order,
					Effects:   effects,
				})
				continue
			}
			switch {
			case r.isLazyUncloned():
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "lazy (not cloned)"})
			case r.Kind == "submodule" && r.Target == "":
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "pinned submodule"})
			case r.blocker() != "":
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "not behind; untouched (" + r.blocker() + ")"})
			default:
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "not behind locally"})
			}
		}
		addWorkspaceSkipped()
		p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0
		p.PointerDifferences = makePointerDiffs(w.repos, moving)
		p.Notes = []string{localSourceNote, noImplicitStageMsg}

	case "refresh":
		p.CLISupported = true
		p.CLI = append([]string{"agent-repos", "status", "--fetch"}, scopeArgs...)
		p.SideEffects = planSideEffects{Network: true, WritesRefs: true}
		p.Order = "parallel-fetch"
		p.OrderReason = "remote-tracking refs are fetched independently without touching worktrees"
		order := 0
		for _, r := range w.repos {
			if canRefresh(r) {
				order++
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "fetch",
					Order:     order,
					Effects:   []string{"update remote-tracking ref " + r.Upstream + " without moving HEAD"},
				})
			} else {
				why := r.blocker()
				if why == "" {
					why = "no same-name origin tracking branch"
				}
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: why})
			}
		}
		addWorkspaceSkipped()
		p.Available = len(p.Targets) > 0

	case "init", "init-sync":
		p.CLISupported = true
		if action == "init" {
			p.CLI = []string{"agent-repos", "init"}
		} else {
			p.CLI = []string{"agent-repos", "sync", "--init"}
		}
		p.SideEffects = planSideEffects{Network: true, WritesWorktree: true, WritesRefs: true}
		p.Order = "parents-first-init"
		p.OrderReason = "initialize parent checkouts before nested manifests or submodules"
		order := 0
		for _, r := range w.repos {
			if r.isLazyUncloned() {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "lazy (not cloned)"})
				continue
			}
			if r.Kind == "linked" && r.Missing {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "linked repository is not cloned by init"})
				continue
			}
			if r.Missing {
				order++
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "init",
					Order:     order,
					Effects:   []string{"clone or initialize checkout from trusted manifest"},
				})
			} else if action == "init-sync" {
				if why := r.blocker(); why != "" {
					p.Blocked = append(p.Blocked, planIssue{Path: r.Path, Reason: why})
				} else if r.Kind == "submodule" && r.Target == "" {
					p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "pinned submodule"})
				} else if r.Behind > 0 || r.detachedModule() {
					order++
					p.Targets = append(p.Targets, planTarget{
						Path:      r.Path,
						Operation: "fast-forward",
						Order:     order,
						Effects:   []string{"fast-forward after initialization"},
					})
				}
			}
		}
		addWorkspaceSkipped()
		p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0

	case "locked":
		p.CLISupported = true
		p.CLI = []string{"agent-repos", "sync", "--locked"}
		p.SideEffects = planSideEffects{WritesWorktree: true, WritesRefs: true}
		p.Order = "parents-first-restore"
		p.OrderReason = "restore direct submodule gitlinks from parent index recursively"
		order := 0
		for _, r := range w.repos {
			if r.Kind != "submodule" {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "not a submodule"})
				continue
			}
			if r.Missing {
				order++
				p.Targets = append(p.Targets, planTarget{
					Path: r.Path, Operation: "restore-pin", Order: order,
					Effects: []string{"initialize missing submodule at indexed commit"},
				})
				continue
			}
			if !r.PointerChanged {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "already at indexed commit"})
				continue
			}
			if r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "" {
				p.Blocked = append(p.Blocked, planIssue{Path: r.Path, Reason: "local changes"})
				continue
			}
			order++
			p.Targets = append(p.Targets, planTarget{
				Path: r.Path, Operation: "restore-pin", Order: order,
				Effects: []string{"checkout indexed commit without fetching branches"},
			})
		}
		addWorkspaceSkipped()
		p.Available = len(p.Blocked) == 0 && len(p.Targets) > 0
		p.Notes = []string{"restores submodules to indexed commits only; manifest clones are untouched"}

	case "commit", "commit-push", "sync-commit", "sync-commit-push", "push", "sync-push", "snapshot", "snapshot-push":
		d := delivery{
			pushOnly:  action == "push" || action == "sync-push",
			push:      strings.HasSuffix(action, "push"),
			snapshot:  strings.HasPrefix(action, "snapshot"),
			syncFirst: strings.HasPrefix(action, "sync-"),
		}
		p.CLISupported = true
		switch action {
		case "commit":
			p.CLI = append([]string{"agent-repos", "commit", "-m", "<message>"}, scopeArgs...)
		case "commit-push":
			p.CLI = append([]string{"agent-repos", "commit", "-m", "<message>", "--push"}, scopeArgs...)
		case "sync-commit":
			p.CLI = append([]string{"agent-repos", "commit", "-m", "<message>", "--sync-first"}, scopeArgs...)
		case "sync-commit-push":
			p.CLI = append([]string{"agent-repos", "commit", "-m", "<message>", "--sync-first", "--push"}, scopeArgs...)
		case "push":
			p.CLI = append([]string{"agent-repos", "push"}, scopeArgs...)
		case "sync-push":
			p.CLI = append([]string{"agent-repos", "push", "--sync-first"}, scopeArgs...)
		case "snapshot":
			p.CLI = append([]string{"agent-repos", "commit", "--snapshot", "-m", "<message>"}, scopeArgs...)
		case "snapshot-push":
			p.CLI = append([]string{"agent-repos", "commit", "--snapshot", "-m", "<message>", "--push"}, scopeArgs...)
		}
		p.SideEffects = planSideEffects{
			Network:          d.syncFirst || d.push,
			WritesWorktree:   d.syncFirst,
			WritesRefs:       true,
			UpdatesSnapshots: d.snapshot,
			Pushes:           d.push,
		}
		p.Order = "children-first"
		p.OrderReason = childrenFirstNote

		moving := map[string]bool{}
		touched := map[string]bool{}
		order := 0
		if d.syncFirst {
			for i := len(w.repos) - 1; i >= 0; i-- {
				r := w.repos[i]
				if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
					if why := r.blocker(); why != "" {
						p.Blocked = append(p.Blocked, planIssue{Path: r.Path, Reason: why})
					} else {
						order++
						moving[r.Path] = true
						touched[r.Path] = true
						p.Targets = append(p.Targets, planTarget{
							Path:      r.Path,
							Operation: "fast-forward",
							Order:     order,
							Effects:   []string{fmt.Sprintf("fast-forward %d commit(s) before delivery", r.Behind)},
						})
					}
				}
			}
		}
		changes, err := d.plan(w.repos)
		if err != nil {
			p.Available = false
			p.Notes = append(p.Notes, err.Error())
		} else {
			for _, c := range changes {
				order++
				touched[c.repo.Path] = true
				op := "push"
				var effects []string
				if c.commit && d.push {
					op = "commit+push"
				} else if c.commit {
					op = "commit"
				}
				if len(c.links) > 0 {
					var linkPaths []string
					for _, child := range c.links {
						linkPaths = append(linkPaths, child.Path)
					}
					effects = append(effects, "record submodule snapshot(s): "+strings.Join(linkPaths, ", "))
				}
				if c.repo.Staged {
					effects = append(effects, fmt.Sprintf("commit %d staged file(s) only", len(c.repo.StagedFiles)))
				}
				if d.push {
					effects = append(effects, "push existing and new ahead commits to "+c.repo.Upstream)
				}
				p.Targets = append(p.Targets, planTarget{
					Path:      c.repo.Path,
					Operation: op,
					Order:     order,
					Effects:   effects,
				})
			}
		}
		for _, r := range w.repos {
			if !touched[r.Path] {
				p.Skipped = append(p.Skipped, planIssue{Path: r.Path, Reason: "no staged changes or ahead commits for this action"})
			}
		}
		addWorkspaceSkipped()
		p.Available = p.Available && len(p.Blocked) == 0 && len(p.Targets) > 0
		p.PointerDifferences = makePointerDiffs(w.repos, moving)
		if !d.snapshot {
			p.Notes = append(p.Notes, noImplicitStageMsg)
		}
		if d.push {
			p.Notes = append(p.Notes, "explicit push authorization required; pushes include existing ahead commits")
		}

	case "prompt":
		p.CLISupported = true
		p.CLI = append([]string{"agent-repos", "prompt"}, scopeArgs...)
		p.Order = "workspace-order"
		order := 0
		for _, r := range w.repos {
			if r.Conflicts > 0 || r.Missing || r.Staged || r.Changes > 0 || r.Behind > 0 || r.blocker() != "" {
				order++
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "review",
					Order:     order,
					Effects:   []string{"include in read-only handoff prompt"},
				})
			}
		}
		addWorkspaceSkipped()
		p.PointerDifferences = makePointerDiffs(w.repos, nil)
		p.Notes = []string{"read-only handoff; does not modify files, refs, or invoke external commands"}

	case "resolve":
		p.CLISupported = false
		p.CLIGap = "interactive menu action; configure resolveCommand and run 'agent-repos auto' or resolve conflicts manually"
		p.SideEffects = planSideEffects{WritesWorktree: true, InvokesCommand: true}
		p.Order = "workspace-order"
		order := 0
		for _, r := range w.repos {
			if r.Conflicts > 0 {
				order++
				p.Targets = append(p.Targets, planTarget{
					Path:      r.Path,
					Operation: "resolve-conflicts",
					Order:     order,
					Effects:   []string{fmt.Sprintf("resolve and stage %d conflicted text file(s)", r.Conflicts)},
				})
			}
		}
		addWorkspaceSkipped()
		p.Available = len(p.Targets) > 0

	default:
		p.CLISupported = false
		p.CLIGap = "menu-only action without a direct CLI equivalent"
		p.Available = false
	}

	return p
}

func buildPlanDocument(w *workspace, choices []choice, scope planScope) planDocument {
	actions := choices
	if len(choices) >= 2 && choices[len(choices)-1].action == "quit" && choices[len(choices)-2].action == "details" {
		actions = choices[:len(choices)-2]
	}
	ids := make([]string, len(actions))
	for i, c := range actions {
		ids[i] = c.action
	}
	recommended := ""
	if len(ids) > 0 {
		recommended = ids[0]
	}
	blocked := map[string]string{}
	hasTracked := false
	for _, r := range w.repos {
		if why := r.blocker(); why != "" {
			blocked[r.Path] = why
		}
		if r.Kind != "submodule" || r.Target != "" {
			hasTracked = true
		}
	}

	repoFPs := repoFingerprintMap(w.repos)
	plans := make([]actionPlan, 0, len(actions)+1)
	hasSync := false
	for i, c := range actions {
		if c.action == "sync" {
			hasSync = true
		}
		ap := buildActionPlan(c.action, w, scope, i == 0)
		for j := range ap.Targets {
			ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
		}
		plans = append(plans, ap)
	}
	// Include full sync assessment when blocked so callers can compare full sync vs behind-only sync.
	if !hasSync && hasTracked && len(blocked) > 0 {
		ap := buildActionPlan("sync", w, scope, false)
		for j := range ap.Targets {
			ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
		}
		plans = append(plans, ap)
	}

	return planDocument{
		Source:             "local",
		SourceNote:         localSourceNote,
		Scope:              scope,
		StateFingerprint:   workspaceFingerprint(w.repos),
		RepoFingerprints:   repoFPs,
		Recommended:        recommended,
		Actions:            ids,
		Plans:              plans,
		PointerDifferences: makePointerDiffs(w.repos, nil),
		Repositories:       w.repos,
		SyncBlockers:       blocked,
		Skipped:            append([]string{}, w.skipped...),
	}
}

func formatCLI(args []string) string {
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

func (l language) formatEffects(se planSideEffects) string {
	var items []string
	if se.Network {
		items = append(items, l.t("plan.effect.network"))
	}
	if se.WritesWorktree {
		items = append(items, l.t("plan.effect.writes_worktree"))
	}
	if se.WritesRefs {
		items = append(items, l.t("plan.effect.writes_refs"))
	}
	if se.InvokesCommand {
		items = append(items, l.t("plan.effect.invokes_command"))
	}
	if se.UpdatesSnapshots {
		items = append(items, l.t("plan.effect.updates_snapshots"))
	}
	if se.Pushes {
		items = append(items, l.t("plan.effect.pushes"))
	}
	if len(items) == 0 {
		return l.t("plan.effect.read_only")
	}
	return strings.Join(items, ", ")
}

func (l language) renderActionPlanItem(out io.Writer, p actionPlan, label string) {
	if label == "" {
		if p.Action == "sync" {
			label = l.t("menu.opt.sync")
		} else {
			label = p.Action
		}
	}
	tag := ""
	if p.Recommended {
		tag = l.t("plan.tag.recommended")
	} else if !p.Available {
		tag = l.t("plan.tag.blocked")
	}
	fmt.Fprintf(out, "  • [%s] %s%s\n", p.Action, label, tag)
	if p.CLISupported {
		fmt.Fprintf(out, "      CLI: %s\n", formatCLI(p.CLI))
	} else if p.CLIGap != "" {
		fmt.Fprintf(out, "      CLI: %s (%s)\n", l.t("plan.cli_gap"), p.CLIGap)
	}
	fmt.Fprintf(out, "      %s: %s\n", l.t("plan.label.effects"), l.formatEffects(p.SideEffects))
	if len(p.Targets) > 0 {
		var parts []string
		for _, t := range p.Targets {
			parts = append(parts, fmt.Sprintf("%d.%s(%s)", t.Order, t.Path, t.Operation))
		}
		orderLabel := ""
		if p.Order == "children-first" {
			orderLabel = l.t("plan.label.children_first")
		}
		fmt.Fprintf(out, "      %s%s: %s\n", l.t("plan.label.targets"), orderLabel, strings.Join(parts, " -> "))
	}
	if len(p.Blocked) > 0 {
		var parts []string
		for _, b := range p.Blocked {
			parts = append(parts, fmt.Sprintf("%s (%s)", b.Path, l.reason(b.Reason)))
		}
		fmt.Fprintf(out, "      %s: %s\n", l.t("plan.label.blocked"), strings.Join(parts, ", "))
	}
	if p.PointerDifferences != nil && len(p.PointerDifferences.Predicted) > 0 {
		fmt.Fprintf(out, "      %s: %s\n", l.t("plan.label.predicted_snapshots"), strings.Join(p.PointerDifferences.Predicted, ", "))
	}
}

func (l language) renderDryRun(out io.Writer, w *workspace, actionID string, scope planScope, verbose, asJSON bool) error {
	repoFPs := repoFingerprintMap(w.repos)
	ap := buildActionPlan(actionID, w, scope, false)
	for j := range ap.Targets {
		ap.Targets[j].Fingerprint = repoFPs[ap.Targets[j].Path]
	}
	doc := dryRunDocument{
		DryRun:           true,
		Source:           "local",
		SourceNote:       localSourceNote,
		Scope:            scope,
		StateFingerprint: workspaceFingerprint(w.repos),
		RepoFingerprints: repoFPs,
		Plan:             ap,
		Repositories:     w.repos,
		Skipped:          append([]string{}, w.skipped...),
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if err := l.overview(out, w, verbose); err != nil {
		return err
	}
	fmt.Fprintln(out, l.t("plan.dry_run_header"))
	l.renderActionPlanItem(out, ap, "")
	return nil
}

func (l language) renderPlan(out io.Writer, w *workspace, choices []choice, scope planScope, verbose, asJSON bool) error {
	doc := buildPlanDocument(w, choices, scope)
	if asJSON {
		return json.NewEncoder(out).Encode(doc)
	}
	if err := l.overview(out, w, verbose); err != nil {
		return err
	}
	fmt.Fprintln(out, l.t("plan.header"))
	labelByAction := map[string]string{}
	for _, c := range choices {
		labelByAction[c.action] = c.label
	}
	for _, p := range doc.Plans {
		l.renderActionPlanItem(out, p, labelByAction[p.Action])
	}
	return nil
}
