package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// These tests drive codefit-check-practices through the REAL server
// (mcp.NewServer) and a real MCP client over the SDK's in-memory transport —
// the bytes an agent receives — on projects written to t.TempDir(). The
// practices walk skips testdata directories, so no fixture here may live in
// one: it would pass by vacuum.

const practicesTool = "codefit-check-practices"

// goLibPanic is a library package whose one practices hit is a builtin panic:
// PRAC-005, natural severity medium.
const goLibPanic = "package lib\n\nfunc F() {\n\tpanic(\"x\")\n}\n"

// checkPractices calls the tool and decodes a successful answer. It fails the
// test on a tool error.
func checkPractices(t *testing.T, ctx context.Context, session *mcpsdk.ClientSession, args map[string]any) mcp.CheckPracticesResponse {
	t.Helper()
	res := callTool(t, ctx, session, practicesTool, args)
	if res.IsError {
		t.Fatalf("%s answered an error, want a result: %s", practicesTool, resultText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out mcp.CheckPracticesResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decoding the answer: %v\n%s", err, raw)
	}
	return out
}

// rawAnswer returns the answer's top-level JSON object, for assertions on what
// is present, absent or null on the wire.
func rawAnswer(t *testing.T, ctx context.Context, session *mcpsdk.ClientSession, args map[string]any) map[string]json.RawMessage {
	t.Helper()
	res := callTool(t, ctx, session, practicesTool, args)
	if res.IsError {
		t.Fatalf("%s answered an error: %s", practicesTool, resultText(res))
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	return top
}

// assertNotMeasured checks every observable effect of a run that audited
// nothing: measured false, the note, no finding, a null score and null counts,
// and the coverage block still present.
func assertNotMeasured(t *testing.T, top map[string]json.RawMessage, wantNote string) {
	t.Helper()
	if string(top["measured"]) != "false" {
		t.Errorf("measured = %s, want false", top["measured"])
	}
	var note string
	_ = json.Unmarshal(top["note"], &note)
	if !strings.Contains(note, wantNote) {
		t.Errorf("note = %q, want it to say %q", note, wantNote)
	}
	if !strings.Contains(note, "not a clean result") {
		t.Errorf("a run that audited nothing must say it is not a clean result; note = %q", note)
	}
	if string(top["findings"]) != "[]" {
		t.Errorf("findings = %s, want [] (present and empty)", top["findings"])
	}
	if string(top["score"]) != "null" {
		t.Errorf("score = %s, want null: nothing was measured", top["score"])
	}
	if string(top["counts"]) != "null" {
		t.Errorf("counts = %s, want null: zero would read as looked and found nothing", top["counts"])
	}
	if _, ok := top["coverage"]; !ok {
		t.Error("the coverage block is missing from a measured: false answer (TC12)")
	}
	if _, ok := top["blocked"]; ok {
		t.Error("practices never blocks: the answer must carry no blocked field")
	}
}

// goPracticeRules is the Go rule set the owner decided (docs/specs/
// practices-dimension.md, "The Go rule set"), written out so a rule that
// silently joins or leaves the declaration fails here.
var goPracticeRules = []string{"PRAC-001", "PRAC-002", "PRAC-003", "PRAC-005", "PRAC-006", "PRAC-007", "PRAC-008"}

// assertGoCoverage is TC12 for one answer: the declared ids, PRAC-004 excluded
// with its reason, the limits, and the path-classification source.
func assertGoCoverage(t *testing.T, c mcp.PracticesCoverage, wantSource string) {
	t.Helper()
	if !slices.Equal(c.Rules, goPracticeRules) {
		t.Errorf("coverage.rules = %v, want the Go rules %v", c.Rules, goPracticeRules)
	}
	if len(c.Excluded) != 1 || c.Excluded[0].ID != "PRAC-004" || !strings.Contains(c.Excluded[0].Reason, "ADR 0056") {
		t.Errorf("coverage.excluded = %+v, want PRAC-004 with its reason", c.Excluded)
	}
	if c.Limits == nil {
		t.Error("coverage.limits must be present ([] when none), never null")
	}
	if c.PathClassification != wantSource {
		t.Errorf("coverage.path_classification = %q, want %q", c.PathClassification, wantSource)
	}
	if c.PathClassificationNote == "" || c.Note == "" {
		t.Errorf("coverage notes must be present: %+v", c)
	}
	if !strings.Contains(c.Note, "codefit-scan-all does NOT run") {
		t.Errorf("coverage.note must say codefit-scan-all does not run these rules; got %q", c.Note)
	}
}

// TC9 + TC13 + TC42: a registered language with no practice rules answers
// measured: false with the note, through its alias too, and never a clean
// result — even over a project full of its files. No registered language is in
// that state since slice S4, so the entry is SYNTHETIC: the real TypeScript
// provider with its practices declaration emptied, under a name and an alias no
// language takes, put in front of the registry for this test only.
func TestCheckPractices_LanguageWithNoRulesIsNotMeasured(t *testing.T) {
	ts, ok := registry.ByName("typescript")
	if !ok {
		t.Fatal("typescript is not registered")
	}
	withEntry(t, registry.Entry{
		Canonical: synthLanguage,
		Aliases:   []string{"synth"},
		New: func(h []string) providers.LanguageProvider {
			return noPracticesRules{LanguageProvider: ts.New(h)}
		},
		Exposure: registry.Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true},
	})
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"src/a.ts": "export const a: any = 1;\nconsole.log(a);\n"})
	for _, lang := range []string{synthLanguage, "synth"} {
		t.Run(lang, func(t *testing.T) {
			top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": lang})
			assertNotMeasured(t, top, "codefit has no practice rules for "+synthLanguage+" yet")
			resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": lang})
			if resp.Language != synthLanguage {
				t.Errorf("language = %q, want the canonical %s", resp.Language, synthLanguage)
			}
			if len(resp.Coverage.Rules) != 0 || resp.Coverage.PathClassification == "" {
				t.Errorf("coverage = %+v, want no rules and a classification source", resp.Coverage)
			}
			if resp.Scope != nil {
				t.Errorf("no walk ran, so there is no scope block; got %+v", resp.Scope)
			}
		})
	}
}

