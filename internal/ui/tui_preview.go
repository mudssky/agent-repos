package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	previewDebounceInterval = 90 * time.Millisecond
	previewCommitLimit      = 8
	previewFileLimit        = 20
	previewTimeout          = 4 * time.Second
)

type repoPreviewData struct {
	Path       string
	Head       string
	IsDir      bool
	DirEntries []string
	Files      []string
	Commits    []string
	Scripts    []string
	LoadedAt   time.Time
	Err        string
}

type previewDebounceMsg struct {
	seq  int
	path string
}

type previewLoadedMsg struct {
	seq  int
	data repoPreviewData
}

type gitToolDoneMsg struct {
	path string
	err  error
}

type repoRescanMsg struct {
	path string
	repo workspace.Repository
	err  error
}

type repoSyncMsg struct {
	path   string
	report workspace.ExecutionReport
	err    error
}

type workspaceSyncMsg struct {
	report workspace.ExecutionReport
	err    error
}

type repoInitMsg struct {
	path string
	err  error
}

// schedulePreview schedules a debounced asynchronous preview fetch for the selected repository.
func (m *Dashboard) schedulePreview(r *workspace.Repository) tea.Cmd {
	if r == nil || r.Dir == "" || r.Missing || r.IsLazyUncloned() {
		return nil
	}
	if m.previewCache != nil {
		if cached, ok := m.previewCache[r.Path]; ok && cached.Head == r.Head && !cached.LoadedAt.IsZero() {
			return nil
		}
	}
	m.previewSeq++
	seq := m.previewSeq
	repoPath := r.Path
	return tea.Tick(previewDebounceInterval, func(time.Time) tea.Msg {
		return previewDebounceMsg{seq: seq, path: repoPath}
	})
}

func loadRepoPreviewCmd(seq int, r workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), previewTimeout)
		defer cancel()
		data := fetchRepoPreviewData(ctx, r)
		return previewLoadedMsg{seq: seq, data: data}
	}
}

func fetchRepoPreviewData(ctx context.Context, r workspace.Repository) repoPreviewData {
	data := repoPreviewData{
		Path:     r.Path,
		Head:     r.Head,
		IsDir:    r.IsDirLink(),
		LoadedAt: time.Now(),
	}
	if r.Dir == "" || r.Missing {
		return data
	}
	if r.IsDirLink() {
		data.DirEntries = fetchDirPreviewEntries(r.Dir, previewFileLimit)
		return data
	}
	if raw, err := gitx.GitReadContext(ctx, r.Dir, "status", "--porcelain=v1", "-z"); err == nil && raw != "" {
		data.Files = parsePreviewStatusFiles(raw, previewFileLimit)
	}
	if logOut, err := gitx.GitReadContext(ctx, r.Dir, "log", "-n", strconv.Itoa(previewCommitLimit), "--oneline"); err == nil && strings.TrimSpace(logOut) != "" {
		for line := range strings.SplitSeq(strings.TrimSpace(logOut), "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				data.Commits = append(data.Commits, trimmed)
			}
		}
	}
	if scripts, err := manifest.EffectiveScripts(r.Dir); err == nil && len(scripts) > 0 {
		names := make([]string, 0, len(scripts))
		for k := range scripts {
			names = append(names, k)
		}
		sort.Strings(names)
		data.Scripts = names
	}
	return data
}

func fetchDirPreviewEntries(dir string, limit int) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs, files []string
	for _, e := range entries {
		name := e.Name()
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		if isDir {
			sub, subErr := os.ReadDir(filepath.Join(dir, name))
			if subErr == nil {
				dirs = append(dirs, fmt.Sprintf("%s/ (%d)", name, len(sub)))
			} else {
				dirs = append(dirs, name+"/")
			}
		} else {
			files = append(files, name)
		}
	}
	sort.Strings(dirs)
	sort.Strings(files)
	all := make([]string, 0, len(dirs)+len(files))
	all = append(all, dirs...)
	all = append(all, files...)
	if limit > 0 && len(all) > limit {
		rest := len(all) - limit
		all = append(all[:limit], fmt.Sprintf("… (+%d)", rest))
	}
	return all
}

func parsePreviewStatusFiles(raw string, limit int) []string {
	entries := strings.Split(raw, "\x00")
	var files []string
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		xy, file := e[:2], e[3:]
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
		files = append(files, fmt.Sprintf("%s %s", xy, file))
		if limit > 0 && len(files) >= limit {
			break
		}
	}
	return files
}

type repoFetchMsg struct {
	path string
	err  error
}

type repoPushMsg struct {
	path string
	err  error
}

