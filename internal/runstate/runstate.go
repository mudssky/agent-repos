package runstate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudssky/agent-repos/internal/diag"
	"github.com/mudssky/agent-repos/internal/gitx"
)

const (
	// StateVersion is the schema version stored in state.json.
	StateVersion = 1
	// DefaultKeepRuns is the default number of recent runs kept by auto-pruning.
	DefaultKeepRuns = 20
	// DefaultMaxAge is the default retention window for historical runs.
	DefaultMaxAge = 14 * 24 * time.Hour

	StatusPending   = "pending"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusTimedOut  = "timed_out"
	StatusCanceled  = "canceled"
	StatusSkipped   = "skipped"
)

// RepoState captures checkpoint and job-log metadata for a single repository in a run.
type RepoState struct {
	Path        string   `json:"path"`
	Dir         string   `json:"dir,omitempty"`
	Command     []string `json:"command,omitempty"`
	Status      string   `json:"status"`
	ExitCode    int      `json:"exitCode"`
	DurationMs  int64    `json:"durationMs,omitempty"`
	StartedAt   string   `json:"startedAt,omitempty"`
	FinishedAt  string   `json:"finishedAt,omitempty"`
	LogFile     string   `json:"logFile,omitempty"`
	Error       string   `json:"error,omitempty"`
	SkipReason  string   `json:"skipReason,omitempty"`
	Head        string   `json:"head,omitempty"`
	DirtyDigest string   `json:"dirtyDigest,omitempty"`
}

// RunState is persisted to ~/.local/state/agent-repos/runs/<run-id>/state.json.
type RunState struct {
	Version     int         `json:"version"`
	RunID       string      `json:"runId"`
	Kind        string      `json:"kind"` // "exec" or "run"
	Workspace   string      `json:"workspace"`
	Script      string      `json:"script,omitempty"`
	Command     []string    `json:"command,omitempty"`
	Signature   string      `json:"signature"`
	AllowExit   []int       `json:"allowExit,omitempty"`
	Concurrency int         `json:"concurrency"`
	StartedAt   time.Time   `json:"startedAt"`
	UpdatedAt   time.Time   `json:"updatedAt"`
	FinishedAt  *time.Time  `json:"finishedAt,omitempty"`
	ResumedFrom string      `json:"resumedFrom,omitempty"`
	Repos       []RepoState `json:"repos"`
}

// RetentionPolicy governs automatic and manual pruning of run history.
type RetentionPolicy struct {
	Keep   int
	MaxAge time.Duration
}

// PruneResult summarizes removed historical run directories.
type PruneResult struct {
	DryRun      bool     `json:"dryRun"`
	Removed     int      `json:"removed"`
	Kept        int      `json:"kept"`
	FreedBytes  int64    `json:"freedBytes"`
	RemovedRuns []string `json:"removedRuns,omitempty"`
}

// RepoFinish holds the final status fields written when a repository finishes execution.
type RepoFinish struct {
	Status      string
	ExitCode    int
	DurationMs  int64
	LogFile     string
	Error       string
	SkipReason  string
	Head        string
	DirtyDigest string
}

// StateDir resolves the XDG state directory for agent-repos.
// Priority: AGENT_REPOS_STATE_DIR > XDG_STATE_HOME/agent-repos > platform default (~/.local/state/agent-repos).
func StateDir() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AGENT_REPOS_STATE_DIR")); override != "" {
		return filepath.Abs(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "agent-repos"), nil
	}
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "agent-repos", "state"), nil
		}
		if cache, err := os.UserCacheDir(); err == nil {
			return filepath.Join(cache, "agent-repos", "state"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "agent-repos"), nil
}

// RunsDir returns the directory storing per-run checkpoints and job logs.
func RunsDir() (string, error) {
	base, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "runs"), nil
}

