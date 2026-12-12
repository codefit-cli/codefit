package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/sensors/practices"
)

// codefit-check-practices for TypeScript, through the REAL server: the S4
// requirements that only the response shows (docs/specs/practices-dimension.md
// TC31, TC32, TC34, TC35, TC36, TC43), and every TypeScript rule at least once.

// tsRuleThroughTheTool is, per TypeScript practices rule, one file whose one
// finding is that rule, with its severity and line. A rule declared without an
// entry here fails TestCheckPractices_EveryTypeScriptRuleThroughTheTool.
var tsRuleThroughTheTool = map[string]struct {
	path, src string
	severity  findings.Severity
	line      int
}{
	"PRAC-003": {"src/a.ts", "export const a = 1;\nexport let x: any;\n", findings.SeverityInfo, 2},
	"PRAC-009": {"src/hook.ts", "import { useEffect } from \"react\";\n\nuseEffect(() => {});\n", findings.SeverityInfo, 3},
	"PRAC-010": {"src/each.ts", "export function f(items: string[]) {\n  items.forEach(async (x) => {});\n}\n", findings.SeverityMedium, 2},
	"PRAC-011": {"src/net.ts", "export const r = fetch(\"/api\");\n", findings.SeverityLow, 1},
	"PRAC-012": {"src/p.ts", "export const p = load().catch(() => {});\n", findings.SeverityLow, 1},
	"PRAC-013": {"src/list.tsx", "export const L = (a: string[]) => (\n  <ul>{a.map((x, i) => <li key={i}>{x}</li>)}</ul>\n);\n", findings.SeverityLow, 2},
	"PRAC-014": {"src/env.ts", "export const k = process.env.API_KEY!;\n", findings.SeverityLow, 1},
}

func TestCheckPractices_EveryTypeScriptRuleThroughTheTool(t *testing.T) {
	ts, _ := registry.ByName("typescript")
	declared := ts.New(nil).Capability().Practices.Declared
	if len(declared) == 0 {
		t.Fatal("vacuum: TypeScript declares no practices rule")
	}
	ctx, session := connect(t)
	for _, id := range declared {
		t.Run(id, func(t *testing.T) {
			fx, ok := tsRuleThroughTheTool[id]
			if !ok {
				t.Fatalf("%s is declared but has no fixture here: add one", id)
			}
			root := writeProj(t, map[string]string{fx.path: fx.src})
			resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
			if !resp.Measured || len(resp.Findings) != 1 {
				t.Fatalf("want one finding in a measured run; got measured=%v %+v", resp.Measured, resp.Findings)
			}
			f := resp.Findings[0]
			if f.ID != id || f.Severity != fx.severity || f.Line != fx.line || f.File != fx.path ||
				f.Fingerprint == "" || f.Baseline != "new" || f.Dimension != findings.DimensionPractices {
				t.Errorf("finding %+v: want %s %s at %s:%d with a fingerprint, baseline new", f, id, fx.severity, fx.path, fx.line)
			}
			if resp.Counts.ByRule[id] != 1 || len(resp.Counts.ByRule) != len(declared) {
				t.Errorf("counts.by_rule = %v, want every declared rule named and %s = 1", resp.Counts.ByRule, id)
			}
		})
	}
}

