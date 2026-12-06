package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/report"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// false-all-clears S10 / ADR 0091, end to end. Every test here drives the REAL
// MCP handlers over a REAL project on disk with the REAL provider. The defect:
// scan-all hides known surface by fingerprint alone, and the fingerprint is
// category + file + the first line of the handler — so an item whose gate
// opened after it became known (a registered helper unregistered, a guard
// removed from the body, a select removed) was in NO bucket on the next scan.

// reopenProject is a TypeScript project with NO cache: the reopening is a
// baseline behaviour and must not depend on the finding cache.
func reopenProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n")
	return root
}

func scanAllIn(t *testing.T, root, language string, changed ...string) mcp.ScanAllResponse {
	t.Helper()
	resp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: language, ChangedFiles: changed})
	if err != nil {
		t.Fatalf("scan-all: %v", err)
	}
	return resp
}

// inAnyBucket reports whether scan-all put the file in any of its three buckets.
func inAnyBucket(resp mcp.ScanAllResponse, file string) bool {
	if hasActionableFile(resp.Actionable.Endpoints, file) || hasCleanFile(resp.ResolvedClean.Endpoints, file) {
		return true
	}
	for _, e := range resp.FrontierPending.Endpoints {
		if e.File == file {
			return true
		}
	}
	return false
}

// reopenedOn returns the reopened concerns scan-all named on file's actionable
// endpoint.
func reopenedOn(resp mcp.ScanAllResponse, file string) []report.ReopenedConcern {
	var out []report.ReopenedConcern
	for _, ep := range resp.Actionable.Endpoints {
		if ep.File == file {
			out = append(out, ep.Reopened...)
		}
	}
	return out
}

