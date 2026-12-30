package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mudssky/cli-telemetry/telemetry"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func runLogsCLI(l i18n.Language, cmd *cobra.Command, root string, args []string, maxTokensFlag int, asJSON bool, cfg logsCLIConfig) error {
	var resolvedCfg *config.Resolved
	if r, rerr := config.Resolve(root, nil); rerr == nil {
		resolvedCfg = &r
	}
	realOut := cmd.OutOrStdout()
	// `logs <run-id> <repo>` explicitly requests one repo's full untruncated log;
	// only apply budget when listing runs/summaries or when --max-tokens is explicitly set.
	var budget int
	if len(args) < 2 || cmd.Flags().Changed("max-tokens") {
		var berr error
		budget, berr = resolveOutputBudget(cmd, maxTokensFlag, resolvedCfg, asJSON, realOut)
		if berr != nil {
			return berr
		}
	}
	if budget <= 0 {
		return executeLogsCommand(l, cmd, args, cfg)
	}
	var logBuf bytes.Buffer
	cmd.SetOut(&logBuf)
	defer cmd.SetOut(realOut)
	if err := executeLogsCommand(l, cmd, args, cfg); err != nil {
		_, _ = realOut.Write(logBuf.Bytes())
		return err
	}
	return applyOutputBudget(cmd.Context(), realOut, &logBuf, logsAction, asJSON, budget, 0, nil)
}

