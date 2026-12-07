package report

import (
	"path/filepath"
	"strings"
	"testing"

	"fbmon/internal/core"
)

// TestRecordedScenarios replays every recorded fault scenario (SPEC §12,
// testdata/report) and checks the top verdict the scenario must give.
func TestRecordedScenarios(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "report", "*.json.gz"))
	if len(files) == 0 {
		t.Skip("no recorded scenarios")
	}
	for _, p := range files {
		name := strings.TrimSuffix(filepath.Base(p), ".json.gz")
		t.Run(name, func(t *testing.T) {
			f, fix := loadFixture(t, name)
			res, err := NewEngine(f.st, f.cfg, core.SystemClock, quietLog()).Evaluate(f.ctx, Scope{Kind: "range", From: fix.From, To: fix.To})
			if err != nil {
				t.Fatal(err)
			}
			got := topID(res)
			if got != fix.Expect {
				for _, v := range res.Verdicts {
					t.Logf("%s %s %.2f %s", v.Rule, v.Status, v.Confidence, v.Summary)
				}
				t.Fatalf("%s: top verdict %q, want %q", fix.Note, got, fix.Expect)
			}
			t.Logf("%s: %s %.2f %s", name, got, res.Top.Confidence, res.Top.Summary)
		})
	}
}
