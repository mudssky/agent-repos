package links

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mudssky/agent-repos/internal/gitx"
)

const (
	excludeBeginMarker = "# BEGIN agent-repos managed links"
	excludeEndMarker   = "# END agent-repos managed links"
)

func resolveInfoExcludePath(root string) (string, error) {
	return resolveInfoExcludePathContext(context.Background(), root)
}

func resolveInfoExcludePathContext(ctx context.Context, root string) (string, error) {
	file, err := gitx.GitReadContext(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(file); err == nil && !info.Mode().IsRegular() {
		return "", errors.New("unsafe Git info/exclude")
	}
	return file, nil
}

// syncManagedExcludes updates the fenced managed-links section in .git/info/exclude so
// local runtime directory links never dirty tracked .gitignore or workspace git status.
func syncManagedExcludes(root string, mountedKeys []string) error {
	file, err := resolveInfoExcludePath(root)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next := renderManagedExcludes(string(data), mountedKeys)
	if next == string(data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(next), 0o600)
}

func readManagedExcludesContext(ctx context.Context, root string) ([]string, error) {
	file, err := resolveInfoExcludePathContext(ctx, root)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var out []string
	inBlock := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == excludeBeginMarker {
			inBlock = true
			continue
		}
		if line == excludeEndMarker {
			inBlock = false
			continue
		}
		if inBlock && line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, strings.TrimPrefix(line, "/"))
		}
	}
	return out, nil
}

func renderManagedExcludes(existing string, mountedKeys []string) string {
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	var kept []string
	inBlock := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == excludeBeginMarker {
			inBlock = true
			continue
		}
		if trimmed == excludeEndMarker {
			inBlock = false
			continue
		}
		if !inBlock {
			kept = append(kept, raw)
		}
	}
	// Trim trailing empty lines before re-appending managed block cleanly.
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

	keys := uniqueSorted(mountedKeys)
	if len(keys) == 0 {
		if len(kept) == 0 {
			return ""
		}
		return strings.Join(kept, "\n") + "\n"
	}

	if len(kept) > 0 {
		kept = append(kept, "")
	}
	kept = append(kept, excludeBeginMarker)
	for _, k := range keys {
		kept = append(kept, "/"+k)
	}
	kept = append(kept, excludeEndMarker)
	return strings.Join(kept, "\n") + "\n"
}

func uniqueSorted(items []string) []string {
	seen := make(map[string]bool, len(items))
	var out []string
	for _, item := range items {
		k := strings.TrimSpace(item)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pruneEmptyParentDirs removes empty intermediate directories created for a link key
// walking upward from filepath.Dir(linkPath) without ever touching workspace root.
func pruneEmptyParentDirs(root, linkPath string) {
	cleanRoot := filepath.Clean(root)
	cur := filepath.Dir(filepath.Clean(linkPath))
	for cur != cleanRoot && cur != "." && cur != filepath.Dir(cur) {
		rel, err := filepath.Rel(cleanRoot, cur)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return
		}
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(cur); err != nil {
			return
		}
		cur = filepath.Dir(cur)
	}
}
