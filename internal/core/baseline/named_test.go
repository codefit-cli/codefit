package baseline_test

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/scope"
)

// These are the core unit tests of S11 (ADR 0092): scan-all records an item as
// seen only when the response NAMED it. Diff still decides every item's state
// over the complete observation — the counts are the complete analysis — and
// DiffResult.NextNaming decides what the baseline records once the response
// budget has said which shown items reached the reader. The end-to-end proofs,
// through the real scan-all handler and its real budget step, live in
// internal/mcp (scanall_named_test.go).

// namedScenario is one Diff exercising every kind of item NextNaming must
// treat: a new item, a changed one (paired with an acknowledged old item), a
// weakened acknowledged item, an unrecorded item with a gap, a known item, a
// strengthened one, an unrecorded one with no gap (stamped silently), a shown
// known affirmation, a gone item and an item of a sensor that did not run.
func namedScenario() (*baseline.Baseline, baseline.DiffResult) {
	ack := &baseline.Ack{Reason: "accepted debt", At: "2026-01-01", By: baseline.ActorHuman}
	prev := &baseline.Baseline{
		Version: "1",
		Items: []baseline.Item{
			{FP: "foreign", Category: "db-fk-no-index", File: "schema.prisma", Snippet: "userId"},
			{FP: "oldPaired", Category: "overfetch", File: "d.ts", Snippet: "old", Gate: gated(false, nil), Ack: ack},
			{FP: "weak", Category: "authz", File: "w.ts", Snippet: "w", Gate: gated(false, map[string]bool{"known_authz_detected": true}), Ack: ack},
			{FP: "unrec", Category: "idor", File: "u.ts", Snippet: "u"},
			{FP: "known", Category: "authz", File: "k.ts", Snippet: "k", Gate: gated(true, nil)},
			{FP: "stronger", Category: "authz", File: "s.ts", Snippet: "s", Gate: gated(true, map[string]bool{"known_authz_detected": false})},
			{FP: "stamp", Category: "authz", File: "t.ts", Snippet: "t"},
			{FP: "aff", Category: "security", File: "a.ts", Snippet: "Possible hardcoded API key"},
			{FP: "gone", Category: "authz", File: "g.ts", Snippet: "g", Gate: gated(true, nil)},
		},
		AuthzHelpers: []baseline.AuthzHelper{{Name: "requirePermission", Language: "typescript", Reason: "r", At: "2026-01-01", By: baseline.ActorHuman}},
	}
	observed := []baseline.Observed{
		observedGated("new", "authz", "n.ts", gated(true, nil)),
		observedGated("newPaired", "overfetch", "d.ts", gated(true, nil)),
		observedGated("weak", "authz", "w.ts", gated(true, map[string]bool{"known_authz_detected": false})),
		observedGated("unrec", "idor", "u.ts", gated(true, nil)),
		observedGated("known", "authz", "k.ts", gated(true, nil)),
		observedGated("stronger", "authz", "s.ts", gated(false, map[string]bool{"known_authz_detected": true})),
		observedGated("stamp", "authz", "t.ts", gated(false, nil)),
		affirm("aff", "a.ts"),
	}
	scanned := map[string]bool{"security": true, "idor": true, "authz": true, "overfetch": true}
	return prev, baseline.Diff(prev, observed, scanned, scope.Full())
}

func yamlOf(t *testing.T, b *baseline.Baseline) string {
	t.Helper()
	out, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func prevItem(t *testing.T, prev *baseline.Baseline, fp string) baseline.Item {
	t.Helper()
	for _, it := range prev.Items {
		if it.FP == fp {
			return it
		}
	}
	t.Fatalf("fp %q is not in the previous baseline", fp)
	return baseline.Item{}
}

func fpsOf(items []baseline.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.FP)
	}
	return out
}

// shownSet is every fingerprint the diff shows — what a response that withheld
// nothing names.
func shownSet(res baseline.DiffResult) map[string]bool {
	out := map[string]bool{}
	for fp, shown := range res.Shown {
		if shown {
			out[fp] = true
		}
	}
	return out
}

