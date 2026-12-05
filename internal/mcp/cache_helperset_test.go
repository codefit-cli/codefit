package mcp_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/cache"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// These tests drive the REAL handlers over a REAL project with the REAL
// TypeScript provider and a REAL on-disk finding cache (cache.enabled: true in
// the project's .codefit.yaml). Nothing here assembles a cache entry or a
// surface item by hand: every value compared was computed by the production
// path.
//
// The defect they lock (false-all-clears S3): the cache key did not include the
// set of recognized authorization helpers. A result computed while a project
// helper was registered — "a known authz helper WAS detected" — was served after
// the helper was unregistered, so an endpoint nothing recognizes as guarded any
// more kept reading as guarded. That is a false all-clear, served by the cache
// alone: a cold scan of the same bytes reports the gap.

// helperGuardedRoute is an authz-only endpoint (a sensitive mutation with no
// client identifier) whose ONLY guard is a project helper the built-in set does
// not know. With requirePermission registered, codefit recognizes the guard and
// its result gates the handler; without it, the endpoint has no known guard.
const helperGuardedRoute = `
export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  if (!allowed) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`

const helperGuardedFile = "app/admin/route.ts"

// cachedHelperProject is a project with the finding cache switched ON, in its
// default directory (.codefit/cache), and the helper-guarded route.
func cachedHelperProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\ncache:\n  enabled: true\n")
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	return root
}

func registerHelper(t *testing.T, root, name string) {
	t.Helper()
	resp, err := mcp.HandleBaselineRegisterAuthzHelper(mcp.BaselineRegisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: name, Reason: "project RBAC wrapper",
	})
	if err != nil || !resp.Registered {
		t.Fatalf("registering %q: registered=%v err=%v", name, resp.Registered, err)
	}
}

func unregisterHelper(t *testing.T, root, name string) {
	t.Helper()
	resp, err := mcp.HandleBaselineUnregisterAuthzHelper(mcp.BaselineUnregisterAuthzHelperRequest{
		Root: root, Language: "typescript", HelperName: name,
	})
	if err != nil || !resp.Unregistered {
		t.Fatalf("unregistering %q: unregistered=%v err=%v", name, resp.Unregistered, err)
	}
}

func scanSecurity(t *testing.T, root string) mcp.ScanResponse {
	t.Helper()
	resp, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("scan-security: %v", err)
	}
	return resp
}

// authzItem returns the authz surface item of the helper-guarded route.
func authzItem(t *testing.T, surface []findings.SurfaceItem) findings.SurfaceItem {
	t.Helper()
	for _, it := range surface {
		if it.File == helperGuardedFile && it.Category == "authz" {
			return it
		}
	}
	t.Fatalf("no authz surface item for %s in %+v — the fixture cannot prove anything", helperGuardedFile, surface)
	return findings.SurfaceItem{}
}