// buildGitToolCommand builds an exec.Cmd for launching an external Git TUI (default lazygit)
// against dir. When the default tool is absent from PATH, it falls back gracefully through
// gitui -> tig -> interactive subshell ($SHELL) so pressing 'g' always works out of the box.
func buildGitToolCommand(toolArgs []string, dir string) (*exec.Cmd, string, error) {
	isDefault := len(toolArgs) == 0 || (len(toolArgs) == 1 && strings.TrimSpace(toolArgs[0]) == config.DefaultTUIGitTool)
	if len(toolArgs) == 0 {
		toolArgs = []string{config.DefaultTUIGitTool}
	}
	if cmd, label, ok := tryLookPathGitTool(toolArgs, dir); ok {
		return cmd, label, nil
	}
	if isDefault {
		for _, fallback := range []string{"gitui", "tig"} {
			if cmd, label, ok := tryLookPathGitTool([]string{fallback}, dir); ok {
				return cmd, label, nil
			}
		}
		if cmd, label, err := buildRepoShellCommand(dir); err == nil {
			return cmd, label + " (fallback)", nil
		}
	}
	bin := toolArgs[0]
	return nil, bin, fmt.Errorf("%s not found in PATH (install lazygit/gitui or configure tui.gitTool in %s)", bin, config.LocalName)
}

func tryLookPathGitTool(toolArgs []string, dir string) (*exec.Cmd, string, bool) {
	bin := strings.TrimSpace(toolArgs[0])
	if bin == "" {
		return nil, "", false
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return nil, "", false
	}
	args := append([]string(nil), toolArgs[1:]...)
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(bin), ".exe"))
	switch base {
	case "lazygit":
		args = append(args, "-p", dir)
	case "gitui":
		args = append(args, "-d", dir)
	}
	cmd := exec.CommandContext(context.Background(), resolved, args...)
	cmd.Dir = dir
	return cmd, base, true
}

func buildRepoShellCommand(dir string) (*exec.Cmd, string, error) {
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		if runtime.GOOS == "windows" {
			shell = "powershell"
		} else {
			shell = "sh"
		}
	}
	resolved, err := exec.LookPath(shell)
	if err != nil {
		return nil, shell, err
	}
	cmd := exec.CommandContext(context.Background(), resolved) //nolint:gosec // interactive user shell resolved via LookPath
	cmd.Dir = dir
	return cmd, filepath.Base(resolved), nil
}

func fetchSingleRepoCmd(r workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := gitx.GitContext(ctx, r.Dir, "fetch", "--prune", "origin")
		return repoFetchMsg{path: r.Path, err: err}
	}
}

func pushSingleRepoCmd(r workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := gitx.GitContext(ctx, r.Dir, "push")
		return repoPushMsg{path: r.Path, err: err}
	}
}

func rescanSingleRepoCmd(r workspace.Repository, timeout time.Duration) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		var cancel context.CancelFunc
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		updated := r
		if r.IsDirLink() {
			info, statErr := os.Stat(r.Dir)
			updated.Missing = r.Dir == "" || statErr != nil || !info.IsDir()
			updated.ScanDeferred = false
			updated.ScanCached = false
			return repoRescanMsg{path: r.Path, repo: updated}
		}
		updated.Missing = !gitx.Exists(filepath.Join(r.Dir, ".git"))
		updated.ScanDeferred = false
		updated.ScanCached = false
		if updated.Missing {
			return repoRescanMsg{path: r.Path, repo: updated}
		}
		err := updated.InspectContext(ctx)
		return repoRescanMsg{path: r.Path, repo: updated, err: err}
	}
}

func syncSingleRepoCmd(r workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		rep, err := workspace.SyncSkipBlockedWithOptions(ctx, []workspace.Repository{r}, workspace.SyncSkipBlockedOptions{
			AllRepos: []workspace.Repository{r},
		})
		return repoSyncMsg{path: r.Path, report: rep, err: err}
	}
}

func syncWorkspaceSkipBlockedCmd(allRepos []workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		opRepos := workspace.FilterOperationalRepos(allRepos)
		rep, err := workspace.SyncSkipBlockedWithOptions(ctx, opRepos, workspace.SyncSkipBlockedOptions{
			AllRepos: allRepos,
		})
		return workspaceSyncMsg{report: rep, err: err}
	}
}

func initSingleRepoCmd(root string, r workspace.Repository) tea.Cmd {
	return func() tea.Msg {
		child := manifest.Child{
			Path:   r.Path,
			URL:    r.EffectiveURL(),
			Branch: r.Target,
		}
		err := workspace.Initialize(root, child)
		return repoInitMsg{path: r.Path, err: err}
	}
}