// The TypeScript coverage block: the declared rules, nothing excluded (TypeScript
// never shipped PRAC-004), one limit per rule, and the default test globs'
// declared limit (R2 point 4) when no config classifies paths.
func TestCheckPractices_TypeScriptCoverageBlock(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"src/a.ts": "export const a = 1;\n"})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
	ts, _ := registry.ByName("typescript")
	rs := ts.New(nil).Capability().Practices
	c := resp.Coverage
	if !slices.Equal(c.Rules, rs.Declared) || len(c.Excluded) != 0 || len(c.Limits) != len(rs.Limits) {
		t.Errorf("coverage = rules %v excluded %v limits %d; want %v, none, %d", c.Rules, c.Excluded, len(c.Limits), rs.Declared, len(rs.Limits))
	}
	if c.PathClassification != "provider defaults" || !strings.Contains(c.PathClassificationNote, "Declared limit:") ||
		!strings.Contains(c.PathClassificationNote, "`__tests__/`") {
		t.Errorf("path classification = %q / %q; want provider defaults with the declared test-path limit", c.PathClassification, c.PathClassificationNote)
	}
	if !strings.Contains(c.Note, "codefit-scan-all does NOT run") {
		t.Errorf("coverage note must say scan-all does not run these rules: %q", c.Note)
	}

	// With a config that classifies paths, the defaults' limit is not stated:
	// the project's own globs classify.
	cfgRoot := writeProj(t, map[string]string{
		".codefit.yaml": "version: \"1\"\nproject:\n  name: t\n  language: typescript\n  path_criticality:\n    test: [\"src/**\"]\n",
		"src/a.ts":      "export let x: any;\n",
	})
	withCfg := checkPractices(t, ctx, session, map[string]any{"root": cfgRoot, "language": "typescript"})
	if withCfg.Coverage.PathClassification != "config" || strings.Contains(withCfg.Coverage.PathClassificationNote, "Declared limit:") {
		t.Errorf("with path_criticality set: %q / %q", withCfg.Coverage.PathClassification, withCfg.Coverage.PathClassificationNote)
	}
	if len(withCfg.Findings) != 1 || withCfg.Findings[0].Severity != findings.SeverityInfo {
		t.Errorf("src/** is test by the config: want PRAC-003 at info; got %+v", withCfg.Findings)
	}
}

// TC31: a file read only in part keeps its findings and is listed with the
// parser's reason and line; parse_status_reported is true and the scope note
// says a missing finding there is not evidence of a clean file. A project whose
// only file is read in part is measured, with the "no file was read whole" note.
func TestCheckPractices_TypeScriptFileReadInPart(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		"src/a.ts":     "let a: any;\nlet b = 1;\n}}}}\n",
		"src/clean.ts": "export const c = 1;\n",
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
	if !resp.Measured || len(resp.Findings) != 1 || resp.Findings[0].ID != "PRAC-003" || resp.Findings[0].Line != 1 {
		t.Fatalf("want a measured run with PRAC-003 on line 1; got measured=%v %+v", resp.Measured, resp.Findings)
	}
	want := []findings.IncompleteFile{{File: "src/a.ts", Reason: "error_node", Line: 3}}
	if !slices.Equal(resp.ParseIncomplete, want) || !resp.ParseStatusReported {
		t.Errorf("parse block = %+v reported=%v; want %+v and reported", resp.ParseIncomplete, resp.ParseStatusReported, want)
	}
	if resp.Scope == nil || !strings.Contains(resp.Scope.Note, "not evidence of a clean file") {
		t.Errorf("the scope note must carry the not-evidence sentence; got %+v", resp.Scope)
	}
	if strings.Contains(resp.ParseStatusNote, "No file in scope was read whole") {
		t.Errorf("one file was read whole; the note says otherwise: %q", resp.ParseStatusNote)
	}

	only := writeProj(t, map[string]string{"src/a.ts": "let a: any;\nlet b = 1;\n}}}}\n"})
	r2 := checkPractices(t, ctx, session, map[string]any{"root": only, "language": "typescript"})
	if !r2.Measured || len(r2.Findings) != 1 || !strings.Contains(r2.ParseStatusNote, "No file in scope was read whole.") {
		t.Errorf("only file read in part: measured=%v findings=%d note=%q; want measured, its finding, the note",
			r2.Measured, len(r2.Findings), r2.ParseStatusNote)
	}
}

