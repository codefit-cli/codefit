package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/report"
	"github.com/codefit-cli/codefit/internal/core/scope"
)

// false-all-clears S11 / ADR 0092, end to end: scan-all records an item as seen
// only when the response NAMED it. Every test here drives the REAL scan-all
// handler (handleScanAllBudgeted, the production path with its budget made an
// argument) over a REAL TypeScript project on disk, and reads the baseline file
// it wrote. The defect: the next baseline was built before the budget step and
// saved whole, so an item on an endpoint the budget withheld was recorded as
// seen and the next scan returned it as known — a reader who never saw it
// would never see it.

// namedGuardedRoute is guarded by a project helper: with requirePermission
// registered it is resolved clean, without it it has an access gap. Its first
// line does not change, so unregistering the helper reopens its authz item
// under the same fingerprint (ADR 0091).
const namedGuardedRoute = `
export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  if (!allowed) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`

const namedGuardedFile = "app/admin/route.ts"

func namedWrite(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// idorRoute is a new endpoint with two access gaps (IDOR and authz) and an
// exposure gap: it outranks an endpoint whose only gap is authz.
func idorRoute(model string) string {
	return `
export async function GET(req: Request, { params }: { params: { id: string } }) {
  return Response.json(await prisma.` + model + `.findUnique({ where: { id: params.id } }));
}`
}

func scanAt(t *testing.T, root, baselinePath string, budget int, changed ...string) ScanAllResponse {
	t.Helper()
	resp, err := handleScanAllBudgeted(ScanAllRequest{Root: root, Language: "typescript", ChangedFiles: changed},
		scope.Of(changed), baselinePath, budget)
	if err != nil {
		t.Fatalf("scan-all at budget %d: %v", budget, err)
	}
	return resp
}

// renderedKeys is every endpoint the response NAMES, in any bucket, keyed
// file:line — the endpoint key AggregateEndpoints groups by.
func renderedKeys(resp ScanAllResponse) map[string]bool {
	out := map[string]bool{}
	for _, ep := range resp.Actionable.Endpoints {
		out[ep.File+":"+strconv.Itoa(ep.Line)] = true
	}
	for _, ep := range resp.ResolvedClean.Endpoints {
		out[ep.File+":"+strconv.Itoa(ep.Line)] = true
	}
	for _, ep := range resp.FrontierPending.Endpoints {
		out[ep.File+":"+strconv.Itoa(ep.Line)] = true
	}
	return out
}

// pinnedKeys are the endpoints carrying a deterministic finding: the budget
// never withholds them (dropActionableTail), so they are named on every scan.
func pinnedKeys(resp ScanAllResponse) map[string]bool {
	out := map[string]bool{}
	for _, ep := range resp.Actionable.Endpoints {
		if len(ep.Deterministic) > 0 {
			out[ep.File+":"+strconv.Itoa(ep.Line)] = true
		}
	}
	return out
}

// endpointFPs maps every endpoint key to the fingerprints of its concerns, from
// the REAL security sensor and the REAL aggregation — the same two calls
// buildScanAll makes — with the helpers the baseline at baselinePath registers.
func endpointFPs(t *testing.T, root, baselinePath string) map[string][]string {
	t.Helper()
	prev, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	res, err := runSecurity(root, "typescript", prev.RecognizedAuthzHelpers("typescript"), scope.Full())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, ep := range report.AggregateEndpoints(res.Findings, res.Surface) {
		key := ep.File + ":" + strconv.Itoa(ep.Line)
		for _, c := range ep.Concerns {
			out[key] = append(out[key], c.Fingerprint)
		}
	}
	return out
}

func storedItems(t *testing.T, baselinePath string) map[string]baseline.Item {
	t.Helper()
	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]baseline.Item{}
	for _, it := range b.Items {
		out[it.FP] = it
	}
	return out
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return b
}

