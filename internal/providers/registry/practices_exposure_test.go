package registry_test

import (
	"slices"
	"testing"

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

// TestPracticesCheckLock_CatchesAnEntryWithNoRules is the lock's positive
// control: the check above must FIRE on the shape it forbids, or its silence
// on the real table means nothing. The entry is the real TypeScript one —
// a real provider whose practices list is really empty today — with only the
// flag flipped.
func TestPracticesCheckLock_CatchesAnEntryWithNoRules(t *testing.T) {
	ts, ok := registry.ByName("typescript")
	if !ok {
		t.Fatal("typescript is not registered")
	}
	if len(ts.New(nil).Capability().Practices.Declared) != 0 {
		t.Fatal("precondition: this control needs a provider with no practices rule; typescript now declares some — pick another")
	}
	ts.Exposure.PracticesCheck = true
	registry.SetTableForTest(t, []registry.Entry{ts})
	if got := practicesExposureViolations(); !slices.Equal(got, []string{"typescript"}) {
		t.Fatalf("the lock must name the entry exposed for practices with no rules; got %v", got)
	}
}

// TestExposedForPractices_IsExactlyGo pins the query codefit-check-practices
// resolves through at slice S3: Go only. TypeScript is registered and exposed
// for security, and must NOT be resolvable here (it answers measured: false).
func TestExposedForPractices_IsExactlyGo(t *testing.T) {
	var got []string
	for _, e := range registry.ExposedForPractices() {
		got = append(got, e.Canonical)
	}
	if !slices.Equal(got, []string{"go"}) {
		t.Fatalf("ExposedForPractices() = %v, want [go]", got)
	}
}
