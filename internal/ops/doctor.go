package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/links"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// DoctorCheck represents a single read-only diagnostic check item.
type DoctorCheck struct {
	Category string `json:"category"` // env, workspace, config, agent, manifest, gitignore, repo, unmanaged
	Status   string `json:"status"`   // ok, warn, error
	Path     string `json:"path,omitempty"`
	Summary  string `json:"summary"`
	Hint     string `json:"hint,omitempty"`
}

// DoctorReport aggregates all diagnostic findings for a workspace.
type DoctorReport struct {
	Root     string        `json:"root"`
	OK       bool          `json:"ok"`
	Errors   int           `json:"errors"`
	Warnings int           `json:"warnings"`
	Passed   int           `json:"passed"`
	Checks   []DoctorCheck `json:"checks"`
	Missing  []string      `json:"missing,omitempty"`
}

func (r *DoctorReport) add(c DoctorCheck) {
	r.Checks = append(r.Checks, c)
	switch c.Status {
	case "ok":
		r.Passed++
	case "warn":
		r.Warnings++
	case "error":
		r.Errors++
	}
}

// RunDoctor executes non-short-circuiting read-only diagnostics on Git, config, manifests, and repos.
func RunDoctor(ctx context.Context, root string, localLimit int) DoctorReport {
	rep := DoctorReport{Root: root, Checks: []DoctorCheck{}}

	// 1. Check Git availability and version.
	if ver, err := gitx.GitContext(ctx, ".", "--version"); err != nil {
		rep.add(DoctorCheck{
			Category: "env", Status: "error",
			Summary: "git is unavailable: " + err.Error(),
			Hint:    "install Git and ensure it is on PATH",
		})
	} else {
		rep.add(DoctorCheck{Category: "env", Status: "ok", Summary: strings.TrimSpace(ver)})
	}

	// 2. Check whether root is a valid Git worktree root.
	isGitRoot := false
	if err := gitx.Checkout(root); err != nil {
		rep.add(DoctorCheck{
			Category: "workspace", Status: "error", Path: ".",
			Summary: err.Error(),
			Hint:    "run inside a Git workspace or specify -C <directory>",
		})
	} else {
		isGitRoot = true
		rep.add(DoctorCheck{Category: "workspace", Status: "ok", Path: ".", Summary: "Git workspace root: " + root})
	}

	// 3. Check user global config and workspace local config independently.
	if _, _, gf, err := config.GlobalConfig(); err != nil {
		rep.add(DoctorCheck{
			Category: "config", Status: "error", Path: gf,
			Summary: "invalid global config: " + err.Error(),
			Hint:    "fix or recreate global config via 'agent-repos config --global'",
		})
	} else if gf != "" && gitx.Exists(gf) {
		rep.add(DoctorCheck{Category: "config", Status: "ok", Path: gf, Summary: "global config valid"})
	}

	if isGitRoot {
		localPath := filepath.Join(root, config.LocalName)
		if _, _, err := config.LocalConfig(root); err != nil {
			rep.add(DoctorCheck{
				Category: "config", Status: "error", Path: config.LocalName,
				Summary: err.Error(),
				Hint:    "ensure " + config.LocalName + " is untracked, a regular file, and valid YAML",
			})
		} else if gitx.Exists(localPath) {
			rep.add(DoctorCheck{Category: "config", Status: "ok", Path: config.LocalName, Summary: "workspace local config valid and untracked"})
		}

		// 4. Verify configured external agent CLI commands exist on PATH.
		if values, err := config.Settings(root); err == nil {
			for _, act := range []string{"commit", "resolve"} {
				a, aerr := config.ConfiguredAgent(values, act)
				if aerr != nil {
					rep.add(DoctorCheck{
						Category: "agent", Status: "error", Path: config.LocalName,
						Summary: act + "Command: " + aerr.Error(),
						Hint:    "set to manual, pi, or a valid JSON argument array",
					})
					continue
				}
				if len(a.Args) == 0 {
					continue
				}
				if _, lookErr := exec.LookPath(a.Args[0]); lookErr != nil {
					rep.add(DoctorCheck{
						Category: "agent", Status: "error", Path: config.LocalName,
						Summary: fmt.Sprintf("%sCommand executable %q not found on PATH", act, a.Args[0]),
						Hint:    fmt.Sprintf("install %q or run 'agent-repos config set %sCommand manual'", a.Args[0], act),
					})
				} else {
					rep.add(DoctorCheck{
						Category: "agent", Status: "ok", Path: config.LocalName,
						Summary: fmt.Sprintf("%sCommand ready (%s)", act, a.Label),
					})
				}
			}
		}

		// 5. Discover workspace and check manifests, anchored .gitignore rules, and Git health.
		w, err := workspace.DiscoverWithConcurrency(ctx, root, false, localLimit)
		if err != nil {
			rep.add(DoctorCheck{
				Category: "manifest", Status: "error", Path: ".",
				Summary: err.Error(),
				Hint:    "fix " + manifest.ManifestName + ", .gitmodules, or mismatched origin URLs",
			})
		} else {
			repoIssues := 0
			for _, r := range w.Repos {
				if r.IsDirLink() {
					continue
				}
				if !r.Missing {
					if m, merr := manifest.Load(r.Dir); merr == nil {
						for rel, decl := range m.Repos {
							isLazy := m.IsLazyPath(rel)
							if decl.Lazy != nil {
								isLazy = *decl.Lazy
							}
							if isLazy && !gitx.Exists(filepath.Join(r.Dir, filepath.FromSlash(rel), ".git")) {
								continue
							}
							ok, ierr := workspace.HasAnchoredIgnoreLine(r.Dir, rel)
							if ierr != nil {
								repoIssues++
								rep.add(DoctorCheck{
									Category: "gitignore", Status: "error", Path: r.Path,
									Summary: fmt.Sprintf("%s: %v", rel, ierr),
									Hint:    "ensure .gitignore is a regular file",
								})
							} else if !ok {
								repoIssues++
								rep.add(DoctorCheck{
									Category: "gitignore", Status: "warn", Path: r.Path,
									Summary: fmt.Sprintf("missing anchored .gitignore rule /%s/", rel),
									Hint:    "run 'agent-repos init' or add /" + rel + "/ to .gitignore",
								})
							}
						}
					}
				}
				if r.IsLazyUncloned() {
					continue
				}
				if r.Missing {
					rep.Missing = append(rep.Missing, r.Path)
					continue
				}
				if r.Conflicts > 0 {
					repoIssues++
					rep.add(DoctorCheck{
						Category: "repo", Status: "error", Path: r.Path,
						Summary: fmt.Sprintf("%d unresolved conflict(s)", r.Conflicts),
						Hint:    "resolve conflicts and stage the fixed files before syncing or committing",
					})
				}
				if r.Operation != "" {
					repoIssues++
					rep.add(DoctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: "Git operation in progress: " + r.Operation,
						Hint:    "finish or abort the in-progress Git operation",
					})
				}
				if r.Ahead > 0 && r.Behind > 0 {
					repoIssues++
					rep.add(DoctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: fmt.Sprintf("diverged history (↑%d ↓%d)", r.Ahead, r.Behind),
						Hint:    "reconcile with rebase or merge manually",
					})
				}
				if r.Branch == "(detached)" && (r.Kind != "submodule" || r.Target != "") {
					repoIssues++
					rep.add(DoctorCheck{
						Category: "repo", Status: "warn", Path: r.Path,
						Summary: "detached HEAD",
						Hint:    "switch to a tracking branch before syncing or committing",
					})
				} else if r.Kind != "submodule" || r.Target != "" {
					if r.Branch != "(detached)" && r.Upstream != "origin/"+r.Branch {
						repoIssues++
						rep.add(DoctorCheck{
							Category: "repo", Status: "warn", Path: r.Path,
							Summary: fmt.Sprintf("upstream %q does not track origin/%s", r.Upstream, r.Branch),
							Hint:    fmt.Sprintf("configure tracking branch origin/%s", r.Branch),
						})
					}
					if r.Target != "" && r.Target != "." && r.Branch != "(detached)" && r.Branch != r.Target {
						repoIssues++
						rep.add(DoctorCheck{
							Category: "repo", Status: "warn", Path: r.Path,
							Summary: fmt.Sprintf("on branch %q, expected %q", r.Branch, r.Target),
							Hint:    "switch to branch " + r.Target,
						})
					}
				}
			}
			if repoIssues == 0 {
				rep.add(DoctorCheck{
					Category: "repo", Status: "ok", Path: ".",
					Summary: fmt.Sprintf("all %d discovered repositories are healthy", len(w.Repos)),
				})
			}
			// Report repositories with inactive .githooks/, lefthook/hookPolicies, or declarative manifest hooks.
			policyCtx, _ := LoadHookPolicyContext(root, w.Groups)
			usesLefthook := len(policyCtx.Policies) > 0
			for _, r := range w.Repos {
				if r.Missing || r.HasLinkProblem() || r.IsDirLink() {
					continue
				}
				hst := InspectRepoHooksWithPoliciesContext(ctx, r, policyCtx)
				if hst.Provider == hookProviderLefthook || hst.Provider == hookProviderLefthookPolicy {
					usesLefthook = true
				}
				if hst.NeedsInstall {
					rep.add(DoctorCheck{
						Category: "hooks", Status: "warn", Path: r.Path,
						Summary: fmt.Sprintf("%s hooks are configured but not activated", hst.Provider),
						Hint:    "run 'agent-repos hooks install' to activate hooks (worktree-safe)",
					})
				}
			}
			if usesLefthook {
				if _, lerr := lefthookBinary(); lerr != nil {
					rep.add(DoctorCheck{
						Category: "hooks", Status: "warn", Path: ".",
						Summary: "lefthook binary not found on PATH while workspace uses lefthook / hookPolicies",
						Hint:    lefthookInstallHint,
					})
				}
			}
			// Report unmanaged local Git repositories under root that are not declared in agent-repos.yaml/.gitmodules/discover.
			if unmanaged, uerr := ScanUnmanagedRepos(root); uerr == nil {
				for _, u := range unmanaged {
					rep.add(DoctorCheck{
						Category: "unmanaged", Status: "warn", Path: u.Path,
						Summary: "unmanaged local Git repository not declared in " + manifest.ManifestName + " or .gitmodules",
						Hint:    "run 'agent-repos adopt --dry-run' to adopt it, or remove temporary checkouts",
					})
				}
			}
			// Check large repositories that have not enabled core.untrackedCache yet.
			for _, chk := range InspectLargeRepoUntrackedCache(ctx, w.Repos, DefaultLargeRepoIndexThreshold) {
				rep.add(chk)
			}
			// Check runtime repository links when linkTemplates or local overrides/bindings exist.
			if lrep, lerr := links.DoctorContext(ctx, root, nil, links.DefaultRuntimeEnv()); lerr != nil {
				rep.add(DoctorCheck{
					Category: "links", Status: "error", Path: ".",
					Summary: lerr.Error(),
					Hint:    "run 'agent-repos links doctor' to inspect runtime repository link configuration",
				})
			} else {
				for _, iss := range lrep.Issues {
					status := "warn"
					if iss.Severity == "error" {
						status = "error"
					}
					rep.add(DoctorCheck{
						Category: "links", Status: status, Path: iss.Key,
						Summary: iss.Message,
						Hint:    iss.Hint,
					})
				}
			}
		}
	}

	rep.OK = rep.Errors == 0
	return rep
}

