package baseline_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/scope"
)

// These are the core unit tests of ADR 0091: a known or acknowledged surface
// item whose fingerprint did not change but whose GATE did is not silently
// hidden. The fingerprint stays category + file + snippet (ADR 0009/0013); the
// gate record rides beside it on the item. The end-to-end proofs, through the
// real MCP handlers and the real providers, live in internal/mcp
// (scanall_reopen_test.go); these pin the decision table of Diff itself.

func gated(gap bool, facts map[string]bool) *baseline.GateRecord {
	return &baseline.GateRecord{Gap: gap, Facts: facts}
}

// observedGated is a surface observation carrying a gate outcome.
func observedGated(fp, cat, file string, g *baseline.GateRecord) baseline.Observed {
	o := surf(fp, cat, file)
	o.Gate = g
	return o
}

func nextItem(t *testing.T, res baseline.DiffResult, fp string) baseline.Item {
	t.Helper()
	for _, it := range res.Next.Items {
		if it.FP == fp {
			return it
		}
	}
	t.Fatalf("fp %q is not in Next.Items: %+v", fp, res.Next.Items)
	return baseline.Item{}
}

// Point 2: recorded "no gap", gap now → reopened, shown, counted, with the
// cause "weakened" and a reason naming the fact that flipped.
func TestDiff_KnownItemThatWeakenedIsReopened(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(false, map[string]bool{"known_authz_detected": true})},
	}}
	res := baseline.Diff(prev, []baseline.Observed{
		observedGated("a", "authz", "a.ts", gated(true, map[string]bool{"known_authz_detected": false})),
	}, secScope(), scope.Full())

	if res.State["a"] != baseline.StateReopened {
		t.Errorf("state = %q, want %q", res.State["a"], baseline.StateReopened)
	}
	if !res.Shown["a"] {
		t.Error("a weakened known item must be shown")
	}
	if res.Counts.Reopened != 1 || res.Counts.ReopenedUnrecorded != 0 || res.Counts.Known != 0 {
		t.Errorf("counts = %+v, want Reopened=1 ReopenedUnrecorded=0 Known=0", res.Counts)
	}
	r := res.Reopened["a"]
	if r.Cause != baseline.CauseWeakened {
		t.Errorf("cause = %q, want %q", r.Cause, baseline.CauseWeakened)
	}
	if !strings.Contains(r.Reason, "known_authz_detected: true → false") {
		t.Errorf("reason must name the fact that flipped, got %q", r.Reason)
	}
}

// Point 5: the reopened item's record is refreshed to "gap" in Next, so the
// following scan hides it again and counts it known.
func TestDiff_ReopenedItemIsShownOnceThenKnown(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(false, nil)},
	}}
	now := []baseline.Observed{observedGated("a", "authz", "a.ts", gated(true, nil))}
	first := baseline.Diff(prev, now, secScope(), scope.Full())
	if g := nextItem(t, first, "a").Gate; g == nil || !g.Gap {
		t.Fatalf("after a reopening the record must say gap=true, got %+v", g)
	}
	second := baseline.Diff(first.Next, now, secScope(), scope.Full())
	if second.State["a"] != baseline.StateKnown || second.Shown["a"] || second.Counts.Reopened != 0 {
		t.Errorf("the scan after a reopening must hide it as known; state=%q shown=%v counts=%+v",
			second.State["a"], second.Shown["a"], second.Counts)
	}
}

// Point 6: an acknowledged item that weakens loses its acknowledgement and is
// shown — the same thing a fingerprint change already does.
func TestDiff_AcknowledgedItemThatWeakenedLosesItsAcknowledgement(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "overfetch", File: "a.ts", Gate: gated(false, map[string]bool{"field_limiting_detected": true}),
			Ack: &baseline.Ack{Reason: "fine", At: "2026-01-01", By: baseline.ActorHuman}},
	}}
	res := baseline.Diff(prev, []baseline.Observed{
		observedGated("a", "overfetch", "a.ts", gated(true, map[string]bool{"field_limiting_detected": false})),
	}, secScope(), scope.Full())
	if res.State["a"] != baseline.StateReopened || !res.Shown["a"] {
		t.Errorf("state=%q shown=%v, want reopened and shown", res.State["a"], res.Shown["a"])
	}
	if res.Counts.Acknowledged != 0 {
		t.Errorf("a weakened item is not counted acknowledged, counts=%+v", res.Counts)
	}
	if ack := nextItem(t, res, "a").Ack; ack != nil {
		t.Errorf("the acknowledgement must be dropped on weakening, got %+v", ack)
	}
}