// itemFor returns the single baseline item of (file, category).
func itemFor(t *testing.T, root, file, category string) baseline.Item {
	t.Helper()
	var found []baseline.Item
	for _, it := range loadBaseline(t, root).Items {
		if it.File == file && it.Category == category {
			found = append(found, it)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one %s item for %s in the baseline, got %+v", category, file, found)
	}
	return found[0]
}

// mustBeHidden asserts the scan put file in no bucket and reopened nothing —
// the precondition every reopening test starts from (the item is known).
func mustBeHidden(t *testing.T, resp mcp.ScanAllResponse, file, why string) {
	t.Helper()
	if inAnyBucket(resp, file) {
		t.Fatalf("%s: %s must be in no bucket (known), but it is in one", why, file)
	}
	if resp.Baseline.Reopened != 0 {
		t.Fatalf("%s: reopened = %d, want 0", why, resp.Baseline.Reopened)
	}
}

// assertReopened asserts file is back in the actionable bucket with exactly one
// reopened concern of the category and cause.
func assertReopened(t *testing.T, resp mcp.ScanAllResponse, file, category, cause string) report.ReopenedConcern {
	t.Helper()
	if !hasActionableFile(resp.Actionable.Endpoints, file) {
		t.Fatalf("%s must be back in the actionable bucket; actionable=%v clean=%+v", file,
			filesOf(resp.Actionable.Endpoints), resp.ResolvedClean.Endpoints)
	}
	var match []report.ReopenedConcern
	for _, r := range reopenedOn(resp, file) {
		if r.Category == category {
			match = append(match, r)
		}
	}
	if len(match) != 1 {
		t.Fatalf("want one reopened %s concern on %s, got %+v", category, file, reopenedOn(resp, file))
	}
	if match[0].Cause != cause || match[0].Fingerprint == "" || match[0].Reason == "" {
		t.Errorf("reopened concern = %+v, want cause %q with a fingerprint and a reason", match[0], cause)
	}
	return match[0]
}

// S10 rule 1, TypeScript: a helper unregistered after the endpoint became
// known reopens it on the next scan-all.
func TestScanAll_UnregisteredHelperReopensTheKnownEndpoint(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")

	first := scanAllIn(t, root, "typescript")
	if !hasCleanFile(first.ResolvedClean.Endpoints, helperGuardedFile) {
		t.Fatalf("fixture: with the helper registered the endpoint must be resolved_clean on the first scan")
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "second scan")

	unregisterHelper(t, root, "requirePermission")
	resp := scanAllIn(t, root, "typescript")
	r := assertReopened(t, resp, helperGuardedFile, "authz", "weakened")
	if !strings.Contains(r.Reason, "known_authz_detected: true → false") {
		t.Errorf("the reason must name the fact that flipped, got %q", r.Reason)
	}
	if resp.Baseline.Reopened != 1 || resp.Baseline.ReopenedUnrecorded != 0 {
		t.Errorf("baseline delta reopened=%d reopened_unrecorded=%d, want 1/0", resp.Baseline.Reopened, resp.Baseline.ReopenedUnrecorded)
	}
	if !strings.Contains(resp.Baseline.Note, "1 reopened") {
		t.Errorf("the delta note must state the reopening, got %q", resp.Baseline.Note)
	}
	// Previous behaviour: surface never blocks — blocked comes only from
	// deterministic security criticals, and a reopening does not change that.
	if resp.Blocked == nil || *resp.Blocked {
		t.Errorf("blocked = %v, want false (a reopened surface item is a question, never a block)", resp.Blocked)
	}
}

// S10 rule 1, Go: the Go provider states known_authz_detected only while a
// helper is registered, so unregistering turns a present true into an absent
// key — the gate outcome flips, and that is what the record compares.
func TestScanAll_GoUnregisteredHelperReopensTheKnownHandler(t *testing.T) {
	root := goHelperProject(t)
	registerHelperFor(t, root, "go", "mustBeAdmin")

	first := scanAllIn(t, root, "go")
	if !hasCleanFile(first.ResolvedClean.Endpoints, "handlers/h.go") {
		t.Fatalf("fixture: with mustBeAdmin registered the Go handler must be resolved_clean, got actionable=%v clean=%+v",
			filesOf(first.Actionable.Endpoints), first.ResolvedClean.Endpoints)
	}
	mustBeHidden(t, scanAllIn(t, root, "go"), "handlers/h.go", "second scan")

	if resp, err := mcp.HandleBaselineUnregisterAuthzHelper(mcp.BaselineUnregisterAuthzHelperRequest{
		Root: root, Language: "go", HelperName: "mustBeAdmin",
	}); err != nil || !resp.Unregistered {
		t.Fatalf("unregistering: %+v err=%v", resp, err)
	}
	r := assertReopened(t, scanAllIn(t, root, "go"), "handlers/h.go", "authz", "weakened")
	if !strings.Contains(r.Reason, "known_authz_detected: true → absent") {
		t.Errorf("the reason must name the fact that went away, got %q", r.Reason)
	}
}

// S10 rule 2: the guard call is removed from the handler body while its first
// line — the fingerprint's content — stays the same.
func TestScanAll_GuardRemovedFromTheBodyReopensTheKnownEndpoint(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	before := itemFor(t, root, helperGuardedFile, "authz")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "second scan")

	mustWrite(t, root, helperGuardedFile, `
export async function POST(req: Request) {
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`)
	resp := scanAllIn(t, root, "typescript")
	assertReopened(t, resp, helperGuardedFile, "authz", "weakened")
	if after := itemFor(t, root, helperGuardedFile, "authz"); after.FP != before.FP {
		t.Fatalf("fixture: the fingerprint changed (%s → %s), so this is the `changed` path, not the defect", before.FP, after.FP)
	}
}