// ParseMaxAge parses retention durations including day ("14d") and week ("2w") suffixes,
// standard Go durations ("24h"), or "0"/"off" to disable age-based pruning.
func ParseMaxAge(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return DefaultMaxAge, nil
	}
	if s == "0" || s == "off" || s == "none" {
		return 0, nil
	}
	if base, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(base)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid maxAge %q (expected e.g. 14d, 2w, 24h, or 0)", raw)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	if base, ok := strings.CutSuffix(s, "w"); ok {
		n, err := strconv.Atoi(base)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid maxAge %q (expected e.g. 14d, 2w, 24h, or 0)", raw)
		}
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid maxAge %q (expected e.g. 14d, 2w, 24h, or 0)", raw)
	}
	return d, nil
}

// NewRunID generates a chronologically sortable, collision-resistant run identifier.
func NewRunID(now time.Time) string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// ComputeSignature computes a deterministic SHA-256 fingerprint of a run's command shape
// so --resume / --retry-failed refuses to mix incompatible commands.
func ComputeSignature(kind, script string, command []string, allowExit []int) string {
	codes := append([]int(nil), allowExit...)
	slices.Sort(codes)
	payload := struct {
		Kind      string   `json:"kind"`
		Script    string   `json:"script,omitempty"`
		Command   []string `json:"command,omitempty"`
		AllowExit []int    `json:"allowExit,omitempty"`
	}{
		Kind:      kind,
		Script:    script,
		Command:   command,
		AllowExit: codes,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte(kind + "\x00" + script + "\x00" + strings.Join(command, "\x00"))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RepoFingerprint captures the current HEAD revision and working-tree status digest for dir.
// It is used to detect whether a previously succeeded repository changed before --resume.
func RepoFingerprint(ctx context.Context, dir string) (string, string) {
	if dir == "" || !gitx.Exists(dir) {
		return "", ""
	}
	head, err := gitx.GitContext(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		head = ""
	}
	status, err := gitx.GitContext(ctx, dir, "status", "--porcelain=v1")
	if err != nil {
		return strings.TrimSpace(head), ""
	}
	sum := sha256.Sum256([]byte(status))
	return strings.TrimSpace(head), hex.EncodeToString(sum[:])
}

// SanitizeRepoLogName converts a workspace-relative repository path into a safe log filename.
func SanitizeRepoLogName(repoPath string) string {
	if repoPath == "" || repoPath == "." {
		return "_root.log"
	}
	var b strings.Builder
	needsHash := false
	for _, r := range repoPath {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == '/' || r == '\\':
			b.WriteString("__")
		default:
			b.WriteByte('_')
			needsHash = true
		}
	}
	name := strings.Trim(b.String(), ".")
	if name == "" {
		name = "repo"
		needsHash = true
	}
	if len(name) > 100 {
		name = name[:100]
		needsHash = true
	}
	if needsHash {
		sum := sha256.Sum256([]byte(repoPath))
		name += "-" + hex.EncodeToString(sum[:3])
	}
	return name + ".log"
}

// IsResumable reports whether a recorded run has incomplete or failed repositories.
func IsResumable(st RunState) bool {
	if st.FinishedAt == nil {
		return true
	}
	for _, r := range st.Repos {
		switch r.Status {
		case StatusPending, StatusRunning, StatusFailed, StatusTimedOut, StatusCanceled:
			return true
		}
	}
	return false
}

// NeedsRetry reports whether a recorded repository status should be re-run by --retry-failed.
func NeedsRetry(status string) bool {
	switch status {
	case StatusFailed, StatusTimedOut, StatusRunning, StatusCanceled:
		return true
	default:
		return false
	}
}

// Recorder atomically persists run state checkpoints and per-repo log files.
type Recorder struct {
	mu      sync.Mutex
	runsDir string
	runDir  string
	logsDir string
	state   RunState
}

// NewRecorder creates the run directory and atomically writes the initial state.json.
func NewRecorder(runsDir string, initial RunState) (*Recorder, error) {
	now := time.Now().UTC()
	if initial.RunID == "" {
		initial.RunID = NewRunID(now)
	}
	if initial.Version == 0 {
		initial.Version = StateVersion
	}
	if initial.StartedAt.IsZero() {
		initial.StartedAt = now
	}
	initial.UpdatedAt = now
	if initial.Workspace != "" {
		if abs, err := filepath.Abs(initial.Workspace); err == nil {
			initial.Workspace = abs
		}
	}

	runDir := filepath.Join(runsDir, initial.RunID)
	logsDir := filepath.Join(runDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return nil, fmt.Errorf("create run state dir: %w", err)
	}
	rec := &Recorder{
		runsDir: runsDir,
		runDir:  runDir,
		logsDir: logsDir,
		state:   initial,
	}
	if err := rec.writeLocked(); err != nil {
		return nil, err
	}
	diag.Logger().Debug("run_state_initialized",
		slog.String("run_id", initial.RunID),
		slog.String("run_dir", runDir),
		slog.Int("repo_count", len(initial.Repos)),
	)
	return rec, nil
}

// RunID returns the active run identifier.
func (r *Recorder) RunID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.RunID
}

