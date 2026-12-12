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
	"PRAC-009": {"a.ts", "import { useEffect } from \"react\";\nuseEffect(() => {});\n"},
	"PRAC-010": {"a.ts", "items.forEach(async (x) => {});\n"},
	"PRAC-011": {"a.ts", "fetch(url);\n"},
	"PRAC-012": {"a.ts", "p.catch(() => {});\n"},
	"PRAC-013": {"a.tsx", "const l = a.map((x, i) => <li key={i} />);\n"},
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

// PRAC-009: `useEffect` from "react" with no dependency array.
func TestPRAC009_UseEffectWithNoDependencyArray(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityInfo, title: "`useEffect` with no dependency array",
		phrases: []string{"no dependency array", "after every commit"}}
	const named = "import { useEffect } from \"react\";\n"
	runPracCases(t, "PRAC-009", msg, []pracCase{
		{name: "named import", src: named + "useEffect(() => {\n  run();\n});\n", lines: []int{2}},
		{name: "aliased named import", src: "import { useEffect as useE } from \"react\";\nuseE(() => {});\n", lines: []int{2}},
		{name: "default import member", src: "import React from \"react\";\nReact.useEffect(() => {});\n", lines: []int{2}},
		{name: "namespace import member", src: "import * as React from \"react\";\nReact.useEffect(() => {});\n", lines: []int{2}},
		{name: "comment inside, spread over lines", src: named + "useEffect(\n  /* c */ () => {\n    run();\n  },\n);\n", lines: []int{2}},

		{name: "empty array", src: named + "useEffect(() => {}, []);\n", reason: "a dependency array is passed"},
		{name: "array with deps", src: named + "useEffect(() => {}, [a]);\n", reason: "a dependency array is passed"},
		{name: "deps variable", src: named + "useEffect(() => {}, deps);\n", reason: "a second argument is passed"},
		{name: "explicit undefined", src: named + "useEffect(() => {}, undefined);\n", reason: "a second argument is present (declared not seen)"},
		{name: "spread argument", src: named + "useEffect(...args);\n", reason: "a spread argument is not one known argument (declared not seen)"},
		{name: "local useEffect, no React import", src: "function useEffect(f: () => void) {}\nuseEffect(() => {});\n", reason: "not React's hook"},
		{name: "from preact/hooks", src: "import { useEffect } from \"preact/hooks\";\nuseEffect(() => {});\n", reason: "not the \"react\" module"},
		{name: "useLayoutEffect", src: "import { useLayoutEffect } from \"react\";\nuseLayoutEffect(() => {});\n", reason: "not in the decided list (a recorded candidate)"},
		{name: "type-only import", src: "import type { useEffect } from \"react\";\nuseEffect(() => {});\n", reason: "a type-only import binds no value"},
		{name: "global React, no import", src: "React.useEffect(() => {});\n", reason: "a global React with no import is not resolved (declared)"},
	})
}

// PRAC-010: an async callback passed to `forEach`.
func TestPRAC010_AsyncCallbackPassedToForEach(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityMedium, title: "async callback passed to `forEach`",
		phrases: []string{"does not wait for the promises", "receiver's type was not checked"}}
	runPracCases(t, "PRAC-010", msg, []pracCase{
		{name: "async arrow", src: "items.forEach(async (x) => {\n  await save(x);\n});\n", lines: []int{1}},
		{name: "optional chain, async function", src: "items?.forEach(async function (x) {\n  await save(x);\n});\n", lines: []int{1}},
		{name: "comment between async and parameters", src: "items.forEach(async /* c */ (x) => {});\n", lines: []int{1}},
		{name: "spread over lines with a comment", src: "items\n  // each\n  .forEach(\n    // cb\n    async x => {},\n  );\n", lines: []int{3}},

		{name: "sync arrow", src: "items.forEach((x) => save(x));\n", reason: "the callback is not async"},
		{name: "sync function", src: "items.forEach(function (x) { save(x); });\n", reason: "the callback is not async"},
		{name: "for of with await", src: "async function f() {\n  for (const x of items) await save(x);\n}\n", reason: "no forEach call"},
		{name: "Promise.all over map", src: "async function f() {\n  await Promise.all(items.map(async (x) => save(x)));\n}\n", reason: "map, not forEach"},
		{name: "handler by name", src: "items.forEach(handler);\n", reason: "an async function passed by name needs dataflow (declared not seen)"},
		{name: "computed access", src: "items[\"forEach\"](async (x) => {});\n", reason: "computed access is not seen (declared)"},
		{name: "forEachAsync", src: "items.forEachAsync(async (x) => {});\n", reason: "the method is not named forEach"},
		{name: "in a string", src: "const s = \"a.forEach(async\";\n", reason: "string content is not code"},
		{name: "async generator", src: "items.forEach(async function* (x) {});\n", reason: "`async function*` is not seen (declared)"},
		{name: "wrapped callback", src: "items.forEach(wrap(async (x) => {}));\n", reason: "the first argument is a call, not an async function (declared not seen)"},
	})
}