// S10 rule 3: every surface category with a gate, not only authorization. An
// over-fetch whose select is removed — the find call's first line unchanged,
// so the fingerprint is too — reopens as an exposure gap.
func TestScanAll_SelectRemovedReopensTheKnownOverfetch(t *testing.T) {
	const file = "app/users/route.ts"
	root := reopenProject(t)
	mustWrite(t, root, file, `
export async function GET() {
  const users = await prisma.user.findMany({
    select: { id: true, name: true },
  });
  return Response.json(users);
}
`)
	scanAllIn(t, root, "typescript")
	before := itemFor(t, root, file, "overfetch")
	if before.Gate == nil || before.Gate.Gap {
		t.Fatalf("fixture: the over-fetch with select must be recorded with no gap, got %+v", before.Gate)
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), file, "second scan")

	mustWrite(t, root, file, `
export async function GET() {
  const users = await prisma.user.findMany({
  });
  return Response.json(users);
}
`)
	resp := scanAllIn(t, root, "typescript")
	r := assertReopened(t, resp, file, "overfetch", "weakened")
	if !strings.Contains(r.Reason, "field_limiting_detected: true → false") {
		t.Errorf("the reason must name field_limiting_detected, got %q", r.Reason)
	}
	if after := itemFor(t, root, file, "overfetch"); after.FP != before.FP {
		t.Fatalf("fixture: the fingerprint changed, so this is the `changed` path, not the defect")
	}
}

// stripGateRecords removes the gate record from every item of the saved
// baseline — exactly what an older binary, which does not know the field, does
// when it re-saves the file.
func stripGateRecords(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, baseline.Name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	items, _ := doc["items"].([]any)
	stripped := 0
	for _, raw := range items {
		if m, ok := raw.(map[string]any); ok {
			if _, has := m["gate"]; has {
				delete(m, "gate")
				stripped++
			}
		}
	}
	if stripped == 0 {
		t.Fatal("no item carried a gate record — the strip proves nothing")
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// S10 rule 4 (and the fail-safe of an older binary): a baseline whose items
// carry no record shows a gap-now item ONCE — every response here names every
// endpoint (ADR 0092) — with a reason that does not claim it weakened, and
// stamps a no-gap item silently. Rule 5 follows: the scan after that hides both
// again.
func TestScanAll_UnrecordedEntriesAreShownOnlyWithAGapNow(t *testing.T) {
	const open = "app/open/route.ts"
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	mustWrite(t, root, open, `
export async function POST(req: Request) {
  await prisma.setting.update({ where: { key: "y" }, data: { value: "z" } });
  return Response.json({ ok: true });
}
`)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	stripGateRecords(t, root)
	if itemFor(t, root, open, "authz").Gate != nil || itemFor(t, root, helperGuardedFile, "authz").Gate != nil {
		t.Fatal("fixture: the strip left a record behind")
	}

	resp := scanAllIn(t, root, "typescript")
	r := assertReopened(t, resp, open, "authz", "unrecorded")
	if strings.Contains(strings.ToLower(r.Reason), "weaken") || !strings.Contains(r.Reason, "cannot tell whether") {
		t.Errorf("the unrecorded reason must say codefit cannot tell, never claim a weakening: %q", r.Reason)
	}
	if inAnyBucket(resp, helperGuardedFile) {
		t.Errorf("an unrecorded item with no gap now must stay hidden; %s is in a bucket", helperGuardedFile)
	}
	if resp.Baseline.Reopened != 1 || resp.Baseline.ReopenedUnrecorded != 1 {
		t.Errorf("delta reopened=%d reopened_unrecorded=%d, want 1/1", resp.Baseline.Reopened, resp.Baseline.ReopenedUnrecorded)
	}
	for _, f := range []string{open, helperGuardedFile} {
		if itemFor(t, root, f, "authz").Gate == nil {
			t.Fatalf("%s must be stamped with a record after the scan", f)
		}
	}
	if g := itemFor(t, root, helperGuardedFile, "authz").Gate; g.Gap {
		t.Errorf("the guarded item must be stamped gap=false, got %+v", g)
	}

	again := scanAllIn(t, root, "typescript")
	mustBeHidden(t, again, open, "the scan after the unrecorded showing")
	mustBeHidden(t, again, helperGuardedFile, "the scan after the unrecorded showing")
}

// S10 rule 5: a reopened item is shown until a response names its endpoint —
// here the first one does — and the next scan hides it again and counts it
// known.
func TestScanAll_ReopenedEndpointIsKnownAgainOnTheNextScan(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	unregisterHelper(t, root, "requirePermission")
	assertReopened(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "authz", "weakened")

	next := scanAllIn(t, root, "typescript")
	mustBeHidden(t, next, helperGuardedFile, "the scan after a reopening")
	if next.Baseline.Known == 0 {
		t.Errorf("the reopened item must be counted known again, delta=%+v", next.Baseline)
	}
	if g := itemFor(t, root, helperGuardedFile, "authz").Gate; g == nil || !g.Gap {
		t.Errorf("after the reopening the record must say gap=true, got %+v", g)
	}
}

// S10 rule 6: an acknowledged item that weakens loses its acknowledgement —
// in the saved file — and is shown.
func TestScanAll_AcknowledgedEndpointThatWeakensLosesItsAcknowledgement(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	fp := itemFor(t, root, helperGuardedFile, "authz").FP
	if _, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{Root: root, Fingerprints: []string{fp}, Reason: "admin-only, guarded"}); err != nil {
		t.Fatal(err)
	}
	if itemFor(t, root, helperGuardedFile, "authz").Ack == nil {
		t.Fatal("fixture: accept did not acknowledge the item")
	}
	// S11 point 4 (ADR 0092): the accept reset the item's "no gap" record to
	// unrecorded; a scan stamps it again, so the item enters the weakening with
	// a recorded "no gap" AND the acknowledgement — the case point 6 is about.
	// TestScanAll_AcceptThenWeakenWithNoScanBetweenKeepsTheAcknowledgement pins
	// the case without that scan.
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "the scan after the accept")

	unregisterHelper(t, root, "requirePermission")
	resp := scanAllIn(t, root, "typescript")
	r := assertReopened(t, resp, helperGuardedFile, "authz", "weakened")
	if !strings.Contains(r.Reason, "acknowledgement is dropped when a response names it") {
		t.Errorf("the reason must say the acknowledgement was dropped, got %q", r.Reason)
	}
	if ack := itemFor(t, root, helperGuardedFile, "authz").Ack; ack != nil {
		t.Errorf("the saved file must no longer carry the acknowledgement, got %+v", ack)
	}
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root, Filter: "acknowledged"})
	if err != nil {
		t.Fatal(err)
	}
	if list.Count != 0 {
		t.Errorf("baseline-list must show no acknowledged item, got %+v", list.Items)
	}
}

