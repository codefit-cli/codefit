package mcp

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/coverage"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// moduleGoFiles walks every Go file of the module (testdata, vendor and dot
// directories skipped) and returns the files for which match reports true,
// split into production files and test files, as module-relative slash paths.
// A file is parsed only when its bytes contain needle.
func moduleGoFiles(t *testing.T, needle string, match func(*ast.File) bool) (production, tests []string) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed — cannot locate the module root")
	}
	root := filepath.Join(filepath.Dir(thisFile), "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s has no go.mod: %v", root, err)
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (name == "testdata" || name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte(needle)) {
			return nil
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		if !match(f) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(path, "_test.go") {
			tests = append(tests, rel)
		} else {
			production = append(production, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the module for %q: %v", needle, err)
	}
	return production, tests
}

// practicesUses returns the files that use a practices analysis method — any
// selector `x.AnalyzePractices` or `x.AnalyzePracticesFile` (the per-file form
// with a parse status, providers.PracticesFileAnalyzer), called or passed as a
// value. Declaring the method (the interface field, a provider's method) is not
// a use.
func practicesUses(t *testing.T) (production, tests []string) {
	t.Helper()
	return moduleGoFiles(t, "AnalyzePractices", func(f *ast.File) bool {
		used := false
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "AnalyzePractices" || sel.Sel.Name == "AnalyzePracticesFile") {
				used = true
			}
			return !used
		})
		return used
	})
}

// practicesSensorPackage is the one production package allowed to call
// AnalyzePractices: the practices sensor. Every tool that runs practices rules
// runs them through it.
const practicesSensorPackage = "github.com/codefit-cli/codefit/internal/sensors/practices"

// practicesSensorImporters returns the files that import the practices sensor.
func practicesSensorImporters(t *testing.T) (production, tests []string) {
	t.Helper()
	return moduleGoFiles(t, "internal/sensors/practices", func(f *ast.File) bool {
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == practicesSensorPackage {
				return true
			}
		}
		return false
	})
}

// TestCoverage_PracticesIDsAreDeterministicExactlyWhereCheckPracticesRunsThem
// is the rewrite, for slice S3, of the guard that kept every practices id
// not_covered while nothing ran practices rules
// (TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices). It
// checks the narrower fact that holds now:
//
//   - AnalyzePractices is called in production ONLY by the practices sensor
//     (internal/sensors/practices);
//   - the sensor is imported in production ONLY by the codefit-check-practices
//     handler (internal/mcp/practices.go) — so that tool is the one runner, and
//     codefit-scan-all does not run practices rules;
//   - for every registered language, codefit-coverage — what it actually
//     serves: TypeScript's hand-written manifest, Go's derived floor — serves
//     each declared practices id as deterministic exactly when that tool runs it
//     (practicesExposed: the PracticesCheck flag and a non-empty Declared), with
//     a claim that names the tool and says codefit-scan-all does NOT run it, and
//     all of them (the count checked equals len(Declared)); otherwise it is
//     never deterministic (rewritten for slice S4, TC39).
//
// WHEN THIS MUST CHANGE: the day scan-all runs the sensor (the DoD slice), a
// second production importer appears and this test fails on purpose. That change
// drops "codefit-scan-all does NOT run it" for the languages scan-all runs
// practices for, and rewrites this guard again. Deleting it is not the update.
func TestCoverage_PracticesIDsAreDeterministicExactlyWhereCheckPracticesRunsThem(t *testing.T) {
	production, tests := practicesUses(t)
	// Positive control: the walk must SEE a use when one exists.
	if len(tests) == 0 {
		t.Fatal("positive control failed: the walk found no AnalyzePractices use even in tests " +
			"(internal/providers/golang/golang_test.go calls it), so an empty production list proves nothing")
	}
	t.Logf("AnalyzePractices uses — production: %v; tests: %v", production, tests)
	for _, f := range production {
		if !strings.HasPrefix(f, "internal/sensors/practices/") {
			t.Errorf("%s calls AnalyzePractices outside the practices sensor: practices rules must run through "+
				"internal/sensors/practices, the one place their walk, criticality and fingerprints live", f)
		}
	}
	importers, importerTests := practicesSensorImporters(t)
	if len(importerTests) == 0 {
		t.Fatal("positive control failed: the walk found no import of the practices sensor even in tests " +
			"(internal/mcp/scope_test.go imports it), so an empty production list proves nothing")
	}
	if !slices.Equal(importers, []string{"internal/mcp/practices.go"}) {
		t.Fatalf("production importers of the practices sensor = %v, want exactly [internal/mcp/practices.go] "+
			"(codefit-check-practices). A new runner — scan-all at the closing step — must update what "+
			"deriveManifest says about who runs practices rules, and this guard (see its doc comment)", importers)
	}

	// The served half reads what codefit-coverage ACTUALLY serves for each
	// language — a hand-written manifest (TypeScript) or the derived floor (Go)
	// — never deriveManifest directly, which TypeScript never serves (S4, B2).
	// Every declared id of every language the tool runs must be in the served
	// index, deterministic, with both claim phrases; the number of ids checked
	// per language must equal len(Declared), so a manifest that names no
	// practices id fails rather than passing vacuously (TC39). A language the
	// tool does not run must serve none of its declared ids as deterministic.
	ran := 0
	for _, e := range registry.All() {
		rs := e.New(nil).Capability().Practices
		runs := practicesExposed(e, rs)
		resp, err := HandleCoverage(CoverageRequest{Language: e.Canonical})
		if err != nil {
			if runs {
				t.Errorf("%s: codefit-check-practices runs it, but codefit-coverage answers an error: %v", e.Canonical, err)
			}
			continue
		}
		served := map[string]coverage.IndexEntry{}
		for _, ie := range resp.Index {
			served[ie.ID] = ie
		}
		checked := 0
		for _, id := range rs.Declared {
			ie, ok := served[id]
			switch {
			case runs && !ok:
				t.Errorf("%s: codefit-check-practices runs %s, but codefit-coverage serves no entry with that id", e.Canonical, id)
				continue
			case runs && ie.Status != coverage.StatusDeterministic:
				t.Errorf("%s: codefit-check-practices runs %s, but codefit-coverage serves it as %q", e.Canonical, id, ie.Status)
				continue
			case runs:
				for _, want := range []string{"run by codefit-check-practices", "codefit-scan-all does NOT run it"} {
					if !strings.Contains(ie.Claim, want) {
						t.Errorf("%s: %s's served claim must say %q; got: %s", e.Canonical, id, want, ie.Claim)
					}
				}
				checked++
			case ok && ie.Status == coverage.StatusDeterministic:
				t.Errorf("%s: codefit-coverage serves practices rule %s as deterministic, but no tool runs it", e.Canonical, id)
			}
		}
		if runs {
			ran++
			if checked != len(rs.Declared) {
				t.Errorf("%s: %d of %d declared practices ids were found served as run by codefit-check-practices",
					e.Canonical, checked, len(rs.Declared))
			}
		}
	}
	if ran == 0 {
		t.Fatal("vacuum: no registered language has practices rules the tool runs, so the guard checked nothing")
	}
}

