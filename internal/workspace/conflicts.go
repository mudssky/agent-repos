package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

var (
	conflictMarker = regexp.MustCompile(`(?m)^(<{7}|={7}|>{7}|\|{7})`)
	//nolint:gocritic // multiline (?m) anchors each conflict delimiter at start of line
	conflictBlock = regexp.MustCompile(`(?ms)^<<<<<<< [^\n]*\n.*?^=======\r?\n.*?^>>>>>>> [^\n]*(?:\n|$)`)
)

type conflictEdit struct {
	dir, file, path, head, stages, source, result string
	mode                                          os.FileMode
}

func readConflict(r Repository, file string) (conflictEdit, error) {
	e := conflictEdit{dir: r.Dir, file: file, path: filepath.Join(r.Dir, file), head: r.Head}
	if config.Sensitive.MatchString(file) || file == ".gitmodules" || !filepath.IsLocal(file) {
		return e, errors.New("unsupported or sensitive conflict path")
	}
	if parent := filepath.Dir(file); parent != "." {
		if err := manifest.CheckPath(r.Dir, filepath.ToSlash(parent)); err != nil {
			return e, err
		}
	}
	stages, err := gitx.Git(r.Dir, "ls-files", "-u", "-z", "--", file)
	if err != nil {
		return e, err
	}
	e.stages = stages
	var ours, theirs bool
	for entry := range strings.SplitSeq(strings.TrimSuffix(stages, "\x00"), "\x00") {
		meta, name, _ := strings.Cut(entry, "\t")
		if name != file || !strings.HasPrefix(meta, "100") {
			return e, errors.New("expected a regular file conflict")
		}
		ours = ours || strings.HasSuffix(meta, " 2")
		theirs = theirs || strings.HasSuffix(meta, " 3")
	}
	info, err := os.Lstat(e.path)
	if err != nil || !ours || !theirs || !info.Mode().IsRegular() || info.Size() > config.MaxInput {
		return e, errors.New("expected a small, two-sided text conflict")
	}
	data, err := os.ReadFile(e.path)
	if err != nil {
		return e, err
	}
	e.source, e.mode = string(data), info.Mode().Perm()
	if strings.ContainsRune(e.source, 0) || !utf8.Valid(data) {
		return e, errors.New("binary conflict")
	}
	return e, nil
}

func (e *conflictEdit) resolve(a config.AgentConfig, note string) error {
	blocks := conflictBlock.FindAllString(e.source, -1)
	if len(blocks) == 0 || conflictMarker.MatchString(conflictBlock.ReplaceAllString(e.source, "")) {
		return errors.New("expected standard Git conflict markers")
	}
	for _, block := range blocks {
		if len(conflictMarker.FindAllString(block, -1)) != 3 {
			return errors.New("nested or nonstandard conflict")
		}
	}
	input, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	answer, err := a.Ask(e.dir, config.ResolvePrompt, note, string(input))
	if err != nil {
		return err
	}
	var parts []string
	if len(answer) > config.MaxInput || !utf8.ValidString(answer) || json.Unmarshal([]byte(answer), &parts) != nil || len(parts) != len(blocks) {
		return errors.New("invalid conflict response")
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" || strings.ContainsRune(part, 0) || conflictMarker.MatchString(part) {
			return errors.New("unsafe conflict replacement")
		}
	}
	// The model never chooses a file path or edits text outside a conflict block.
	i := 0
	e.result = conflictBlock.ReplaceAllStringFunc(e.source, func(block string) string {
		text := strings.TrimSuffix(strings.ReplaceAll(parts[i], "\r\n", "\n"), "\n")
		i++
		if strings.HasSuffix(block, "\n") {
			text += "\n"
		}
		if strings.Contains(block, "\r\n") {
			text = strings.ReplaceAll(text, "\n", "\r\n")
		}
		return text
	})
	return nil
}

func (e *conflictEdit) apply() error {
	head, err := gitx.Git(e.dir, "rev-parse", "HEAD")
	if err != nil || head != e.head {
		return errors.New("HEAD changed during conflict resolution")
	}
	now, err := readConflict(Repository{Dir: e.dir}, e.file)
	if err != nil || now.stages != e.stages || now.source != e.source || now.mode != e.mode {
		return errors.New("conflict changed during resolution")
	}
	// Replacing a file avoids writing through a hard link.
	f, err := os.CreateTemp(filepath.Dir(e.path), ".agent-repos-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(e.result)
	if err = errors.Join(err, f.Chmod(e.mode), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), e.path); err != nil {
		return err
	}
	if _, err := gitx.Git(e.dir, "add", "--", e.file); err != nil {
		return err
	}
	stages, err := gitx.Git(e.dir, "ls-files", "-u", "-z", "--", e.file)
	if err != nil || stages != "" {
		return errors.New("unmerged entries remain")
	}
	return nil
}

// ResolveConflicts uses the configured external resolveCommand to merge two-sided text conflicts and stage them.
func ResolveConflicts(root string, repos []Repository, note string) error {
	a, err := config.LoadAgent(root, "resolve")
	if err != nil {
		return err
	}
	if len(a.Args) == 0 {
		return fmt.Errorf("no resolveCommand configured; use prompt or configure resolveCommand in %s", config.LocalName)
	}
	var edits []conflictEdit
	for _, r := range repos {
		for _, file := range r.ConflictFiles {
			e, err := readConflict(r, file)
			if err != nil {
				return fmt.Errorf("%s %q: %w", r.Path, file, err)
			}
			edits = append(edits, e)
		}
	}
	for i := range edits {
		if err := edits[i].resolve(a, note); err != nil {
			return fmt.Errorf("%q: %w", edits[i].file, err)
		}
	}
	for _, e := range edits {
		if err := e.apply(); err != nil {
			return fmt.Errorf("%q: %w", e.file, err)
		}
	}
	return nil
}
