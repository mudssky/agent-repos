package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/mudssky/cli-telemetry/telemetry"
	"github.com/mudssky/cli-telemetry/webui"
	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/clihuman"
	"github.com/mudssky/agent-repos/internal/config"
)

func floatPtr(v float64) *float64 { return &v }

// agentReposDashboardManifest defines the declarative L2 WebUI plugin manifest for agent-repos.
func agentReposDashboardManifest() telemetry.DashboardManifest {
	return telemetry.DashboardManifest{
		Schema:      telemetry.SchemaVersion,
		App:         appName,
		Title:       "agent-repos Workspace Telemetry",
		Description: "Token budget guardrails, scan cache efficiency, item volume, and sort strategies.",
		Cards: []telemetry.MetricCardSpec{
			{
				ID:          "budget_exceeded_rate",
				Title:       "Token 护栏触发率",
				Description: "extra.budget_exceeded == true 占带护栏检测调用的比例",
				ExtraKey:    "budget_exceeded",
				Aggregation: telemetry.AggBoolRate,
				Unit:        "%",
				WarnAbove:   floatPtr(15),
				DangerAbove: floatPtr(35),
			},
			{
				ID:          "cache_hit_rate",
				Title:       "扫描缓存命中率",
				Description: "extra.cache_hit == true 占带缓存统计调用的比例",
				ExtraKey:    "cache_hit",
				Aggregation: telemetry.AggBoolRate,
				Unit:        "%",
				GoodAbove:   floatPtr(60),
			},
			{
				ID:          "avg_item_count",
				Title:       "平均处理条目数",
				Description: "extra.item_count 均值",
				ExtraKey:    "item_count",
				Aggregation: telemetry.AggAvg,
			},
			{
				ID:          "p95_item_count",
				Title:       "P95 条目数",
				Description: "extra.item_count P95",
				ExtraKey:    "item_count",
				Aggregation: telemetry.AggP95,
			},
		},
		Charts: []telemetry.PluginChartSpec{
			{
				ID:       "sort_distribution",
				Title:    "排序策略分布",
				Type:     "bar",
				ExtraKey: "sort",
				Metric:   "count",
				Limit:    8,
			},
		},
		Filters: []telemetry.PluginFilterSpec{
			{
				ID:       "budget_exceeded",
				Label:    "⚠ 仅看护栏超限",
				ExtraKey: "budget_exceeded",
				Value:    "true",
			},
		},
		EventColumns: []telemetry.EventColumnSpec{
			{Key: "item_count", Label: "条目数", Format: "number"},
			{Key: "budget_exceeded", Label: "护栏", Format: "bool_warn"},
		},
	}
}

func statsCommand() *cobra.Command {
	var days int
	var harness string
	var model string
	var serveWeb bool
	var addr string
	var allApps bool
	var clearLogs bool
	var keepDays int

	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Inspect local CLI operation telemetry, token volume, or open the local stats WebUI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			asJSON, _ := cmd.Flags().GetBool("json")
			if clearLogs {
				return runStatsClear(cmd, allApps, keepDays, asJSON)
			}
			if serveWeb {
				return runStatsWeb(cmd, addr, allApps)
			}
			return runStatsReport(cmd, days, harness, model, allApps, asJSON)
		},
	}

	cmd.Flags().IntVar(&days, "days", 30, "lookback window in days (0 = all time)")
	cmd.Flags().StringVar(&harness, "harness", "", "filter stats by caller harness (e.g. claude, codex, omp, cli)")
	cmd.Flags().StringVar(&model, "model", "", "filter stats by caller model")
	cmd.Flags().BoolVar(&serveWeb, "web", false, "start the embedded localhost stats WebUI dashboard")
	cmd.Flags().StringVar(&addr, "addr", "127.0.0.1:4188", "listen address for --web (localhost recommended)")
	cmd.Flags().BoolVar(&allApps, "all-apps", false, "include telemetry from all local CLIs using cli-telemetry Spec v1")
	cmd.Flags().BoolVar(&clearLogs, "clear", false, "prune local telemetry JSONL files older than --keep-days (0 removes all)")
	cmd.Flags().IntVar(&keepDays, "keep-days", 90, "retention window in days used with --clear (0 removes all)")
	return cmd
}

func resolveAgentReposTelemetryDir() (string, error) {
	dir, _, err := telemetry.ResolveAppDir(telemetry.DirOptions{
		App:       appName,
		ConfigDir: config.GlobalTelemetryDir(),
	})
	return dir, err
}

func resolveStatsDirs(allApps bool) (string, []telemetry.AppSource, []string, error) {
	appDir, err := resolveAgentReposTelemetryDir()
	if err != nil {
		return "", nil, nil, err
	}
	if allApps {
		root, err := telemetry.DefaultStateRoot(nil)
		if err != nil {
			return "", nil, nil, err
		}
		sources, err := telemetry.DiscoverSources(telemetry.DiscoverOptions{
			StateRoot: root,
			ExtraDirs: []string{appName + "=" + appDir},
		})
		if err != nil {
			return root, nil, nil, err
		}
		dirs := make([]string, 0, len(sources))
		for _, a := range sources {
			dirs = append(dirs, a.Dir)
		}
		return root, sources, dirs, nil
	}
	sources := []telemetry.AppSource{{
		App:    appName,
		Dir:    appDir,
		Origin: telemetry.OriginDefault,
		Exists: true,
	}}
	return appDir, sources, []string{appDir}, nil
}

