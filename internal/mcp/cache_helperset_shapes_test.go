package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/mcp"
)

// More shapes of false-all-clears S3, each driven through the real handlers,
// a real provider and a real on-disk cache. They were found by an independent
// verification of the fix and are kept as regression tests: the Go provider
// (exposed for security scans too), codefit-scan-endpoint, a hand-edited
// baseline, and a helper registered for another language.

// goHelperProject is a Go project with the cache on and one handler whose only
// guard is a project helper the built-in set does not know.
func goHelperProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: go\ncache:\n  enabled: true\n")
	mustWrite(t, root, "go.mod", "module example.com/p\n\ngo 1.22\n")
	mustWrite(t, root, "handlers/h.go", `package handlers

import "net/http"

func Purge(w http.ResponseWriter, r *http.Request) {
	mustBeAdmin(r)
	w.Write([]byte("purged"))
}

func mustBeAdmin(r *http.Request) {}
`)
	return root
}

func registerHelperFor(t *testing.T, root, language, name string) {
	t.Helper()
	resp, err := mcp.HandleBaselineRegisterAuthzHelper(mcp.BaselineRegisterAuthzHelperRequest{
		Root: root, Language: language, HelperName: name, Reason: "project RBAC wrapper",
	})
	if err != nil || !resp.Registered {
		t.Fatalf("registering %s/%q: registered=%v err=%v", language, name, resp.Registered, err)
	}
}

// The Go provider takes the same helper set the TypeScript one does, so the
// same stale entry was possible for a Go project.
func TestScanSecurity_GoCacheDoesNotServeAResultComputedUnderAnotherHelperSet(t *testing.T) {
	root := goHelperProject(t)
	registerHelperFor(t, root, "go", "mustBeAdmin")

	first, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "go"})
	if err != nil {
		t.Fatal(err)
	}
	var guarded bool
	for _, it := range first.Surface {
		if it.File == "handlers/h.go" && it.Category == "authz" {
			guarded = it.StructuralFacts["known_authz_detected"]
		}
	}
	if !guarded {
		t.Fatalf("with mustBeAdmin registered the Go handler must read as guarded — the fixture proves nothing: %+v",
			first.Surface)
	}

	resp, err := mcp.HandleBaselineUnregisterAuthzHelper(mcp.BaselineUnregisterAuthzHelperRequest{
		Root: root, Language: "go", HelperName: "mustBeAdmin",
	})
	if err != nil || !resp.Unregistered {
		t.Fatalf("unregistering: %+v err=%v", resp, err)
	}
	second, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "go"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range second.Surface {
		if it.File != "handlers/h.go" || it.Category != "authz" {
			continue
		}
		found = true
		if it.StructuralFacts["known_authz_detected"] {
			t.Errorf("after unregistering mustBeAdmin the Go handler still reads as guarded: %q — the cache "+
				"served the result computed under the old helper set", it.StructuralSignals)
		}
		if strings.Contains(strings.Join(it.StructuralSignals, " "), "mustBeAdmin") {
			t.Errorf("a signal still names the unregistered helper: %q", it.StructuralSignals)
		}
	}
	if !found {
		t.Fatalf("no authz item for handlers/h.go after unregistering: %+v", second.Surface)
	}
}

// codefit-scan-endpoint re-runs the same sensor, so it reads the same cache.
// Warmed by scan-security with the helper registered, it must answer under the
// helper set of the moment it is called.
func TestScanEndpoint_CacheDoesNotServeAResultComputedUnderAnotherHelperSet(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")
	scanSecurity(t, root)

	before, err := mcp.HandleScanEndpoint(mcp.ScanEndpointRequest{Root: root, Language: "typescript", File: helperGuardedFile})
	if err != nil {
		t.Fatal(err)
	}
	const registered = "requirePermission (registered for this project)"
	if !strings.Contains(endpointJSON(t, before), registered) {
		t.Fatalf("with the helper registered scan-endpoint must name it — the fixture proves nothing: %s",
			endpointJSON(t, before))
	}

	unregisterHelper(t, root, "requirePermission")
	after, err := mcp.HandleScanEndpoint(mcp.ScanEndpointRequest{Root: root, Language: "typescript", File: helperGuardedFile})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(endpointJSON(t, after), registered) {
		t.Errorf("after unregistering, scan-endpoint still names %q — served the entry computed under the old "+
			"helper set", registered)
	}
}

func endpointJSON(t *testing.T, r mcp.ScanEndpointResponse) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A baseline edited by hand is loaded as written: codefit neither trims nor
// case-folds a helper name, and the provider matches names exactly. So " x"
// and "X" are different helpers from "x", and the key must treat them as
// different inputs: the warm result under each must equal a cold, uncached
// scan of the same bytes and the same baseline.
func TestScanSecurity_HandEditedHelperNamesKeyAsTheProviderReadsThem(t *testing.T) {
	writeBaseline := func(root, name string) {
		mustWrite(t, root, ".codefit-baseline", "version: \"1\"\nauthz_helpers:\n"+
			"  - name: \""+name+"\"\n    language: typescript\n    reason: r\n    at: \"2026-01-01\"\n    by: human\n")
	}
	for _, tc := range []struct{ name, edited string }{
		{"whitespace-padded name", " requirePermission"},
		{"case-different name", "RequirePermission"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := cachedHelperProject(t)
			writeBaseline(root, "requirePermission")
			if !authzItem(t, scanSecurity(t, root).Surface).StructuralFacts["known_authz_detected"] {
				t.Fatal("with the exact name the guard must be recognized — the fixture proves nothing")
			}

			writeBaseline(root, tc.edited)
			warm := authzItem(t, scanSecurity(t, root).Surface)

			cold := t.TempDir()
			mustWrite(t, cold, helperGuardedFile, helperGuardedRoute)
			writeBaseline(cold, tc.edited)
			ref := authzItem(t, scanSecurity(t, cold).Surface)

			if ref.StructuralFacts["known_authz_detected"] {
				t.Fatalf("a cold scan recognized %q as requirePermission — the provider normalises names, so "+
					"this test's premise is wrong", tc.edited)
			}
			if got, want := strings.Join(warm.StructuralSignals, " | "), strings.Join(ref.StructuralSignals, " | "); got != want {
				t.Errorf("warm result under %q differs from a cold scan:\nwarm: %s\ncold: %s", tc.edited, got, want)
			}
			if warm.StructuralFacts["known_authz_detected"] != ref.StructuralFacts["known_authz_detected"] {
				t.Errorf("known_authz_detected warm=%v cold=%v under %q", warm.StructuralFacts["known_authz_detected"],
					ref.StructuralFacts["known_authz_detected"], tc.edited)
			}
		})
	}
}

// A helper registered for ANOTHER language is not part of this language's
// recognized set, so it must not change the key: the TypeScript scan stays a
// hit. The hit is proved with the tracer, not inferred from a count.
func TestScanSecurity_HelperOfAnotherLanguageKeepsTheCacheHit(t *testing.T) {
	root := cachedHelperProject(t)
	registerHelper(t, root, "requirePermission")
	scanSecurity(t, root)
	tracer := traceEntry(t, root)

	registerHelperFor(t, root, "go", "mustBeAdmin")
	resp := scanSecurity(t, root)
	if !carriesTracer(resp.Surface, tracer) {
		t.Error("registering a Go helper made the TypeScript scan miss — the key reads helpers of another language")
	}
	if got := len(cacheEntries(t, root)); got != 1 {
		t.Errorf("want still exactly one cache entry, got %d", got)
	}
}
