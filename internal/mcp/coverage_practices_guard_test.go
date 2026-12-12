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

// practicesUses returns the files that use the AnalyzePractices method — any
// selector `x.AnalyzePractices`, called or passed as a value. Declaring the
// method (the interface field, a provider's method) is not a use.
func practicesUses(t *testing.T) (production, tests []string) {
	t.Helper()
	return moduleGoFiles(t, "AnalyzePractices", func(f *ast.File) bool {
		used := false
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "AnalyzePractices" {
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

// TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices is the
// general rule behind serving Go's practices rules as not_covered: it is not a
// Go special case, it follows from the fact that NO production path runs
// practices rules for ANY language. While that holds, no registered provider's
// declared practices id may be served as deterministic — neither by the derived
// floor nor by a hand-written manifest.
//
// The narrower fact it checks now that the practices sensor exists
// (internal/sensors/practices): AnalyzePractices is called in production ONLY
// by that sensor, and while no production file imports the sensor, nothing
// runs it — so nothing runs practices rules.
//
// WHEN THIS MUST CHANGE: the day a tool runs the sensor (roadmap H1,
// docs/specs/practices-dimension.md R7), a production file imports it and this
// test fails on purpose. That change must then update deriveManifest to serve
// as deterministic exactly the practices ids that tool runs, for the languages
// it runs them for, and rewrite this guard to check that narrower fact.
// Deleting the guard is not the update.
func TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices(t *testing.T) {
	production, tests := practicesUses(t)
	// Positive control: the walk must SEE a use when one exists. The Go
	// provider's own tests call AnalyzePractices; a walk that finds none of them
	// is blind, and its "no production use" would mean nothing.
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
	if len(importers) > 0 {
		t.Fatalf("a production file now imports the practices sensor: %v. If a tool runs practices rules, "+
			"deriveManifest must serve the ids it runs as deterministic and this guard must be rewritten "+
			"for that narrower fact (see this test's doc comment)", importers)
	}

	checked := 0
	for _, e := range registry.All() {
		p := e.New(nil)
		declared := p.Capability().Practices.Declared
		for _, d := range deriveManifest(p).Deterministic {
			if slices.Contains(declared, d.ID) {
				t.Errorf("%s: the derived floor serves practices rule %s as deterministic, but nothing runs practices rules", e.Canonical, d.ID)
			}
		}
		resp, err := HandleCoverage(CoverageRequest{Language: e.Canonical})
		if err != nil {
			continue // not exposed: nothing is served for it
		}
		for _, ie := range resp.Index {
			if slices.Contains(declared, ie.ID) && ie.Status == coverage.StatusDeterministic {
				t.Errorf("%s: codefit-coverage serves practices rule %s as deterministic, but nothing runs practices rules", e.Canonical, ie.ID)
			}
		}
		checked += len(declared)
	}
	if checked == 0 {
		t.Fatal("vacuum: no registered provider declares a practices rule, so the guard checked nothing")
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

// TestDeriveManifest_NotRunPracticesRuleKeepsItsDeclaredLimit: moving a
// practices rule to not_covered must not cut it off from its declared limit
// (ADR 0075's placement): the claim still warns of the limit, the detail still
// carries it, alongside the "not run" statement, and no other entry carries it.
func TestDeriveManifest_NotRunPracticesRuleKeepsItsDeclaredLimit(t *testing.T) {
	entry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	m := deriveManifest(limitedPractices{entry.New(nil)})

	var got *coverage.Entry
	for i := range m.NotCovered {
		if m.NotCovered[i].ID == "PRAC-001" {
			got = &m.NotCovered[i]
		}
	}
	if got == nil {
		t.Fatal("PRAC-001 is not in NotCovered")
	}
	for _, want := range []string{"DECLARED LIMIT", "NOT run"} {
		if !strings.Contains(got.Claim, want) {
			t.Errorf("PRAC-001's claim must say %q; got: %s", want, got.Claim)
		}
	}
	for _, want := range []string{examplePracticesLimit, "NOT run"} {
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