func resolveCurrentRepoPath(dir string, dirExplicit bool, repos []workspace.Repository) string {
	if dirExplicit {
		return ""
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	bestPath := ""
	bestLen := 0
	for _, r := range repos {
		if r.Dir == "" {
			continue
		}
		if (absDir == r.Dir || strings.HasPrefix(absDir, r.Dir+string(filepath.Separator))) && len(r.Dir) > bestLen {
			bestLen = len(r.Dir)
			bestPath = r.Path
		}
	}
	return bestPath
}

func runListCLI(
	ctx context.Context,
	out, errOut io.Writer,
	repos []workspace.Repository,
	listSort string,
	repoLimit int,
	listAbs, asJSON bool,
) (int, map[string]int, error) {
	if repoLimit < 0 {
		return 0, nil, fmt.Errorf("--limit must be >= 0 (got %d)", repoLimit)
	}
	normSort, sortErr := ui.ValidateSortWithDefault(listSort, ui.SortPath)
	if sortErr != nil {
		return 0, nil, sortErr
	}
	totalRepos := len(repos)
	repos = sortReposForCLI(repos, normSort)
	telemetry.RecordExtra(ctx, "sort", normSort)
	telemetry.RecordExtra(ctx, "item_count", totalRepos)
	breakdown := workspace.TopLevelBreakdown(repos)

	truncated := false
	if repoLimit > 0 && len(repos) > repoLimit {
		repos = repos[:repoLimit]
		truncated = true
		telemetry.RecordExtra(ctx, "shown_count", len(repos))
	}
	paths := make([]string, 0, len(repos))
	for _, r := range repos {
		if listAbs {
			paths = append(paths, r.Dir)
		} else {
			paths = append(paths, r.Path)
		}
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return totalRepos, breakdown, enc.Encode(paths)
	}
	for _, p := range paths {
		fmt.Fprintln(out, p)
	}
	if truncated {
		fmt.Fprintf(errOut, "... showing %d of %d repos (use --limit 0, @group, or --tag to see more)\n", len(paths), totalRepos)
	}
	return totalRepos, breakdown, nil
}

func runCatalogCLI(
	ctx context.Context,
	l i18n.Language,
	out io.Writer,
	root string,
	w *workspace.Workspace,
	selectors []string,
	rf workspace.Filter,
	localLimit int,
	catalogSort string,
	repoLimit int,
	catalogWrite string,
	asJSON, catalogCompact bool,
) (int, map[string]int, error) {
	if repoLimit < 0 {
		return 0, nil, fmt.Errorf("--limit must be >= 0 (got %d)", repoLimit)
	}
	normSort, sortErr := ui.ValidateSortWithDefault(catalogSort, ui.SortPath)
	if sortErr != nil {
		return 0, nil, sortErr
	}
	repos, err := w.SelectAndFilter(ctx, selectors, rf, localLimit)
	if err != nil {
		return 0, nil, err
	}
	repos = sortReposForCLI(repos, normSort)
	nonRootCount := 0
	for _, r := range repos {
		if r.Path != "." {
			nonRootCount++
		}
	}
	telemetry.RecordExtra(ctx, "sort", normSort)
	telemetry.RecordExtra(ctx, "item_count", nonRootCount)
	breakdown := workspace.TopLevelBreakdown(repos)

	truncated := false
	shownCount := nonRootCount
	if catalogWrite == "" && repoLimit > 0 && nonRootCount > repoLimit {
		repos, shownCount = sliceNonRootRepos(repos, repoLimit)
		truncated = true
		telemetry.RecordExtra(ctx, "shown_count", shownCount)
	}
	doc := ops.BuildCatalog(root, w, repos)
	if truncated {
		doc.Total = nonRootCount
		doc.Shown = shownCount
		doc.Truncated = true
		doc.Hint = fmt.Sprintf("... showing %d of %d repos (use --limit 0, @group, or --tag to see more)", shownCount, nonRootCount)
	}
	err = ops.RenderCatalogOutputWithOptions(l, out, doc, ops.CatalogRenderOptions{
		WriteFile: catalogWrite,
		AsJSON:    asJSON,
		Compact:   catalogCompact,
	})
	return nonRootCount, breakdown, err
}

func runSkillsCLI(
	ctx context.Context,
	l i18n.Language,
	out io.Writer,
	root string,
	w *workspace.Workspace,
	selectors []string,
	rf workspace.Filter,
	localLimit int,
	skillLimit int,
	asJSON, compact, noPolicy bool,
) (int, map[string]int, error) {
	if skillLimit < 0 {
		return 0, nil, fmt.Errorf("--limit must be >= 0 (got %d)", skillLimit)
	}
	repos, err := w.SelectAndFilter(ctx, selectors, rf, localLimit)
	if err != nil {
		return 0, nil, err
	}
	var policy *config.ContextPolicy
	if !noPolicy {
		pol, perr := config.LoadContextPolicyContext(ctx, root)
		if perr != nil {
			return 0, nil, perr
		}
		if !pol.IsEmpty() {
			policy = &pol
		}
	}
	doc := ops.DiscoverRepoSkillsWithPolicy(root, repos, skillLimit, policy)
	telemetry.RecordExtra(ctx, "item_count", doc.Total)
	if doc.Truncated {
		telemetry.RecordExtra(ctx, "shown_count", doc.Shown)
	}
	breakdown := workspace.TopLevelBreakdown(repos)
	err = ops.RenderRepoSkills(l, out, doc, ops.RepoSkillsRenderOptions{
		AsJSON:  asJSON,
		Compact: compact,
	})
	return doc.Total, breakdown, err
}

func (s *cliState) runContextCLI(
	ctx context.Context,
	cmd *cobra.Command,
	l i18n.Language,
	out io.Writer,
	root string,
	w *workspace.Workspace,
	selectors []string,
	localLimit int,
	resolved *config.Resolved,
) error {
	opts, err := s.resolveContextOptions(cmd, resolved)
	if err != nil {
		return err
	}
	opts.NoPolicy = s.noPolicy
	if !s.noPolicy {
		pol, perr := config.LoadContextPolicyContext(ctx, root)
		if perr != nil {
			return perr
		}
		if !pol.IsEmpty() {
			opts.Policy = &pol
		}
	}
	rf := s.rf
	if len(selectors) == 0 && !rf.HasDynamic() && rf.Tag == "" && rf.Kind == "" && !rf.Exact {
		current := resolveCurrentRepoPath(s.dir, false, w.Repos)
		switch {
		case current != "" && current != ".":
			selectors = []string{current}
			rf.Exact = true
		case len(w.Repos) == 1 && w.Repos[0].Path == ".":
			selectors = []string{"."}
			rf.Exact = true
		default:
			return errors.New("specify a repository path (e.g. agent-repos context <repo>), run inside a child repository, or pass --exact . for workspace root")
		}
	}
	repos, err := w.SelectAndFilter(ctx, selectors, rf, localLimit)
	if err != nil {
		return err
	}
	doc := ops.CollectRepoContext(root, repos, opts)
	telemetry.RecordExtra(ctx, "item_count", doc.TotalRepos)
	if doc.ReposTruncated {
		telemetry.RecordExtra(ctx, "shown_count", doc.ShownRepos)
	}
	if len(doc.TruncatedFiles) > 0 {
		telemetry.RecordExtra(ctx, "truncated_files", len(doc.TruncatedFiles))
	}
	return ops.RenderRepoContext(l, out, doc, ops.ContextRenderOptions{AsJSON: s.asJSON})
}

func (s *cliState) resolveContextOptions(cmd *cobra.Command, resolved *config.Resolved) (ops.ContextOptions, error) {
	if s.contextRepoLimit < 0 {
		return ops.ContextOptions{}, fmt.Errorf("--limit must be >= 0 (got %d)", s.contextRepoLimit)
	}
	opts := ops.DefaultContextOptions()
	opts.RepoLimit = s.contextRepoLimit
	opts.Full = s.contextFull
	if resolved != nil {
		opts.MaxInstructionChars = resolved.Context.MaxInstructionChars
		opts.MaxSkills = resolved.Context.MaxSkills
		opts.MaxSkillDescChars = resolved.Context.MaxSkillDescChars
	}
	if cmd != nil && cmd.Flags().Changed("max-instruction-chars") {
		if s.contextMaxInstructionChars < 0 {
			return ops.ContextOptions{}, fmt.Errorf("--max-instruction-chars must be >= 0 (got %d)", s.contextMaxInstructionChars)
		}
		opts.MaxInstructionChars = s.contextMaxInstructionChars
	}
	if cmd != nil && cmd.Flags().Changed("max-skills") {
		if s.contextMaxSkills < 0 {
			return ops.ContextOptions{}, fmt.Errorf("--max-skills must be >= 0 (got %d)", s.contextMaxSkills)
		}
		opts.MaxSkills = s.contextMaxSkills
	}
	if cmd != nil && cmd.Flags().Changed("max-skill-desc-chars") {
		if s.contextMaxSkillDescChars < 0 {
			return ops.ContextOptions{}, fmt.Errorf("--max-skill-desc-chars must be >= 0 (got %d)", s.contextMaxSkillDescChars)
		}
		opts.MaxSkillDescChars = s.contextMaxSkillDescChars
	}
	return opts, nil
}

func sliceNonRootRepos(repos []workspace.Repository, limit int) ([]workspace.Repository, int) {
	limited := make([]workspace.Repository, 0, limit+1)
	kept := 0
	for _, r := range repos {
		if r.Path == "." {
			limited = append(limited, r)
			continue
		}
		if kept < limit {
			limited = append(limited, r)
			kept++
		}
	}
	return limited, kept
}

func sortReposForCLI(repos []workspace.Repository, sortMode string) []workspace.Repository {
	switch sortMode {
	case ui.SortRecent:
		return workspace.SortReposByRecent(repos)
	case ui.SortPriority:
		return ui.SortReposByPriority(repos)
	default:
		return repos
	}
}

// DefaultAgentMaxTokens is the default output token budget applied in --json or non-TTY mode.
const DefaultAgentMaxTokens = 2000

// BudgetGuardReport is the structured exit-0 response emitted when output exceeds maxTokens.
type BudgetGuardReport struct {
	BudgetExceeded  bool           `json:"budgetExceeded"`
	Command         string         `json:"command"`
	MaxTokens       int            `json:"maxTokens"`
	EstimatedTokens int64          `json:"estimatedTokens"`
	ActualBytes     int            `json:"actualBytes"`
	TotalItems      int            `json:"totalItems,omitempty"`
	Breakdown       map[string]int `json:"breakdown,omitempty"`
	Hints           []string       `json:"hints"`
}

// isBudgetGuarded returns true only for read-only inspection/listing/search/log commands where
// replacing an oversized dump with a structured narrowing hint is safe and side-effect free.
// Write/execution commands (exec, run scripts, pull, sync, commit, push, etc.) are always exempt
// so post-execution reports and run IDs are never hidden.
func isBudgetGuarded(action string, runList, stream bool, catalogWrite string) bool {
	if stream || strings.TrimSpace(catalogWrite) != "" {
		return false
	}
	switch action {
	case catalogAction, skillsAction, viewList, statusAction, planAction, searchAction, logsAction, treeAction, appName:
		return true
	case hooksActionRun:
		return runList
	default:
		return false
	}
}

func startOutputBudget(cmd *cobra.Command, action string, runList, stream bool, catalogWrite string, maxTokensFlag int, resolved *config.Resolved, asJSON bool, realOut io.Writer) (*bytes.Buffer, int, error) {
	if !isBudgetGuarded(action, runList, stream, catalogWrite) {
		return nil, 0, nil
	}
	budget, err := resolveOutputBudget(cmd, maxTokensFlag, resolved, asJSON, realOut)
	if err != nil || budget <= 0 {
		return nil, 0, err
	}
	return &bytes.Buffer{}, budget, nil
}

func flushOutputBudget(ctx context.Context, realOut io.Writer, buf *bytes.Buffer, action string, asJSON bool, budget, totalItems int, breakdown map[string]int, runErr error) error {
	if buf == nil || buf.Len() == 0 {
		return nil
	}
	if runErr != nil && !workspace.IsReportedError(runErr) {
		_, _ = realOut.Write(buf.Bytes())
		return nil
	}
	return applyOutputBudget(ctx, realOut, buf, action, asJSON, budget, totalItems, breakdown)
}

func isOutputTTY(w io.Writer) bool {
	return ui.IsTTY(w)
}

// resolveOutputBudget resolves the effective token limit following:
// --max-tokens > AGENT_REPOS_MAX_TOKENS > ui.maxTokens > default (2000 for --json/non-TTY, 0 for interactive TTY).
// Interactive human TTY commands (non-JSON) are never budget-limited unless --max-tokens is explicitly passed.
func resolveOutputBudget(cmd *cobra.Command, maxTokensFlag int, resolved *config.Resolved, asJSON bool, out io.Writer) (int, error) {
	if cmd != nil && cmd.Flags().Changed("max-tokens") {
		if maxTokensFlag < 0 {
			return 0, fmt.Errorf("--max-tokens must be >= 0 (got %d)", maxTokensFlag)
		}
		return maxTokensFlag, nil
	}
	if !asJSON && isOutputTTY(out) {
		return 0, nil
	}
	if raw, ok := os.LookupEnv("AGENT_REPOS_MAX_TOKENS"); ok && strings.TrimSpace(raw) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("AGENT_REPOS_MAX_TOKENS: expected non-negative integer (got %q)", raw)
		}
		return n, nil
	}
	if resolved != nil {
		if raw := strings.TrimSpace(resolved.Value("ui.maxTokens")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return 0, fmt.Errorf("ui.maxTokens: expected non-negative integer (got %q)", raw)
			}
			return n, nil
		}
	}
	return DefaultAgentMaxTokens, nil
}

