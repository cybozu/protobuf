package main

import (
	"strings"
	"testing"
	"time"
)

func TestRenderReport(t *testing.T) {
	d := reportData{
		GoLineFrom: "1.25.5", GoLineTo: "1.26.0",
		Rows: []reportRow{
			{Name: "go line", From: "1.25.5", To: "1.26.0", Evidence: evidence{Published: time.Date(2026, 8, 19, 0, 0, 0, 0, time.UTC), DateOnly: true, Source: sourceGoRelease}},
			{Name: "golang.org/x/text", From: "v0.36.0", To: "v0.44.0", Evidence: evidence{Published: ago(1000 * time.Hour), Source: sourceGitCommit}},
		},
		Transitive: []reportRow{{Name: "go.yaml.in/yaml/v3", To: "v3.0.5", Evidence: evidence{Published: ago(1000 * time.Hour), Source: sourceGoProxy}}},
		Held:       []heldUpdate{{Name: "bufbuild/buf", Version: "v1.76.0", Reason: "too new"}},
		GoSumAdded: 2, Generated: 4, Formatted: []string{"a.proto", "b.proto"}, RunURL: "https://example.com/run",
	}
	got := renderReport(d)
	for _, want := range []string{
		"Users of this module need Go 1.26.0 or later",
		"| `go line` | 1.25.5 | 1.26.0 | 2026-08-19 |",
		"| `go.yaml.in/yaml/v3` | (none) | v3.0.5 |",
		"- `golang.org/x/text@v0.44.0` (git-commit)",
		"- `go.yaml.in/yaml/v3@v3.0.5` (go-proxy)",
		"- `bufbuild/buf@v1.76.0`: too new",
		"go.sum: 2 added, 0 removed",
		"generated `*.pb.go` files: 4 changed",
		"`buf format`, with the same tokens and comment text: `a.proto`, `b.proto`",
		"[preparation run](https://example.com/run)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(renderReport(reportData{}), "IMPORTANT") {
		t.Error("no go line change, no warning")
	}
}