// TC32: TypeScript answers measured: false, each with its own note and counts,
// for a root that holds only declaration files, only files over the bound, only
// .js files, only generated files, or nothing.
func TestCheckPractices_TypeScriptNothingAnalysed(t *testing.T) {
	ctx, session := connect(t)
	cases := []struct {
		name  string
		files map[string]string
		big   string // a path written sparse, one byte over the bound
		note  []string
		check func(t *testing.T, r mcp.CheckPracticesResponse)
	}{
		{name: "only declaration files", files: map[string]string{"types/a.d.ts": "export let x: any;\n"},
			note: []string{"no file with the typescript provider's extensions (.ts, .tsx) under root", "1 declaration file(s)"},
			check: func(t *testing.T, r mcp.CheckPracticesResponse) {
				if r.Skipped == nil || r.Skipped.DeclarationFiles == nil || *r.Skipped.DeclarationFiles != 1 {
					t.Errorf("skipped = %+v, want declaration_files 1", r.Skipped)
				}
			}},
		{name: "only files over the bound", big: "src/huge.ts",
			note: []string{"No file in scope was analysed", "1 are over the 1048576-byte per-file bound"},
			check: func(t *testing.T, r mcp.CheckPracticesResponse) {
				if r.Skipped == nil || len(r.Skipped.Oversize) != 1 || r.Skipped.Oversize[0] != (practices.OversizeFile{File: "src/huge.ts", Bytes: practices.MaxFileBytes + 1}) {
					t.Errorf("skipped = %+v, want src/huge.ts listed as oversize with its size", r.Skipped)
				}
			}},
		{name: "only .js files", files: map[string]string{"web/app.js": "var x = 1;\n"},
			note: []string{"no file with the typescript provider's extensions", "1 with a related extension the provider does not read (.js 1)"},
			check: func(t *testing.T, r mcp.CheckPracticesResponse) {
				if r.Skipped == nil || r.Skipped.UnreadRelated[".js"] != 1 || r.Skipped.OtherExtension != 0 {
					t.Errorf("skipped = %+v, want unread_related_extensions .js 1 and other_extension 0", r.Skipped)
				}
			}},
		{name: "only generated files", files: map[string]string{"src/__generated__/q.ts": "export let x: any;\n"},
			note: []string{"No file in scope was analysed: 1 were recognised as generated"},
			check: func(t *testing.T, r mcp.CheckPracticesResponse) {
				if r.Skipped == nil || !slices.Equal(r.Skipped.GeneratedFiles, []string{"src/__generated__/q.ts"}) {
					t.Errorf("skipped = %+v, want the generated file named", r.Skipped)
				}
			}},
		{name: "empty root", files: map[string]string{},
			note: []string{"no file with the typescript provider's extensions (.ts, .tsx) under root"},
			check: func(t *testing.T, r mcp.CheckPracticesResponse) {
				if strings.Contains(r.Note, "counted in `skipped`:") {
					t.Errorf("nothing was skipped, so the note lists no count: %q", r.Note)
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProj(t, tc.files)
			if tc.big != "" {
				writeSparse(t, filepath.Join(root, tc.big), practices.MaxFileBytes+1)
			}
			args := map[string]any{"root": root, "language": "typescript"}
			top := rawAnswer(t, ctx, session, args)
			assertNotMeasured(t, top, tc.note[0])
			r := checkPractices(t, ctx, session, args)
			for _, w := range tc.note[1:] {
				if !strings.Contains(r.Note, w) {
					t.Errorf("note = %q, want it to say %q", r.Note, w)
				}
			}
			tc.check(t, r)
		})
	}
}

// writeSparse creates a file of size bytes without writing them.
func writeSparse(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TC34: TypeScript's walk policy, through the response. Declaration files and a
// .next build directory are not walked and are counted; a protoc header and a
// __generated__ directory name a file generated; an @generated banner is not
// recognised, so that file is checked (declared limit). The TypeScript answer
// never speaks of `testdata`.
func TestCheckPractices_TypeScriptWalkPolicy(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		"src/types.d.ts":           "export let x: any;\n",
		".next/types/x.ts":         "export let x: any;\n",
		"src/proto.ts":             "// Code generated by protoc-gen-ts_proto. DO NOT EDIT.\nexport let x: any;\n",
		"src/__generated__/rel.ts": "export let x: any;\n",
		"src/banner.ts":            "// @generated\nexport let x: any;\n",
	})
	res := callTool(t, ctx, session, practicesTool, map[string]any{"root": root, "language": "typescript"})
	if res.IsError {
		t.Fatal(resultText(res))
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(string(raw), "testdata") {
		t.Errorf("the TypeScript answer speaks of testdata, a Go convention:\n%s", raw)
	}
	var resp mcp.CheckPracticesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Findings) != 1 || resp.Findings[0].File != "src/banner.ts" {
		t.Errorf("only src/banner.ts is checked; got %+v", resp.Findings)
	}
	s := resp.Skipped
	if s == nil || s.DeclarationFiles == nil || *s.DeclarationFiles != 1 || s.BuildDirectory == nil || *s.BuildDirectory != 1 ||
		s.Testdata != nil || !slices.Equal(s.GeneratedFiles, []string{"src/__generated__/rel.ts", "src/proto.ts"}) {
		t.Errorf("skipped = %+v; want declaration_files 1, build_directory 1, no testdata, the two generated files", s)
	}
	for _, w := range []string{"`declaration_files`", "`build_directory`", "`@generated`"} {
		if !strings.Contains(s.Note, w) {
			t.Errorf("the skipped note must explain %s; got %q", w, s.Note)
		}
	}
	if resp.Scope == nil || resp.Scope.AuditableTotal != 3 {
		t.Errorf("scope = %+v, want 3 auditable (two generated, the banner file)", resp.Scope)
	}
}