// noPracticesRules is a real provider whose practices declaration is emptied.
type noPracticesRules struct {
	providers.LanguageProvider
}

func (n noPracticesRules) Capability() providers.Capability {
	c := n.LanguageProvider.Capability()
	c.Practices = providers.RuleSet{}
	return c
}

// An unregistered language is a tool error worded like the other tools'.
func TestCheckPractices_UnregisteredLanguageIsAnError(t *testing.T) {
	ctx, session := connect(t)
	res := callTool(t, ctx, session, practicesTool, map[string]any{"root": t.TempDir(), "language": "python"})
	if !res.IsError || !strings.Contains(resultText(res), `unsupported language "python"`) {
		t.Errorf("want a tool error saying unsupported language \"python\"; got isError=%v %q", res.IsError, resultText(res))
	}
}

// TC10: a Go project with no .go file, and a request whose changed_files names
// none, each answer measured: false with their own note.
func TestCheckPractices_NothingAuditable(t *testing.T) {
	ctx, session := connect(t)
	t.Run("no .go file under root", func(t *testing.T) {
		root := writeProj(t, map[string]string{"README.md": "# x\n", "testdata/only.go": goLibPanic})
		top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
		assertNotMeasured(t, top, "There is no file with the go provider's extensions (.go) under root")
		resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
		assertGoCoverage(t, resp.Coverage, "provider defaults")
		if resp.Skipped == nil || resp.Skipped.Testdata == nil || *resp.Skipped.Testdata != 1 {
			t.Errorf("the testdata file must be counted as skipped; got %+v", resp.Skipped)
		}
	})
	t.Run("changed_files names none", func(t *testing.T) {
		root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
		args := map[string]any{"root": root, "language": "go", "changed_files": []string{"lib/missing.go", "README.md"}}
		top := rawAnswer(t, ctx, session, args)
		assertNotMeasured(t, top, "changed_files named none of the 1 auditable .go file(s)")
		resp := checkPractices(t, ctx, session, args)
		if resp.Scope == nil || resp.Scope.Mode != mcp.ScopeModePartial ||
			!slices.Equal(resp.Scope.Unmatched, []string{"README.md", "lib/missing.go"}) {
			t.Errorf("scope = %+v, want partial with both paths unmatched", resp.Scope)
		}
		assertGoCoverage(t, resp.Coverage, "provider defaults")
	})
}