// PRAC-011: `fetch` with no `signal`.
func TestPRAC011_FetchWithNoSignal(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityLow, title: "`fetch` with no AbortSignal",
		phrases: []string{"passes no `signal`", "was not checked"}}
	runPracCases(t, "PRAC-011", msg, []pracCase{
		{name: "no options", src: "const r = await fetch(url);\n", lines: []int{1}},
		{name: "options without signal", src: "const r = await fetch(url, { method: \"POST\" });\n", lines: []int{1}},
		{name: "window.fetch", src: "const r = await window.fetch(url);\n", lines: []int{1}},
		{name: "globalThis.fetch", src: "const r = await globalThis.fetch(url, {});\n", lines: []int{1}},
		{name: "comment inside", src: "const r = await fetch(/* c */ url);\n", lines: []int{1}},
		{name: "options spread over lines with a comment", src: "const r = await fetch(url, {\n  // the verb\n  method: \"POST\",\n});\n", lines: []int{1}},
		{name: "Request passed by name", src: "const r = await fetch(req);\n", lines: []int{1}},

		{name: "shorthand signal", src: "const r = await fetch(url, { signal });\n", reason: "a signal property is passed"},
		{name: "signal from AbortSignal.timeout", src: "const r = await fetch(url, { signal: AbortSignal.timeout(5000) });\n", reason: "a signal property is passed"},
		{name: "string key signal", src: "const r = await fetch(url, { \"signal\": s });\n", reason: "a signal property is passed"},
		{name: "computed key", src: "const r = await fetch(url, { [\"signal\"]: s });\n", reason: "a computed key may name signal: absence not established"},
		{name: "options variable", src: "const r = await fetch(url, opts);\n", reason: "options through a variable cannot be read"},
		{name: "options spread", src: "const r = await fetch(url, { ...opts });\n", reason: "a spread may carry signal: absence not established"},
		{name: "new Request inline", src: "const r = await fetch(new Request(url, { signal }));\n", reason: "a Request built inline carries its own options"},
		{name: "spread arguments", src: "const r = await fetch(...args);\n", reason: "a spread may carry options: absence not established"},
		{name: "node-fetch import", src: "import fetch from \"node-fetch\";\nconst r = await fetch(url);\n", reason: "the file imports its own fetch"},
		{name: "own fetch", src: "function fetch(u: string) {}\nfetch(url);\n", reason: "the file declares its own fetch"},
		{name: "a method named fetch", src: "obj.fetch(url);\n", reason: "not the global fetch"},
		{name: "no arguments", src: "fetch();\n", reason: "neither the one-argument nor the two-argument form"},
	})
}