// TC35: each JavaScript-family extension is counted on its own; a .md file is
// other_extension; neither count includes the other's.
func TestCheckPractices_TypeScriptRelatedExtensions(t *testing.T) {
	ctx, session := connect(t)
	files := map[string]string{"src/a.ts": "export const a = 1;\n", "README.md": "# x\n"}
	for _, ext := range []string{".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"} {
		files["web/f"+ext] = "x\n"
	}
	root := writeProj(t, files)
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
	want := map[string]int{".js": 1, ".jsx": 1, ".mjs": 1, ".cjs": 1, ".mts": 1, ".cts": 1}
	if resp.Skipped == nil || len(resp.Skipped.UnreadRelated) != len(want) || resp.Skipped.OtherExtension != 1 {
		t.Fatalf("skipped = %+v; want %v and other_extension 1", resp.Skipped, want)
	}
	for ext, n := range want {
		if resp.Skipped.UnreadRelated[ext] != n {
			t.Errorf("unread_related_extensions[%s] = %d, want %d", ext, resp.Skipped.UnreadRelated[ext], n)
		}
	}
}

// TC36: the per-file bound through the tool. One byte over: no finding, listed
// with its size, not analysed. Exactly the bound: analysed.
func TestCheckPractices_TypeScriptPerFileBound(t *testing.T) {
	ctx, session := connect(t)
	withAny := func(size int) string {
		head := "export let x: any;\n//"
		return head + strings.Repeat("a", size-len(head)-1) + "\n"
	}
	root := writeProj(t, map[string]string{
		"src/over.ts": withAny(practices.MaxFileBytes + 1),
		"src/at.ts":   withAny(practices.MaxFileBytes),
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
	if len(resp.Findings) != 1 || resp.Findings[0].File != "src/at.ts" {
		t.Errorf("only the file at the bound is analysed; got %+v", resp.Findings)
	}
	if resp.Skipped == nil || len(resp.Skipped.Oversize) != 1 ||
		resp.Skipped.Oversize[0] != (practices.OversizeFile{File: "src/over.ts", Bytes: practices.MaxFileBytes + 1}) {
		t.Errorf("skipped.oversize = %+v, want src/over.ts with %d bytes", resp.Skipped, practices.MaxFileBytes+1)
	}
	if resp.Scope == nil || resp.Scope.Audited != 2 {
		t.Errorf("scope = %+v, want both files audited (the oversize one counted, never analysed)", resp.Scope)
	}
}

// TC43: two `any` annotations on one line are two findings that share one
// fingerprint (the identity has the line's text, not a column — R3's declared
// limit), and both are counted.
func TestCheckPractices_TwoHitsOnOneLineShareAFingerprint(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"src/a.ts": "export let a: any, b: any;\n"})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "typescript"})
	if len(resp.Findings) != 2 || resp.Counts.ByRule["PRAC-003"] != 2 {
		t.Fatalf("want two PRAC-003 findings, both counted; got %+v counts %+v", resp.Findings, resp.Counts)
	}
	if resp.Findings[0].Fingerprint == "" || resp.Findings[0].Fingerprint != resp.Findings[1].Fingerprint {
		t.Errorf("the two hits must share one fingerprint (declared limit); got %q and %q",
			resp.Findings[0].Fingerprint, resp.Findings[1].Fingerprint)
	}
}