// RunDir returns the directory storing this run's state.json and logs.
func (r *Recorder) RunDir() string {
	return r.runDir
}

// SyncLogWriter serializes concurrent writes (e.g. stdout + stderr) to a per-repo log file.
type SyncLogWriter struct {
	mu   sync.Mutex
	file *os.File
}

// Write appends bytes safely to the underlying log file.
func (w *SyncLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Write(p)
}

// Close closes the underlying log file.
func (w *SyncLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.file.Close()
}

// OpenRepoLog creates a 0600 log file for repoPath and writes header if non-empty.
func (r *Recorder) OpenRepoLog(repoPath, header string) (*SyncLogWriter, string, error) {
	logPath := filepath.Join(r.logsDir, SanitizeRepoLogName(repoPath))
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("open repo log %s: %w", logPath, err)
	}
	if header != "" {
		if _, err := f.WriteString(header); err != nil {
			_ = f.Close()
			return nil, "", err
		}
	}
	return &SyncLogWriter{file: f}, logPath, nil
}

// MarkRunning transitions repository idx to running and atomically checkpoints state.json.
func (r *Recorder) MarkRunning(idx int, logFile, head, dirtyDigest string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if idx < 0 || idx >= len(r.state.Repos) {
		return nil
	}
	now := time.Now().UTC()
	r.state.Repos[idx].Status = StatusRunning
	r.state.Repos[idx].StartedAt = now.Format(time.RFC3339)
	if logFile != "" {
		r.state.Repos[idx].LogFile = logFile
	}
	if head != "" {
		r.state.Repos[idx].Head = head
	}
	if dirtyDigest != "" {
		r.state.Repos[idx].DirtyDigest = dirtyDigest
	}
	r.state.UpdatedAt = now
	return r.writeLocked()
}

// MarkFinished records final execution metadata for repository idx and atomically checkpoints state.json.
func (r *Recorder) MarkFinished(idx int, fin RepoFinish) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if idx < 0 || idx >= len(r.state.Repos) {
		return nil
	}
	now := time.Now().UTC()
	repo := &r.state.Repos[idx]
	repo.Status = fin.Status
	repo.ExitCode = fin.ExitCode
	repo.DurationMs = fin.DurationMs
	repo.FinishedAt = now.Format(time.RFC3339)
	if fin.LogFile != "" {
		repo.LogFile = fin.LogFile
	}
	repo.Error = fin.Error
	repo.SkipReason = fin.SkipReason
	if fin.Head != "" {
		repo.Head = fin.Head
	}
	if fin.DirtyDigest != "" {
		repo.DirtyDigest = fin.DirtyDigest
	}
	r.state.UpdatedAt = now
	return r.writeLocked()
}

// Finalize stamps finishedAt, persists state.json, and enforces retention pruning.
func (r *Recorder) Finalize(policy RetentionPolicy) (PruneResult, error) {
	r.mu.Lock()
	now := time.Now().UTC()
	r.state.FinishedAt = &now
	r.state.UpdatedAt = now
	err := r.writeLocked()
	runID := r.state.RunID
	runsDir := r.runsDir
	r.mu.Unlock()
	if err != nil {
		return PruneResult{}, err
	}
	pruned, pruneErr := Prune(runsDir, policy, runID, false)
	if pruneErr != nil {
		diag.Logger().Warn("run_state_prune_failed", slog.String("error", pruneErr.Error()))
	}
	return pruned, nil
}