// DefaultLargeRepoIndexThreshold is the .git/index byte size (~2,000+ tracked files)
// above which doctor recommends testing and enabling Git's core.untrackedCache.
const DefaultLargeRepoIndexThreshold int64 = 300 * 1024

// InspectLargeRepoUntrackedCache inspects non-missing repositories whose .git/index
// meets or exceeds threshold bytes and returns read-only warnings for any that have not
// enabled core.untrackedCache yet. It never mutates Git configuration or recommends
// core.fsmonitor (which can stall on external USB volumes).
func InspectLargeRepoUntrackedCache(ctx context.Context, repos []workspace.Repository, threshold int64) []DoctorCheck {
	if threshold <= 0 {
		threshold = DefaultLargeRepoIndexThreshold
	}
	var checks []DoctorCheck
	for _, r := range repos {
		if r.Missing || r.HasLinkProblem() || r.HasInspectProblem() || r.Dir == "" {
			continue
		}
		indexBytes := gitx.IndexFileSize(r.Dir)
		if indexBytes < threshold {
			continue
		}
		val, err := gitx.GitReadContext(ctx, r.Dir, "config", "--get", "core.untrackedCache")
		if err == nil {
			norm := strings.ToLower(strings.TrimSpace(val))
			if norm == "true" || norm == "keep" {
				continue
			}
		} else if !gitx.NoMatch(err) {
			continue
		}
		targetArg := r.Path
		if r.Kind == "linked" && r.Dir != "" {
			targetArg = r.Dir
		}
		checks = append(checks, DoctorCheck{
			Category: "scan",
			Status:   "warn",
			Path:     r.Path,
			Summary: fmt.Sprintf("large repository (.git/index %d KB) has core.untrackedCache disabled; cold git status may scan thousands of directories",
				(indexBytes+1023)/1024),
			Hint: fmt.Sprintf("verify filesystem support and enable locally: git -C %s update-index --test-untracked-cache && git -C %s config --local core.untrackedCache true && git -C %s status",
				targetArg, targetArg, targetArg),
		})
	}
	return checks
}

