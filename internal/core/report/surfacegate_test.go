package report_test

import (
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/report"
	"github.com/codefit-cli/codefit/internal/core/surface"
)

// SurfaceGate is the gate the baseline records (ADR 0091). It must be the SAME
// gate the endpoint buckets are built from, never a second implementation: a
// record that disagreed with the bucket would reopen items the buckets call
// clean, or miss the ones they call actionable. So each case is checked against
// the concern AggregateEndpoints builds from the same item.
func TestSurfaceGate_IsTheGateTheBucketsUse(t *testing.T) {
	cases := []struct {
		name      string
		item      findings.SurfaceItem
		wantGated bool
		wantGap   bool
	}{
		{"authz with a guard whose result is used", findings.SurfaceItem{Category: "authz",
			StructuralFacts: map[string]bool{"known_authz_detected": true, "authz_result_used": true}}, true, false},
		{"authz with no guard", findings.SurfaceItem{Category: "authz",
			StructuralFacts: map[string]bool{"known_authz_detected": false}}, true, true},
		{"authz with a discarded guard result", findings.SurfaceItem{Category: "authz",
			StructuralFacts: map[string]bool{"known_authz_detected": true, "authz_result_used": false}}, true, true},
		{"authz with the guard key absent (Go, no helper registered)", findings.SurfaceItem{Category: "authz",
			StructuralFacts: map[string]bool{"authz_denial_response_detected": true}}, true, true},
		{"idor with a local access", findings.SurfaceItem{Category: "idor",
			StructuralFacts: map[string]bool{"local_access_detected": true}}, true, true},
		{"idor at the frontier", findings.SurfaceItem{Category: "idor",
			StructuralFacts: map[string]bool{"local_access_detected": false}}, true, false},
		{"overfetch with select", findings.SurfaceItem{Category: "overfetch",
			StructuralFacts: map[string]bool{"field_limiting_detected": true}}, true, false},
		{"overfetch without select", findings.SurfaceItem{Category: "overfetch",
			StructuralFacts: map[string]bool{"field_limiting_detected": false}}, true, true},
		{"nplus1 (always an efficiency gap)", findings.SurfaceItem{Category: "nplus1"}, true, true},
		// Negative fixtures: categories with NO gate notion. Reason: the endpoint
		// buckets never classify them by a gap, so there is no "no gap → gap"
		// transition to record; the baseline keeps its previous behaviour for them
		// (declared in COVERAGE.md).
		{"db schema category", findings.SurfaceItem{Category: string(surface.CategoryDBFKNoIndex)}, false, false},
		{"unknown category", findings.SurfaceItem{Category: "something-else"}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.item.File, tc.item.Line, tc.item.Fingerprint = "a.ts", 3, "fp"
			gated, gap := report.SurfaceGate(tc.item)
			if gated != tc.wantGated || gap != tc.wantGap {
				t.Errorf("SurfaceGate = (gated %v, gap %v), want (%v, %v)", gated, gap, tc.wantGated, tc.wantGap)
			}
			eps := report.AggregateEndpoints(nil, []findings.SurfaceItem{tc.item})
			if len(eps) != 1 || len(eps[0].Concerns) != 1 {
				t.Fatalf("fixture: want one endpoint with one concern, got %+v", eps)
			}
			if got := eps[0].Concerns[0].Actionable; got != gap {
				t.Errorf("the bucket's concern says actionable=%v but SurfaceGate says gap=%v — two gates", got, gap)
			}
		})
	}
}
