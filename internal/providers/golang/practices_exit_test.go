package golang_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// PRAC-006 — process exit outside main (docs/specs/practices-dimension.md,
// "The Go rule set"). Every case drives the real provider on source text.

func TestPracticeProcessExitFiresOutsideMain(t *testing.T) {
	for name, src := range map[string]string{
		"log.Fatalf in a library function":  "package lib\nimport \"log\"\nfunc F() { log.Fatalf(\"%d\", 1) }\n",
		"log.Fatal in a library function":   "package lib\nimport \"log\"\nfunc F() { log.Fatal(1) }\n",
		"log.Fatalln in a library method":   "package lib\nimport \"log\"\ntype T struct{}\nfunc (T) F() { log.Fatalln(1) }\n",
		"os.Exit in a helper of main":       "package main\nimport \"os\"\nfunc fail() { os.Exit(1) }\nfunc main() { fail() }\n",
		"os.Exit through an aliased import": "package lib\nimport sys \"os\"\nfunc F() { sys.Exit(2) }\n",
		// Uber's guide says only in main(): init is another function.
		"os.Exit in init of package main": "package main\nimport \"os\"\nfunc init() { os.Exit(1) }\nfunc main() {}\n",
		// A function named main outside package main is not the program's entry point.
		"func main of a library package": "package lib\nimport \"os\"\nfunc main() { os.Exit(1) }\n",
		// A method named main is not func main.
		"method main in package main":    "package main\nimport \"os\"\ntype T struct{}\nfunc (T) main() { os.Exit(1) }\nfunc main() {}\n",
		"package-level function literal": "package lib\nimport \"os\"\nvar Stop = func() { os.Exit(1) }\n",
		"TestMain with a non-testing M":  "package lib\nimport \"os\"\ntype M struct{}\nfunc (M) Run() int { return 0 }\nfunc TestMain(m *M) { os.Exit(m.Run()) }\n",
		// A selector M of a package that is not testing.
		"TestMain with another package's M": "package lib\nimport (\n\t\"os\"\n\tfake \"example.com/testing\"\n)\n" +
			"func TestMain(m *fake.M) { os.Exit(m.Run()) }\n",
		"os.Exit inside a goroutine literal": "package lib\nimport \"os\"\nfunc F() { go func() { os.Exit(1) }() }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-006"); n != 1 {
			t.Errorf("%s: want one PRAC-006, got %d", name, n)
		}
	}
}

// The forms PRAC-006 does not fire on, each with its reason.
func TestPracticeProcessExitNegativeForms(t *testing.T) {
	for name, src := range map[string]string{
		// The one place the sources agree a program may exit.
		"os.Exit in main": "package main\nimport \"os\"\nfunc main() { os.Exit(1) }\n",
		// A function literal is judged by the declaration it is written in.
		"log.Fatal in a goroutine literal started from main": "package main\nimport \"log\"\n" +
			"func main() { go func() { log.Fatal(1) }() }\n",
		// testing documents m.Run's result as an exit code to pass to os.Exit.
		"os.Exit(m.Run()) in TestMain": "package lib\nimport (\n\t\"os\"\n\t\"testing\"\n)\n" +
			"func TestMain(m *testing.M) { os.Exit(m.Run()) }\n",
		"TestMain through an aliased testing import": "package lib\nimport (\n\t\"os\"\n\ttt \"testing\"\n)\n" +
			"func TestMain(m *tt.M) { os.Exit(m.Run()) }\n",
		// A local type with a method named Fatal: not the log package.
		"local type with a Fatal method": "package lib\ntype logger struct{}\nfunc (logger) Fatal(...any) {}\n" +
			"func F(l logger) { l.Fatal(1) }\n",
		// Declared not seen: a *log.Logger value's Fatal needs types.
		"(*log.Logger).Fatal (declared not seen)": "package lib\nimport \"log\"\nfunc F(l *log.Logger) { l.Fatal(1) }\n",
		// A third-party logger imported under the name log is not the standard log package.
		"third-party logger named log": "package lib\nimport log \"example.com/logrus\"\nfunc F() { log.Fatal(1) }\n",
		// Declared not seen: syscall.Exit is not in the decided list.
		"syscall.Exit (declared not seen)": "package lib\nimport \"syscall\"\nfunc F() { syscall.Exit(1) }\n",
		// Declared not seen: a dot import is not resolved.
		"dot-imported Exit (declared not seen)": "package lib\nimport . \"os\"\nfunc F() { Exit(1) }\n",
		// The hit lands inside the helper, never at its call sites.
		"call site of an exiting helper": "package lib\nfunc fail() {}\nfunc F() { fail() }\n",
		// Not a call: a function value.
		"os.Exit as a value (declared not seen)": "package lib\nimport \"os\"\nvar exit = os.Exit\n",
		// log.Panic does not exit the process.
		"log.Panic": "package lib\nimport \"log\"\nfunc F() { log.Panic(1) }\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-006"); n != 0 {
			t.Errorf("%s: PRAC-006 must not fire, got %d", name, n)
		}
	}
}

// R2: no rule decides test-ness from the path. TestMain is recognised by its
// signature, so the same source answers the same in x.go and x_test.go.
func TestPracticeProcessExitDoesNotConsultTheFilename(t *testing.T) {
	exitInLib := "package lib\nimport \"os\"\nfunc F() { os.Exit(1) }\n"
	testMain := "package lib\nimport (\n\t\"os\"\n\t\"testing\"\n)\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n"
	for _, path := range []string{"x.go", "x_test.go"} {
		if countID(analyzePractices(t, path, exitInLib), "PRAC-006") != 1 {
			t.Errorf("%s: os.Exit in a library function must fire whatever the file name", path)
		}
		if countID(analyzePractices(t, path, testMain), "PRAC-006") != 0 {
			t.Errorf("%s: TestMain is exempt by its signature, whatever the file name", path)
		}
	}
}

// R1: the message states the fact the rule checked — this call ends the process
// outside func main, and deferred functions do not run — and never calls it a
// defect, because the sources disagree (Google best practices calls log.Fatal
// the reliable way to stop on an invariant violation).
func TestPracticeProcessExitStatesTheFactOnly(t *testing.T) {
	cases := map[string]struct{ src, names, mentions string }{
		"os.Exit": {"package lib\nimport sys \"os\"\nfunc F() { sys.Exit(2) }\n", "os.Exit", "deferred functions do not run"},
		"log.Fatalf": {"package lib\nimport \"log\"\nfunc F() { log.Fatalf(\"x\") }\n", "log.Fatalf",
			"os.Exit(1)"},
	}
	for name, c := range cases {
		f := firstWithID(t, analyzePractices(t, "x.go", c.src), "PRAC-006")
		desc := f.Description
		for _, want := range []string{c.names, "func main", c.mentions, "deferred functions do not run"} {
			if !strings.Contains(desc, want) {
				t.Errorf("%s: Description must say %q: %q", name, want, desc)
			}
		}
		for _, field := range []string{f.Title, f.Description} {
			low := strings.ToLower(field)
			for _, claim := range []string{"should", "must not", "bug", "defect", "possibly"} {
				if strings.Contains(low, claim) {
					t.Errorf("%s: %q asserts more than the fact it checked (%q)", name, field, claim)
				}
			}
		}
		if f.Confidence != 1.0 || f.Dimension != findings.DimensionPractices {
			t.Errorf("%s: Confidence %v Dimension %q, want 1.0 practices", name, f.Confidence, f.Dimension)
		}
		if f.Line != 3 {
			t.Errorf("%s: Line = %d, want 3 (the call)", name, f.Line)
		}
	}
}
