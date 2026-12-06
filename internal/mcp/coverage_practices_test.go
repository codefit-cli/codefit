package mcp_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/coverage"
	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// TestHandleCoverage_Go_DeclaredPracticesAreServedAsNotRun asks codefit-coverage
// for go what it covers, through the real handler and the real Go provider, and
// checks the answer about the four practices rules the provider implements.
//
// The rules are implemented (Capability().Practices.Declared says so, and that
// is true, ADR 0064), but no production path runs them: there is no practices
// sensor and no registered tool calls AnalyzePractices. Serving them as
// deterministic told an agent a clean scan had checked them. Each one must stay
// an entry of its own (ids are append-only), served as not_covered, with a claim
// that says it is implemented and that nothing runs it.
func TestHandleCoverage_Go_DeclaredPracticesAreServedAsNotRun(t *testing.T) {
	entry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	capability := entry.New(nil).Capability()
	declared := capability.Practices.Declared
	if len(declared) == 0 {
		t.Fatal("vacuum: go declares no practices rules, so every check below would pass over nothing")
	}

	resp := coverageOf(t, mcp.CoverageRequest{Language: "go", Detail: declared})
	byID := indexByID(resp)
	for _, id := range declared {
		e, ok := byID[id]
		if !ok {
			t.Errorf("%s is gone from the go coverage index — ids are append-only; it must stay, as not_covered", id)
			continue
		}
		if e.Status != coverage.StatusNotCovered {
			t.Errorf("%s is served as %q: no tool runs practices rules, so it must be %q", id, e.Status, coverage.StatusNotCovered)
		}
		for _, want := range []string{id, "implemented in the go provider", "NOT run", "no codefit tool runs practices rules"} {
			if !strings.Contains(e.Claim, want) {
				t.Errorf("%s's claim must say %q on its own entry; got: %s", id, want, e.Claim)
			}
		}
		if len(e.Claim) > coverage.MaxClaimBytes {
			t.Errorf("%s's claim is %d bytes, over the %d-byte cap", id, len(e.Claim), coverage.MaxClaimBytes)
		}
		t.Logf("%s claim: %d bytes (cap %d)", id, len(e.Claim), coverage.MaxClaimBytes)
	}

	// The prose an agent gets when it asks for the entry by id says the same
	// thing: the "not run" statement cannot be lost between index and detail.
	if len(resp.Detail) != len(declared) {
		t.Fatalf("asked for %d practices entries by id, got %d back (unrecognized: %v)", len(declared), len(resp.Detail), resp.Unrecognized)
	}
	for _, d := range resp.Detail {
		if !strings.Contains(coverage.ProseOf(d), "NOT run") {
			t.Errorf("%s's full prose drops the \"NOT run\" statement: %s", d.ID, coverage.ProseOf(d))
		}
	}

	// The other side of the same fact: the security rules ARE run (the security
	// sensor, scan-security, scan-all), so they stay deterministic. Without this,
	// an answer that moved every rule to not_covered would pass the loop above.
	for _, id := range capability.Security.Declared {
		if e, ok := byID[id]; !ok || e.Status != coverage.StatusDeterministic {
			t.Errorf("security rule %s must stay deterministic; got %+v (present=%v)", id, e, ok)
		}
	}
}