// limitedPractices is the real Go provider with one practices limit added. No
// provider declares a practices limit today, so this is the only way to drive
// the derived floor down the branch that must keep a limit reachable; a
// RuleSet carrying Practices.Limits is a legal declaration (ValidLimits accepts
// it, since PRAC-001 is declared).
type limitedPractices struct {
	providers.LanguageProvider
}

const examplePracticesLimit = "example practices limit: not read over shape X"

func (l limitedPractices) Capability() providers.Capability {
	c := l.LanguageProvider.Capability()
	c.Practices.Limits = append(slices.Clone(c.Practices.Limits), providers.RuleLimit{ID: "PRAC-001", Limit: examplePracticesLimit})
	return c
}

// TestDeriveManifest_PracticesRuleKeepsItsDeclaredLimit: serving a practices
// rule as run by codefit-check-practices must keep it welded to its declared
// limit (ADR 0075's placement): the claim still warns of the limit, the detail
// still carries it, alongside the statement that codefit-scan-all does not run
// it, and no other entry carries it. (Rewrite of the not-run version.)
func TestDeriveManifest_PracticesRuleKeepsItsDeclaredLimit(t *testing.T) {
	entry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	m := deriveManifest(limitedPractices{entry.New(nil)})

	var got *coverage.Entry
	for i := range m.Deterministic {
		if m.Deterministic[i].ID == "PRAC-001" {
			got = &m.Deterministic[i]
		}
	}
	if got == nil {
		t.Fatal("PRAC-001 is not in Deterministic")
	}
	for _, want := range []string{"DECLARED LIMIT", "codefit-scan-all does NOT run it"} {
		if !strings.Contains(got.Claim, want) {
			t.Errorf("PRAC-001's claim must say %q; got: %s", want, got.Claim)
		}
	}
	for _, want := range []string{examplePracticesLimit, "codefit-scan-all does NOT run it"} {
		if !strings.Contains(got.Detail, want) {
			t.Errorf("PRAC-001's detail must carry %q; got: %s", want, got.Detail)
		}
	}
	if len(got.Claim) > coverage.MaxClaimBytes {
		t.Errorf("PRAC-001's claim is %d bytes, over the %d-byte cap", len(got.Claim), coverage.MaxClaimBytes)
	}
	t.Logf("PRAC-001 claim with a limit: %d bytes (cap %d)", len(got.Claim), coverage.MaxClaimBytes)
	for _, bucket := range [][]coverage.Entry{m.Deterministic, m.Reasoning, m.NotCovered, m.DeliveredElsewhere} {
		for _, e := range bucket {
			if e.ID != "PRAC-001" && strings.Contains(e.Claim+e.Detail, examplePracticesLimit) {
				t.Errorf("PRAC-001's limit also appears on %s", e.ID)
			}
		}
	}
}