// RenderDoctorReport prints a DoctorReport in JSON or human-readable form using default folding options.
func RenderDoctorReport(l i18n.Language, out io.Writer, rep DoctorReport, asJSON bool) error {
	return RenderDoctorReportWithOptions(l, out, rep, asJSON, workspace.ListRenderOptions{})
}

func doctorStatusPriority(status string) int {
	switch status {
	case "error":
		return 0
	case "warn":
		return 1
	default:
		return 2
	}
}

// RenderDoctorReportWithOptions prints a DoctorReport in JSON or prioritized human-readable form,
// placing errors and warnings first and folding uncloned/missing repositories at the bottom according to opts.
func RenderDoctorReportWithOptions(l i18n.Language, out io.Writer, rep DoctorReport, asJSON bool, opts workspace.ListRenderOptions) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Fprintf(out, l.T("doctor.header"), rep.Root)
	checks := slices.Clone(rep.Checks)
	slices.SortStableFunc(checks, func(a, b DoctorCheck) int {
		return doctorStatusPriority(a.Status) - doctorStatusPriority(b.Status)
	})
	for _, c := range checks {
		mark := "✓"
		switch c.Status {
		case "warn":
			mark = "!"
		case "error":
			mark = "✗"
		}
		loc := c.Category
		if c.Path != "" {
			loc += " " + c.Path
		}
		fmt.Fprintf(out, "  %s [%-16s] %s\n", mark, loc, c.Summary)
		if c.Hint != "" && c.Status != "ok" {
			fmt.Fprintf(out, "      %s: %s\n", l.T("doctor.hint"), c.Hint)
		}
	}
	workspace.RenderFoldedMissing(l, out, rep.Missing, opts)
	fmt.Fprintf(out, l.T("doctor.summary"), rep.Passed, rep.Warnings, rep.Errors)
	return nil
}
