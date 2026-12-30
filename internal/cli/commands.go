package cli

import (
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
)

type subcommandDef struct {
	name string
	desc string
}

var subcommandAliases = map[string][]string{
	statusAction:   {"st"},
	planAction:     {"p"},
	execAction:     {"x"},
	searchAction:   {"grep"},
	hooksActionRun: {"r"},
	commitAction:   {"ci"},
	viewList:       {"ls"},
	contextAction:  {"ctx"},
}

var subcommandDefs = []subcommandDef{
	{viewAction, "Manage isolated multi-repository Git worktrees"},
	{linksAction, "Manage cross-platform runtime repository links, overrides, and local mounts"},
	{statusAction, "Show local Git status without fetching"},
	{viewList, "Print matching repository paths, one per line"},
	{planAction, "Preview recommended actions and sync blockers without fetching"},
	{tuiAction, "Open the Neovim-style interactive two-pane control tower TUI"},
	{menuAction, "Open the interactive quick-action menu for sync, commit, push, and conflicts"},
	{treeAction, "Show nested repository paths and branches"},
	{initAction, "Initialize a workspace manifest or clone missing repositories from trusted manifests"},
	{getAction, "Clone missing manifest-declared repositories and initialize submodules"},
	{relocateAction, "Preview or move external checkouts into declared manifest paths"},
	{adoptAction, "Scan unmanaged local Git repositories and add them to agent-repos.yaml and .gitignore"},
	{addAction, "Clone or adopt a single repository and record it in agent-repos.yaml and .gitignore"},
	{cloneAction, "Clone a remote URL into reference/ or forks/, or clone manifest-declared paths/@groups"},
	{mvAction, "Move or archive a manifest-declared repository and update agent-repos.yaml and .gitignore"},
	{catalogAction, "Generate a Markdown or JSON workspace repository catalog from manifests"},
	{pullAction, "Fetch and fast-forward clean tracking branches (pull only, never pushes)"},
	{syncAction, "Bidirectional sync: fast-forward behind branches and push ahead commits"},
	{configAction, "Inspect or edit workspace-local settings and optional agent CLI commands"},
	{doctorAction, "Run read-only diagnostics on Git, manifests, ignore rules, branches, and configuration"},
	{autoAction, "Run configured agent CLI to resolve text conflicts or commit staged changes"},
	{commitAction, "Commit staged files, optionally update snapshots and push"},
	{pushAction, "Push existing ahead commits, children first"},
	{execAction, "Run a command concurrently across selected repositories with a safe worker limit"},
	{searchAction, "Search code across selected repositories concurrently using ripgrep (rg)"},
	{hooksActionRun, "List or run named scripts declared in agent-repos.yaml (root by default, -r across repositories)"},
	{logsAction, "Inspect or prune persisted exec/run checkpoints and per-repository job logs"},
	{workspaceAction, "Print a VS Code workspace file for the workspace root"},
	{rootAction, "Print the resolved enclosing workspace root directory (use --top for outermost)"},
	{skillAction, "Inspect, print, or install the bundled agent-repos skill (en / zh-CN)"},
	{skillsAction, "Discover project-level skills across selected repositories (frontmatter name & description)"},
	{contextAction, "Load a repository's primary instructions (AGENTS.md/CLAUDE.md) and skill index with safe truncation"},
	{hooksAction, "Inspect, install, or run worktree-safe Git hooks (.githooks/ or manifest hooks:)"},
	{promptAction, "Print a read-only handoff for a coding agent"},
}

func (s *cliState) registerSubcommands(root *cobra.Command) {
	for _, item := range subcommandDefs {
		sub := &cobra.Command{
			Use:     item.name + " [path|@group ...]",
			Aliases: subcommandAliases[item.name],
			Short:   item.desc,
			Args:    cobra.ArbitraryArgs,
			RunE:    s.runCommand,
		}
		s.bindPrimarySubcommandFlags(sub, item.name)
		s.bindSharedSubcommandFlags(sub, item.name)
		root.AddCommand(sub)
	}
}