// Point 7: gap → no gap is silent and the record is refreshed.
func TestDiff_StrengthenedItemStaysHiddenAndItsRecordIsRefreshed(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(true, map[string]bool{"known_authz_detected": false})},
	}}
	res := baseline.Diff(prev, []baseline.Observed{
		observedGated("a", "authz", "a.ts", gated(false, map[string]bool{"known_authz_detected": true})),
	}, secScope(), scope.Full())
	if res.State["a"] != baseline.StateKnown || res.Shown["a"] || res.Counts.Reopened != 0 {
		t.Errorf("a strengthened item must stay hidden as known; state=%q shown=%v counts=%+v", res.State["a"], res.Shown["a"], res.Counts)
	}
	g := nextItem(t, res, "a").Gate
	if g == nil || g.Gap || !g.Facts["known_authz_detected"] {
		t.Errorf("the record must be refreshed to the stronger observation, got %+v", g)
	}
}

// Point 4: no record + gap now → shown once with the cause "unrecorded", whose
// reason does not claim a weakening; no record + no gap → stamped silently.
func TestDiff_UnrecordedItemsAreShownOnlyWithAGapNow(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "gapNow", Category: "authz", File: "a.ts"},
		{FP: "clean", Category: "authz", File: "b.ts"},
	}}
	res := baseline.Diff(prev, []baseline.Observed{
		observedGated("gapNow", "authz", "a.ts", gated(true, nil)),
		observedGated("clean", "authz", "b.ts", gated(false, nil)),
	}, secScope(), scope.Full())

	if res.State["gapNow"] != baseline.StateReopened || !res.Shown["gapNow"] {
		t.Errorf("an unrecorded item with a gap now must be shown as reopened; state=%q shown=%v", res.State["gapNow"], res.Shown["gapNow"])
	}
	r := res.Reopened["gapNow"]
	if r.Cause != baseline.CauseUnrecorded {
		t.Errorf("cause = %q, want %q", r.Cause, baseline.CauseUnrecorded)
	}
	if strings.Contains(strings.ToLower(r.Reason), "weaken") || !strings.Contains(r.Reason, "cannot tell whether") {
		t.Errorf("the unrecorded reason must say codefit cannot tell, and must not claim a weakening; got %q", r.Reason)
	}
	if res.Counts.Reopened != 1 || res.Counts.ReopenedUnrecorded != 1 || res.Counts.Known != 1 {
		t.Errorf("counts = %+v, want Reopened=1 ReopenedUnrecorded=1 Known=1", res.Counts)
	}
	if res.Shown["clean"] || res.State["clean"] != baseline.StateKnown {
		t.Errorf("an unrecorded item with no gap now must stay hidden as known; state=%q shown=%v", res.State["clean"], res.Shown["clean"])
	}
	for _, fp := range []string{"gapNow", "clean"} {
		if nextItem(t, res, fp).Gate == nil {
			t.Errorf("%s must be stamped with a record after the scan", fp)
		}
	}
}

// Point 4 on an ACKNOWLEDGED unrecorded item with a gap now: shown, but the
// human's acknowledgement is KEPT — an unrecorded item is not proven to have
// weakened, and only a weakening (point 6) drops an acknowledgement.
func TestDiff_UnrecordedAcknowledgedItemWithAGapKeepsItsAcknowledgement(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "idor", File: "a.ts", Ack: &baseline.Ack{Reason: "owner check upstream", At: "2026-01-01", By: baseline.ActorHuman}},
	}}
	res := baseline.Diff(prev, []baseline.Observed{observedGated("a", "idor", "a.ts", gated(true, nil))}, secScope(), scope.Full())
	if res.State["a"] != baseline.StateReopened || res.Reopened["a"].Cause != baseline.CauseUnrecorded {
		t.Errorf("state=%q cause=%q, want reopened/unrecorded", res.State["a"], res.Reopened["a"].Cause)
	}
	if nextItem(t, res, "a").Ack == nil {
		t.Error("an unrecorded item's acknowledgement must be kept")
	}
	second := baseline.Diff(res.Next, []baseline.Observed{observedGated("a", "idor", "a.ts", gated(true, nil))}, secScope(), scope.Full())
	if second.State["a"] != baseline.StateAcked || second.Shown["a"] {
		t.Errorf("the next scan must hide it as acknowledged again; state=%q shown=%v", second.State["a"], second.Shown["a"])
	}
}

// Negative fixture: an unchanged known item (record and observation agree)
// stays hidden. Reason: nothing about it changed, so showing it would be the
// noise the baseline exists to remove.
func TestDiff_UnchangedRecordedItemStaysHidden(t *testing.T) {
	for _, gap := range []bool{false, true} {
		prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{{FP: "a", Category: "authz", File: "a.ts", Gate: gated(gap, nil)}}}
		res := baseline.Diff(prev, []baseline.Observed{observedGated("a", "authz", "a.ts", gated(gap, nil))}, secScope(), scope.Full())
		if res.Shown["a"] || res.State["a"] != baseline.StateKnown {
			t.Errorf("gap=%v: an unchanged item must stay hidden as known; state=%q shown=%v", gap, res.State["a"], res.Shown["a"])
		}
	}
}

