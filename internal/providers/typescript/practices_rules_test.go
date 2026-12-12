package typescript_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// These tests drive each TypeScript practices rule through the REAL provider —
// its parser and its check table, via AnalyzePractices — on source text, never
// on a hand-built tree (TC40). Every rule has positive controls, the negative
// fixtures its section of docs/specs/practices-dimension.md lists, each with
// the reason it does not fire written beside it, and a comment-proof form
// spread over several lines (TC44).

// pracCase is one fixture of one rule. lines are the lines the rule must fire
// on, in order; nil means it must not fire, and reason says why.
type pracCase struct {
	name   string
	src    string
	lines  []int
	reason string
	// exts are the extensions the case runs under; nil means both .ts and .tsx.
	exts []string
}

// ruleMessage is what every finding of one rule must carry: its severity, and
// phrases its description states (the fact, and the caveat where the check
// cannot see something).
type ruleMessage struct {
	severity findings.Severity
	title    string
	phrases  []string
}

func practicesOf(t *testing.T, path, src string) []findings.Finding {
	t.Helper()
	fs, err := typescript.New().AnalyzePractices(providers.SourceFile{Path: path, Content: []byte(src)})
	if err != nil {
		t.Fatalf("AnalyzePractices(%s): %v", path, err)
	}
	return fs
}

func linesOf(fs []findings.Finding, id string) []int {
	var out []int
	for _, f := range fs {
		if f.ID == id {
			out = append(out, f.Line)
		}
	}
	return out
}

// runPracCases runs every case of one rule and checks every observable effect
// of each finding: id, dimension, severity, line, title, description phrases
// and confidence.
func runPracCases(t *testing.T, id string, msg ruleMessage, cases []pracCase) {
	t.Helper()
	for _, tc := range cases {
		if tc.lines == nil && tc.reason == "" {
			t.Fatalf("%s: negative case %q has no written reason", id, tc.name)
		}
		exts := tc.exts
		if exts == nil {
			exts = []string{".ts", ".tsx"}
		}
		for _, ext := range exts {
			t.Run(fmt.Sprintf("%s/%s", tc.name, ext), func(t *testing.T) {
				fs := practicesOf(t, "src/file"+ext, tc.src)
				got := linesOf(fs, id)
				if !slices.Equal(got, tc.lines) {
					if tc.lines == nil {
						t.Fatalf("%s fired on lines %v; it must not (%s)\n%s", id, got, tc.reason, tc.src)
					}
					t.Fatalf("%s fired on lines %v, want %v\n%s", id, got, tc.lines, tc.src)
				}
				for _, f := range fs {
					if f.ID != id {
						continue
					}
					if f.Dimension != findings.DimensionPractices || f.Severity != msg.severity || f.Confidence != 1.0 ||
						f.File != "src/file"+ext || f.Title != msg.title || f.Suggestion == "" {
						t.Errorf("finding %+v: want dimension practices, severity %s, confidence 1.0, title %q, a suggestion",
							f, msg.severity, msg.title)
					}
					for _, p := range msg.phrases {
						if !strings.Contains(f.Description, p) {
							t.Errorf("%s description must state %q; got %q", id, p, f.Description)
						}
					}
				}
			})
		}
	}
}