func (s *cliState) bindPrimarySubcommandFlags(sub *cobra.Command, name string) {
	switch name {
	case viewAction:
		bindView(sub, &s.runDryRun)
	case linksAction:
		bindLinks(sub, &s.runDryRun, &s.showAll)
	case viewList:
		sub.Flags().BoolVar(&s.listAbs, "abs", false, "print absolute repository paths")
		sub.Flags().StringVar(&s.listSort, "sort", ui.SortPath, "sort repositories: path, recent (latest local activity), or priority")
		sub.Flags().IntVar(&s.repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all)")
	case execAction:
		s.bindExecSubcommand(sub)
	case searchAction:
		sub.Use = "search [path|@group ...] -- <rg-args...>"
		sub.Example = "  agent-repos search \"ResolveColumns\"\n  agent-repos search --tag go \"ResolveColumns\"\n  agent-repos search @apps -- -i \"sitehub\"\n  agent-repos search -l @hubs -- \"agent-repos\""
		sub.Flags().BoolVarP(&s.searchFilesOnly, "files-with-matches", "l", false, "print only matching file paths per repository")
		sub.Flags().BoolVarP(&s.searchIgnoreCase, "ignore-case", "i", false, "case-insensitive search")
		sub.Flags().DurationVar(&s.execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository search timeout (0 disables timeout)")
	case hooksActionRun:
		s.bindRunSubcommand(sub)
	case logsAction:
		s.bindLogsSubcommand(sub)
	case configAction:
		sub.Use = "config [list | get KEY | explain KEY | init | set KEY VALUE | unset KEY]"
		sub.Example = "  agent-repos config init\n  agent-repos config --global set ui.language zh-CN\n  agent-repos config set commitCommand '[\"claude\",\"-p\"]'"
		sub.Args = cobra.MaximumNArgs(3)
		sub.Flags().BoolVar(&s.configGlobal, "global", false, "inspect or edit user-level global defaults (~/.config/agent-repos/config.yaml)")
	case skillAction, skillsAction:
		s.bindSkillSubcommands(sub, name)
	case contextAction:
		s.bindContextSubcommand(sub)
	case hooksAction:
		sub.Use = "hooks [status | install | run <stage> | export [repo]] [path|@group ...]"
		sub.Example = "  agent-repos hooks\n  agent-repos hooks install\n  agent-repos hooks install @tools --dry-run\n  agent-repos hooks run pre-commit\n  agent-repos hooks export apps/web --write"
		sub.Flags().BoolVar(&s.skillForce, "force", false, "overwrite existing unmanaged hooks, external managers, or exported lefthook.yml")
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview hook installation, export, or step execution without writing/running")
		sub.Flags().BoolVar(&s.hooksWrite, "write", false, "write exported standalone lefthook.yml into the repository root")
		sub.Flags().DurationVar(&s.execTimeout, "timeout", ops.DefaultExecTimeout, "per-step hook timeout (0 disables timeout)")
	case adoptAction, addAction, cloneAction, catalogAction, relocateAction, mvAction, initAction, getAction:
		s.bindWorkspaceManageSubcommand(sub, name)
	case tuiAction, menuAction, doctorAction, rootAction:
		sub.Use = name
		sub.Args = cobra.NoArgs
	}
}

func (s *cliState) bindSkillSubcommands(sub *cobra.Command, name string) {
	if name == skillAction {
		sub.Use = "skill [status | install | print]"
		sub.Example = "  agent-repos skill\n  agent-repos skill install --global --lang zh-CN\n  agent-repos skill install --lang en\n  agent-repos skill print --lang zh-CN"
		sub.Args = cobra.MaximumNArgs(1)
		sub.Flags().BoolVar(&s.skillGlobal, "global", false, "install to user-global skills directory (~/.agents/skills/agent-repos)")
		sub.Flags().StringVar(&s.skillDir, "dir", "", "install into a custom skills base directory instead of workspace or global")
		sub.Flags().BoolVar(&s.skillForce, "force", false, "replace an existing symlinked skill directory with an installed copy")
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview skill installation without writing files")
		return
	}
	sub.Example = "  agent-repos skills --exact infra/self-hosted-compose --compact\n  agent-repos skills infra/self-hosted-compose\n  agent-repos skills @apps --json --compact\n  agent-repos skills --tag go --limit 20"
	sub.Flags().BoolVar(&s.catalogCompact, "compact", false, "emit compact token-efficient output (repo, name, description, path)")
	sub.Flags().IntVar(&s.repoLimit, "limit", 0, "maximum number of skills to display (0 shows all)")
	sub.Flags().BoolVar(&s.noPolicy, "no-policy", false, "bypass workspace context ignore/excludeSkills policies and show all raw skills")
	sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy and deferred explicit-scan repositories")
}

func (s *cliState) bindContextSubcommand(sub *cobra.Command) {
	sub.Example = "  agent-repos context apps/sitehub\n  agent-repos context --exact hubs/agent-hub\n  agent-repos context apps/sitehub --json\n  agent-repos context apps/sitehub --max-instruction-chars 12000\n  agent-repos context apps/sitehub --full\n  agent-repos context reference/github/org/lib --no-policy"
	sub.Flags().BoolVar(&s.contextFull, "full", false, "disable instruction and skill truncation limits (still bounded by 512 KiB read cap)")
	sub.Flags().BoolVar(&s.noPolicy, "no-policy", false, "bypass workspace context ignore, excludeSkills, and parent-injection policies")
	sub.Flags().IntVar(&s.contextMaxInstructionChars, "max-instruction-chars", ops.DefaultContextMaxInstructionChars, "max characters kept from AGENTS.md/CLAUDE.md (0 disables truncation)")
	sub.Flags().IntVar(&s.contextMaxSkills, "max-skills", ops.DefaultContextMaxSkills, "max project-level skills listed per repository (0 shows all)")
	sub.Flags().IntVar(&s.contextMaxSkillDescChars, "max-skill-desc-chars", ops.DefaultContextMaxSkillDescChars, "max characters kept per skill description (0 disables truncation)")
	sub.Flags().IntVar(&s.contextRepoLimit, "limit", ops.DefaultContextRepoLimit, "maximum number of repositories to expand (0 shows all)")
	sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy and deferred explicit-scan repositories")
}

func (s *cliState) bindExecSubcommand(sub *cobra.Command) {
	sub.Use = "exec [path|@group ...] -- <command> [args...]"
	sub.Example = "  agent-repos exec -- git status -s\n  agent-repos exec -w -- pnpm test\n  agent-repos exec --since 30d '!@docs' -- go test ./...\n  agent-repos exec --allow-exit 1 @apps -- rg -l TODO\n  agent-repos exec --resume @apps -- go test ./...\n  agent-repos exec --stream @product -- make test"
	sub.Flags().BoolVarP(&s.workspaceRootOnly, "workspace-root", "w", false, "run command in the resolved workspace root only (like pnpm -w exec)")
	sub.Flags().DurationVar(&s.execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository command timeout (0 disables timeout)")
	sub.Flags().BoolVar(&s.failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
	sub.Flags().BoolVar(&s.stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
	sub.Flags().StringSliceVar(&s.execAllowExit, "allow-exit", nil, "non-zero exit codes treated as succeeded (e.g. 1 or 0,1 for grep/diff)")
	bindExecRunStateFlags(sub, &s.resumeRef, &s.retryFailedRef, &s.noVerifyDirty, &s.noRecord)
}

func (s *cliState) bindRunSubcommand(sub *cobra.Command) {
	sub.Use = "run [script] [path|@group ...] [-- args...]"
	sub.Example = "  agent-repos run\n  agent-repos run -l @tools\n  agent-repos run -l --tag go --json\n  agent-repos run check\n  agent-repos run -w catalog\n  agent-repos run -r test --since 30d --stream\n  agent-repos run -r qa --resume\n  agent-repos run -r test --dry-run --json"
	sub.Flags().BoolVarP(&s.runList, "list", "l", false, "list available scripts across selected repositories (supports path/@group/--tag filters)")
	sub.Flags().BoolVarP(&s.workspaceRootOnly, "workspace-root", "w", false, "run or list scripts in the resolved workspace root only (mirrors pnpm -w)")
	sub.Flags().BoolVarP(&s.runRecursive, "recursive", "r", false, "run script concurrently across selected repositories (like pnpm -r)")
	sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview target repositories and commands without executing")
	sub.Flags().DurationVar(&s.execTimeout, "timeout", ops.DefaultExecTimeout, "per-repository command timeout (0 disables timeout)")
	sub.Flags().BoolVar(&s.failFast, "fail-fast", false, "cancel remaining repositories after the first failure")
	sub.Flags().BoolVar(&s.stream, "stream", false, "stream output line-by-line with [repo] prefixes instead of buffering")
	bindExecRunStateFlags(sub, &s.resumeRef, &s.retryFailedRef, &s.noVerifyDirty, &s.noRecord)
}

func (s *cliState) bindLogsSubcommand(sub *cobra.Command) {
	sub.Use = "logs [run-id|last [repo] | prune]"
	sub.Example = "  agent-repos logs\n  agent-repos logs last\n  agent-repos logs last --failed\n  agent-repos logs last apps/sitehub\n  agent-repos logs prune --keep 20 --max-age 14d"
	sub.Args = cobra.MaximumNArgs(2)
	sub.Flags().BoolVar(&s.logsFailed, "failed", false, "show failed, timed out, or interrupted repositories and their full logs")
	sub.Flags().BoolVar(&s.logsAll, "all", false, "include runs across all workspaces instead of only the current workspace")
	sub.Flags().IntVar(&s.logsLimit, "limit", 20, "maximum number of runs to list (0 shows all)")
	sub.Flags().IntVar(&s.logsKeep, "keep", 0, "override retained run count for logs prune")
	sub.Flags().StringVar(&s.logsMaxAge, "max-age", "", "override max retention age for logs prune (e.g. 14d, 24h, 0)")
	sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview runs to remove in logs prune without deleting")
}

func (s *cliState) bindWorkspaceManageSubcommand(sub *cobra.Command, name string) {
	switch name {
	case adoptAction:
		sub.Use = "adopt [path ...]"
		sub.Example = "  agent-repos adopt --dry-run\n  agent-repos adopt\n  agent-repos adopt apps tools --json"
		sub.Args = cobra.ArbitraryArgs
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview repositories, remotes, groups, and .gitignore rules without writing")
	case addAction:
		sub.Use = "add <url|repo> [path]"
		sub.Example = "  agent-repos add https://github.com/org/tool.git tools/tool --desc \"CLI helper\" --tag go,cli\n  agent-repos add api apps/api --remote team --branch main\n  agent-repos add old archive/old --lazy --dry-run"
		sub.Args = cobra.RangeArgs(1, 2)
		sub.Flags().StringVar(&s.addBranch, "branch", "", "expected branch name for the added repository")
		sub.Flags().StringVar(&s.addRemote, "remote", "", "remote alias from agent-repos.yaml when passing a short repository name")
		sub.Flags().StringVar(&s.addDesc, "desc", "", "short repository description recorded in agent-repos.yaml")
		sub.Flags().StringSliceVar(&s.addTags, "tag", nil, "tags attached to the repository in agent-repos.yaml (repeatable or comma-separated)")
		sub.Flags().BoolVar(&s.addLazy, "lazy", false, "mark the added repository as lazy (do not clone now)")
		bindRecursiveCloneFlags(sub, &s.cloneRecursive, &s.cloneNoRecursive)
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview manifest and clone changes without modifying files")
	case cloneAction:
		bindCloneFlags(sub, &s.cloneOpts, &s.runDryRun, &s.includeLazy, &s.cloneRecursive, &s.cloneNoRecursive)
	case catalogAction:
		sub.Example = "  agent-repos catalog\n  agent-repos catalog --write README.md\n  agent-repos catalog --json --compact\n  agent-repos catalog --sort recent --limit 20 --json\n  agent-repos catalog --tag go --json"
		sub.Flags().StringVar(&s.catalogWrite, "write", "", "update or append the generated catalog block in a Markdown file (e.g. README.md)")
		sub.Flags().BoolVar(&s.catalogCompact, "compact", false, "emit compact token-efficient JSON output (path, desc, tags, lazy)")
		sub.Flags().StringVar(&s.catalogSort, "sort", ui.SortPath, "sort repositories: path, recent (latest local activity), or priority")
		sub.Flags().IntVar(&s.repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all; ignored with --write)")
	case relocateAction:
		sub.Use = "relocate --from <dir> [--from <dir> ...] [--with-worktrees] [--leave-symlink] [--apply]"
		sub.Args = cobra.NoArgs
		sub.Example = "  agent-repos relocate --from ../forgejo --json\n  agent-repos relocate --from ../forgejo --with-worktrees --leave-symlink --apply"
		sub.Flags().StringArrayVar(&s.relocateFrom, "from", nil, "external directory or checkout (repeatable; relative to current directory)")
		sub.Flags().BoolVar(&s.relocateApply, "apply", false, "move eligible checkouts; default is a read-only preview")
		sub.Flags().BoolVar(&s.relocateWithWorktrees, "with-worktrees", false, "also relocate repos with relative submodules and linked worktrees, repairing worktree links after move")
		sub.Flags().BoolVar(&s.relocateLeaveSymlink, "leave-symlink", false, "leave a compatibility symlink at each original source path pointing to the relocated checkout")
	case mvAction:
		sub.Use = "mv <src> <dst>"
		sub.Example = "  agent-repos mv apps/old archive/old\n  agent-repos mv apps/old archive/old --dry-run --json\n  agent-repos mv apps/old archive/old --drop"
		sub.Args = cobra.ExactArgs(2)
		sub.ValidArgsFunction = completeMoveArgs
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview directory, manifest, and .gitignore changes without modifying files")
		sub.Flags().BoolVar(&s.mvDrop, "drop", false, "remove the local checkout after verifying it is clean and pushed")
	case initAction, getAction:
		s.bindInitOrGetSubcommand(sub, name)
	}
}

func bindRecursiveCloneFlags(sub *cobra.Command, recursive, noRecursive *bool) {
	sub.Flags().BoolVarP(recursive, "recursive", "r", false, "recursively initialize nested manifest repositories and Git submodules")
	sub.Flags().BoolVar(noRecursive, "no-recursive", false, "do not recursively initialize nested repositories or submodules (overrides config)")
	sub.MarkFlagsMutuallyExclusive("recursive", "no-recursive")
}

func (s *cliState) bindInitOrGetSubcommand(sub *cobra.Command, name string) {
	sub.Use = name + " [path|@group ...]"
	sub.Args = cobra.ArbitraryArgs
	sub.ValidArgsFunction = completeSelectors
	sub.Flags().BoolVar(&s.includeLazy, "include-lazy", false, "also clone lazy/archive repositories when no selector is given")
	bindRecursiveCloneFlags(sub, &s.cloneRecursive, &s.cloneNoRecursive)
	if name == getAction {
		sub.Example = "  agent-repos get apps/api\n  agent-repos get @tools\n  agent-repos get hubs/eternity-kingdom --recursive\n  agent-repos get\n  agent-repos get --include-lazy"
		return
	}
	sub.Flags().StringVar(&s.initTemplate, "template", "", "scaffold template for a new agent-repos.yaml: minimal, workspace, hybrid-submodules, monorepo-hub")
	sub.Flags().BoolVar(&s.initGitInit, "git-init", false, "initialize a Git repository if the workspace root is not yet one")
	sub.Flags().BoolVar(&s.initScan, "scan", false, "scan and adopt unmanaged local Git repositories into agent-repos.yaml (same as adopt)")
	sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview scan/adopt changes without writing (used with --scan)")
}

func commandSupportsFilterFlags(name string) bool {
	switch name {
	case configAction, initAction, getAction, adoptAction, addAction, cloneAction, mvAction, relocateAction,
		tuiAction, menuAction, doctorAction, rootAction, skillAction, logsAction, linksAction:
		return false
	default:
		return true
	}
}

func (s *cliState) bindFilterFlags(sub *cobra.Command, name string) {
	if name == hooksActionRun {
		sub.ValidArgsFunction = completeRunArgs
	} else {
		sub.ValidArgsFunction = completeSelectors
	}
	sub.Flags().BoolVar(&s.rf.Exact, "exact", false, "match exact repository paths without descending into children")
	sub.Flags().StringVar(&s.rf.Since, "since", "", "include only repositories with commits since duration/date (e.g. 30d, 2w, 2026-11-16)")
	sub.Flags().BoolVar(&s.rf.Dirty, "dirty", false, "include only repositories with unstaged, untracked, staged, or conflicted changes")
	sub.Flags().BoolVar(&s.rf.Clean, "clean", false, "include only clean repositories")
	sub.Flags().BoolVar(&s.rf.Missing, "missing", false, "include only uncloned/missing repositories")
	sub.Flags().BoolVar(&s.rf.Staged, "staged", false, "include only repositories with staged changes")
	sub.Flags().BoolVar(&s.rf.Ahead, "ahead", false, "include only repositories ahead of upstream")
	branchHelp := "include only repositories whose branch matches pattern (exact or glob)"
	if name == viewAction {
		branchHelp = "new branch name for each projected worktree"
	}
	sub.Flags().StringVar(&s.rf.Branch, "branch", "", branchHelp)
	sub.Flags().StringVar(&s.rf.Kind, "kind", "", "include only repositories of kind: root, clone, submodule, linked, discovered")
	sub.Flags().StringVar(&s.rf.Remote, "remote", "", "include only repositories matching remote alias or platform (e.g. github, gitea)")
	sub.Flags().StringVar(&s.rf.Tag, "tag", "", "include only repositories carrying a matching tag (exact or glob)")
	if name != syncAction && name != pullAction {
		sub.Flags().BoolVar(&s.rf.Behind, "behind", false, "include only repositories behind upstream")
	}
}

func (s *cliState) bindSyncFlags(sub *cobra.Command, name string) {
	sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy, deferred scan:explicit, and sync:explicit repositories")
	sub.Flags().BoolVar(&s.initMissing, "init", false, "initialize missing checkouts before syncing")
	sub.Flags().BoolVar(&s.includeLazy, "include-lazy", false, "also clone lazy/archive repositories when used with --init")
	bindRecursiveCloneFlags(sub, &s.cloneRecursive, &s.cloneNoRecursive)
	sub.Flags().BoolVar(&s.locked, "locked", false, "restore submodules to indexed commits, without pulling branches")
	sub.Flags().BoolVar(&s.behindOnly, "behind", false, "fast-forward only clean tracking branches that are already behind")
	sub.Flags().BoolVar(&s.strictSync, "strict", false, "fail fast without mutating any repository if any checked-out repository is blocked")
	sub.Flags().BoolVar(&s.skipBlocked, "skip-blocked", false, "fast-forward all clean tracking repos and report blocked repos with options and recommendations (default)")
	if name == syncAction {
		sub.Flags().BoolVar(&s.syncNoPush, "no-push", false, "skip pushing ahead commits during sync (pull/fast-forward only)")
		sub.MarkFlagsMutuallyExclusive("locked", "no-push")
	}
	sub.MarkFlagsMutuallyExclusive("init", "locked", "behind")
	sub.MarkFlagsMutuallyExclusive("init", "skip-blocked")
	sub.MarkFlagsMutuallyExclusive("locked", "skip-blocked")
	sub.MarkFlagsMutuallyExclusive("init", "strict")
	sub.MarkFlagsMutuallyExclusive("locked", "strict")
	sub.MarkFlagsMutuallyExclusive("strict", "skip-blocked")
}

func (s *cliState) bindSharedSubcommandFlags(sub *cobra.Command, name string) {
	if commandSupportsFilterFlags(name) {
		s.bindFilterFlags(sub, name)
	}
	if name == syncAction || name == pullAction || name == commitAction || name == pushAction {
		sub.Flags().BoolVar(&s.runDryRun, "dry-run", false, "preview target repositories, order, and blockers without modifying repositories")
	}
	if name == syncAction || name == pullAction || name == commitAction || name == pushAction || name == autoAction {
		sub.Flags().StringSliceVar(&s.expectState, "expect-state", nil, "require state fingerprint(s) from plan --json before executing (fp1:<hash> or <path>=rfp1:<hash>)")
	}
	if name == statusAction || name == planAction || name == treeAction {
		sub.Flags().BoolVar(&s.showFiles, "files", false, "include unstaged and untracked file paths")
	}
	if name == autoAction || name == promptAction || name == commitAction {
		sub.Flags().StringVar(&s.d.Note, "note", "", "additional agent instructions")
	}
	switch name {
	case statusAction:
		sub.Flags().StringVar(&s.sortOrder, "sort", ui.SortPriority, "sort repositories: priority (conflicts/dirty/ahead first), path, or recent (latest local activity)")
		sub.Flags().IntVar(&s.repoLimit, "limit", 0, "maximum number of repositories to display (0 shows all)")
		sub.Flags().BoolVar(&s.fetch, "fetch", false, "refresh origin tracking branches before reporting status")
		sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy uncloned repositories in table output")
	case treeAction:
		sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy uncloned repositories in table output")
	case tuiAction:
		sub.Flags().String("theme", "", "color theme: auto, light, dark, mono")
		sub.Flags().BoolVar(&s.noFetch, "no-fetch", false, "skip automatic remote and version checks in the menu")
		sub.Flags().BoolVar(&s.showAll, "all", false, "include lazy and deferred explicit-scan repositories")
	case menuAction:
		sub.Flags().String("style", "", "menu style: dashboard, compact, plain")
		sub.Flags().String("theme", "", "color theme: auto, light, dark, mono")
		sub.Flags().BoolVar(&s.noFetch, "no-fetch", false, "skip automatic remote and version checks in the menu")
	case commitAction:
		sub.Flags().BoolVar(&s.agent, "agent", false, "generate a title for each staged diff using configured commitCommand")
		sub.Flags().StringVarP(&s.d.Message, "message", "m", "", "commit message")
		sub.MarkFlagsMutuallyExclusive("message", "agent")
		sub.Flags().BoolVar(&s.d.Push, "push", false, "push new and existing ahead commits")
		sub.Flags().BoolVar(&s.d.Snapshot, "snapshot", false, "record changed submodule pointers in selected parents")
		sub.Flags().BoolVar(&s.d.SyncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
	case pushAction:
		sub.Flags().BoolVar(&s.d.SyncFirst, "sync-first", false, "fast-forward other clean behind checkouts first")
		sub.Flags().BoolVar(&s.strictSync, "strict", false, "fail fast without mutating any repository if any target repository is blocked")
		sub.Flags().BoolVar(&s.skipBlocked, "skip-blocked", false, "push all eligible ahead repos and report blocked repos with options and recommendations (default)")
		sub.MarkFlagsMutuallyExclusive("strict", "skip-blocked")
	case syncAction, pullAction:
		s.bindSyncFlags(sub, name)
	}
}