// TC11: sensors.practices.enabled: false answers measured: false naming the key.
func TestCheckPractices_DisabledByConfig(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		".codefit.yaml": "version: \"1\"\nproject:\n  name: t\n  language: go\nsensors:\n  practices:\n    enabled: false\n",
		"lib/lib.go":    goLibPanic,
	})
	top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
	assertNotMeasured(t, top, "`sensors.practices.enabled: false`")
	assertGoCoverage(t, checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"}).Coverage, "provider defaults")

	// Control: the same project with the key set to true is measured. Without
	// it, a measured: false above could come from the project, not the key.
	root2 := writeProj(t, map[string]string{
		".codefit.yaml": "version: \"1\"\nproject:\n  name: t\n  language: go\nsensors:\n  practices:\n    enabled: true\n",
		"lib/lib.go":    goLibPanic,
	})
	if resp := checkPractices(t, ctx, session, map[string]any{"root": root2, "language": "go"}); !resp.Measured || len(resp.Findings) != 1 {
		t.Errorf("enabled: true must measure the one finding; got measured=%v findings=%d", resp.Measured, len(resp.Findings))
	}
}

// A measured run, every observable effect: the finding with its fingerprint
// and baseline state, counts per rule (every declared rule, zero included) and
// per severity, the score over every finding, the scope, the skips, the parse
// block, the coverage block (TC12), the budget, and .codefit-baseline left
// byte-identical.
func TestCheckPractices_MeasuredRun(t *testing.T) {
	ctx, session := connect(t)
	const prevBaseline = "version: \"1\"\nitems: []\n"
	root := writeProj(t, map[string]string{
		"lib/lib.go":       goLibPanic,
		"lib/lib_test.go":  goLibPanic,
		"gen/gen.go":       "// Code generated by x. DO NOT EDIT.\n\n" + goLibPanic,
		"testdata/skip.go": goLibPanic,
		baseline.Name:      prevBaseline,
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})

	if !resp.Measured || resp.Note != "" {
		t.Fatalf("measured = %v note = %q, want a measured run with no note", resp.Measured, resp.Note)
	}
	if len(resp.Findings) != 2 {
		t.Fatalf("want two PRAC-005 findings (lib.go, lib_test.go), got %+v", resp.Findings)
	}
	// Declared order: severity first, so the medium production hit leads.
	if resp.Findings[0].File != "lib/lib.go" || resp.Findings[0].Severity != findings.SeverityMedium ||
		resp.Findings[1].File != "lib/lib_test.go" || resp.Findings[1].Severity != findings.SeverityInfo {
		t.Errorf("findings out of the declared order or wrongly weighted: %+v", resp.Findings)
	}
	for _, f := range resp.Findings {
		if f.Fingerprint == "" || f.Baseline != "new" || f.Line != 4 {
			t.Errorf("finding %+v: want a fingerprint, baseline new, line 4", f)
		}
	}
	if resp.Counts == nil || resp.Counts.Total != 2 ||
		resp.Counts.ByRule["PRAC-005"] != 2 || resp.Counts.ByRule["PRAC-001"] != 0 || len(resp.Counts.ByRule) != len(goPracticeRules) ||
		resp.Counts.BySeverity["medium"] != 1 || resp.Counts.BySeverity["info"] != 1 || len(resp.Counts.BySeverity) != 5 {
		t.Errorf("counts = %+v, want total 2, every declared rule and every severity named", resp.Counts)
	}
	if resp.Score == nil || *resp.Score != 95 {
		t.Errorf("score = %v, want 95 (one medium: 100 - 5)", resp.Score)
	}
	if resp.Scope == nil || resp.Scope.Mode != mcp.ScopeModeFull || resp.Scope.Audited != 3 || resp.Scope.AuditableTotal != 3 {
		t.Errorf("scope = %+v, want full, 3 of 3 (the generated file is opened)", resp.Scope)
	}
	if resp.Skipped == nil || resp.Skipped.Testdata == nil || *resp.Skipped.Testdata != 1 || resp.Skipped.Generated != 1 ||
		!slices.Equal(resp.Skipped.GeneratedFiles, []string{"gen/gen.go"}) || resp.Skipped.Note == "" {
		t.Errorf("skipped = %+v, want testdata 1, generated [gen/gen.go], a note", resp.Skipped)
	}
	if resp.ParseStatusReported || len(resp.ParseIncomplete) != 0 || resp.ParseStatusNote == "" {
		t.Errorf("parse block = %+v, want not reported, empty, with a note", resp.ParseStatusBlock)
	}
	assertGoCoverage(t, resp.Coverage, "provider defaults")
	if resp.Baseline == nil || resp.Baseline.New != 2 || resp.Baseline.Known != 0 || resp.Baseline.Accepted != 0 ||
		!strings.Contains(resp.Baseline.Note, "never writes") {
		t.Errorf("baseline = %+v, want 2 new, 0 known, 0 accepted, and the read-only note", resp.Baseline)
	}
	if resp.Budget.Withheld != 0 || resp.Budget.Rendered != 2 || resp.Budget.Bytes != mcp.ResponseBudgetBytes ||
		!strings.Contains(resp.Budget.Note, "nothing was withheld") {
		t.Errorf("budget = %+v, want nothing withheld against the declared budget", resp.Budget)
	}
	got, err := os.ReadFile(filepath.Join(root, baseline.Name))
	if err != nil || string(got) != prevBaseline {
		t.Errorf(".codefit-baseline changed: the tool must never write it; now %q (err %v)", got, err)
	}
}