// Fixture guard: every branch NextNaming distinguishes is present, or the tests
// below pass over a scenario that never reaches the branch they claim to pin.
func TestNamedScenario_ReachesEveryState(t *testing.T) {
	_, res := namedScenario()
	want := map[string]baseline.State{
		"new": baseline.StateNew, "newPaired": baseline.StateChanged, "weak": baseline.StateReopened,
		"unrec": baseline.StateReopened, "known": baseline.StateKnown, "stronger": baseline.StateKnown,
		"stamp": baseline.StateKnown, "aff": baseline.StateKnown,
	}
	for fp, st := range want {
		if res.State[fp] != st {
			t.Errorf("fixture: %s has state %q, want %q", fp, res.State[fp], st)
		}
	}
	if res.Reopened["weak"].Cause != baseline.CauseWeakened || res.Reopened["unrec"].Cause != baseline.CauseUnrecorded {
		t.Errorf("fixture: reopen causes = %+v", res.Reopened)
	}
	if !res.Shown["aff"] {
		t.Error("fixture: the known affirmation must be shown")
	}
}

// Zero withheld: a response that names every shown item records exactly what
// Diff computed, byte for byte — the behaviour before S11.
func TestNextNaming_EverythingNamedIsTheDiffsNext(t *testing.T) {
	_, res := namedScenario()
	if got, want := yamlOf(t, res.NextNaming(shownSet(res))), yamlOf(t, res.Next); got != want {
		t.Errorf("with every shown item named the recorded baseline must be Diff's Next.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// S11 point 1: a new item the response did not name is not added.
func TestNextNaming_UnnamedNewItemIsNotRecorded(t *testing.T) {
	_, res := namedScenario()
	named := shownSet(res)
	delete(named, "new")
	next := res.NextNaming(named)
	if hasItem(next.Items, "new") {
		t.Errorf("a new item the response did not name must not be recorded; items = %v", fpsOf(next.Items))
	}
	if !hasItem(res.Next.Items, "new") {
		t.Fatal("fixture: Diff's Next must hold the new item, or this test proves nothing")
	}
}

// S11 point 1: a changed item the response did not name keeps its OLD paired
// item verbatim — acknowledgement and record included — in the place the new
// one would have taken, and the new one is not added. The next scan pairs them
// again and shows the item as changed.
func TestNextNaming_UnnamedChangedItemKeepsItsOldPairedItem(t *testing.T) {
	prev, res := namedScenario()
	named := shownSet(res)
	delete(named, "newPaired")
	next := res.NextNaming(named)
	if hasItem(next.Items, "newPaired") {
		t.Errorf("the new side of an unnamed change must not be recorded; items = %v", fpsOf(next.Items))
	}
	got := itemIn(t, next, "oldPaired")
	if yamlOf(t, &baseline.Baseline{Items: []baseline.Item{got}}) != yamlOf(t, &baseline.Baseline{Items: []baseline.Item{prevItem(t, prev, "oldPaired")}}) {
		t.Errorf("the old paired item must be kept verbatim, got %+v", got)
	}
	for i, it := range res.Next.Items {
		if it.FP == "newPaired" && next.Items[i].FP != "oldPaired" {
			t.Errorf("the old item must take the new one's place (index %d), got %q there", i, next.Items[i].FP)
		}
	}
	again := baseline.Diff(next, []baseline.Observed{observedGated("newPaired", "overfetch", "d.ts", gated(true, nil))},
		map[string]bool{"overfetch": true}, scope.Full())
	if again.State["newPaired"] != baseline.StateChanged {
		t.Errorf("the next scan must show it as changed again, got %q", again.State["newPaired"])
	}
}

// S11 point 1: a reopened item the response did not name keeps its previous
// item verbatim — gate record and acknowledgement untouched — for both causes,
// so the next scan reopens it again with the same cause.
func TestNextNaming_UnnamedReopenedItemKeepsItsPreviousItemVerbatim(t *testing.T) {
	prev, res := namedScenario()
	for _, fp := range []string{"weak", "unrec"} {
		named := shownSet(res)
		delete(named, fp)
		next := res.NextNaming(named)
		got := itemIn(t, next, fp)
		want := prevItem(t, prev, fp)
		if yamlOf(t, &baseline.Baseline{Items: []baseline.Item{got}}) != yamlOf(t, &baseline.Baseline{Items: []baseline.Item{want}}) {
			t.Errorf("%s: an unnamed reopened item must keep its previous item verbatim.\ngot:  %+v\nwant: %+v", fp, got, want)
		}
		if fp == "weak" && (got.Ack == nil || got.Gate == nil || got.Gate.Gap) {
			t.Errorf("weak: acknowledgement and the no-gap record must survive, got ack=%v gate=%+v", got.Ack, got.Gate)
		}
		var obs baseline.Observed
		if fp == "weak" {
			obs = observedGated("weak", "authz", "w.ts", gated(true, map[string]bool{"known_authz_detected": false}))
		} else {
			obs = observedGated("unrec", "idor", "u.ts", gated(true, nil))
		}
		again := baseline.Diff(next, []baseline.Observed{obs}, map[string]bool{"authz": true, "idor": true}, scope.Full())
		if again.State[fp] != baseline.StateReopened || again.Reopened[fp].Cause != res.Reopened[fp].Cause {
			t.Errorf("%s: the next scan must reopen it again with cause %q, got state %q cause %q",
				fp, res.Reopened[fp].Cause, again.State[fp], again.Reopened[fp].Cause)
		}
	}
}

// S11 point 1: items that are never shown — known, a strengthened refresh, an
// unrecorded item with no gap (stamped silently) — and items outside the pass
// (a sensor that did not run, a gone item) persist exactly as Diff wrote them,
// even when the response named nothing at all. The shown known affirmation is
// recorded as Diff wrote it too: it is shown on every scan until accepted, so
// recording it hides nothing.
func TestNextNaming_ItemsNeverShownPersistAsToday(t *testing.T) {
	_, res := namedScenario()
	next := res.NextNaming(map[string]bool{})
	for _, fp := range []string{"known", "stronger", "stamp", "aff", "foreign", "gone"} {
		got := itemIn(t, next, fp)
		want := nextItem(t, res, fp)
		if yamlOf(t, &baseline.Baseline{Items: []baseline.Item{got}}) != yamlOf(t, &baseline.Baseline{Items: []baseline.Item{want}}) {
			t.Errorf("%s must persist as Diff wrote it.\ngot:  %+v\nwant: %+v", fp, got, want)
		}
	}
	if next.AuthzHelpers == nil || len(next.AuthzHelpers) != 1 {
		t.Errorf("the registered helpers must be carried, got %+v", next.AuthzHelpers)
	}
}

// Item order stays stable: what NextNaming keeps keeps Diff's relative order.
func TestNextNaming_KeepsTheOrderOfWhatItKeeps(t *testing.T) {
	_, res := namedScenario()
	next := res.NextNaming(map[string]bool{})
	pos := map[string]int{}
	for i, it := range res.Next.Items {
		pos[it.FP] = i
	}
	last := -1
	for _, it := range next.Items {
		p, ok := pos[it.FP]
		if !ok {
			p = pos["newPaired"] // the old paired item stands in the new one's place
		}
		if p < last {
			t.Errorf("order changed at %s: %v vs Diff's %v", it.FP, fpsOf(next.Items), fpsOf(res.Next.Items))
		}
		last = p
	}
}

// NextNaming must not write through to Diff's Next: the response's agent
// reasoning block is computed from it, over the complete analysis.
func TestNextNaming_DoesNotMutateTheDiffsNext(t *testing.T) {
	_, res := namedScenario()
	before := yamlOf(t, res.Next)
	_ = res.NextNaming(map[string]bool{})
	if after := yamlOf(t, res.Next); after != before {
		t.Errorf("NextNaming changed Diff's Next.\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// S11 point 4: accepting an item whose stored record says "no gap" resets the
// record to unrecorded, so a weakening the human never saw — its endpoint was
// withheld — does not cost the acknowledgement just given. A record that says
// "gap", and an item with no record, are left as they are.
func TestAccept_ResetsANoGapRecordToUnrecorded(t *testing.T) {
	b := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "nogap", Category: "authz", File: "a.ts", Gate: gated(false, map[string]bool{"known_authz_detected": true})},
		{FP: "gap", Category: "authz", File: "b.ts", Gate: gated(true, map[string]bool{"known_authz_detected": false})},
		{FP: "none", Category: "security", File: "c.ts"},
	}}
	if _, err := b.Accept([]string{"nogap", "gap", "none"}, "accepted debt", "2026-12-05"); err != nil {
		t.Fatal(err)
	}
	by := map[string]baseline.Item{}
	for _, it := range b.Items {
		by[it.FP] = it
	}
	if by["nogap"].Gate != nil {
		t.Errorf("a no-gap record must be reset to unrecorded on accept, got %+v", by["nogap"].Gate)
	}
	if g := by["gap"].Gate; g == nil || !g.Gap || g.Facts["known_authz_detected"] {
		t.Errorf("a gap record must be left as it is, got %+v", g)
	}
	if by["none"].Gate != nil {
		t.Errorf("an item with no record must stay without one, got %+v", by["none"].Gate)
	}
	for fp, it := range by {
		if it.Ack == nil {
			t.Errorf("%s must be acknowledged", fp)
		}
	}
}

// S11 point 4, through Diff: the weakened item whose endpoint was withheld is
// accepted; the next scan shows it ONCE as unrecorded and keeps the
// acknowledgement, and the scan after that hides it as acknowledged. Accepted
// with no gap now, it is stamped silently and keeps the acknowledgement too.
func TestAccept_OnAnUnnamedWeakenedItemKeepsTheAcknowledgement(t *testing.T) {
	scanned := map[string]bool{"authz": true}
	prev := &baseline.Baseline{Version: "1", Items: []baseline.Item{
		{FP: "a", Category: "authz", File: "a.ts", Gate: gated(false, map[string]bool{"known_authz_detected": true})},
	}}
	weakened := []baseline.Observed{observedGated("a", "authz", "a.ts", gated(true, map[string]bool{"known_authz_detected": false}))}
	withheld := baseline.Diff(prev, weakened, scanned, scope.Full()).NextNaming(map[string]bool{})
	if _, err := withheld.Accept([]string{"a"}, "the human accepts it", "2026-12-05"); err != nil {
		t.Fatal(err)
	}
	first := baseline.Diff(withheld, weakened, scanned, scope.Full())
	if first.State["a"] != baseline.StateReopened || first.Reopened["a"].Cause != baseline.CauseUnrecorded {
		t.Fatalf("after the accept the next scan must show it once as unrecorded, got state %q cause %q",
			first.State["a"], first.Reopened["a"].Cause)
	}
	if nextItem(t, first, "a").Ack == nil {
		t.Fatal("the acknowledgement just given must be kept")
	}
	second := baseline.Diff(first.Next, weakened, scanned, scope.Full())
	if second.State["a"] != baseline.StateAcked || second.Shown["a"] {
		t.Errorf("the scan after must hide it as acknowledged, got state %q shown %v", second.State["a"], second.Shown["a"])
	}

	clean := []baseline.Observed{observedGated("a", "authz", "a.ts", gated(false, map[string]bool{"known_authz_detected": true}))}
	stamped := baseline.Diff(withheld, clean, scanned, scope.Full())
	if stamped.Shown["a"] || stamped.State["a"] != baseline.StateAcked || nextItem(t, stamped, "a").Ack == nil {
		t.Errorf("accepted with no gap now it must be stamped silently and keep its acknowledgement; state %q shown %v",
			stamped.State["a"], stamped.Shown["a"])
	}
	if g := nextItem(t, stamped, "a").Gate; g == nil || g.Gap {
		t.Errorf("the silent stamp must record no gap, got %+v", g)
	}
}

func itemIn(t *testing.T, b *baseline.Baseline, fp string) baseline.Item {
	t.Helper()
	for _, it := range b.Items {
		if it.FP == fp {
			return it
		}
	}
	t.Fatalf("fp %q is not in the recorded baseline: %v", fp, fpsOf(b.Items))
	return baseline.Item{}
}

// S11 point 5: a reopen reason no longer promises that the item is known again
// on the next scan — that holds only when a response names its endpoint — and
// an acknowledged weakened item's reason no longer says the acknowledgement was
// dropped, which happens only when it is named.
func TestReopenReasons_SayTheItemIsKnownOnlyOnceItIsNamed(t *testing.T) {
	_, res := namedScenario()
	for _, fp := range []string{"weak", "unrec"} {
		r := res.Reopened[fp].Reason
		if strings.Contains(r, "known again on the next scan") || !strings.Contains(r, "until a scan-all response names its endpoint") {
			t.Errorf("%s: the reason must say it is known only once a response names its endpoint, got %q", fp, r)
		}
	}
	if r := res.Reopened["weak"].Reason; strings.Contains(r, "was dropped") || !strings.Contains(r, "dropped when a response names it") {
		t.Errorf("weak: the acknowledgement is dropped only when the item is named, got %q", r)
	}
	if r := res.Reopened["unrec"].Reason; !strings.Contains(r, "or an acknowledgement reset it") {
		t.Errorf("unrec: an unrecorded item can also be one an acknowledgement reset, got %q", r)
	}
}
