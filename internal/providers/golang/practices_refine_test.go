package golang_test

import (
	"fmt"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// The Go rule set (docs/specs/practices-dimension.md, "The Go rule set"):
// the refinements of the two kept rules PRAC-001 and PRAC-005. Every case
// drives the real provider (AnalyzePractices on source text through go/parser);
// no finding is built by hand.

func countID(fs []findings.Finding, id string) int {
	n := 0
	for _, f := range fs {
		if f.ID == id {
			n++
		}
	}
	return n
}

// PRAC-001 refinement ---------------------------------------------------------

// boolResultCalls are the 13 standard-library package functions whose last
// result is a bool, each signature confirmed with `go doc` on Go 1.26.12. The
// value is the assignment that discards that bool, written against the import
// path's local name; %s is replaced by the local name.
var boolResultCalls = []struct {
	path, call string
}{
	{"strings", "a, b, _ := %s.Cut(s, \",\"); _, _ = a, b"},
	{"strings", "a, _ := %s.CutPrefix(s, \"x\"); _ = a"},
	{"strings", "a, _ := %s.CutSuffix(s, \"x\"); _ = a"},
	{"bytes", "a, b, _ := %s.Cut([]byte(s), nil); _, _ = a, b"},
	{"bytes", "a, _ := %s.CutPrefix([]byte(s), nil); _ = a"},
	{"bytes", "a, _ := %s.CutSuffix([]byte(s), nil); _ = a"},
	{"os", "a, _ := %s.LookupEnv(s); _ = a"},
	{"slices", "a, _ := %s.BinarySearch([]int{1}, 1); _ = a"},
	{"slices", "a, _ := %s.BinarySearchFunc([]int{1}, 1, nil); _ = a"},
	{"sort", "a, _ := %s.Find(1, nil); _ = a"},
	{"runtime", "a, b, c, _ := %s.Caller(0); _, _, _ = a, b, c"},
	{"runtime/debug", "a, _ := %s.ReadBuildInfo(); _ = a"},
	{"net/netip", "a, _ := %s.AddrFromSlice(nil); _ = a"},
}

func localName(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}

// TC3 for the refinement: a discarded trailing bool from a table function is not
// a hit, through a plain and an aliased import, while the rule's positive
// control in the same test still fires.
func TestPracticeDiscardedReturnValueSkipsStandardLibraryBoolResults(t *testing.T) {
	for _, c := range boolResultCalls {
		for _, alias := range []string{"", "zz"} {
			local := localName(c.path)
			imp := fmt.Sprintf("%q", c.path)
			if alias != "" {
				local = alias
				imp = alias + " " + imp
			}
			src := fmt.Sprintf("package x\nimport %s\nfunc f(s string) { %s }\n", imp, fmt.Sprintf(c.call, local))
			if n := countID(analyzePractices(t, "x.go", src), "PRAC-001"); n != 0 {
				t.Errorf("%s via import %s: the discarded value is the documented bool result, want no PRAC-001, got %d\n%s",
					c.call, imp, n, src)
			}
		}
	}

	// Positive control: same shape, last result an error.
	src := "package x\nimport \"os\"\nfunc f(p string) { v, _ := os.ReadFile(p); _ = v }\n"
	if countID(analyzePractices(t, "x.go", src), "PRAC-001") != 1 {
		t.Error("positive control: v, _ := os.ReadFile(p) must fire PRAC-001")
	}
}

// An explicit instantiation wraps the selector in an index expression; it is
// still the table function.
func TestPracticeDiscardedReturnValueSkipsAnInstantiatedTableFunction(t *testing.T) {
	src := "package x\nimport \"slices\"\nfunc f(xs []int) { i, _ := slices.BinarySearch[[]int](xs, 1); _ = i }\n"
	if n := countID(analyzePractices(t, "x.go", src), "PRAC-001"); n != 0 {
		t.Errorf("slices.BinarySearch[[]int] is the table function, want no PRAC-001, got %d", n)
	}
}

// The shape without the property: the same names that are NOT the standard
// library function keep firing, because the rule cannot know their last result
// is a bool.
func TestPracticeDiscardedReturnValueStillFiresOnLookalikes(t *testing.T) {
	for name, src := range map[string]string{
		// A package whose local name is strings but whose path is not the standard library.
		"strings.Cut from another module": "package x\nimport strings \"example.com/strings\"\n" +
			"func f(s string) { a, b, _ := strings.Cut(s, \",\"); _, _ = a, b }\n",
		// A method named Cut: not resolvable without types.
		"method named Cut": "package x\ntype T struct{}\nfunc (T) Cut() (int, bool) { return 0, false }\n" +
			"func f(t T) { a, _ := t.Cut(); _ = a }\n",
		// A local function named LookupEnv.
		"local LookupEnv": "package x\nfunc LookupEnv(string) (string, bool) { return \"\", false }\n" +
			"func f() { a, _ := LookupEnv(\"K\"); _ = a }\n",
		// A function of a table package that is not in the table: its last result is an error.
		"strconv.ParseBool": "package x\nimport \"strconv\"\nfunc f(s string) { b, _ := strconv.ParseBool(s); _ = b }\n",
		// Declared limit: a dot import is not resolved, so Cut reads as a local call and fires.
		"dot import (declared limit)": "package x\nimport . \"strings\"\nfunc f(s string) { a, b, _ := Cut(s, \",\"); _, _ = a, b }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-001"); n != 1 {
			t.Errorf("%s: want one PRAC-001 (not the table function, or not resolvable), got %d", name, n)
		}
	}
}

