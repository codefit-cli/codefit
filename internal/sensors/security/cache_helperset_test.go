package security

import (
	"path/filepath"
	"testing"

	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// false-all-clears S3 at the sensor: the sensor keys its cache on the authz
// helpers it was told about with WithAuthzHelpers. Driven with the REAL
// TypeScript provider built with the same names, as internal/mcp's runSecurity
// builds it, over a real file and a real on-disk cache.

const helperRoute = `export async function POST(req: Request) {
  const allowed = await requirePermission("admin");
  if (!allowed) return new Response("forbidden", { status: 403 });
  await prisma.setting.update({ where: { key: "x" }, data: { value: "y" } });
  return Response.json({ ok: true });
}
`

// runWithHelpers runs the sensor the way production does: the provider and the
// sensor are given the same helper names.
func runWithHelpers(t *testing.T, root string, cfgDir string, helpers []string) (findings.SensorResult, *countingProvider) {
	t.Helper()
	p := &countingProvider{LanguageProvider: typescript.New(typescript.WithAuthzHelpers(helpers))}
	res, err := New(p, WithAuthzHelpers(helpers)).Run(auditctx.AuditContext{
		ProjectRoot: root, Language: "ts", Config: cacheConfig(cfgDir),
	})
	if err != nil {
		t.Fatalf("sensor Run: %v", err)
	}
	return res, p
}

func knownAuthz(t *testing.T, res findings.SensorResult) bool {
	t.Helper()
	for _, it := range res.Surface {
		if it.Category == "authz" && it.File == "app/admin/route.ts" {
			return it.StructuralFacts["known_authz_detected"]
		}
	}
	t.Fatalf("no authz item for app/admin/route.ts in %+v", res.Surface)
	return false
}

func TestCache_HelperSetIsPartOfTheKey(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "app/admin/route.ts", helperRoute)
	dir := filepath.Join(t.TempDir(), "cache")

	withHelper, cold := runWithHelpers(t, root, dir, []string{"requirePermission"})
	if cold.fileCalls == 0 || !knownAuthz(t, withHelper) {
		t.Fatalf("the cold run must analyse the file and recognize the registered helper (calls=%d)", cold.fileCalls)
	}

	// The same set again, with the name repeated: the providers read a set, so
	// this is the same input and must HIT. (Order is covered at key level by
	// internal/core/cache's TestKeyHelperSetIgnoresOrderAndRepetition.)
	_, same := runWithHelpers(t, root, dir, []string{"requirePermission", "requirePermission"})
	if same.fileCalls != 0 {
		t.Errorf("the same helper set re-analysed %d file(s) — the cache never hits", same.fileCalls)
	}

	// The helper is unregistered: a different input, so a MISS, and the answer
	// is the one the new set gives.
	without, changed := runWithHelpers(t, root, dir, nil)
	if changed.fileCalls == 0 {
		t.Error("the run without the helper was served the entry computed WITH it")
	}
	if knownAuthz(t, without) {
		t.Error("without the helper, known_authz_detected is still true — a false all-clear served by the cache")
	}
}

// The sensor option is what keys the cache. Built WITHOUT it, the sensor keys
// as if there were no helpers — the declared limit of WithAuthzHelpers. This
// pins the limit so a later change that makes the sensor learn the helpers
// another way has to update the declaration with it.
func TestCache_WithoutTheOptionTheSensorKeysAsIfThereWereNoHelpers(t *testing.T) {
	root := t.TempDir()
	writeSrc(t, root, "app/admin/route.ts", helperRoute)
	dir := filepath.Join(t.TempDir(), "cache")

	runWithHelpers(t, root, dir, nil) // writes the entry for "no helpers"

	p := &countingProvider{LanguageProvider: typescript.New(typescript.WithAuthzHelpers([]string{"requirePermission"}))}
	if _, err := New(p).Run(auditctx.AuditContext{ProjectRoot: root, Language: "ts", Config: cacheConfig(dir)}); err != nil {
		t.Fatal(err)
	}
	if p.fileCalls != 0 {
		t.Errorf("without WithAuthzHelpers the sensor re-analysed %d file(s); the declared limit says it keys "+
			"as if there were no helpers — update the WithAuthzHelpers doc if this changed on purpose", p.fileCalls)
	}
}