func itemYAML(t *testing.T, it baseline.Item) string {
	t.Helper()
	b, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// budgetWhere finds, by probing, the largest budget at which a scan from the
// CURRENT baseline satisfies pred — each probe on a throwaway copy of the
// baseline, so the search records nothing. Budgets descend from the size of the
// complete response in steps of 10 bytes: deterministic, and derived from the
// real response rather than a number that drifts with every note edit.
func budgetWhere(t *testing.T, root, baselinePath string, pred func(ScanAllResponse) bool) int {
	t.Helper()
	probe := func(budget int) ScanAllResponse {
		cp := filepath.Join(t.TempDir(), baseline.Name)
		if data := readBytes(t, baselinePath); data != nil {
			if err := os.WriteFile(cp, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return scanAt(t, root, cp, budget)
	}
	full, err := json.Marshal(probe(ResponseBudgetBytes))
	if err != nil {
		t.Fatal(err)
	}
	for b := len(full) + 200; b > 500; b -= 10 {
		if resp := probe(b); pred(resp) {
			return b
		}
	}
	t.Fatal("no budget satisfies the predicate — the fixture cannot exercise this rule")
	return 0
}

// bucketKeys is every endpoint the three buckets hold BEFORE the budget step —
// what a scan from the current baseline names when nothing is withheld —
// probed on a throwaway copy of the baseline. An endpoint missing from a
// budgeted response is withheld only if it is in here; one that is not was in
// no bucket at all (every concern known).
func bucketKeys(t *testing.T, root, baselinePath string) map[string]bool {
	t.Helper()
	cp := filepath.Join(t.TempDir(), baseline.Name)
	if data := readBytes(t, baselinePath); data != nil {
		if err := os.WriteFile(cp, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return renderedKeys(scanAt(t, root, cp, ResponseBudgetBytes))
}

// fitsAndWithholds is the predicate of a response that is NOT still over (so
// the baseline is saved), withholds at least `min` endpoints, and names at
// least one endpoint the budget could have withheld.
func fitsAndWithholds(min int) func(ScanAllResponse) bool {
	return func(r ScanAllResponse) bool {
		named := len(renderedKeys(r)) - len(pinnedKeys(r))
		return r.Budget.Withheld >= min && named >= 1 && !strings.Contains(r.Budget.Note, "WARNING")
	}
}

// S11 point 1, new items: an item on an endpoint the budget withheld is not
// recorded, and the next scan returns it as NEW — not known.
func TestScanAllNamed_WithheldNewItemIsNotRecorded(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	budget := budgetWhere(t, root, path, fitsAndWithholds(2))

	resp := scanAt(t, root, path, budget)
	named := renderedKeys(resp)
	stored := storedItems(t, path)
	byEndpoint := endpointFPs(t, root, path)
	var withheld []string
	for key, fps := range byEndpoint {
		for _, fp := range fps {
			_, recorded := stored[fp]
			if named[key] && !recorded {
				t.Errorf("%s was named but its item %s was not recorded", key, fp)
			}
			if !named[key] && recorded {
				t.Errorf("%s was WITHHELD by the budget but its item %s was recorded as seen", key, fp)
			}
		}
		if !named[key] {
			withheld = append(withheld, key)
		}
	}
	if len(withheld) == 0 {
		t.Fatal("fixture: nothing was withheld — this test proves nothing")
	}

	next := scanAt(t, root, path, ResponseBudgetBytes)
	again := renderedKeys(next)
	for _, key := range withheld {
		if !again[key] {
			t.Errorf("the withheld endpoint %s must come back on the next scan, it is in no bucket", key)
		}
	}
	if next.Baseline.New == 0 {
		t.Errorf("the withheld items must come back as new, delta = %+v", next.Baseline)
	}
}

// S11 point 1, changed items: an endpoint whose items changed and that the
// budget withheld keeps its OLD items verbatim; the new ones are not added,
// and the next scan shows them as changed again.
func TestScanAllNamed_WithheldChangedItemKeepsItsOldItem(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	scanAt(t, root, path, ResponseBudgetBytes)
	before := storedItems(t, path)

	// Change the handler's first line in three files: their authz/idor anchors
	// change, so those items are paired as changed at the same file+category.
	for _, f := range []string{"app/orders/[id]/route.ts", "app/users/[id]/route.ts", "app/invoices/[id]/route.ts"} {
		data := string(readBytes(t, filepath.Join(root, filepath.FromSlash(f))))
		namedWrite(t, root, f, strings.Replace(data, "(req: Request", "(request: Request", 1))
	}
	budget := budgetWhere(t, root, path, func(r ScanAllResponse) bool {
		return fitsAndWithholds(1)(r) && r.Actionable.Withheld >= 1
	})
	inBuckets := bucketKeys(t, root, path)
	resp := scanAt(t, root, path, budget)
	if resp.Baseline.Changed == 0 {
		t.Fatalf("fixture: nothing changed, delta = %+v", resp.Baseline)
	}
	named := renderedKeys(resp)
	after := storedItems(t, path)
	byEndpoint := endpointFPs(t, root, path)
	observedNow := map[string]bool{}
	for _, fps := range byEndpoint {
		for _, fp := range fps {
			observedNow[fp] = true
		}
	}
	sawWithheldChange := false
	for key, fps := range byEndpoint {
		if named[key] || !inBuckets[key] {
			continue // named, or in no bucket at all (every concern known): not withheld
		}
		for _, fp := range fps {
			if _, known := before[fp]; known {
				continue // unchanged: known, persists as before
			}
			sawWithheldChange = true
			if _, ok := after[fp]; ok {
				t.Errorf("withheld endpoint %s: its new item %s was recorded", key, fp)
			}
		}
		file := key[:strings.LastIndex(key, ":")]
		for fp, old := range before {
			if old.File != file || observedNow[fp] {
				continue // only the old side of a change: an item this scan no longer observes
			}
			if got, ok := after[fp]; !ok || itemYAML(t, got) != itemYAML(t, old) {
				t.Errorf("withheld endpoint %s: its old item %s must be kept verbatim, got %+v (present=%v)", key, fp, got, ok)
			}
		}
	}
	if !sawWithheldChange {
		t.Fatal("fixture: no changed item sits on a withheld endpoint — this test proves nothing")
	}

	next := scanAt(t, root, path, ResponseBudgetBytes)
	if next.Baseline.Changed == 0 {
		t.Errorf("the withheld changed items must come back as changed, delta = %+v", next.Baseline)
	}
}

// reopenUnderBudget builds the reopening the defect hid: the guarded endpoint
// is known with a recorded "no gap" (and, when acked, an acknowledgement);
// then the helper is unregistered and three new endpoints that outrank it
// arrive. It returns the root, the baseline path, the authz item's stored
// state before the reopening, and a budget at which the reopened endpoint is
// withheld while the response still fits.
func reopenUnderBudget(t *testing.T, acked bool) (string, string, baseline.Item, int) {
	t.Helper()
	root := t.TempDir()
	namedWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n")
	namedWrite(t, root, namedGuardedFile, namedGuardedRoute)
	path := filepath.Join(root, baseline.Name)
	if r, err := HandleBaselineRegisterAuthzHelper(BaselineRegisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: "requirePermission", Reason: "project RBAC wrapper",
	}); err != nil || !r.Registered {
		t.Fatalf("registering: %+v %v", r, err)
	}
	scanAt(t, root, path, ResponseBudgetBytes)
	var fp string
	for k, it := range storedItems(t, path) {
		if it.File == namedGuardedFile && it.Category == "authz" {
			fp = k
		}
	}
	if fp == "" {
		t.Fatal("fixture: the guarded endpoint's authz item was not recorded")
	}
	if acked {
		if _, err := HandleBaselineAccept(BaselineAcceptRequest{Root: root, Fingerprints: []string{fp}, Reason: "admin-only"}); err != nil {
			t.Fatal(err)
		}
		// The accept reset the no-gap record (point 4); a full scan stamps it
		// again, so the item enters the reopening with "no gap" AND an ack.
		scanAt(t, root, path, ResponseBudgetBytes)
	}
	before := storedItems(t, path)[fp]
	if before.Gate == nil || before.Gate.Gap || (acked && before.Ack == nil) {
		t.Fatalf("fixture: the item must be known with a recorded no-gap (acked=%v), got %+v", acked, before)
	}

	for _, m := range []string{"order", "invoice", "payment"} {
		namedWrite(t, root, "app/"+m+"s/[id]/route.ts", idorRoute(m))
	}
	if r, err := HandleBaselineUnregisterAuthzHelper(BaselineUnregisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: "requirePermission",
	}); err != nil || !r.Unregistered {
		t.Fatalf("unregistering: %+v %v", r, err)
	}
	budget := budgetWhere(t, root, path, func(r ScanAllResponse) bool {
		return fitsAndWithholds(1)(r) && !hasActionable(r, namedGuardedFile) && r.Baseline.Reopened == 1
	})
	return root, path, before, budget
}

func hasActionable(r ScanAllResponse, file string) bool {
	for _, ep := range r.Actionable.Endpoints {
		if ep.File == file {
			return true
		}
	}
	return false
}

// S11 point 1, reopened items: a reopened item whose endpoint the budget
// withheld keeps its previous item verbatim — the "no gap" record and the
// acknowledgement untouched — and the next scan reopens it again as weakened.
// S11 point 5: the dropped-acknowledgement count counts only items the
// response named, so this response does not claim an acknowledgement it kept.
func TestScanAllNamed_WithheldReopenedItemKeepsItsPreviousItem(t *testing.T) {
	for _, acked := range []bool{false, true} {
		root, path, before, budget := reopenUnderBudget(t, acked)
		resp := scanAt(t, root, path, budget)
		if hasActionable(resp, namedGuardedFile) || resp.Baseline.Reopened != 1 {
			t.Fatalf("acked=%v fixture: the reopened endpoint must be withheld and still counted, reopened=%d",
				acked, resp.Baseline.Reopened)
		}
		after := storedItems(t, path)[before.FP]
		if itemYAML(t, after) != itemYAML(t, before) {
			t.Errorf("acked=%v: the withheld reopened item must keep its previous item verbatim.\nbefore: %s\nafter:  %s",
				acked, itemYAML(t, before), itemYAML(t, after))
		}
		if strings.Contains(resp.Baseline.Note, "acknowledgement on") {
			t.Errorf("acked=%v: the note claims a dropped acknowledgement on an item the response did not name: %q",
				acked, resp.Baseline.Note)
		}
		if strings.Contains(resp.Baseline.Note, "Each is known again on the next scan") {
			t.Errorf("acked=%v: the note still promises the withheld reopened item is known next scan: %q", acked, resp.Baseline.Note)
		}

		next := scanAt(t, root, path, ResponseBudgetBytes)
		var got []report.ReopenedConcern
		for _, ep := range next.Actionable.Endpoints {
			if ep.File == namedGuardedFile {
				got = append(got, ep.Reopened...)
			}
		}
		if len(got) != 1 || got[0].Cause != "weakened" {
			t.Fatalf("acked=%v: the next scan must reopen it again as weakened, got %+v", acked, got)
		}
		if acked {
			if !strings.Contains(next.Baseline.Note, "the acknowledgement on 1 of the ones this response names was dropped") {
				t.Errorf("once named, the dropped acknowledgement must be stated, note = %q", next.Baseline.Note)
			}
			if storedItems(t, path)[before.FP].Ack != nil {
				t.Error("once named, the weakened item's acknowledgement must be dropped in the file")
			}
		}
	}
}

// S11 point 3: convergence. Repeated FULL scans under a small budget each name
// a batch not named before; no item is recorded before the scan that names it;
// and the scans end with nothing withheld and every endpoint named exactly once
// — except the endpoints carrying a deterministic finding, which the budget
// never withholds and which are therefore named on every scan.
func TestScanAllNamed_RepeatedScansConvergeAndNameEachEndpointOnce(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	// The tightest kind of budget that still makes progress: it names exactly ONE
	// endpoint the budget could have withheld.
	budget := budgetWhere(t, root, path, func(r ScanAllResponse) bool {
		return fitsAndWithholds(1)(r) && len(renderedKeys(r))-len(pinnedKeys(r)) == 1
	})
	byEndpoint := endpointFPs(t, root, path)

	namedIn := map[string]int{} // endpoint key → the scan that named it
	pinnedEver := map[string]bool{}
	recorded := map[string]bool{}
	scans := 0
	for ; scans < 12; scans++ {
		resp := scanAt(t, root, path, budget)
		pinned := pinnedKeys(resp)
		for k := range pinned {
			pinnedEver[k] = true
		}
		keys := renderedKeys(resp)
		fresh := 0
		for key := range keys {
			if pinned[key] {
				continue
			}
			if prior, ok := namedIn[key]; ok {
				t.Errorf("scan %d named %s again (first named on scan %d)", scans, key, prior)
				continue
			}
			namedIn[key] = scans
			fresh++
		}
		for fp := range storedItems(t, path) {
			if recorded[fp] {
				continue
			}
			recorded[fp] = true
			owner := ""
			for key, fps := range byEndpoint {
				for _, f := range fps {
					if f == fp {
						owner = key
					}
				}
			}
			if !keys[owner] {
				t.Errorf("scan %d recorded %s, whose endpoint %s it did not name", scans, fp, owner)
			}
		}
		if resp.Budget.Withheld == 0 {
			break
		}
		if fresh == 0 {
			t.Fatalf("scan %d withheld %d endpoint(s) and named nothing new — no progress", scans, resp.Budget.Withheld)
		}
	}
	if scans < 2 {
		t.Fatalf("fixture: the scans converged in %d scan(s) — the budget never forced more than one batch", scans+1)
	}
	if scans == 12 {
		t.Fatal("the scans did not converge in 12 runs")
	}
	all := storedItems(t, path)
	for key, fps := range byEndpoint {
		if _, ok := namedIn[key]; !ok && !pinnedEver[key] {
			t.Errorf("endpoint %s was never named", key)
		}
		for _, fp := range fps {
			if _, ok := all[fp]; !ok {
				t.Errorf("endpoint %s: item %s was never recorded", key, fp)
			}
		}
	}
	t.Logf("converged in %d scans at budget %d: %v", scans+1, budget, namedIn)
}

// The regression lock on shared code: with ZERO withheld the stored baseline is
// byte-identical to Diff's Next — exactly what scan-all wrote before S11 — over
// a scan carrying new, changed, known, reopened and gone items at once. The
// expectation comes from the same buildScanAll the handler runs, on a copy of
// the same baseline, never from a re-implementation of the diff.
func TestScanAllNamed_ZeroWithheldRecordsDiffsNextByteForByte(t *testing.T) {
	root, path, _, _ := reopenUnderBudget(t, true)
	// A changed item and a gone one too.
	data := string(readBytes(t, filepath.Join(root, "app/orders/[id]/route.ts")))
	namedWrite(t, root, "app/orders/[id]/route.ts", strings.Replace(data, "(req: Request", "(request: Request", 1))
	scanAt(t, root, path, ResponseBudgetBytes)
	data = string(readBytes(t, filepath.Join(root, "app/invoices/[id]/route.ts")))
	namedWrite(t, root, "app/invoices/[id]/route.ts", strings.Replace(data, "(req: Request", "(request: Request", 1))
	if err := os.Remove(filepath.Join(root, "app/payments/[id]/route.ts")); err != nil {
		t.Fatal(err)
	}

	cp := filepath.Join(t.TempDir(), baseline.Name)
	if err := os.WriteFile(cp, readBytes(t, path), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, pending, err := buildScanAll(ScanAllRequest{Root: root, Language: "typescript"}, scope.Full(), cp)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(t.TempDir(), baseline.Name)
	if err := pending.diff.Next.Save(wantPath); err != nil {
		t.Fatal(err)
	}

	resp := scanAt(t, root, path, ResponseBudgetBytes)
	if resp.Budget.Withheld != 0 {
		t.Fatalf("fixture: the full budget withheld %d endpoint(s)", resp.Budget.Withheld)
	}
	if resp.Baseline.Changed == 0 || resp.Baseline.Gone == 0 || resp.Baseline.Known == 0 {
		t.Fatalf("fixture: want changed, gone and known items in one scan, delta = %+v", resp.Baseline)
	}
	if got, want := string(readBytes(t, path)), string(readBytes(t, wantPath)); got != want {
		t.Errorf("with nothing withheld the stored baseline must be Diff's Next byte for byte.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// S11 point 6, the declared limit, pinned. When the response fits its budget
// but leaves room for no endpoint the budget may withhold, the full scan names
// nothing new and records nothing new: repeating it makes no progress. The way
// forward is a scan narrowed with changed_files, which returns the withheld
// items as NEW (they were never recorded), or codefit-scan-endpoint. A form
// this change does NOT cover, written down so it is never mistaken for one it
// does.
func TestScanAllNamed_NoRoomForAnyDroppableEndpointMakesNoProgress(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	budget := budgetWhere(t, root, path, func(r ScanAllResponse) bool {
		return r.Budget.Withheld > 0 && len(renderedKeys(r)) == len(pinnedKeys(r)) && !strings.Contains(r.Budget.Note, "WARNING")
	})

	first := scanAt(t, root, path, budget)
	afterFirst := readBytes(t, path)
	second := scanAt(t, root, path, budget)
	if second.Budget.Withheld != first.Budget.Withheld || len(renderedKeys(second)) != len(renderedKeys(first)) {
		t.Errorf("the repeated scan was expected to name the same endpoints: withheld %d → %d",
			first.Budget.Withheld, second.Budget.Withheld)
	}
	if string(readBytes(t, path)) != string(afterFirst) {
		t.Error("the repeated scan recorded something — the limit this test declares no longer holds; update COVERAGE.md and the ADR")
	}

	withheldFile := "app/orders/[id]/route.ts"
	narrowed := scanAt(t, root, path, ResponseBudgetBytes, withheldFile)
	if !hasActionable(narrowed, withheldFile) || narrowed.Baseline.New == 0 {
		t.Errorf("a scan narrowed to a withheld file must return its items as new, delta = %+v", narrowed.Baseline)
	}
}

// S11 point 6, the way forward, through the real handler: after a full scan
// that withheld an actionable endpoint, a scan narrowed with changed_files to
// that endpoint's file names it, and every one of its items comes back as NEW —
// none known. Before S11 the withheld items had been recorded as seen, so the
// narrowed scan returned them as known and the endpoint was in no bucket.
func TestScanAllNamed_ScanNarrowedToAWithheldFileReturnsItsItemsAsNew(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	budget := budgetWhere(t, root, path, func(r ScanAllResponse) bool {
		return fitsAndWithholds(1)(r) && r.Actionable.Withheld >= 2
	})
	actionableAtFull := map[string]bool{}
	cp := filepath.Join(t.TempDir(), baseline.Name)
	for _, ep := range scanAt(t, root, cp, ResponseBudgetBytes).Actionable.Endpoints {
		actionableAtFull[ep.File+":"+strconv.Itoa(ep.Line)] = true
	}

	named := renderedKeys(scanAt(t, root, path, budget))
	fileOf := func(key string) string { return key[:strings.LastIndex(key, ":")] }
	namedFiles := map[string]bool{}
	for key := range named {
		namedFiles[fileOf(key)] = true
	}
	// A withheld actionable endpoint in a file the response named nothing in, so
	// the narrowed scan's delta counts that endpoint's items alone.
	var withheldKey string
	var withheldFPs []string
	for key, fps := range endpointFPs(t, root, path) {
		if actionableAtFull[key] && !namedFiles[fileOf(key)] && (withheldKey == "" || key < withheldKey) {
			withheldKey, withheldFPs = key, fps
		}
	}
	if withheldKey == "" {
		t.Fatal("fixture: the full scan withheld no actionable endpoint in a file it named nothing in — this test proves nothing")
	}
	withheldFile := fileOf(withheldKey)

	narrowed := scanAt(t, root, path, ResponseBudgetBytes, withheldFile)
	if !renderedKeys(narrowed)[withheldKey] {
		t.Errorf("a scan narrowed to the withheld file %s must name its endpoint %s", withheldFile, withheldKey)
	}
	if narrowed.Baseline.New != len(withheldFPs) || narrowed.Baseline.Known != 0 {
		t.Errorf("a scan narrowed to the withheld file %s must return its %d items as new and none known, delta = %+v",
			withheldFile, len(withheldFPs), narrowed.Baseline)
	}
}

// S11 point 6, second declared form: accepting a NEW item that no response
// ever named fails with "not in the baseline" — the item is not stored, so
// there is nothing to acknowledge until a response names it.
func TestScanAllNamed_AcceptingANeverNamedNewItemIsNotInTheBaseline(t *testing.T) {
	root := t.TempDir()
	budgetFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	budget := budgetWhere(t, root, path, fitsAndWithholds(2))
	resp := scanAt(t, root, path, budget)
	named := renderedKeys(resp)
	var fp string
	for key, fps := range endpointFPs(t, root, path) {
		if !named[key] && len(fps) > 0 {
			fp = fps[0]
		}
	}
	if fp == "" {
		t.Fatal("fixture: no withheld endpoint")
	}
	_, err := HandleBaselineAccept(BaselineAcceptRequest{Root: root, Fingerprints: []string{fp}, Reason: "accepted"})
	if err == nil || !strings.Contains(err.Error(), "not in the baseline") {
		t.Errorf("accepting a never-named new item must fail with \"not in the baseline\", got %v", err)
	}
}

// S11 point 5: the budget note says withheld endpoints are not recorded and
// are returned again.
func TestScanAllNamed_BudgetNoteSaysWithheldEndpointsAreNotRecorded(t *testing.T) {
	note := budgetNote(40000, 8, 1, 1, 1, false)
	if !strings.Contains(note, "NOT recorded in the baseline") || !strings.Contains(note, "returned again on the next scan") {
		t.Errorf("the budget note must say withheld endpoints are not recorded and come back, got %q", note)
	}
	if complete := budgetNote(40000, 8, 0, 0, 0, false); strings.Contains(complete, "NOT recorded") {
		t.Errorf("a response that withheld nothing must not talk about withheld endpoints, got %q", complete)
	}
}

// S11 point 5, still over budget: such a response records nothing (ADR 0061),
// so its delta note does not claim that the reopened items it names are
// recorded, nor that an acknowledgement was dropped — and the file is left
// byte for byte as it was.
func TestScanAllNamed_StillOverReopenNoteRecordsNothing(t *testing.T) {
	root, path, _, _ := reopenUnderBudget(t, true)
	before := readBytes(t, path)
	resp := scanAt(t, root, path, 500)
	if !strings.Contains(resp.Budget.Note, "WARNING") || resp.Baseline.Reopened != 1 {
		t.Fatalf("fixture: want a still-over response with one reopening, budget note %q reopened %d",
			resp.Budget.Note, resp.Baseline.Reopened)
	}
	note := resp.Baseline.Note
	if !strings.Contains(note, "the baseline is not saved: each is shown again on the next scan") ||
		strings.Contains(note, "is recorded") || strings.Contains(note, "acknowledgement on") {
		t.Errorf("a still-over response must say nothing is recorded and claim no dropped acknowledgement, got %q", note)
	}
	if string(readBytes(t, path)) != string(before) {
		t.Error("a still-over response must leave the baseline untouched")
	}
}

// S11 point 5, frontier endpoints: a reopened item on a frontier_pending
// endpoint is named there too (`reopened`), so a dropped acknowledgement on it
// is counted — the count reads both buckets a reopened item can be in.
func TestScanAllNamed_DroppedAcknowledgementOnAFrontierEndpointIsCounted(t *testing.T) {
	const file = "app/audit/route.ts"
	root := t.TempDir()
	namedWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n")
	namedWrite(t, root, file, `
export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  if (!allowed) return new Response("forbidden", { status: 403 });
  const body = await req.json();
  return Response.json(await AuditService.record(body));
}
`)
	path := filepath.Join(root, baseline.Name)
	if r, err := HandleBaselineRegisterAuthzHelper(BaselineRegisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: "requirePermission", Reason: "project RBAC wrapper",
	}); err != nil || !r.Registered {
		t.Fatalf("registering: %+v %v", r, err)
	}
	scanAt(t, root, path, ResponseBudgetBytes)
	var fps []string
	for fp, it := range storedItems(t, path) {
		if it.File == file && it.Category == "authz" {
			fps = append(fps, fp)
		}
	}
	if len(fps) != 1 {
		t.Fatalf("fixture: want one authz item for %s, got %v", file, fps)
	}
	if _, err := HandleBaselineAccept(BaselineAcceptRequest{Root: root, Fingerprints: fps, Reason: "admin-only"}); err != nil {
		t.Fatal(err)
	}
	scanAt(t, root, path, ResponseBudgetBytes) // stamps the reset record again
	if r, err := HandleBaselineUnregisterAuthzHelper(BaselineUnregisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: "requirePermission",
	}); err != nil || !r.Unregistered {
		t.Fatalf("unregistering: %+v %v", r, err)
	}

	resp := scanAt(t, root, path, ResponseBudgetBytes)
	var reopened []report.ReopenedConcern
	for _, ep := range resp.FrontierPending.Endpoints {
		if ep.File == file {
			reopened = append(reopened, ep.Reopened...)
		}
	}
	if len(reopened) != 1 || reopened[0].Cause != "weakened" || hasActionable(resp, file) {
		t.Fatalf("fixture: want the endpoint reopened as weakened in frontier_pending, got %+v (actionable=%v)",
			reopened, hasActionable(resp, file))
	}
	if !strings.Contains(resp.Baseline.Note, "the acknowledgement on 1 of the ones this response names was dropped") {
		t.Errorf("the dropped acknowledgement on a frontier endpoint must be counted, note = %q", resp.Baseline.Note)
	}
	if storedItems(t, path)[fps[0]].Ack != nil {
		t.Error("named, the weakened item's acknowledgement must be dropped in the file")
	}
}

// S11 point 1, the DB dimension: its section is never withheld, so every DB
// item is named and recorded as before — also when the budget withholds
// endpoints. The DB items are found through the stored file and the response's
// own db section, both from the real DB sensor.
func TestScanAllNamed_DBItemsAreRecordedWhenEndpointsAreWithheld(t *testing.T) {
	root := t.TempDir()
	dbCarryingFixture(t, root)
	path := filepath.Join(root, baseline.Name)
	budget := budgetWhere(t, root, path, fitsAndWithholds(2))
	resp := scanAt(t, root, path, budget)
	if resp.DB == nil || !resp.DB.Measured || (len(resp.DB.Findings) == 0 && len(resp.DB.Surface) == 0) {
		t.Fatalf("fixture: the DB dimension must run and show something, got %+v", resp.DB)
	}
	stored := storedItems(t, path)
	for _, f := range resp.DB.Findings {
		if _, ok := stored[f.Fingerprint]; !ok {
			t.Errorf("DB finding %s (%s) is named in the db section but was not recorded", f.ID, f.Fingerprint)
		}
	}
	for _, it := range resp.DB.Surface {
		if _, ok := stored[it.Fingerprint]; !ok {
			t.Errorf("DB surface item %s (%s) is named in the db section but was not recorded", it.ID, it.Fingerprint)
		}
	}
}
