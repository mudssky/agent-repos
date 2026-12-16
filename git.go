package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func exists(name string) bool {
	_, err := os.Lstat(name)
	return !errors.Is(err, os.ErrNotExist)
}

// Avoid ambient Git variables redirecting operations to a different worktree.
func git(dir string, args ...string) (string, error) {
	return gitContext(context.Background(), dir, args...)
}

func gitContext(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false"}, args...)...)
	cmd.Dir = dir
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(k) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY":
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	if _, limited := ctx.Deadline(); limited {
		cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
		cmd.WaitDelay = time.Second
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: git %s: %w %s", dir, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

func noMatch(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func submodules(dir string) (map[string]child, error) {
	result := map[string]child{}
	file := filepath.Join(dir, ".gitmodules")
	if !exists(file) {
		return result, nil
	}
	if stat, err := os.Lstat(file); err != nil || !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid %s", file)
	}
	data, err := git(dir, "config", "-z", "--file", ".gitmodules", "--get-regexp", `^submodule\..*\.(path|branch|update)$`)
	if noMatch(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	byName := map[string]child{}
	for _, record := range strings.Split(strings.TrimSuffix(data, "\x00"), "\x00") {
		key, value, ok := strings.Cut(record, "\n")
		if !ok {
			return nil, fmt.Errorf("invalid .gitmodules entry in %s", dir)
		}
		i := strings.LastIndexByte(key, '.')
		name, attr := key[:i], key[i+1:]
		c := byName[name]
		c.module = name
		switch attr {
		case "path":
			c.path = value
		case "branch":
			c.branch = value
		case "update":
			c.skip = value == "none"
		}
		byName[name] = c
	}
	for key, c := range byName {
		if c.path == "" {
			return nil, fmt.Errorf("%s: missing path", key)
		}
		if _, ok := result[c.path]; ok {
			return nil, fmt.Errorf("duplicate submodule %q", c.path)
		}
		override, err := git(dir, "config", "--local", "--get", key+".update")
		if err == nil {
			c.skip = override == "none"
		} else if !noMatch(err) {
			return nil, err
		}
		if !c.skip {
			if branch, err := git(dir, "config", "--local", "--get", key+".branch"); err == nil {
				c.branch = branch
			} else if !noMatch(err) {
				return nil, err
			}
		}
		result[c.path] = c
	}
	return result, nil
}

func checkout(dir string) error {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	actual, err := os.Stat(top)
	if err != nil {
		return err
	}
	expected, err := os.Stat(dir)
	if err != nil || !os.SameFile(actual, expected) {
		return fmt.Errorf("%s is not a Git worktree root", dir)
	}
	return nil
}

func checkOrigin(dir, url string) error {
	if err := checkout(dir); err != nil {
		return err
	}
	if url != "" {
		origin, err := git(dir, "config", "--get", "remote.origin.url")
		if err != nil || strings.TrimSuffix(origin, ".git") != strings.TrimSuffix(url, ".git") {
			return fmt.Errorf("%s: origin differs from manifest; refusing to use this checkout", dir)
		}
	}
	return nil
}

func (r *repository) inspect() error {
	if err := checkOrigin(r.dir, r.url); err != nil {
		return err
	}
	if r.url != "" {
		r.originURL = r.url
	} else if origin, err := git(r.dir, "config", "--get", "remote.origin.url"); err == nil {
		r.originURL = strings.TrimSpace(origin)
	}
	data, err := git(r.dir, "status", "--branch", "--ahead-behind", "--porcelain=v2", "--ignore-submodules=all", "-unormal", "-z")
	if err != nil {
		return err
	}
	if data != "" {
		records := strings.Split(strings.TrimSuffix(data, "\x00"), "\x00")
		for i := 0; i < len(records); i++ {
			line := records[i]
			switch {
			case strings.HasPrefix(line, "# branch.head "):
				r.Branch = strings.TrimPrefix(line, "# branch.head ")
			case strings.HasPrefix(line, "# branch.oid "):
				r.Head = strings.TrimPrefix(line, "# branch.oid ")
			case strings.HasPrefix(line, "# branch.upstream "):
				r.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
			case strings.HasPrefix(line, "# branch.ab "):
				if _, err := fmt.Sscanf(line, "# branch.ab +%d -%d", &r.Ahead, &r.Behind); err != nil {
					return err
				}
			case strings.HasPrefix(line, "u "):
				// Count below, including unmerged gitlinks hidden by status.
			case strings.HasPrefix(line, "1 "):
				r.Changes++
				if parts := strings.SplitN(line, " ", 9); len(parts) == 9 && len(parts[1]) == 2 && parts[1][1] != '.' {
					r.unstaged = append(r.unstaged, parts[8])
				}
			case strings.HasPrefix(line, "2 "):
				r.Changes++
				if parts := strings.SplitN(line, " ", 10); len(parts) == 10 && len(parts[1]) == 2 && parts[1][1] != '.' {
					r.unstaged = append(r.unstaged, parts[9])
				}
				// Porcelain v2 -z follows rename/copy entries with a NUL-terminated origPath.
				i++
			case strings.HasPrefix(line, "? "):
				r.Changes++
				r.untracked = append(r.untracked, strings.TrimPrefix(line, "? "))
			case line != "" && !strings.HasPrefix(line, "#"):
				r.Changes++
			}
		}
	}
	// A changed gitlink is not a file edit. A staged pointer still blocks sync.
	staged, err := git(r.dir, "diff", "--cached", "--raw", "--no-abbrev", "-z", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if staged != "" {
		r.index = staged
		fields := strings.Split(strings.TrimSuffix(staged, "\x00"), "\x00")
		if len(fields)%2 != 0 {
			return errors.New("invalid Git index output")
		}
		for i := 1; i < len(fields); i += 2 {
			if strings.HasSuffix(fields[i-1], " U") {
				r.ConflictFiles = append(r.ConflictFiles, fields[i])
			} else {
				r.StagedFiles = append(r.StagedFiles, fields[i])
			}
		}
	}
	r.Staged = len(r.StagedFiles) > 0
	r.Conflicts = len(r.ConflictFiles)
	dir, err := git(r.dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if exists(filepath.Join(dir, name)) {
			r.Operation = name
			break
		}
	}
	return nil
}