// PRAC-003 (TypeScript): `any` in a type position.
func TestPRAC003_AnyInATypePosition(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityInfo, title: "`any` in a type position",
		phrases: []string{"written `any`", "not type-checked"}}
	runPracCases(t, "PRAC-003", msg, []pracCase{
		{name: "variable annotation", src: "let x: any = 1;\n", lines: []int{1}},
		{name: "as any", src: "const y = z as any;\n", lines: []int{1}},
		{name: "satisfies any", src: "const y = z satisfies any;\n", lines: []int{1}},
		{name: "angle-bracket assertion", src: "const v = <any>q;\n", lines: []int{1}, exts: []string{".ts"}},
		{name: "type argument", src: "type R = Record<string, any>;\nlet p: Promise<any>;\n", lines: []int{1, 2}},
		{name: "rest parameter", src: "function f(...args: any[]) {}\n", lines: []int{1}},
		{name: "parameter and return", src: "function f(a: any): any {\n  return a;\n}\n", lines: []int{1, 1}},
		{name: "type parameter default and constraint", src: "function g<T = any>() {}\nfunction h<T extends any>() {}\n", lines: []int{1, 2}},
		{name: "catch clause", src: "try {\n  f();\n} catch (e: any) {\n  g(e);\n}\n", lines: []int{3}},
		{name: "property and index signature", src: "class C {\n  p: any;\n}\ninterface I {\n  [k: string]: any;\n}\n", lines: []int{2, 5}},
		{name: "union, tuple, alias", src: "type U = string | any;\ntype T = [any, number];\ntype L = any;\n", lines: []int{1, 2, 3}},
		{name: "two on one line", src: "let a: any, b: any;\n", lines: []int{1, 1}},
		{name: "comment inside", src: "let x: /* c */ any;\n", lines: []int{1}},
		{name: "spread over lines with a comment", src: "let x:\n  // the type\n  any = 1;\n", lines: []int{3}},

		{name: "unknown everywhere", src: "let x: unknown;\nconst y = z as unknown;\nfunction f(...a: unknown[]): unknown { return a; }\ntype R = Record<string, unknown>;\n",
			reason: "`unknown` is not `any`"},
		{name: "a value named any", src: "const any = 1;\nf(any);\n", reason: "an identifier in a value position is not a type"},
		{name: "a property named any", src: "const o = { any: 1 };\nconst v = o.any;\n", reason: "a property name is not a type"},
		{name: "any in a string", src: "const s = \"any\";\n", reason: "string content is not a type"},
		{name: "any in comments", src: "// any\n/** @param {any} x */\nfunction f(x: number) {}\n", reason: "comments are not type positions (JSDoc types are not read)"},
		{name: "unannotated parameter", src: "function f(a) {\n  return a;\n}\n", reason: "an implicit any is tsc's noImplicitAny, not written `any`"},
	})
}

// PRAC-014: `process.env.X!`.
func TestPRAC014_EnvReadAssertedNonNull(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityLow, title: "`process.env` read asserted non-null",
		phrases: []string{"asserted non-null with `!`", "possibly `undefined`", "does not change runtime behaviour",
			"was not examined"}}
	runPracCases(t, "PRAC-014", msg, []pracCase{
		{name: "dot access", src: "const k = process.env.API_KEY!;\n", lines: []int{1}},
		{name: "string index", src: "const k = process.env[\"API_KEY\"]!;\n", lines: []int{1}},
		{name: "default import from node:process", src: "import process from \"node:process\";\nconst k = process.env.API_KEY!;\n", lines: []int{2}},
		{name: "namespace import from process", src: "import * as process from \"process\";\nconst k = process.env.API_KEY!;\n", lines: []int{2}},
		{name: "comment inside", src: "const k = process.env./* c */API_KEY!;\n", lines: []int{1}},
		{name: "spread over lines with a comment", src: "const k = process\n  // the env\n  .env\n  .API_KEY!;\n", lines: []int{1}},

		{name: "nullish default", src: "const k = process.env.API_KEY ?? \"d\";\n", reason: "no non-null assertion"},
		{name: "or default", src: "const k = process.env.API_KEY || \"d\";\n", reason: "no non-null assertion"},
		{name: "as string", src: "const k = process.env.API_KEY as string;\n", reason: "an `as` assertion is not `!` (declared not seen)"},
		{name: "destructured", src: "const { API_KEY } = process.env;\nconst k = API_KEY!;\n", reason: "a destructured read is not seen (declared)"},
		{name: "another object", src: "const k = other.env.API_KEY!;\n", reason: "the object is not `process`"},
		{name: "own top-level process", src: "const process = { env: {} as Record<string, string> };\nconst k = process.env.API_KEY!;\n",
			reason: "the file declares its own top-level `process`"},
		{name: "process from another module", src: "import process from \"./process\";\nconst k = process.env.API_KEY!;\n",
			reason: "`process` is imported from a module other than \"process\" or \"node:process\""},
		{name: "computed index", src: "const k = process.env[name]!;\n", reason: "a non-string index names no variable (declared not seen)"},
		{name: "parenthesized", src: "const k = (process.env.API_KEY)!;\n", reason: "a parenthesized operand is not seen (declared)"},
		{name: "non-null on something else", src: "const k = map.get(\"x\")!;\n", reason: "not an environment read"},
	})
}

// The table and the declaration are one set (TC28, the practices twin of
// Control A): both directions, and every declared check fires through the real
// AnalyzePractices on its positive fixture.
var practicesPositiveFixture = map[string]struct{ path, src string }{
	"PRAC-003": {"a.ts", "let x: any = 1;\n"},
	"PRAC-014": {"a.ts", "const k = process.env.API_KEY!;\n"},
}

