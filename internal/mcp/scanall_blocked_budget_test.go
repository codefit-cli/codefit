package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestScanAllBlocked_SurvivesBudgetWithholding locks the budget row of the
// `blocked` census (S1, false-all-clears): `blocked` is a CONCLUSION over the
// complete security result, decided in buildScanAll before anything is
// rendered, so a response that withholds endpoints to fit its byte budget — and
// that is STILL over budget after withholding everything it may — reports the
// critical all the same. What it guards is the rendering step leaving the key
// alone: clearing or nulling `blocked` to make a response fit fails here.
//
// What it does NOT guard, measured by mutation: a `blocked` recomputed from the
// rendered buckets. Affirmed endpoints are pinned through any budget (R2 of the
// response-budget spec), so the critical's endpoint is rendered even at one
// byte and that mutation survives this test. It is caught instead where the
// rendered buckets and the complete result really diverge, re-measured for S2
// (ADR 0100), which made an accepted critical unblock and so retired the test
// that used to catch it here: an acknowledgement the baseline filter honours
// but that is not a valid acceptance
// (TestAcceptance_T8_InvalidHandWrittenAcceptanceDoesNotUnblock, and
// TestAcceptance_T14_ContradictoryDuplicatesDoNotUnblock with the accepted
// entry last), and the severity re-weighting
// (TestScanAllBlocked_NegativeFixtures).
//
// The fixture is budgetFixture (mixed buckets) plus one synthetic
// credential-shaped literal in a non-route file: layer 1 affirms it critical.
// The literal is split in two in this source so it is not a new SEC-001 site in
// codefit's own self-audit census; the fixture on disk holds it whole.
func TestScanAllBlocked_SurvivesBudgetWithholding(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	keys := filepath.Join(root, "src", "lib", "keys.ts")
	if err := os.MkdirAll(filepath.Dir(keys), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keys, []byte(`export const vendorToken = "sk-ant-`+`api03-AbCdEf1234567890";`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// budget=1 cannot fit even the empty response: the maximum divergence
	// between the complete analysis and what is rendered.
	starved := runBudgeted(t, root, 1)
	if starved.Budget.Withheld == 0 || !strings.Contains(starved.Budget.Note, "WARNING") {
		t.Fatalf("probe broken: a 1-byte budget must withhold endpoints AND stay over budget (%+v) — "+
			"this is not the still-over response the test is about", starved.Budget)
	}

	raw, err := json.Marshal(starved)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	if got := string(top["blocked"]); got != "true" {
		t.Errorf("a starved scan-all response reports `blocked` = %q over a project with a critical "+
			"security finding; want true — withholding narrows what is SHOWN, never what was concluded", got)
	}
}