func budgetHintsForCommand(action string) []string {
	switch action {
	case catalogAction:
		return []string{
			"agent-repos catalog --json --compact",
			"agent-repos catalog @apps --json",
			"agent-repos list --sort recent --limit 20",
			"agent-repos catalog --json --max-tokens 0",
		}
	case skillsAction:
		return []string{
			"agent-repos skills --exact <repo-path> --compact",
			"agent-repos skills @apps --json --compact",
			"agent-repos skills --limit 20 --compact",
			"agent-repos skills --max-tokens 0",
		}
	case statusAction, appName:
		return []string{
			"agent-repos status --dirty --json",
			"agent-repos status --sort recent --limit 20 --json",
			"agent-repos status @apps --json",
			"agent-repos status --json --max-tokens 0",
		}
	case planAction:
		return []string{
			"agent-repos plan --dirty --json",
			"agent-repos plan @apps --json",
			"agent-repos plan --json --max-tokens 0",
		}
	case searchAction:
		return []string{
			"agent-repos search -l <pattern>",
			"agent-repos search @apps -- <pattern>",
			"agent-repos search --max-tokens 0 -- <pattern>",
		}
	case viewList:
		return []string{
			"agent-repos list --sort recent --limit 20",
			"agent-repos list @apps",
			"agent-repos list --max-tokens 0",
		}
	case logsAction:
		return []string{
			"agent-repos logs --failed",
			"agent-repos logs --limit 10",
			"agent-repos logs --max-tokens 0",
		}
	case hooksActionRun:
		return []string{
			"agent-repos run -l @apps --json",
			"agent-repos run -l --tag <tag> --json",
			"agent-repos run -l --max-tokens 0 --json",
		}
	default:
		return []string{
			fmt.Sprintf("agent-repos %s @<group>", action),
			fmt.Sprintf("agent-repos %s --max-tokens 0", action),
		}
	}
}