// R7 point 5: findings are marked against .codefit-baseline, read only. A
// fingerprint tracked there is known; an acceptance on it does not apply
// (codefit's acceptance rule covers security findings only), and the file is
// left byte-identical. With no baseline file, nothing is written either.
func TestCheckPractices_BaselineIsReadNeverWritten(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	first := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	if len(first.Findings) != 1 {
		t.Fatalf("want one finding, got %+v", first.Findings)
	}
	if _, err := os.Stat(filepath.Join(root, baseline.Name)); !os.IsNotExist(err) {
		t.Fatalf("with no baseline file the tool must not create one; stat err = %v", err)
	}
	fp := first.Findings[0].Fingerprint
	tracked := "version: \"1\"\nitems:\n  - fp: " + fp + "\n    category: practices\n    file: lib/lib.go\n" +
		"    acknowledged:\n      reason: accepted debt\n      at: \"2026-12-12\"\n      by: human\n"
	if err := os.WriteFile(filepath.Join(root, baseline.Name), []byte(tracked), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	if resp.Findings[0].Baseline != "known" || resp.Baseline.Known != 1 || resp.Baseline.New != 0 {
		t.Errorf("a tracked fingerprint must read known; got finding %+v block %+v", resp.Findings[0], resp.Baseline)
	}
	if resp.Baseline.Accepted != 0 || resp.Findings[0].Baselined {
		t.Errorf("practices acceptance is not applied at this slice; got block %+v finding %+v", resp.Baseline, resp.Findings[0])
	}
	if resp.Score == nil || *resp.Score != 95 {
		t.Errorf("the score counts the tracked finding; got %v", resp.Score)
	}
	got, _ := os.ReadFile(filepath.Join(root, baseline.Name))
	if string(got) != tracked {
		t.Errorf(".codefit-baseline changed after the call:\n%s", got)
	}

	// An unreadable baseline is declared, and no finding is marked.
	if err := os.WriteFile(filepath.Join(root, baseline.Name), []byte("items: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	if bad.BaselineError == "" || bad.Baseline != nil || bad.Findings[0].Baseline != "" {
		t.Errorf("an unreadable baseline must be declared and mark nothing; got error %q block %+v finding %+v",
			bad.BaselineError, bad.Baseline, bad.Findings[0])
	}
}

// TC19 through the tool: one file that does not parse is listed with its
// reason and line, the run completes, the other file's findings are reported,
// and the scope note says so. Every file failing answers measured: false.
func TestCheckPractices_ParseFailures(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/good.go": goLibPanic, "lib/bad.go": "package lib\n\nfunc broken( {\n"})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	if !resp.Measured || len(resp.Findings) != 1 || resp.Findings[0].File != "lib/good.go" {
		t.Fatalf("the parsable file must still be reported in a measured run; got measured=%v %+v", resp.Measured, resp.Findings)
	}
	if len(resp.ParseIncomplete) != 1 || resp.ParseIncomplete[0] != (findings.IncompleteFile{File: "lib/bad.go", Reason: "parse_error", Line: 3}) {
		t.Errorf("parse_incomplete = %+v, want lib/bad.go parse_error line 3", resp.ParseIncomplete)
	}
	if !strings.Contains(resp.ParseStatusNote, "No practices rule ran on") {
		t.Errorf("parse_status_note must say the rules did not run on the listed file; got %q", resp.ParseStatusNote)
	}
	if resp.Scope == nil || !strings.Contains(resp.Scope.Note, "did not parse") {
		t.Errorf("a full scope with a failed file must carry the caveat; got %+v", resp.Scope)
	}

	allBad := writeProj(t, map[string]string{"a.go": "package a\nfunc (\n", "b.go": "nope\n"})
	top := rawAnswer(t, ctx, session, map[string]any{"root": allBad, "language": "go"})
	assertNotMeasured(t, top, "Every auditable file in scope failed to parse")
	r2 := checkPractices(t, ctx, session, map[string]any{"root": allBad, "language": "go"})
	if len(r2.ParseIncomplete) != 2 {
		t.Errorf("both files must be listed; got %+v", r2.ParseIncomplete)
	}
	assertGoCoverage(t, r2.Coverage, "provider defaults")
}

// A run whose in-scope files are all generated audited nothing either: that is
// measured: false too, never a clean zero.
func TestCheckPractices_OnlyGeneratedFilesIsNotMeasured(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"gen/gen.go": "// Code generated by x. DO NOT EDIT.\n\n" + goLibPanic})
	top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
	assertNotMeasured(t, top, "No file in scope was analysed: 1 carry the generated-code header and 0 failed to parse")
}

// TC17 through the tool, with a config: the classification source is config
// when path_criticality is set, and security's test_severity does not reach
// practices (TC18).
func TestCheckPractices_ClassificationSourceIsDeclared(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		".codefit.yaml": "version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    test: [\"lib/**\"]\n" +
			"sensors:\n  security:\n    test_severity: keep\n",
		"lib/lib.go": goLibPanic,
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	assertGoCoverage(t, resp.Coverage, "config")
	if len(resp.Findings) != 1 || resp.Findings[0].Severity != findings.SeverityInfo {
		t.Errorf("lib/** is test by the config: want PRAC-005 at info despite security's keep; got %+v", resp.Findings)
	}
}

// Layer 0: changed_files narrows what is opened; the scope declares it.
func TestCheckPractices_PartialScope(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"a/a.go": strings.Replace(goLibPanic, "lib", "a", 1), "b/b.go": strings.Replace(goLibPanic, "lib", "b", 1)})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go", "changed_files": []string{"a/a.go"}})
	if resp.Scope == nil || resp.Scope.Mode != mcp.ScopeModePartial || resp.Scope.Audited != 1 || resp.Scope.AuditableTotal != 2 {
		t.Fatalf("scope = %+v, want partial 1 of 2", resp.Scope)
	}
	if strings.Contains(resp.Scope.Note, "blocked") || !strings.Contains(resp.Scope.Note, "1 of 2") {
		t.Errorf("the partial note must state 1 of 2 and not speak of `blocked` (practices never blocks): %q", resp.Scope.Note)
	}
	if len(resp.Findings) != 1 || resp.Findings[0].File != "a/a.go" {
		t.Errorf("only a/a.go is in scope; got %+v", resp.Findings)
	}
}