// S10 rule 7: an item that gets stronger stays hidden and its record is
// refreshed — proved twice: the file says gap=false, and a later weakening is
// then reported as such (it would not be if the record had kept gap=true).
func TestScanAll_StrengthenedEndpointStaysHiddenAndItsRecordIsRefreshed(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	scanAllIn(t, root, "typescript")
	if g := itemFor(t, root, helperGuardedFile, "authz").Gate; g == nil || !g.Gap {
		t.Fatalf("fixture: with no helper registered the item must be recorded with a gap, got %+v", g)
	}

	registerHelper(t, root, "requirePermission")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "the strengthening scan")
	if g := itemFor(t, root, helperGuardedFile, "authz").Gate; g == nil || g.Gap {
		t.Fatalf("the record must be refreshed to gap=false, got %+v", g)
	}

	unregisterHelper(t, root, "requirePermission")
	assertReopened(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "authz", "weakened")
}

// A narrowed scan (changed_files) never opens the out-of-scope file, so it
// carries that item's record forward unchanged — and the next full scan still
// measures the weakening against what was last SEEN.
func TestScanAll_NarrowedScanCarriesTheRecordOfOutOfScopeItems(t *testing.T) {
	const other = "app/other/route.ts"
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	mustWrite(t, root, other, `
export async function POST(req: Request) {
  await prisma.setting.update({ where: { key: "y" }, data: { value: "z" } });
  return Response.json({ ok: true });
}
`)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	before := itemFor(t, root, helperGuardedFile, "authz")
	if before.Gate == nil {
		t.Fatalf("fixture: the full scan must record %s, got no record", helperGuardedFile)
	}

	unregisterHelper(t, root, "requirePermission")
	narrowed := scanAllIn(t, root, "typescript", other)
	if inAnyBucket(narrowed, helperGuardedFile) || narrowed.Baseline.Reopened != 0 {
		t.Fatalf("a narrowed scan that did not open %s must not report it", helperGuardedFile)
	}
	after := itemFor(t, root, helperGuardedFile, "authz")
	if after.Gate == nil || after.Gate.Gap != before.Gate.Gap || after.Gate.Facts["known_authz_detected"] != before.Gate.Facts["known_authz_detected"] {
		t.Fatalf("the out-of-scope item's record changed across a narrowed scan: %+v → %+v", before.Gate, after.Gate)
	}

	assertReopened(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "authz", "weakened")
}