func runStatsReport(cmd *cobra.Command, days int, harness, model string, allApps, asJSON bool) error {
	location, sources, dirs, err := resolveStatsDirs(allApps)
	if err != nil {
		return err
	}
	var since time.Time
	if days > 0 {
		since = time.Now().UTC().AddDate(0, 0, -days)
	}
	appFilter := appName
	if allApps {
		appFilter = ""
	}
	events, err := telemetry.ReadEvents(telemetry.ReadOptions{
		Dirs:    dirs,
		App:     appFilter,
		Harness: harness,
		Model:   model,
		Since:   since,
	})
	if err != nil {
		return err
	}
	pluginDir, _ := telemetry.UserPluginsDir(nil)
	summary, bundle := telemetry.SummarizeWithPlugins(sources, events, telemetry.PluginEvalOptions{
		AppFilter: appFilter,
		PluginDir: pluginDir,
		Manifests: map[string]telemetry.DashboardManifest{
			appName: agentReposDashboardManifest(),
		},
	})
	out := cmd.OutOrStdout()
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(summary)
	}
	if summary.TotalEvents == 0 {
		_, err := fmt.Fprintf(out, "No telemetry events found under %s\n", location)
		return err
	}
	fmt.Fprintf(out, "Events: %d  Errors: %d (%.1f%%)  Tokens: %d (P50=%d P95=%d Max=%d)  Latency: P50=%dms P95=%dms\n\n",
		summary.TotalEvents, summary.ErrorEvents, summary.ErrorRate,
		summary.TotalTokens, summary.P50Tokens, summary.P95Tokens, summary.MaxTokens,
		summary.P50DurationMs, summary.P95DurationMs)

	renderStatsBuckets(out, "By Harness", summary.ByHarness, true)
	renderStatsBuckets(out, "By Model", summary.ByModel, true)
	renderStatsBuckets(out, "Top Commands", summary.ByCommand, false)
	if len(summary.PluginCards) > 0 {
		fmt.Fprintf(out, "Plugin Metrics (%s):\n", bundle.Source)
		for _, c := range summary.PluginCards {
			fmt.Fprintf(out, "  - %s: %s\n", c.Title, c.Value)
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "Data dir: %s  (tip: run `agent-repos stats --web` for local dashboard)\n", location)
	return nil
}

func renderStatsBuckets(out interface{ Write([]byte) (int, error) }, title string, items []telemetry.BucketStats, showTopCmd bool) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintln(out, title+":")
	headers := []clihuman.Column{
		{Header: "KEY", Align: clihuman.AlignLeft},
		{Header: "CALLS", Align: clihuman.AlignRight},
		{Header: "ERR%", Align: clihuman.AlignRight},
		{Header: "P95", Align: clihuman.AlignRight},
		{Header: "AVG_TOK", Align: clihuman.AlignRight},
		{Header: "MAX_TOK", Align: clihuman.AlignRight},
	}
	if showTopCmd {
		headers = append(headers, clihuman.Column{Header: "TOP_CMD", Align: clihuman.AlignLeft})
	}
	limit := min(len(items), 15)
	rows := make([][]string, 0, limit)
	for _, b := range items[:limit] {
		row := []string{
			b.Key,
			clihuman.FormatCount(uint64(max(0, b.Count))),
			fmt.Sprintf("%.1f%%", b.ErrorRate),
			clihuman.FormatElapsedMs(uint64(max(0, b.P95DurationMs))),
			fmt.Sprintf("%.0f", b.AvgTokens),
			clihuman.FormatCount(uint64(max(0, b.MaxTokens))),
		}
		if showTopCmd {
			row = append(row, b.TopCommand)
		}
		rows = append(rows, row)
	}
	fmt.Fprintln(out, clihuman.RenderTable(headers, rows, "  "))
	fmt.Fprintln(out)
}

func runStatsWeb(cmd *cobra.Command, addr string, allApps bool) error {
	appDir, err := resolveAgentReposTelemetryDir()
	if err != nil {
		return err
	}
	// Best-effort drop dashboard.json alongside agent-repos logs so standalone
	// `cli-telemetry serve` also renders agent-repos's L2 plugin cards & charts.
	_ = telemetry.WriteDashboardManifest(appDir, agentReposDashboardManifest())

	opts := webui.Options{
		Manifests: map[string]telemetry.DashboardManifest{
			appName: agentReposDashboardManifest(),
		},
	}
	if allApps {
		root, err := telemetry.DefaultStateRoot(nil)
		if err != nil {
			return err
		}
		opts.StateRoot = root
		opts.ExtraDirs = []string{appName + "=" + appDir}
	} else {
		opts.StateRoot = appDir
		opts.ConfigPath = filepath.Join(appDir, ".no-viewer-config")
		opts.RegistryPath = filepath.Join(appDir, ".no-registry")
		opts.ExtraDirs = []string{appName + "=" + appDir}
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(cmd.Context(), "tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           webui.NewHandler(opts),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-cmd.Context().Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	fmt.Fprintf(cmd.OutOrStdout(), "agent-repos stats WebUI listening on http://%s\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runStatsClear(cmd *cobra.Command, allApps bool, keepDays int, asJSON bool) error {
	if keepDays < 0 {
		return fmt.Errorf("--keep-days must be >= 0 (got %d)", keepDays)
	}
	_, sources, _, err := resolveStatsDirs(allApps)
	if err != nil {
		return err
	}
	removed := 0
	now := time.Now()
	for _, source := range sources {
		// A shared directory may also contain months owned by another CLI.
		n, err := telemetry.PruneAppDir(source.Dir, source.App, keepDays, now)
		if err != nil {
			return err
		}
		removed += n
	}
	if asJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
			"removedFiles": removed,
			"keepDays":     keepDays,
		})
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Removed %d telemetry file(s).\n", removed)
	return err
}