func TestPracticesCheckTable_EqualsTheDeclaration(t *testing.T) {
	p := typescript.New()
	declared := p.Capability().Practices.Declared
	running := p.PracticeCheckIDs()
	if !setEqual(declared, running) {
		t.Fatalf("check table %v != Capability().Practices.Declared %v", running, declared)
	}
	if len(declared) == 0 {
		t.Fatal("vacuum: TypeScript declares no practices rule")
	}
	// Positive control: the comparison must fail on a seeded wrong set.
	if setEqual(declared, append(slices.Clone(running), "PRAC-999")) || setEqual(declared, running[1:]) {
		t.Fatal("positive control failed: setEqual accepted a set that differs from the declaration")
	}
	if p.Capability().Practices.Enumerable {
		t.Error("Practices.Enumerable must stay false: there is no loader to enumerate (ADR 0066); the twin grounds the ids")
	}
	for _, id := range declared {
		fx, ok := practicesPositiveFixture[id]
		if !ok {
			t.Errorf("%s is declared but has no positive fixture here: an id whose check never fires would pass", id)
			continue
		}
		if got := linesOf(practicesOf(t, fx.path, fx.src), id); len(got) == 0 {
			t.Errorf("%s is declared and in the table, but its check does not fire on its positive fixture %q", id, fx.src)
		}
	}
}

// TC45 (R11): TypeScript never declares the retired PRAC-004, and its PRAC-003
// is info, as Go's.
func TestPracticesIDSpace_TypeScript(t *testing.T) {
	rs := typescript.New().Capability().Practices
	if slices.Contains(rs.Declared, "PRAC-004") {
		t.Error("PRAC-004 is retired in every language (ADR 0056, R11)")
	}
	for _, ex := range rs.Excluded {
		if ex.ID == "PRAC-004" {
			t.Error("TypeScript never shipped PRAC-004, so it does not list it as excluded (R11)")
		}
	}
	if !slices.Contains(rs.Declared, "PRAC-003") {
		t.Fatal("TypeScript's `any` rule is PRAC-003 (R11)")
	}
	fs := practicesOf(t, "a.ts", "let x: any;\n")
	if len(fs) != 1 || fs[0].ID != "PRAC-003" || fs[0].Severity != findings.SeverityInfo {
		t.Errorf("PRAC-003 must fire at info; got %+v", fs)
	}
	if ok, orphans := rs.ValidLimits(); !ok {
		t.Errorf("every practices limit must name a declared rule; orphans %v", orphans)
	}
}

// AnalyzePractices and AnalyzePracticesFile return the same findings, in the
// same order, for the same file — so the sensor's per-file path and the plain
// method cannot drift.
func TestAnalyzePractices_EqualsAnalyzePracticesFile(t *testing.T) {
	src := "import process from \"node:process\";\nlet a: any;\nconst k = process.env.X!;\nfunction f(b: any) {}\n"
	for _, path := range []string{"a.ts", "a.tsx"} {
		p := typescript.New()
		plain, err := p.AnalyzePractices(providers.SourceFile{Path: path, Content: []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		withStatus, err := p.AnalyzePracticesFile(providers.SourceFile{Path: path, Content: []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		if len(plain) != 3 || !slices.EqualFunc(plain, withStatus.Findings, func(a, b findings.Finding) bool { return a == b }) {
			t.Errorf("%s: AnalyzePractices %+v != AnalyzePracticesFile %+v (want 3 findings)", path, plain, withStatus.Findings)
		}
		if !withStatus.Parse.Reported || !withStatus.Parse.Complete {
			t.Errorf("%s: a file that parses whole must report a complete status; got %+v", path, withStatus.Parse)
		}
	}
}

// The practices path never runs the security rules: a file the security scan
// flags yields practices findings only, and the security scan of the same file
// is unchanged by the practices checks being present.
func TestPracticesPath_RunsNoSecurityRule(t *testing.T) {
	src := "const apiKey = \"not-a-real-key-test-fixture\";\nexport let x: any = apiKey;\n"
	p := typescript.New()
	sec, err := p.AnalyzeSecurity(providers.SourceFile{Path: "src/a.ts", Content: []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec) == 0 {
		t.Fatal("positive control failed: the security scan must flag the hard-coded secret")
	}
	for _, f := range practicesOf(t, "src/a.ts", src) {
		if f.Dimension != findings.DimensionPractices || !strings.HasPrefix(f.ID, "PRAC-") {
			t.Errorf("the practices path returned a non-practices finding: %+v", f)
		}
	}
}