// record-verdict creates the item when it is the first to see it, and writes
// the gate record with it.
func TestRecordVerdict_WritesTheGateRecordOnTheItemItCreates(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	item := authzItem(t, scanSecurity(t, root).Surface)

	resp, err := mcp.HandleBaselineRecordVerdict(mcp.BaselineRecordVerdictRequest{
		Root: root, Language: "typescript",
		Verdicts: []surface.Confirmation{{
			SurfaceID: item.ID, Category: item.Category, File: item.File, Line: item.Line,
			Verdict: surface.VerdictVulnerable, Reasoning: "no recognized guard", Confidence: 0.7,
		}},
	})
	if err != nil || len(resp.Persisted) != 1 {
		t.Fatalf("record-verdict: %+v err=%v", resp, err)
	}
	g := itemFor(t, root, helperGuardedFile, "authz").Gate
	if g == nil || !g.Gap {
		t.Errorf("the created item must carry its gate record (gap=true: requirePermission is not registered), got %+v", g)
	}
}

// Negative fixture: an unchanged known item stays hidden. Reason: nothing about
// it changed — showing it would be the noise the baseline exists to remove.
func TestScanAll_UnchangedKnownEndpointStaysHidden(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "second scan")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "third scan")
}

// Negative fixture, declared not covered: the BODY of a registered helper no
// longer checking anything. Reason: codefit recognizes a helper by its name at
// the call site and never reads the helper's body, so the handler's facts — and
// therefore its gate — are unchanged. This test pins the limit; if it starts
// failing, COVERAGE.md is wrong and must change with it.
func TestScanAll_HelperBodyChangeIsNotCovered(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, "lib/authz.ts", `
export async function requirePermission(p: string) {
  const session = await getSession();
  return session?.roles?.includes(p) ?? false;
}
`)
	mustWrite(t, root, helperGuardedFile, `import { requirePermission } from "../../lib/authz";
`+helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "second scan")

	mustWrite(t, root, "lib/authz.ts", `
export async function requirePermission(p: string) {
  return true;
}
`)
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "declared limit: helper body changed")
}

// Negative fixture, declared not covered: one recognized guard swapped for
// another, or one of two removed. Reason: the facts record THAT a recognized
// guard gates the handler, not WHICH one, so the gate is unchanged.
func TestScanAll_RecognizedGuardSwappedOrOneOfTwoRemovedIsNotCovered(t *testing.T) {
	root := reopenProject(t)
	registerHelper(t, root, "requirePermission")
	registerHelper(t, root, "requireRole")
	mustWrite(t, root, helperGuardedFile, `
export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  const role = await requireRole("owner");
  if (!allowed || !role) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`)
	scanAllIn(t, root, "typescript")
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "second scan")

	// One of two removed.
	mustWrite(t, root, helperGuardedFile, `
export async function POST(req: Request) {
  const role = await requireRole("owner");
  if (!role) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`)
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "declared limit: one of two guards removed")

	// Swapped for another recognized guard.
	mustWrite(t, root, helperGuardedFile, `
export async function POST(req: Request) {
  const allowed = await requirePermission("viewer");
  if (!allowed) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`)
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "declared limit: guard swapped")
}

