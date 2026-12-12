package golang_test

import (
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// TestPracticeNewRuleSeverities pins the natural severity of the rules added
// with the Go rule set. These severities are the spec's PROPOSAL, pending the
// owner's decision (docs/specs/practices-dimension.md, "The Go rule set"), so
// they are pinned in this one test only: changing one is this test, one const
// in practices.go and the docs that name it.
func TestPracticeNewRuleSeverities(t *testing.T) {
	for _, c := range []struct {
		id, src string
		want    findings.Severity
	}{
		{"PRAC-006", "package lib\nimport \"os\"\nfunc F() { os.Exit(1) }\n", findings.SeverityLow},
		{"PRAC-007", "package lib\nimport \"net/http\"\nfunc F(u string) { _, _ = http.Get(u) }\n", findings.SeverityMedium},
		{"PRAC-008", "package lib\nimport \"net/http\"\nfunc F() { _ = http.ListenAndServe(\":80\", nil) }\n", findings.SeverityMedium},
	} {
		if got := firstWithID(t, analyzePractices(t, "x.go", c.src), c.id).Severity; got != c.want {
			t.Errorf("%s severity = %s, want %s (the spec's proposal)", c.id, got, c.want)
		}
	}
}