// PRAC-012: `.catch` with an empty handler.
func TestPRAC012_CatchWithAnEmptyHandler(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityLow, title: "`.catch` with an empty handler",
		phrases: []string{"caught and discarded", "receiver's type was not checked"}}
	runPracCases(t, "PRAC-012", msg, []pracCase{
		{name: "empty arrow", src: "p.catch(() => {});\n", lines: []int{1}},
		{name: "unused parameter", src: "p.catch((_e) => {});\n", lines: []int{1}},
		{name: "function expression", src: "p.catch(function () {});\n", lines: []int{1}},
		{name: "optional chain", src: "p?.catch(() => {});\n", lines: []int{1}},
		{name: "only a comment", src: "p.catch(() => { /* ignore */ });\n", lines: []int{1}},
		{name: "async empty handler", src: "p.catch(async () => {});\n", lines: []int{1}},
		{name: "spread over lines with a comment", src: "load()\n  .then(use)\n  // swallow\n  .catch(\n    /* h */ () => {\n    },\n  );\n", lines: []int{4}},

		{name: "logs the error", src: "p.catch((e) => log(e));\n", reason: "the handler does something"},
		{name: "named handler", src: "p.catch(handle);\n", reason: "a named handler is not read (declared not seen)"},
		{name: "returns null", src: "p.catch(() => null);\n", reason: "an expression body is not an empty block (declared not seen)"},
		{name: "then with a rejection handler", src: "p.then(ok, () => {});\n", reason: "then's second argument is not seen (declared)"},
		{name: "try catch clause", src: "try {\n  f();\n} catch {}\n", reason: "a catch clause is ESLint no-empty's, not a .catch call"},
		{name: "finally", src: "p.finally(() => {});\n", reason: "not catch"},
		{name: "handler with a statement", src: "p.catch(() => {\n  count++;\n});\n", reason: "the body is not empty"},
	})
}

// PRAC-013: JSX `key` equal to the `.map` index.
func TestPRAC013_JSXKeyIsTheMapIndex(t *testing.T) {
	msg := ruleMessage{severity: findings.SeverityLow, title: "JSX `key` is the `.map` index",
		phrases: []string{"second parameter of a `.map` callback", "receiver's type was not checked"}}
	tsx := []string{".tsx"}
	runPracCases(t, "PRAC-013", msg, []pracCase{
		{name: "arrow", src: "const l = a.map((x, i) => <li key={i} />);\n", lines: []int{1}, exts: tsx},
		{name: "function expression", src: "const l = a.map(function (x, i) {\n  return <li key={i} />;\n});\n", lines: []int{2}, exts: tsx},
		{name: "optional chain, destructured item", src: "const l = a?.map(({ id }, index) => <Row key={index} />);\n", lines: []int{1}, exts: tsx},
		{name: "Fragment", src: "const l = a.map((x, i) => <React.Fragment key={i}><li /></React.Fragment>);\n", lines: []int{1}, exts: tsx},
		{name: "nested element", src: "const l = a.map((x, i) => (\n  <ul>\n    <li key={i} />\n  </ul>\n));\n", lines: []int{3}, exts: tsx},
		{name: "comment inside", src: "const l = a.map((x, i) => <li key={/* c */ i} />);\n", lines: []int{1}, exts: tsx},
		{name: "spread over lines with comments", src: "const l = a.map(\n  // cb\n  (x, /* idx */ i) => (\n    <li\n      key={i}\n    />\n  ),\n);\n", lines: []int{5}, exts: tsx},

		{name: "stable id", src: "const l = a.map((x, i) => <li key={x.id} />);\n", reason: "the key is not the index", exts: tsx},
		{name: "first parameter", src: "const l = a.map((i) => <li key={i} />);\n", reason: "the first parameter is the element, not the index", exts: tsx},
		{name: "inner function shadows", src: "const l = a.map((x, i) => <Row render={(y, i) => <li key={i} />} />);\n", reason: "an inner function stands between the key and the map callback", exts: tsx},
		{name: "template literal", src: "const l = a.map((x, i) => <li key={`row-${i}`} />);\n", reason: "a key derived from the index is not seen (declared)", exts: tsx},
		{name: "Array.from", src: "const l = Array.from(a, (x, i) => <li key={i} />);\n", reason: "not a .map call (declared not seen)", exts: tsx},
		{name: "second argument of map", src: "const l = a.map(fn, (x, i) => <li key={i} />);\n", reason: "the callback is not map's first argument", exts: tsx},
		{name: "ts file", src: "const l = a.map((x, i) => i);\n", reason: "a .ts file holds no JSX", exts: []string{".ts"}},
	})
}
