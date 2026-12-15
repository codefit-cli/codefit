package registry_test

import (
	"slices"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// practicesExposureViolations names every entry of the CURRENT table (whatever
// registry.All returns) that sets Exposure.PracticesCheck while its provider
// declares no practices rule. Such an entry would let codefit-check-practices
// run a sensor with nothing to run and answer a clean result for a run that
// audited nothing — the false all-clear ADR 0102 exists to forbid.
func practicesExposureViolations() []string {
	var bad []string
	for _, e := range registry.All() {
		if !e.Exposure.PracticesCheck {
			continue
		}
		if len(e.New(nil).Capability().Practices.Declared) == 0 {
			bad = append(bad, e.Canonical)
		}
	}
	return bad
}

// TestPracticesCheckRequiresDeclaredPracticesRules is TC13's registry lock
// (docs/specs/practices-dimension.md R7 point 1): no registered entry exposes
// practices without declaring practices rules.
func TestPracticesCheckRequiresDeclaredPracticesRules(t *testing.T) {
	if bad := practicesExposureViolations(); len(bad) > 0 {
		t.Errorf("entries %v set Exposure.PracticesCheck but their provider declares no practices rule "+
			"(Capability().Practices.Declared is empty): codefit-check-practices would audit nothing and "+
			"could answer clean", bad)
	}
}

// noPracticesRules is a real provider whose practices declaration is emptied:
// the shape the lock forbids, built in the test so no fake language ever enters
// the real table.
type noPracticesRules struct {
	providers.LanguageProvider
}

func (n noPracticesRules) Capability() providers.Capability {
	c := n.LanguageProvider.Capability()
	c.Practices = providers.RuleSet{}
	return c
}

// TestPracticesCheckLock_CatchesAnEntryWithNoRules is the lock's positive
// control: the check above must FIRE on the shape it forbids, or its silence
// on the real table means nothing. The entry is SYNTHETIC (TC42): the real
// TypeScript provider with its practices declaration emptied, under a name no
// language takes, exposed for practices.
func TestPracticesCheckLock_CatchesAnEntryWithNoRules(t *testing.T) {
	real, ok := registry.ByName("typescript")
	if !ok {
		t.Fatal("typescript is not registered")
	}
	synthetic := registry.Entry{
		Canonical: "synthlang",
		New: func(h []string) providers.LanguageProvider {
			return noPracticesRules{LanguageProvider: real.New(h)}
		},
		Exposure: registry.Exposure{PracticesCheck: true},
	}
	registry.SetTableForTest(t, []registry.Entry{real, synthetic})
	if got := practicesExposureViolations(); !slices.Equal(got, []string{"synthlang"}) {
		t.Fatalf("the lock must name exactly the synthetic entry exposed for practices with no rules; got %v", got)
	}
}

// TestExposedForPractices_IsGoAndTypeScript pins the query codefit-check-
// practices resolves through at slice S4: Go and TypeScript, in table order.
func TestExposedForPractices_IsGoAndTypeScript(t *testing.T) {
	var got []string
	for _, e := range registry.ExposedForPractices() {
		got = append(got, e.Canonical)
	}
	if !slices.Equal(got, []string{"go", "typescript"}) {
		t.Fatalf("ExposedForPractices() = %v, want [go typescript]", got)
	}
}

// anyFixture is, per registered language, a source file whose one practices
// finding is PRAC-003 (the rule that a type position discards type
// information). A language that joins the registry without one fails the lock
// below loudly.
var anyFixture = map[string]providers.SourceFile{
	"go":         {Path: "lib/lib.go", Content: []byte("package lib\n\nvar X interface{}\n")},
	"typescript": {Path: "src/a.ts", Content: []byte("export let x: any;\n")},
}

// TestPracticesIDSpace_IsShared is R11's lock (TC45): no registered provider
// declares the retired PRAC-004, and the PRAC-003 of every language that
// declares it fires at info through its real AnalyzePractices.
func TestPracticesIDSpace_IsShared(t *testing.T) {
	withPRAC003 := 0
	for _, e := range registry.All() {
		p := e.New(nil)
		rs := p.Capability().Practices
		if slices.Contains(rs.Declared, "PRAC-004") {
			t.Errorf("%s declares PRAC-004, retired in every language for good (ADR 0056, R11)", e.Canonical)
		}
		if !slices.Contains(rs.Declared, "PRAC-003") {
			continue
		}
		withPRAC003++
		src, ok := anyFixture[e.Canonical]
		if !ok {
			t.Errorf("%s declares PRAC-003 but has no fixture here: add one", e.Canonical)
			continue
		}
		fs, err := p.AnalyzePractices(src)
		if err != nil {
			t.Fatalf("%s: %v", e.Canonical, err)
		}
		if len(fs) != 1 || fs[0].ID != "PRAC-003" || fs[0].Severity != findings.SeverityInfo {
			t.Errorf("%s: want one PRAC-003 finding at info; got %+v", e.Canonical, fs)
		}
	}
	if withPRAC003 < 2 {
		t.Errorf("PRAC-003 must exist in both Go and TypeScript (R11); %d registered language(s) declare it", withPRAC003)
	}
}
