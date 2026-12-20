package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/mudssky/cli-telemetry/telemetry"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/ui"
	"github.com/mudssky/agent-repos/internal/workspace"
)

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
	case "catalog", "list", "status", "plan", "search", "logs", "tree", "agent-repos":
		return true
	case "run":
		return runList
	default:
		return false
	}
}

func isOutputTTY(w io.Writer) bool {
	// Unwrap telemetry.CountingWriter if present via underlying *os.File check or standard os.Stdout.
	if f, ok := w.(*os.File); ok {
		info, err := f.Stat()
		return err == nil && (info.Mode()&os.ModeCharDevice) != 0
	}
	if cw, ok := w.(*telemetry.CountingWriter); ok {
		_ = cw
		// CountingWriter wraps root.OutOrStdout(); check os.Stdout as best-effort when running real CLI.
		if info, err := os.Stdout.Stat(); err == nil {
			return (info.Mode() & os.ModeCharDevice) != 0
		}
	}
	return false
}

// resolveOutputBudget resolves the effective token limit following:
// --max-tokens > AGENT_REPOS_MAX_TOKENS > ui.maxTokens > default (2000 for --json/non-TTY, 0 for TTY).
func resolveOutputBudget(cmd *cobra.Command, maxTokensFlag int, resolved *config.Resolved, asJSON bool, out io.Writer) (int, error) {
	if cmd != nil && cmd.Flags().Changed("max-tokens") {
		if maxTokensFlag < 0 {
			return 0, fmt.Errorf("--max-tokens must be >= 0 (got %d)", maxTokensFlag)
		}
		return maxTokensFlag, nil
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
	if asJSON || !isOutputTTY(out) {
		return DefaultAgentMaxTokens, nil
	}
	return 0, nil
}

func budgetHintsForCommand(action string) []string {
	switch action {
	case "catalog":
		return []string{
			"agent-repos catalog --json --compact",
			"agent-repos catalog @apps --json",
			"agent-repos list --sort recent --limit 20",
			"agent-repos catalog --json --max-tokens 0",
		}
	case "status", "agent-repos":
		return []string{
			"agent-repos status --dirty --json",
			"agent-repos status --sort recent --limit 20 --json",
			"agent-repos status @apps --json",
			"agent-repos status --json --max-tokens 0",
		}
	case "plan":
		return []string{
			"agent-repos plan --dirty --json",
			"agent-repos plan @apps --json",
			"agent-repos plan --json --max-tokens 0",
		}
	case "search":
		return []string{
			"agent-repos search -l <pattern>",
			"agent-repos search @apps -- <pattern>",
			"agent-repos search --max-tokens 0 -- <pattern>",
		}
	case "list":
		return []string{
			"agent-repos list --sort recent --limit 20",
			"agent-repos list @apps",
			"agent-repos list --max-tokens 0",
		}
	case "logs":
		return []string{
			"agent-repos logs --failed",
			"agent-repos logs --limit 10",
			"agent-repos logs --max-tokens 0",
		}
	case "run":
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