func applyOutputBudget(ctx context.Context, realOut io.Writer, buf *bytes.Buffer, action string, asJSON bool, budget, totalItems int, breakdown map[string]int) error {
	raw := buf.Bytes()
	est := telemetry.EstimateTokens(raw)
	if budget > 0 {
		telemetry.RecordExtra(ctx, "budget_limit", budget)
	}
	if budget <= 0 || est <= int64(budget) {
		if budget > 0 {
			telemetry.RecordExtra(ctx, "budget_exceeded", false)
		}
		_, err := realOut.Write(raw)
		return err
	}

	telemetry.RecordExtra(ctx, "budget_exceeded", true)
	rep := BudgetGuardReport{
		BudgetExceeded:  true,
		Command:         action,
		MaxTokens:       budget,
		EstimatedTokens: est,
		ActualBytes:     len(raw),
		TotalItems:      totalItems,
		Breakdown:       breakdown,
		Hints:           budgetHintsForCommand(action),
	}
	if asJSON {
		enc := json.NewEncoder(realOut)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Output budget exceeded for `agent-repos %s`: estimated ~%d tokens (%d bytes) > limit %d tokens", action, est, len(raw), budget)
	if totalItems > 0 {
		fmt.Fprintf(&b, " across %d items", totalItems)
	}
	b.WriteString(".\n")
	if len(breakdown) > 0 {
		keys := make([]string, 0, len(breakdown))
		for k := range breakdown {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, breakdown[k]))
		}
		fmt.Fprintf(&b, "Breakdown: %s\n", strings.Join(parts, ", "))
	}
	b.WriteString("Try narrowing scope or pass --max-tokens 0 to bypass:\n")
	for _, h := range rep.Hints {
		fmt.Fprintf(&b, "  - %s\n", h)
	}
	_, err := io.WriteString(realOut, b.String())
	return err
}
