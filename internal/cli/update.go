package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/ui"
)

func updateCommand() *cobra.Command {
	var check bool
	cmd := &cobra.Command{Use: "update", Short: "Check or install the latest stable GitHub release", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		rel, err := ops.LatestRelease(&http.Client{Timeout: 20 * time.Second})
		if err != nil {
			return err
		}
		install := !check && rel.Newer()
		if install {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			target, err := filepath.EvalSymlinks(exe)
			if err != nil {
				return err
			}
			if err := rel.Install(&http.Client{Timeout: 15 * time.Minute}, target); err != nil {
				return err
			}
		}
		l := ui.CommandLanguage(cmd)
		out := cmd.OutOrStdout()
		if jsonMode, _ := cmd.Flags().GetBool("json"); jsonMode {
			return json.NewEncoder(out).Encode(map[string]any{"current": ops.Version, "latest": rel.Tag, "updated": install, "available": rel.Newer() && !install})
		}
		switch {
		case install:
			fmt.Fprintf(out, l.T("update.updated"), ops.Version, rel.Tag)
		case rel.Newer():
			fmt.Fprintf(out, l.T("update.available"), ops.Version, rel.Tag)
		default:
			fmt.Fprintf(out, l.T("update.up_to_date"), ops.Version)
		}
		return nil
	}}
	cmd.Flags().BoolVar(&check, "check", false, "check only, without installing")
	return cmd
}
