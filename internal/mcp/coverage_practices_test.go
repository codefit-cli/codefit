package mcp_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/coverage"
	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// TestHandleCoverage_Go_DeclaredPracticesAreServedAsRunByCheckPractices asks
// codefit-coverage for go what it covers, through the real handler and the real
// Go provider, and checks the answer about the four practices rules the
// provider implements.
//
// Since slice S3 those rules ARE run — by codefit-check-practices, and by
// nothing else: codefit-scan-all does not run the practices sensor yet. Each id
// stays an entry of its own (ids are append-only), served as deterministic,
// and its claim names the one tool that runs it and says scan-all does NOT, so
// an agent never reads a clean scan-all as having checked it
// (docs/specs/practices-dimension.md R7 point 9). This is the rewrite of the
// test that served them as not run while no tool ran them.
func TestHandleCoverage_Go_DeclaredPracticesAreServedAsRunByCheckPractices(t *testing.T) {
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
			t.Errorf("%s is gone from the go coverage index — ids are append-only", id)
			continue
		}
		if e.Status != coverage.StatusDeterministic {
			t.Errorf("%s is served as %q: codefit-check-practices runs it, so it must be %q", id, e.Status, coverage.StatusDeterministic)
		}
		for _, want := range []string{id, "run by codefit-check-practices", "codefit-scan-all does NOT run it"} {
			if !strings.Contains(e.Claim, want) {
				t.Errorf("%s's claim must say %q on its own entry; got: %s", id, want, e.Claim)
			}
		}
		if strings.Contains(e.Claim, "no codefit tool runs") {
			t.Errorf("%s's claim still says no tool runs it: %s", id, e.Claim)
		}
		if len(e.Claim) > coverage.MaxClaimBytes {
			t.Errorf("%s's claim is %d bytes, over the %d-byte cap", id, len(e.Claim), coverage.MaxClaimBytes)
		}
		t.Logf("%s claim: %d bytes (cap %d)", id, len(e.Claim), coverage.MaxClaimBytes)
	}

	// The prose an agent gets when it asks for the entry by id says the same
	// thing: the scan-all statement cannot be lost between index and detail.
	if len(resp.Detail) != len(declared) {
		t.Fatalf("asked for %d practices entries by id, got %d back (unrecognized: %v)", len(declared), len(resp.Detail), resp.Unrecognized)
	}
	for _, d := range resp.Detail {
		if !strings.Contains(coverage.ProseOf(d), "codefit-scan-all does NOT run it") {
			t.Errorf("%s's full prose drops the scan-all statement: %s", d.ID, coverage.ProseOf(d))
		}
	}

	// Previous behaviour kept: the security rules stay deterministic with their
	// own claims, which never mention codefit-check-practices.
	for _, id := range capability.Security.Declared {
		e, ok := byID[id]
		if !ok || e.Status != coverage.StatusDeterministic {
			t.Errorf("security rule %s must stay deterministic; got %+v (present=%v)", id, e, ok)
		}
		if strings.Contains(e.Claim, "codefit-check-practices") {
			t.Errorf("security rule %s's claim names the practices tool: %s", id, e.Claim)
		}
	}
	// And the excluded PRAC-004 stays not_covered.
	if e, ok := byID["PRAC-004"]; !ok || e.Status != coverage.StatusNotCovered {
		t.Errorf("PRAC-004 must stay not_covered; got %+v (present=%v)", e, ok)
	}
}