// TC6: practices findings never enter AggregateEndpoints. A project with a
// practices finding and no handler: the practices answer is a flat finding list
// with no endpoint shape, every finding keeps its real line, and codefit-scan-all
// on the same project names no endpoint at all.
func TestCheckPractices_FindingsNeverBecomeEndpoints(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
	for _, key := range []string{"actionable", "resolved_clean", "frontier_pending", "endpoints"} {
		if _, ok := top[key]; ok {
			t.Errorf("the practices answer carries the endpoint key %q", key)
		}
	}
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})
	if len(resp.Findings) != 1 || resp.Findings[0].Line == 0 {
		t.Fatalf("want one finding on its real line, got %+v", resp.Findings)
	}
	all, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if n := all.Actionable.Count + all.ResolvedClean.Count + all.FrontierPending.Count; n != 0 {
		t.Errorf("scan-all named %d endpoint(s) for a project with a practices finding and no handler", n)
	}
}

// The response is JSON the agent can read without the Go types: the keys the
// tool description names are on the wire.
func TestCheckPractices_WireKeys(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
	for _, key := range []string{"language", "measured", "findings", "score", "counts", "baseline", "scope", "skipped",
		"parse_status_reported", "parse_incomplete", "parse_status_note", "coverage", "budget"} {
		if _, ok := top[key]; !ok {
			t.Errorf("the answer has no %q key", key)
		}
	}
	var fs []map[string]json.RawMessage
	_ = json.Unmarshal(top["findings"], &fs)
	if len(fs) != 1 || !bytes.Equal(fs[0]["baseline"], []byte(`"new"`)) || len(fs[0]["fingerprint"]) == 0 {
		t.Errorf("a finding must carry its baseline state and fingerprint on the wire: %s", top["findings"])
	}
}