// Negative fixture, declared not covered: authorization in app-level
// middleware. Reason: codefit reads the handler body only; the handler had a
// gap all along (no guard in its body), so removing middleware.ts changes
// nothing codefit measured — the item stays known, as it was.
func TestScanAll_AppLevelMiddlewareRemovalIsNotCovered(t *testing.T) {
	const open = "app/open/route.ts"
	root := reopenProject(t)
	mustWrite(t, root, "middleware.ts", `
import { NextResponse } from "next/server";
export async function middleware(req: Request) {
  const session = await getSession(req);
  if (!session) return new NextResponse("unauthorized", { status: 401 });
  return NextResponse.next();
}
export const config = { matcher: ["/open/:path*"] };
`)
	mustWrite(t, root, open, `
export async function POST(req: Request) {
  await prisma.setting.update({ where: { key: "y" }, data: { value: "z" } });
  return Response.json({ ok: true });
}
`)
	first := scanAllIn(t, root, "typescript")
	if !hasActionableFile(first.Actionable.Endpoints, open) {
		t.Fatalf("fixture: the handler with no guard in its body must be actionable on the first scan")
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), open, "second scan")

	if err := os.Remove(filepath.Join(root, "middleware.ts")); err != nil {
		t.Fatal(err)
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), open, "declared limit: app-level middleware removed")
}

// The two counts are measurements, like new/changed/known: present on every
// scan-all response, 0 included, so "nothing reopened" is a claim codefit makes
// rather than an absent key a reader has to interpret.
func TestScanAll_ReopenCountsArePresentAsMeasuredZeros(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	_, wire := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	var delta map[string]json.RawMessage
	if err := json.Unmarshal(wire["baseline"], &delta); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"reopened", "reopened_unrecorded"} {
		if got := string(delta[k]); got != "0" {
			t.Errorf("baseline.%s = %q on a first scan, want the key present with 0", k, got)
		}
	}
	if strings.Contains(string(wire["baseline"]), "reopened —") {
		t.Errorf("a scan that reopened nothing must not mention reopening in the note: %s", wire["baseline"])
	}
}

// A frontier endpoint (its data leaves the handler body) can carry an authz
// gap too, so it can be reopened. It is then back in the frontier bucket, and
// the cause and reason must ride on it there — not only on actionable ones.
func TestScanAll_ReopenedFrontierEndpointCarriesItsReason(t *testing.T) {
	const file = "app/frontier/route.ts"
	root := reopenProject(t)
	mustWrite(t, root, file, `
export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  if (!allowed) return new Response("forbidden", { status: 403 });
  return Response.json(await settingsService.update(await req.json()));
}
`)
	registerHelper(t, root, "requirePermission")
	first := scanAllIn(t, root, "typescript")
	if !inAnyBucket(first, file) {
		t.Fatalf("fixture: the endpoint must be in a bucket on the first scan; got %+v", first)
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), file, "second scan")

	unregisterHelper(t, root, "requirePermission")
	resp := scanAllIn(t, root, "typescript")
	var got []report.ReopenedConcern
	inFrontier := false
	for _, e := range resp.FrontierPending.Endpoints {
		if e.File == file {
			inFrontier = true
			got = e.Reopened
		}
	}
	if !inFrontier {
		t.Fatalf("fixture: want the reopened endpoint in frontier_pending; actionable=%v", filesOf(resp.Actionable.Endpoints))
	}
	if len(got) != 1 || got[0].Category != "authz" || got[0].Cause != "weakened" || got[0].Reason == "" {
		t.Errorf("the frontier endpoint must name its reopened authz concern with cause and reason, got %+v", got)
	}
}

