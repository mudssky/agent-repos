package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type repoResult struct {
	Path       string `json:"path"`
	Operation  string `json:"operation"`
	Status     string `json:"status"` // succeeded, failed, skipped, not_run
	BeforeHead string `json:"beforeHead,omitempty"`
	AfterHead  string `json:"afterHead,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Error      string `json:"error,omitempty"`
}

type stateDrift struct {
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Reason   string `json:"reason"`
}

type executionReport struct {
	Action       string       `json:"action"`
	Success      bool         `json:"success"`
	Error        string       `json:"error,omitempty"`
	Drift        []stateDrift `json:"drift,omitempty"`
	Results      []repoResult `json:"results"`
	Repositories []repository `json:"repositories,omitempty"`
}

// reportedError marks an error whose structured JSON report has already been written to stdout.
type reportedError struct {
	err error
}

func (e reportedError) Error() string { return e.err.Error() }
func (e reportedError) Unwrap() error { return e.err }

func repoFingerprint(r repository) string {
	h := sha256.New()
	fmt.Fprintf(h, "v1\x00%s\x00%s\x00%t\x00%s\x00%s\x00%s\x00%d\x00%d\x00%s\x00%d\x00%t\x00%s",
		r.Path, r.Kind, r.Missing, r.Branch, r.Head, r.Upstream,
		r.Ahead, r.Behind, r.Operation, r.Conflicts, r.PointerChanged, r.index)
	return "rfp1:" + hex.EncodeToString(h.Sum(nil))[:16]
}

func workspaceFingerprint(repos []repository) string {
	h := sha256.New()
	h.Write([]byte("v1\x00"))
	for _, r := range repos {
		fmt.Fprintf(h, "%s=%s\x00", r.Path, repoFingerprint(r))
	}
	return "fp1:" + hex.EncodeToString(h.Sum(nil))[:16]
}

func repoFingerprintMap(repos []repository) map[string]string {
	m := make(map[string]string, len(repos))
	for _, r := range repos {
		m[r.Path] = repoFingerprint(r)
	}
	return m
}

func verifyExpectedState(repos []repository, expected []string) ([]stateDrift, error) {
	if len(expected) == 0 {
		return nil, nil
	}
	byPath := repoFingerprintMap(repos)
	wholeActual := workspaceFingerprint(repos)
	var drifts []stateDrift
	for _, raw := range expected {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, "fp1:") {
			if token != wholeActual {
				drifts = append(drifts, stateDrift{
					Path:     "*",
					Expected: token,
					Actual:   wholeActual,
					Reason:   "workspace state changed since plan",
				})
			}
			continue
		}
		p, want, ok := strings.Cut(token, "=")
		if !ok || p == "" || !strings.HasPrefix(want, "rfp1:") {
			return nil, fmt.Errorf("invalid --expect-state %q: expected fp1:<hash> or <path>=rfp1:<hash>", raw)
		}
		norm := normalizeSelector(p)
		actual, exists := byPath[norm]
		if !exists {
			drifts = append(drifts, stateDrift{
				Path:     norm,
				Expected: want,
				Actual:   "",
				Reason:   "repository not in selected scope",
			})
			continue
		}
		if actual != want {
			drifts = append(drifts, stateDrift{
				Path:     norm,
				Expected: want,
				Actual:   actual,
				Reason:   "repository head, branch, or staged index changed since plan",
			})
		}
	}
	if len(drifts) > 0 {
		var paths []string
		for _, d := range drifts {
			paths = append(paths, d.Path)
		}
		return drifts, fmt.Errorf("state drift detected in %s; re-run plan before executing", strings.Join(paths, ", "))
	}
	return nil, nil
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func (l language) renderExecutionReport(out io.Writer, report executionReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	if len(report.Drift) > 0 {
		fmt.Fprintln(out, l.text("State drift detected (aborted before writing):", "检测到状态变化（已在写入前中止）："))
		for _, d := range report.Drift {
			fmt.Fprintf(out, "  ! %s  %s\n", d.Path, d.Reason)
		}
	}
	if len(report.Results) == 0 {
		return nil
	}
	for _, res := range report.Results {
		if res.Status == "skipped" {
			continue
		}
		mark := "•"
		switch res.Status {
		case "succeeded":
			mark = "✓"
		case "failed":
			mark = "✗"
		case "not_run":
			mark = "-"
		}
		detail := res.Status
		if res.Commit != "" {
			detail += " " + shortSHA(res.Commit)
		} else if res.AfterHead != "" && res.AfterHead != res.BeforeHead {
			detail += " " + shortSHA(res.BeforeHead) + "->" + shortSHA(res.AfterHead)
		}
		if res.Error != "" {
			detail += ": " + res.Error
		}
		fmt.Fprintf(out, "  %s %-20s %-12s %s\n", mark, res.Path, res.Operation, detail)
	}
	return nil
}

func isReportedError(err error) bool {
	var re reportedError
	return errors.As(err, &re)
}