func (r *Recorder) writeLocked() error {
	raw, err := json.MarshalIndent(r.state, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return gitx.AtomicWriteFile(filepath.Join(r.runDir, "state.json"), raw, 0o600)
}

// ReadRunState reads a single state.json file from disk.
func ReadRunState(file string) (RunState, error) {
	raw, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return RunState{}, err
	}
	var st RunState
	if err := json.Unmarshal(raw, &st); err != nil {
		return RunState{}, fmt.Errorf("parse %s: %w", file, err)
	}
	return st, nil
}

// ListRuns loads all recorded runs sorted newest-first, optionally filtered to workspaceRoot.
func ListRuns(runsDir, workspaceRoot string) ([]RunState, error) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []RunState{}, nil
		}
		return nil, err
	}
	wantRoot := ""
	if strings.TrimSpace(workspaceRoot) != "" {
		if abs, aerr := filepath.Abs(workspaceRoot); aerr == nil {
			wantRoot = abs
		} else {
			wantRoot = filepath.Clean(workspaceRoot)
		}
	}

	runs := make([]RunState, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		st, rerr := ReadRunState(filepath.Join(runsDir, entry.Name(), "state.json"))
		if rerr != nil {
			continue
		}
		if wantRoot != "" && filepath.Clean(st.Workspace) != filepath.Clean(wantRoot) {
			continue
		}
		runs = append(runs, st)
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].StartedAt.Equal(runs[j].StartedAt) {
			return runs[i].StartedAt.After(runs[j].StartedAt)
		}
		return runs[i].RunID > runs[j].RunID
	})
	return runs, nil
}

// LoadRun resolves a run reference ("", "last", exact run ID, or unique prefix).
func LoadRun(runsDir, ref, workspaceRoot string) (RunState, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == "last" {
		runs, err := ListRuns(runsDir, workspaceRoot)
		if err != nil {
			return RunState{}, err
		}
		if len(runs) == 0 {
			return RunState{}, errors.New("no recorded runs found for this workspace")
		}
		return runs[0], nil
	}

	exactFile := filepath.Join(runsDir, filepath.Base(trimmed), "state.json")
	if filepath.Base(trimmed) == trimmed && gitx.Exists(exactFile) {
		return ReadRunState(exactFile)
	}

	all, err := ListRuns(runsDir, "")
	if err != nil {
		return RunState{}, err
	}
	var matches []RunState
	for _, st := range all {
		if strings.HasPrefix(st.RunID, trimmed) {
			matches = append(matches, st)
		}
	}
	switch len(matches) {
	case 0:
		return RunState{}, fmt.Errorf("run %q not found", trimmed)
	case 1:
		return matches[0], nil
	default:
		return RunState{}, fmt.Errorf("run prefix %q is ambiguous (%d matches)", trimmed, len(matches))
	}
}

func dirSizeBytes(dir string) int64 {
	var total int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// Prune removes historical run directories exceeding policy.Keep or older than policy.MaxAge.
// protectRunID is never deleted even if policy.Keep is 0.
func Prune(runsDir string, policy RetentionPolicy, protectRunID string, dryRun bool) (PruneResult, error) {
	runs, err := ListRuns(runsDir, "")
	if err != nil {
		return PruneResult{}, err
	}
	now := time.Now().UTC()
	res := PruneResult{DryRun: dryRun}
	kept := 0
	for _, st := range runs {
		if st.RunID == protectRunID {
			kept++
			continue
		}
		overKeep := policy.Keep > 0 && kept >= policy.Keep
		overAge := policy.MaxAge > 0 && now.Sub(st.StartedAt) > policy.MaxAge
		if !overKeep && !overAge {
			kept++
			continue
		}
		runDir := filepath.Join(runsDir, st.RunID)
		res.FreedBytes += dirSizeBytes(runDir)
		res.Removed++
		res.RemovedRuns = append(res.RemovedRuns, st.RunID)
		if !dryRun {
			if err := os.RemoveAll(runDir); err != nil {
				return res, err
			}
		}
	}
	res.Kept = kept
	return res, nil
}
