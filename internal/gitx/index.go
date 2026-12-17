package gitx

import (
	"bufio"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// GitStateStamp captures cheap filesystem metadata for a repository's HEAD, active ref,
// and index without spawning a git subprocess.
type GitStateStamp struct {
	HeadContent   string `json:"headContent,omitempty"`
	HeadOID       string `json:"headOid,omitempty"`
	HeadModUnix   int64  `json:"headModUnix,omitempty"`
	HeadSize      int64  `json:"headSize,omitempty"`
	RefModUnix    int64  `json:"refModUnix,omitempty"`
	RefSize       int64  `json:"refSize,omitempty"`
	PackedModUnix int64  `json:"packedModUnix,omitempty"`
	PackedSize    int64  `json:"packedSize,omitempty"`
	IndexModUnix  int64  `json:"indexModUnix,omitempty"`
	IndexSize     int64  `json:"indexSize,omitempty"`
}

// Equal reports whether two GitStateStamps represent the same lightweight .git state.
func (s GitStateStamp) Equal(other GitStateStamp) bool {
	return s == other
}

// ReadGitStateStamp reads lightweight HEAD, active ref, packed-refs, and index metadata
// using filesystem stat/read calls only (zero git subprocess calls).
func ReadGitStateStamp(worktreeDir string) (GitStateStamp, bool) {
	gitDir := ResolveGitDir(worktreeDir)
	if gitDir == "" {
		return GitStateStamp{}, false
	}
	var st GitStateStamp
	headPath := filepath.Join(gitDir, "HEAD")
	headInfo, err := os.Stat(headPath)
	if err != nil || !headInfo.Mode().IsRegular() {
		return GitStateStamp{}, false
	}
	st.HeadModUnix = headInfo.ModTime().UnixNano()
	st.HeadSize = headInfo.Size()

	headBytes, err := os.ReadFile(headPath)
	if err != nil {
		return GitStateStamp{}, false
	}
	headContent := strings.TrimSpace(string(headBytes))
	st.HeadContent = headContent

	populateHeadRefStamp(gitDir, headContent, &st)

	if idxInfo, ierr := os.Stat(filepath.Join(gitDir, "index")); ierr == nil && idxInfo.Mode().IsRegular() {
		st.IndexModUnix = idxInfo.ModTime().UnixNano()
		st.IndexSize = idxInfo.Size()
	}
	return st, true
}

func populateHeadRefStamp(gitDir, headContent string, st *GitStateStamp) {
	refName, ok := strings.CutPrefix(headContent, "ref:")
	if !ok {
		if isValidGitOID(headContent) {
			st.HeadOID = headContent
		}
		return
	}
	refName = strings.TrimSpace(refName)
	if refName == "" || !strings.HasPrefix(refName, "refs/") || !filepath.IsLocal(filepath.FromSlash(refName)) {
		return
	}
	commonDir := resolveGitCommonDir(gitDir)
	root, err := os.OpenRoot(commonDir)
	if err != nil {
		return
	}
	defer root.Close()

	relRef := filepath.FromSlash(refName)
	if refInfo, rerr := root.Stat(relRef); rerr == nil && refInfo.Mode().IsRegular() {
		st.RefModUnix = refInfo.ModTime().UnixNano()
		st.RefSize = refInfo.Size()
		st.HeadOID = readRootRefOID(root, relRef)
	}
	if pInfo, perr := root.Stat("packed-refs"); perr == nil && pInfo.Mode().IsRegular() {
		st.PackedModUnix = pInfo.ModTime().UnixNano()
		st.PackedSize = pInfo.Size()
		if st.HeadOID == "" {
			st.HeadOID = lookupPackedRef(filepath.Join(commonDir, "packed-refs"), refName)
		}
	}
}

func readRootRefOID(root *os.Root, relRef string) string {
	f, err := root.Open(relRef)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return ""
	}
	oid := strings.TrimSpace(string(b))
	if !isValidGitOID(oid) {
		return ""
	}
	return oid
}

func resolveGitCommonDir(gitDir string) string {
	commondirFile := filepath.Join(gitDir, "commondir")
	data, err := os.ReadFile(commondirFile)
	if err != nil {
		return gitDir
	}
	rel := strings.TrimSpace(string(data))
	if rel == "" {
		return gitDir
	}
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel)
	}
	return filepath.Clean(filepath.Join(gitDir, rel))
}

func lookupPackedRef(packedPath, refName string) string {
	f, err := os.Open(packedPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == refName && isValidGitOID(fields[0]) {
			return fields[0]
		}
	}
	return ""
}

func isValidGitOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// ResolveGitDir locates the .git directory for worktreeDir using fast filesystem
// inspection only (zero git subprocess calls). It supports standard repositories,
// Git worktrees, and submodules whose .git entry is a "gitdir: <path>" text file.
// Returns an empty string when worktreeDir has no readable .git entry.
func ResolveGitDir(worktreeDir string) string {
	if strings.TrimSpace(worktreeDir) == "" {
		return ""
	}
	dotGit := filepath.Join(worktreeDir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	if !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return ""
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(worktreeDir, target)
	}
	return filepath.Clean(target)
}

// IndexFileSize returns the byte size of worktreeDir's Git index file (.git/index),
// or 0 if it cannot be determined. Used as a lightweight proxy for repository size
// in LPT scan scheduling and large-repository diagnostics.
func IndexFileSize(worktreeDir string) int64 {
	gitDir := ResolveGitDir(worktreeDir)
	if gitDir == "" {
		return 0
	}
	info, err := os.Stat(filepath.Join(gitDir, "index"))
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}