// The forms PRAC-001 does not fire on, each with its reason.
func TestPracticeDiscardedReturnValueNegativeForms(t *testing.T) {
	for name, src := range map[string]string{
		// A single LHS: no trailing value among several; deciding the dropped value is an error needs go/types.
		"_ = f()": "package x\nfunc g() error { return nil }\nfunc f() { _ = g() }\n",
		// A bare call statement is not an assignment at all.
		"bare f()": "package x\nfunc g() error { return nil }\nfunc f() { g() }\n",
		// Comma-ok forms on a non-call are not calls.
		"v, _ := m[k]":  "package x\nfunc f(m map[string]int, k string) { v, _ := m[k]; _ = v }\n",
		"v, _ := x.(T)": "package x\nfunc f(x any) { v, _ := x.(int); _ = v }\n",
		"v, _ := <-ch":  "package x\nfunc f(ch chan int) { v, _ := <-ch; _ = v }\n",
		// Declared not seen: a package-level ValueSpec is not an assignment statement.
		"var v, _ = f() (declared not seen)": "package x\nimport \"os\"\nvar v, _ = os.ReadFile(\"p\")\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-001"); n != 0 {
			t.Errorf("%s: PRAC-001 must not fire, got %d", name, n)
		}
	}
}

// PRAC-005 refinement ---------------------------------------------------------

// TC3 for the exemptions: panic where Effective Go and the Google style guide
// accept it is not a hit; the shapes that look like them but are not keep
// firing.
func TestPracticePanicExemptsInitAndMustFunctions(t *testing.T) {
	for name, src := range map[string]string{
		"init":                       "package x\nfunc init() { panic(1) }\n",
		"func literal inside init":   "package x\nfunc init() { f := func() { panic(1) }; f() }\n",
		"Must":                       "package x\nfunc Must(err error) { if err != nil { panic(err) } }\n",
		"MustParse":                  "package x\nfunc MustParse(s string) int { panic(s) }\n",
		"mustLoad":                   "package x\nfunc mustLoad(s string) int { panic(s) }\n",
		"method MustGet":             "package x\ntype T struct{}\nfunc (T) MustGet() int { panic(1) }\n",
		"non-ASCII upper after Must": "package x\nfunc MustÉtat() { panic(1) }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-005"); n != 0 {
			t.Errorf("%s: panic here is the accepted setup idiom, want no PRAC-005, got %d", name, n)
		}
	}
}

func TestPracticePanicStillFiresOnLookalikesOfTheExemptions(t *testing.T) {
	for name, src := range map[string]string{
		"Mustard (lower-case after Must)": "package x\nfunc Mustard() { panic(1) }\n",
		"mustard":                         "package x\nfunc mustard() { panic(1) }\n",
		// Spec default (product decision left to the owner): a bare `must` is not exempt.
		"bare must": "package x\nfunc must(err error) { panic(err) }\n",
		// A method named init is not the package initializer.
		"method init":                   "package x\ntype T struct{}\nfunc (T) init() { panic(1) }\n",
		"initialize":                    "package x\nfunc initialize() { panic(1) }\n",
		"ordinary library function":     "package x\nfunc f() { panic(1) }\n",
		"exported library function":     "package x\nfunc Parse() { panic(1) }\n",
		"package-level var initializer": "package x\nvar v = func() int { panic(1) }()\n",
		// Declared: a recover in the same package does not silence the rule.
		"recovered in the same package": "package x\nfunc f() { defer func() { _ = recover() }(); panic(1) }\n",
		// Declared limit: a local panic := … is not seen, so the call still reads as the builtin.
		"local panic variable (declared limit)": "package x\nfunc f() { panic := func(any) {}; panic(1) }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-005"); n != 1 {
			t.Errorf("%s: want one PRAC-005, got %d", name, n)
		}
	}
}

// A file that declares its own top-level panic calls that, not the builtin: the
// message "panic aborts the program" would be false, so the file-scoped guard
// (the one PRAC-003 uses for `any`) silences the rule there.
func TestPracticePanicIgnoredWhenFileRedeclaresIt(t *testing.T) {
	for name, src := range map[string]string{
		"func panic": "package x\nfunc panic(v any) {}\nfunc f() { panic(1) }\n",
		"var panic":  "package x\nvar panic = func(any) {}\nfunc f() { panic(1) }\n",
		// Does not type-check (a constant is not callable); the rule is syntactic,
		// and the declaration alone decides that this panic is not the builtin.
		"const panic": "package x\nconst panic = 1\nfunc f() { panic(1) }\n",
		// A type named panic turns panic(1) into a conversion.
		"type panic": "package x\ntype panic int\nfunc f() { _ = panic(1) }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-005"); n != 0 {
			t.Errorf("%s: the file's own panic is not the builtin, want no PRAC-005, got %d", name, n)
		}
	}
	// Positive control: the same file shape without the declaration fires.
	if countID(analyzePractices(t, "x.go", "package x\nfunc f() { panic(1) }\n"), "PRAC-005") != 1 {
		t.Error("positive control: a builtin panic in a library function must fire")
	}
}