// cacheEntries lists every entry file under the project's default cache dir,
// relative to it, sorted. An entry is written on a MISS and only on a miss, so a
// new name here is the proof the run recomputed a file instead of reusing one.
func cacheEntries(t *testing.T, root string) []string {
	t.Helper()
	dir := filepath.Join(root, ".codefit", "cache")
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".json") {
			rel, relErr := filepath.Rel(dir, p)
			if relErr != nil {
				return relErr
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("listing cache entries under %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// S3, the false all-clear itself, through codefit-scan-security: scan while a
// helper is registered, unregister it, scan the UNCHANGED file again. The second
// result must be the one a cold scan computes — no known guard — and it must
// come from a fresh analysis, not from the entry the first scan wrote.
func TestScanSecurity_CacheDoesNotServeAResultComputedUnderAnotherHelperSet(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")

	first := scanSecurity(t, root)
	if got := authzItem(t, first.Surface).StructuralFacts["known_authz_detected"]; !got {
		t.Fatalf("with requirePermission registered, known_authz_detected = %v, want true — "+
			"the fixture does not exercise the helper at all", got)
	}
	entriesA := cacheEntries(t, root)
	if len(entriesA) == 0 {
		t.Fatal("the first scan wrote no cache entry — the cache is not on, so this test proves nothing")
	}

	unregisterHelper(t, root, "requirePermission")
	second := scanSecurity(t, root)

	if len(second.RecognizedAuthzHelpers) != 0 {
		t.Fatalf("recognized_authz_helpers = %v after unregistering, want [] — the baseline did not change",
			second.RecognizedAuthzHelpers)
	}
	item := authzItem(t, second.Surface)
	if item.StructuralFacts["known_authz_detected"] {
		t.Errorf("after unregistering the only helper, known_authz_detected is still true and the signals read %q — "+
			"the cache served the result computed under the OLD helper set: an endpoint nothing recognizes "+
			"as guarded reads as guarded (a false all-clear)", item.StructuralSignals)
	}
	for _, s := range item.StructuralSignals {
		if strings.Contains(s, "requirePermission") && strings.Contains(strings.ToLower(s), "registered") {
			t.Errorf("a signal still names the unregistered helper as registered: %q", s)
		}
	}
	if entriesB := cacheEntries(t, root); len(entriesB) <= len(entriesA) {
		t.Errorf("no new cache entry after the helper set changed (before %v, after %v) — the second scan "+
			"reused an entry instead of analysing the file under the new helper set", entriesA, entriesB)
	}

	// Cold reference: the same bytes with no helper, no cache. The warm result
	// under the new helper set must equal it.
	cold := t.TempDir()
	mustWrite(t, cold, helperGuardedFile, helperGuardedRoute)
	ref := authzItem(t, scanSecurity(t, cold).Surface)
	if got, want := item.StructuralFacts["known_authz_detected"], ref.StructuralFacts["known_authz_detected"]; got != want {
		t.Errorf("warm known_authz_detected = %v, cold = %v — the cache changed the answer", got, want)
	}
	if got, want := strings.Join(item.StructuralSignals, " | "), strings.Join(ref.StructuralSignals, " | "); got != want {
		t.Errorf("warm signals differ from a cold scan of the same bytes.\nwarm: %s\ncold: %s", got, want)
	}
}

// S3 through codefit-scan-all. The cache is shared by every tool that runs the
// security sensor, so an entry scan-security wrote while a helper was
// registered is one scan-all can be served. Here scan-security warms the cache
// with the helper registered, the helper is unregistered, and scan-all runs for
// the first time: the endpoint must be actionable, never resolved_clean.
//
// Why scan-all is not simply run twice: its first run records the endpoint in
// the baseline, so a second run would answer through the baseline, not only the
// sensor. That used to mean `known` — in no bucket — whatever the cache did; since
// ADR 0091 (false-all-clears S10) the weakened endpoint comes back as `reopened`
// (scanall_reopen_test.go proves that path, with no cache at all). Either way the
// baseline, not the cache, would be deciding what shows; this ordering keeps the
// endpoint NEW so the buckets show exactly what the sensor returned.
func TestScanAll_CacheDoesNotServeAResultComputedUnderAnotherHelperSet(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")

	warm := scanSecurity(t, root)
	if !authzItem(t, warm.Surface).StructuralFacts["known_authz_detected"] {
		t.Fatal("with the helper registered the guard must be recognized — the fixture proves nothing")
	}
	if len(cacheEntries(t, root)) == 0 {
		t.Fatal("scan-security wrote no cache entry — the cache is not on, so this test proves nothing")
	}

	unregisterHelper(t, root, "requirePermission")
	resp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatal(err)
	}
	if hasCleanFile(resp.ResolvedClean.Endpoints, helperGuardedFile) {
		t.Errorf("after unregistering its only helper, %s is resolved_clean — the cache served the verdict "+
			"computed under the old helper set (a false all-clear)", helperGuardedFile)
	}
	if !hasActionableFile(resp.Actionable.Endpoints, helperGuardedFile) {
		t.Errorf("after unregistering its only helper, %s must be actionable; actionable=%v clean=%+v",
			helperGuardedFile, filesOf(resp.Actionable.Endpoints), resp.ResolvedClean.Endpoints)
	}
}

// traceEntry marks the single cache entry the project holds with a tracer
// signal and returns it. The tracer is NOT a value the production path can
// produce, on purpose: it is a provenance probe, not a reality the test locks.
// A response that carries it was served from that entry; one that does not was
// computed afresh. Key and parse status are kept, so the entry stays one the
// cache accepts (cache.Get verifies both).
func traceEntry(t *testing.T, root string) string {
	t.Helper()
	entries := cacheEntries(t, root)
	if len(entries) != 1 {
		t.Fatalf("want exactly one cache entry (one source file), got %v", entries)
	}
	path := filepath.Join(root, ".codefit", "cache", filepath.FromSlash(entries[0]))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var e cache.Entry
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatal(err)
	}
	if len(e.Surface) == 0 || e.Parse == nil || e.Key == "" {
		t.Fatalf("the entry is not a real surface-bearing entry: %+v", e)
	}
	const tracer = "TRACER: served from the cache entry written by the first scan"
	for i := range e.Surface {
		e.Surface[i].StructuralSignals = append(e.Surface[i].StructuralSignals, tracer)
	}
	out, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return tracer
}

func carriesTracer(surface []findings.SurfaceItem, tracer string) bool {
	for _, it := range surface {
		if slices.Contains(it.StructuralSignals, tracer) {
			return true
		}
	}
	return false
}

// The previous behaviour still holds where nothing changed: with the SAME
// helper set, a second scan of the unchanged file is served from the entry the
// first scan wrote. The fix must not turn the cache into a permanent miss.
func TestScanSecurity_UnchangedHelperSetStillHitsTheCache(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")

	first := scanSecurity(t, root)
	tracer := traceEntry(t, root)

	second := scanSecurity(t, root)
	if !carriesTracer(second.Surface, tracer) {
		t.Error("with an unchanged helper set the second scan did not use the cached entry — the key is not " +
			"stable across runs, so the cache never hits")
	}
	if got, want := authzItem(t, second.Surface).StructuralFacts["known_authz_detected"],
		authzItem(t, first.Surface).StructuralFacts["known_authz_detected"]; got != want {
		t.Errorf("known_authz_detected changed between two scans with the same helper set: %v → %v", want, got)
	}
}

// The tracer form of the S3 test: after the helper set changes, the response
// must not carry anything from the entry written under the old set.
func TestScanSecurity_ChangedHelperSetNeverServesTheOldEntry(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")
	scanSecurity(t, root)
	tracer := traceEntry(t, root)

	unregisterHelper(t, root, "requirePermission")
	if carriesTracer(scanSecurity(t, root).Surface, tracer) {
		t.Error("after unregistering the helper the scan was served the entry written under the old helper set")
	}

	// And going BACK to the first set reuses the first set's entry: it is
	// still the right answer for that set.
	registerHelper(t, root, "requirePermission")
	if !carriesTracer(scanSecurity(t, root).Surface, tracer) {
		t.Error("re-registering the same helper did not reuse the entry computed under that same set")
	}
}

// With the cache disabled nothing is written and the answer does not depend on
// it: a project whose .codefit.yaml has no cache: section creates no cache
// directory. The config file is PRESENT on purpose: with no config at all the
// sensor never reaches the cache.enabled check, and this test would pass
// whatever that check did.
func TestScanSecurity_CacheDisabledWritesNothing(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n")
	mustWrite(t, root, helperGuardedFile, helperGuardedRoute)
	registerHelper(t, root, "requirePermission")
	resp := scanSecurity(t, root)
	if !authzItem(t, resp.Surface).StructuralFacts["known_authz_detected"] {
		t.Error("with requirePermission registered and no cache, known_authz_detected must be true")
	}
	if _, err := os.Stat(filepath.Join(root, ".codefit", "cache")); !os.IsNotExist(err) {
		t.Errorf("a project that did not opt in got a cache directory (stat err = %v)", err)
	}
}