// Negative fixture: a category with no gate notion (nil Gate — the DB schema
// categories) behaves exactly as before the record existed, whatever the old
// item carried. Reason: there is no "gap" to compare, so there is nothing to
// reopen; the limit is declared in COVERAGE.md.
func TestDiff_ObservationWithoutAGateKeepsThePreviousBehaviour(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{{FP: "a", Category: "db-fk-no-index", File: "schema.prisma"}}}
	scanned := map[string]bool{"db-fk-no-index": true}
	res := baseline.Diff(prev, []baseline.Observed{{FP: "a", Category: "db-fk-no-index", File: "schema.prisma"}}, scanned, scope.Full())
	if res.State["a"] != baseline.StateKnown || res.Shown["a"] || nextItem(t, res, "a").Gate != nil {
		t.Errorf("a gate-less item must stay known, hidden and unrecorded; state=%q shown=%v gate=%+v",
			res.State["a"], res.Shown["a"], nextItem(t, res, "a").Gate)
	}
}

// New and changed items are recorded at once, so a first weakening after they
// go known is caught.
func TestDiff_NewAndChangedItemsAreRecorded(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{{FP: "old", Category: "authz", File: "b.ts"}}}
	res := baseline.Diff(prev, []baseline.Observed{
		observedGated("new", "authz", "a.ts", gated(false, nil)),
		observedGated("replaced", "authz", "b.ts", gated(false, nil)),
	}, secScope(), scope.Full())
	if res.State["replaced"] != baseline.StateChanged {
		t.Fatalf("fixture: want the b.ts item paired as changed, got %q", res.State["replaced"])
	}
	for _, fp := range []string{"new", "replaced"} {
		if g := nextItem(t, res, fp).Gate; g == nil || g.Gap {
			t.Errorf("%s must be recorded with gap=false, got %+v", fp, g)
		}
	}
}

// Out-of-scope items (a narrowed pass) are carried forward verbatim — record
// included — so a pass that never looked at an item never rewrites what it
// last saw.
func TestDiff_OutOfScopeItemKeepsItsRecord(t *testing.T) {
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(false, map[string]bool{"known_authz_detected": true})},
	}}
	res := baseline.Diff(prev, nil, secScope(), scope.Of([]string{"b.ts"}))
	g := nextItem(t, res, "a").Gate
	if g == nil || g.Gap || !g.Facts["known_authz_detected"] {
		t.Errorf("an out-of-scope item must keep its record unchanged, got %+v", g)
	}
}

// The record round-trips through the file, and a file whose items lack it — an
// older binary re-saved it — loads as unrecorded (nil), never as "no gap".
func TestGateRecord_RoundTripsAndAMissingFieldLoadsAsUnrecorded(t *testing.T) {
	path := filepath.Join(t.TempDir(), baseline.Name)
	b := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(false, map[string]bool{"known_authz_detected": true})},
	}}
	if err := b.Save(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "gap: false") {
		t.Errorf("a recorded no-gap must be written explicitly, file:\n%s", data)
	}
	got, err := baseline.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if g := got.Items[0].Gate; g == nil || g.Gap || !g.Facts["known_authz_detected"] {
		t.Errorf("record did not round-trip: %+v", g)
	}

	stripped := strings.NewReplacer("    gate:\n", "", "        gap: false\n", "", "        facts:\n", "", "            known_authz_detected: true\n", "").Replace(string(data))
	if strings.Contains(stripped, "gate") {
		t.Fatalf("the strip did not remove the record — this test proves nothing:\n%s", stripped)
	}
	if err := os.WriteFile(path, []byte(stripped), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := baseline.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if old.Items[0].Gate != nil {
		t.Errorf("an item without the field must load as unrecorded (nil), got %+v", old.Items[0].Gate)
	}
}

// record-verdict creates an item when it is the first to see it; the item must
// carry the gate record it was observed with, so its first weakening after that
// is caught. On an EXISTING item recording a verdict leaves the record alone:
// only a scan's observation advances it, and rewriting it here could hide a
// weakening the next scan-all would otherwise report.
func TestRecordVerdictWithGate_RecordsOnCreationOnly(t *testing.T) {
	b := &baseline.Baseline{Version: "1"}
	it := b.RecordVerdictWithGate("fp1", "authz", "a.ts", "GET", gated(false, map[string]bool{"known_authz_detected": true}), vulnerable("r"))
	if it.Gate == nil || it.Gate.Gap || !it.Gate.Facts["known_authz_detected"] {
		t.Fatalf("a created item must carry the observed record, got %+v", it.Gate)
	}
	again := b.RecordVerdictWithGate("fp1", "authz", "a.ts", "GET", gated(true, nil), vulnerable("r2"))
	if again.Gate == nil || again.Gate.Gap {
		t.Errorf("recording on an existing item must not rewrite its record, got %+v", again.Gate)
	}
	if len(b.Items) != 1 || len(b.Items[0].AgentVerdicts) != 2 {
		t.Errorf("one entry per fingerprint with both verdicts, got %+v", b.Items)
	}
}
