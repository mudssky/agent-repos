// Synced from modules/modules/cli-human/go; edit upstream and re-sync.

package clihuman

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type conformanceFixtures struct {
	FormatBytes []struct {
		Input    uint64 `json:"input"`
		Expected string `json:"expected"`
	} `json:"format_bytes"`
	FormatCount []struct {
		Input    uint64 `json:"input"`
		Expected string `json:"expected"`
	} `json:"format_count"`
	FormatDurationSecs []struct {
		Input    float64 `json:"input"`
		Expected string  `json:"expected"`
	} `json:"format_duration_secs"`
	FormatElapsedMs []struct {
		Input    uint64 `json:"input"`
		Expected string `json:"expected"`
	} `json:"format_elapsed_ms"`
	FormatPercent []struct {
		Part     uint64 `json:"part"`
		Total    uint64 `json:"total"`
		Expected string `json:"expected"`
	} `json:"format_percent"`
	DisplayWidth []struct {
		Input    string `json:"input"`
		Expected int    `json:"expected"`
	} `json:"display_width"`
	TruncateDisplay []struct {
		Input    string `json:"input"`
		MaxWidth int    `json:"max_width"`
		Expected string `json:"expected"`
	} `json:"truncate_display"`
}

func verifyConformanceFixtures(t *testing.T, fixturePath string) {
	t.Helper()
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		return
	}
	var fx conformanceFixtures
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal conformance fixtures: %v", err)
	}
	for _, tc := range fx.FormatBytes {
		if got := FormatBytes(tc.Input); got != tc.Expected {
			t.Errorf("FormatBytes(%d) = %q, want %q", tc.Input, got, tc.Expected)
		}
	}
	for _, tc := range fx.FormatCount {
		if got := FormatCount(tc.Input); got != tc.Expected {
			t.Errorf("FormatCount(%d) = %q, want %q", tc.Input, got, tc.Expected)
		}
	}
	for _, tc := range fx.FormatDurationSecs {
		if got := FormatDurationSecs(tc.Input); got != tc.Expected {
			t.Errorf("FormatDurationSecs(%v) = %q, want %q", tc.Input, got, tc.Expected)
		}
	}
	for _, tc := range fx.FormatElapsedMs {
		if got := FormatElapsedMs(tc.Input); got != tc.Expected {
			t.Errorf("FormatElapsedMs(%d) = %q, want %q", tc.Input, got, tc.Expected)
		}
	}
	for _, tc := range fx.FormatPercent {
		if got := FormatPercent(tc.Part, tc.Total); got != tc.Expected {
			t.Errorf("FormatPercent(%d,%d) = %q, want %q", tc.Part, tc.Total, got, tc.Expected)
		}
	}
	for _, tc := range fx.DisplayWidth {
		if got := DisplayWidth(tc.Input); got != tc.Expected {
			t.Errorf("DisplayWidth(%q) = %d, want %d", tc.Input, got, tc.Expected)
		}
	}
	for _, tc := range fx.TruncateDisplay {
		if got := TruncateDisplay(tc.Input, tc.MaxWidth); got != tc.Expected {
			t.Errorf("TruncateDisplay(%q,%d) = %q, want %q", tc.Input, tc.MaxWidth, got, tc.Expected)
		}
	}
}

func TestConformanceAndTable(t *testing.T) {
	// 在源仓内运行时自动加载 Spec v1 一致性向量；被复制到宿主仓时同样可执行基础断言
	verifyConformanceFixtures(t, filepath.Join("..", "spec", "v1", "conformance", "fixtures.json"))

	// 内置最小自包含断言（拷入任意宿主仓即可直接跑通）
	if got := FormatBytes(5_693_767); got != "5.43 MB" {
		t.Fatalf("FormatBytes = %q", got)
	}
	if got := FormatDimensions(1600, 1600); got != "1600×1600" {
		t.Fatalf("FormatDimensions = %q", got)
	}
	if got := FormatDimensions(0, 800); got != "-" {
		t.Fatalf("FormatDimensions zero = %q", got)
	}
	table := RenderTable(
		[]Column{
			{Header: "来源", Align: AlignLeft},
			{Header: "大小", Align: AlignRight},
		},
		[][]string{
			{"embedded", "522.8 MB"},
			{"外置", "6.8 MB"},
		},
		"  ",
	)
	if !strings.Contains(table, "embedded  522.8 MB") || !strings.Contains(table, "外置        6.8 MB") {
		t.Fatalf("unexpected CJK table alignment:\n%s", table)
	}
}
