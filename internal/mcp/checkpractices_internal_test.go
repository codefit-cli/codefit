package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// TC13: Go is resolved for practices through its own PracticesCheck flag, never
// through SecurityScan. The real Go entry is copied with the two flags set
// apart; the decision must follow PracticesCheck alone. Resolving through
// SecurityScan flips both rows.
func TestPracticesExposed_FollowsPracticesCheckNotSecurityScan(t *testing.T) {
	goEntry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	rules := goEntry.New(nil).Capability().Practices
	if len(rules.Declared) == 0 {
		t.Fatal("vacuum: go declares no practices rules")
	}

	practicesOnly := goEntry
	practicesOnly.Exposure = registry.Exposure{PracticesCheck: true}
	if !practicesExposed(practicesOnly, rules) {
		t.Error("an entry with PracticesCheck and no SecurityScan must be run for practices")
	}
	securityOnly := goEntry
	securityOnly.Exposure = registry.Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true}
	if practicesExposed(securityOnly, rules) {
		t.Error("an entry with SecurityScan and no PracticesCheck must NOT be run for practices")
	}
	// The defensive half: the flag with no declared rule is never run, even if
	// the registry lock were bypassed — it would answer an empty clean result.
	noRules := rules
	noRules.Declared = nil
	if practicesExposed(practicesOnly, noRules) {
		t.Error("an entry whose provider declares no practices rule must NOT be run, whatever its flag")
	}
}

// floodProject writes n library files, each with a panic (PRAC-005, medium) and
// an empty interface (PRAC-003), and n test files with a panic (info), so the
// declared order has several severities, rules and files to sort.
func floodProject(t *testing.T, n int) string {
	t.Helper()
	root := t.TempDir()
	for i := range n {
		dir := filepath.Join(root, fmt.Sprintf("pkg%02d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		lib := fmt.Sprintf("package pkg%02d\n\nfunc F(v interface{}) {\n\tpanic(v)\n}\n", i)
		test := fmt.Sprintf("package pkg%02d\n\nfunc g() {\n\tpanic(1)\n}\n", i)
		if err := os.WriteFile(filepath.Join(dir, "lib.go"), []byte(lib), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "lib_test.go"), []byte(test), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TC14: a response over its budget withholds the TAIL in the declared order,
// keeps the complete per-rule and per-severity counts and the score over every
// finding, fits the budget, and says what it withheld and how to narrow.
func TestCheckPractices_BudgetWithholdsTheTailAndKeepsTheCounts(t *testing.T) {
	root := floodProject(t, 12)
	req := CheckPracticesRequest{Root: root, Language: "go"}

	full, err := handleCheckPracticesBudgeted(req, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	total := len(full.Findings)
	if total != 36 || full.Budget.Withheld != 0 {
		t.Fatalf("unbounded run: %d findings, withheld %d; want 36 and 0", total, full.Budget.Withheld)
	}
	// The declared order: severity, then rule, file, line.
	for i := 1; i < total; i++ {
		a, b := full.Findings[i-1], full.Findings[i]
		key := func(f PracticesFinding) string {
			return fmt.Sprintf("%d|%s|%s|%06d", severityOrder[f.Severity], f.ID, f.File, f.Line)
		}
		if key(a) > key(b) {
			t.Fatalf("findings out of the declared order at %d: %s before %s", i, key(a), key(b))
		}
	}
	if full.Findings[0].Severity != findings.SeverityMedium || full.Findings[total-1].Severity != findings.SeverityInfo {
		t.Fatalf("want medium first and info last; got %s … %s", full.Findings[0].Severity, full.Findings[total-1].Severity)
	}

	fullBytes, _ := json.Marshal(full)
	budget := len(fullBytes) / 2
	cut, err := handleCheckPracticesBudgeted(req, budget)
	if err != nil {
		t.Fatal(err)
	}
	cutBytes, _ := json.Marshal(cut)
	if len(cutBytes) > budget {
		t.Errorf("the cut response is %d bytes, over its %d-byte budget", len(cutBytes), budget)
	}
	r, w := cut.Budget.Rendered, cut.Budget.Withheld
	if w == 0 || r == 0 || r+w != total || len(cut.Findings) != r {
		t.Fatalf("budget = %+v with %d findings rendered; want a non-empty prefix and a non-empty tail summing to %d", cut.Budget, len(cut.Findings), total)
	}
	for i := range cut.Findings {
		if cut.Findings[i].Fingerprint != full.Findings[i].Fingerprint {
			t.Fatalf("rendered finding %d is not the %d-th of the declared order: the cut must withhold the TAIL", i, i)
		}
	}
	if !slices.Equal(mapPairs(cut.Counts.ByRule), mapPairs(full.Counts.ByRule)) ||
		!slices.Equal(mapPairs(cut.Counts.BySeverity), mapPairs(full.Counts.BySeverity)) || cut.Counts.Total != total {
		t.Errorf("counts changed under the cut: %+v, want %+v", cut.Counts, full.Counts)
	}
	if *cut.Score != *full.Score {
		t.Errorf("score under the cut = %d, want %d (computed over every finding)", *cut.Score, *full.Score)
	}
	if cut.Baseline.New != full.Baseline.New {
		t.Errorf("the baseline block counts every finding: %d under the cut, %d unbounded", cut.Baseline.New, full.Baseline.New)
	}
	for _, want := range []string{fmt.Sprintf("%d of %d findings", w, total), "withheld", "`changed_files`", "`ordering`"} {
		if !strings.Contains(cut.Budget.Note, want) {
			t.Errorf("budget note must say %q; got %q", want, cut.Budget.Note)
		}
	}
	if cut.Budget.Ordering != practicesOrdering || cut.Budget.Bytes != budget {
		t.Errorf("budget must declare its ordering and bytes; got %+v", cut.Budget)
	}
	t.Logf("unbounded %d bytes; budget %d: rendered %d, withheld %d, %d bytes", len(fullBytes), budget, r, w, len(cutBytes))
}

func mapPairs(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, fmt.Sprintf("%s=%d", k, v))
	}
	slices.Sort(out)
	return out
}