// The Go fingerprint's content is `func` plus the handler's name, so removing the
// helper call from the body leaves it unchanged: the handler must reopen.
func TestScanAll_GoGuardRemovedFromTheBodyReopensTheKnownHandler(t *testing.T) {
	root := goHelperProject(t)
	registerHelperFor(t, root, "go", "mustBeAdmin")
	scanAllIn(t, root, "go")
	before := itemFor(t, root, "handlers/h.go", "authz")
	mustBeHidden(t, scanAllIn(t, root, "go"), "handlers/h.go", "second scan")

	mustWrite(t, root, "handlers/h.go", `package handlers

import "net/http"

func Purge(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("purged"))
}

func mustBeAdmin(r *http.Request) {}
`)
	assertReopened(t, scanAllIn(t, root, "go"), "handlers/h.go", "authz", "weakened")
	if after := itemFor(t, root, "handlers/h.go", "authz"); after.FP != before.FP {
		t.Fatalf("fixture: the fingerprint changed, so this is the `changed` path, not the defect")
	}
}

// The delta note states only what happened: it mentions a dropped
// acknowledgement only when a reopening dropped one, and it names no bucket,
// because a reopened item can land in actionable or in frontier_pending.
func TestScanAll_ReopenNoteMentionsADroppedAcknowledgementOnlyWhenOneWas(t *testing.T) {
	reopen := func(t *testing.T, accept bool) string {
		t.Helper()
		root := reopenProject(t)
		mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
		registerHelper(t, root, "requirePermission")
		scanAllIn(t, root, "typescript")
		if accept {
			fp := itemFor(t, root, helperGuardedFile, "authz").FP
			if _, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{Root: root, Fingerprints: []string{fp}, Reason: "guarded"}); err != nil {
				t.Fatal(err)
			}
			// The accept reset the "no gap" record (S11 point 4); a scan stamps it
			// again before the weakening.
			scanAllIn(t, root, "typescript")
		}
		unregisterHelper(t, root, "requirePermission")
		resp := scanAllIn(t, root, "typescript")
		if resp.Baseline.Reopened != 1 {
			t.Fatalf("fixture: want one reopening, delta=%+v", resp.Baseline)
		}
		return resp.Baseline.Note
	}

	plain := reopen(t, false)
	if strings.Contains(plain, "acknowledgement") {
		t.Errorf("no reopened item carried an acknowledgement, yet the note mentions one: %q", plain)
	}
	if strings.Contains(plain, "actionable endpoint") {
		t.Errorf("the note must not name a bucket the reopened item may not be in: %q", plain)
	}
	acked := reopen(t, true)
	if !strings.Contains(acked, "the acknowledgement on 1 of the ones this response names was dropped") {
		t.Errorf("a reopening that dropped an acknowledgement must say so in the note: %q", acked)
	}
}

// S11 point 4 (ADR 0092), the consequence stated: an item accepted and then
// weakened with NO scan in between — the accept reset its "no gap" record, so
// there is nothing to measure a weakening against — is shown as unrecorded
// until a scan-all response names its endpoint, and KEEPS the acknowledgement just given; the scan after hides it
// as acknowledged. This is the protection for an item whose weakening no
// response named (its endpoint withheld) and that a human accepted anyway.
func TestScanAll_AcceptThenWeakenWithNoScanBetweenKeepsTheAcknowledgement(t *testing.T) {
	root := reopenProject(t)
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	scanAllIn(t, root, "typescript")
	fp := itemFor(t, root, helperGuardedFile, "authz").FP
	if _, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{Root: root, Fingerprints: []string{fp}, Reason: "admin-only, guarded"}); err != nil {
		t.Fatal(err)
	}
	if g := itemFor(t, root, helperGuardedFile, "authz").Gate; g != nil {
		t.Fatalf("accepting must reset a recorded no-gap to unrecorded, got %+v", g)
	}

	unregisterHelper(t, root, "requirePermission")
	assertReopened(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "authz", "unrecorded")
	if itemFor(t, root, helperGuardedFile, "authz").Ack == nil {
		t.Error("the acknowledgement just given must be kept")
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), helperGuardedFile, "the scan after the unrecorded showing")
}
