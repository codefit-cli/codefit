package mcp_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/sensors/practices"
)

// These tests cover the S4 plumbing of codefit-check-practices (docs/specs/
// practices-dimension.md, R7 points 6, 11, 12 and R8 point 3) through the REAL
// server. A provider that misbehaves is reached through a SYNTHETIC registry
// entry put in front of the table by mcp.SetPracticesLanguage — never through a
// fake language added to the real registry. The synthetic providers wrap a real
// provider, so everything but the one misbehaviour is the real thing.

// synthLanguage is the name of the synthetic entries below. No registered
// language may ever take it.
const synthLanguage = "synthlang"

// withSyntheticEntry routes synthLanguage to an entry building p, exposed for
// practices, for the duration of the test.
func withSyntheticEntry(t *testing.T, p providers.LanguageProvider) {
	t.Helper()
	withEntry(t, registry.Entry{
		Canonical: synthLanguage,
		New:       func([]string) providers.LanguageProvider { return p },
		Exposure:  registry.Exposure{PracticesCheck: true},
	})
}

// withEntry puts entry in front of the registry for codefit-check-practices,
// by its canonical name and its aliases, for the duration of the test.
func withEntry(t *testing.T, entry registry.Entry) {
	t.Helper()
	names := append([]string{entry.Canonical}, entry.Aliases...)
	for _, n := range names {
		if _, taken := registry.ByName(n); taken {
			t.Fatalf("%q is a registered language: the synthetic entry would shadow a real one", n)
		}
	}
	restore := mcp.SetPracticesLanguage(func(name string) (registry.Entry, bool) {
		if slices.Contains(names, name) {
			return entry, true
		}
		return registry.ByName(name)
	})
	t.Cleanup(restore)
}

// listedChecks wraps a real provider and lists a check set of its own, so the
// set the handler is told will run can differ from the declared one.
type listedChecks struct {
	providers.LanguageProvider
	running []string
}

func (l listedChecks) PracticeCheckIDs() []string { return l.running }

// failingFileAnalyzer wraps a real provider whose per-file practices analysis
// fails with an error that is not a parse status — what a rule-load or
// internal failure looks like to the sensor.
type failingFileAnalyzer struct {
	providers.LanguageProvider
}

var errSyntheticAnalysis = errors.New("synthetic: the check table could not be built")

func (failingFileAnalyzer) AnalyzePracticesFile(providers.SourceFile) (providers.PracticesAnalysis, error) {
	return providers.PracticesAnalysis{}, errSyntheticAnalysis
}

func goProvider(t *testing.T) providers.LanguageProvider {
	t.Helper()
	e, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	return e.New(nil)
}

// TC29: a provider exposed for practices whose check table is empty, or holds
// other ids than it declares, is a tool error naming the ids — never a measured
// clean answer and never measured: false. The project holds a clean Go file, so
// a handler that skipped the comparison would answer measured and clean.
func TestCheckPractices_CheckSetMismatchIsAToolError(t *testing.T) {
	declared := goProvider(t).Capability().Practices.Declared
	if len(declared) < 2 {
		t.Fatalf("vacuum: the wrapped provider declares %v", declared)
	}
	root := writeProj(t, map[string]string{"lib/lib.go": "package lib\n\nfunc F() int { return 1 }\n"})
	cases := []struct {
		name    string
		running []string
		want    []string
	}{
		{"empty check table", []string{}, []string{"holds none", fmt.Sprint(slices.Sorted(slices.Values(declared)))}},
		{"one check missing", declared[1:], []string{"differ from the rules it declares", fmt.Sprint(declared[1:])}},
		{"one check undeclared", append(slices.Clone(declared), "PRAC-999"), []string{"differ from the rules it declares", "PRAC-999"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withSyntheticEntry(t, listedChecks{LanguageProvider: goProvider(t), running: tc.running})
			ctx, session := connect(t)
			res := callTool(t, ctx, session, practicesTool, map[string]any{"root": root, "language": synthLanguage})
			text := resultText(res)
			if !res.IsError {
				t.Fatalf("a check set that differs from the declaration must be a tool error; got a result: %s", text)
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("the error must name %q; got %q", w, text)
				}
			}
		})
	}
	t.Run("control: the same set answers measured", func(t *testing.T) {
		withSyntheticEntry(t, listedChecks{LanguageProvider: goProvider(t), running: slices.Clone(declared)})
		ctx, session := connect(t)
		if resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": synthLanguage}); !resp.Measured {
			t.Errorf("a check set equal to the declaration must run; got measured=false note=%q", resp.Note)
		}
	})
}

// TC30: an error from PracticesFileAnalyzer that is not a parse status fails the
// run as a tool error naming the file; it is never listed in parse_incomplete
// and never answered "every auditable file in scope failed to parse".
func TestCheckPractices_AnalyzerErrorIsAToolError(t *testing.T) {
	withSyntheticEntry(t, failingFileAnalyzer{LanguageProvider: goProvider(t)})
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	res := callTool(t, ctx, session, practicesTool, map[string]any{"root": root, "language": synthLanguage})
	text := resultText(res)
	if !res.IsError {
		t.Fatalf("an analyser error must be a tool error; got a result: %s", text)
	}
	for _, w := range []string{"lib/lib.go", errSyntheticAnalysis.Error()} {
		if !strings.Contains(text, w) {
			t.Errorf("the error must name %q; got %q", w, text)
		}
	}
	for _, never := range []string{"failed to parse", "parse_incomplete", "parse_error"} {
		if strings.Contains(text, never) {
			t.Errorf("an analyser error is not a parse failure; the answer says %q: %q", never, text)
		}
	}
}

// TC37, first half: with a budget below the fixed part, no finding is rendered,
// the flag is set, the note names the response's own size and the budget, and it
// never says only that findings "did not fit". Counts and score still cover
// every finding.
func TestCheckPractices_FixedPartOverBudgetIsDeclared(t *testing.T) {
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	const budget = 1000
	resp, err := mcp.CheckPracticesBudgeted(mcp.CheckPracticesRequest{Root: root, Language: "go"}, budget)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(resp)
	if len(raw) <= budget {
		t.Fatalf("vacuum: the fixed part (%d bytes) fits the %d-byte budget", len(raw), budget)
	}
	if len(resp.Findings) != 0 || !resp.Budget.FixedPartOverBudget || resp.Budget.Rendered != 0 || resp.Budget.Withheld != 1 {
		t.Errorf("findings=%d budget=%+v; want none rendered, the flag set, 1 withheld", len(resp.Findings), resp.Budget)
	}
	for _, w := range []string{fmt.Sprintf("is %d bytes", len(raw)), fmt.Sprintf("over the %d-byte budget", budget), "`changed_files`"} {
		if !strings.Contains(resp.Budget.Note, w) {
			t.Errorf("budget note must say %q; got %q", w, resp.Budget.Note)
		}
	}
	if strings.Contains(resp.Budget.Note, "did not fit") {
		t.Errorf("the note must not read as an ordinary cut: %q", resp.Budget.Note)
	}
	if resp.Counts == nil || resp.Counts.Total != 1 || resp.Score == nil || *resp.Score != 95 {
		t.Errorf("counts and score must still cover every finding; got counts %+v score %v", resp.Counts, resp.Score)
	}

	// Control: a budget the fixed part fits does not set the flag.
	fits, err := mcp.CheckPracticesBudgeted(mcp.CheckPracticesRequest{Root: root, Language: "go"}, mcp.ResponseBudgetBytes)
	if err != nil {
		t.Fatal(err)
	}
	if fits.Budget.FixedPartOverBudget || len(fits.Findings) != 1 {
		t.Errorf("under the real budget the flag must be unset and the finding rendered; got %+v", fits.Budget)
	}
}

// TC37, second half: 25 files that did not parse, 25 generated files and 25
// unmatched paths each render 20 entries and count the other 5, the scope's
// counts add up, and the shared scope block of another tool on the same request
// is not capped.
func TestCheckPractices_GrowingListsAreCapped(t *testing.T) {
	files := map[string]string{"lib/lib.go": goLibPanic}
	var changed []string
	for i := range 25 {
		broken := fmt.Sprintf("broken/b%02d.go", i)
		gen := fmt.Sprintf("gen/g%02d.go", i)
		files[broken] = "package broken\n\nfunc (\n"
		files[gen] = "// Code generated by x. DO NOT EDIT.\n\n" + goLibPanic
		changed = append(changed, broken, gen, fmt.Sprintf("gone/m%02d.go", i))
	}
	changed = append(changed, "lib/lib.go")
	root := writeProj(t, files)
	ctx, session := connect(t)
	args := map[string]any{"root": root, "language": "go", "changed_files": changed}
	resp := checkPractices(t, ctx, session, args)

	cap := mcp.MaxRenderedPracticesList
	if len(resp.ParseIncomplete) != cap || resp.ParseIncompleteWithheld != 25-cap {
		t.Errorf("parse_incomplete: %d named, %d withheld; want %d and %d", len(resp.ParseIncomplete), resp.ParseIncompleteWithheld, cap, 25-cap)
	}
	if resp.Skipped == nil || len(resp.Skipped.GeneratedFiles) != cap || resp.Skipped.GeneratedFilesWithheld != 25-cap || resp.Skipped.Generated != 25 {
		t.Errorf("generated_files: %+v; want %d named, %d withheld, 25 counted", resp.Skipped, cap, 25-cap)
	}
	if resp.Scope == nil || len(resp.Scope.Unmatched) != cap || resp.Scope.UnmatchedWithheld != 25-cap {
		t.Fatalf("scope: %+v; want %d unmatched named and %d withheld", resp.Scope, cap, 25-cap)
	}
	if err := resp.Scope.Validate(); err != nil {
		t.Errorf("the capped scope block must satisfy the invariant: %v", err)
	}
	if resp.Scope.Requested != resp.Scope.Audited+len(resp.Scope.Unmatched)+resp.Scope.UnmatchedWithheld {
		t.Errorf("scope counts do not add up: %+v", resp.Scope)
	}
	for _, w := range []string{"`unmatched_withheld` counts the other 5", "`parse_incomplete_withheld` counts the other 5"} {
		if !strings.Contains(resp.Scope.Note+" "+resp.ParseStatusNote, w) {
			t.Errorf("the notes must say %q; scope %q parse %q", w, resp.Scope.Note, resp.ParseStatusNote)
		}
	}

	// The invariant itself: a withheld count that does not add up is refused.
	bad := *resp.Scope
	bad.UnmatchedWithheld++
	if bad.Validate() == nil {
		t.Error("Validate must refuse a scope whose unmatched, withheld and audited do not add up to requested")
	}

	// Another tool's scope block over 25 unmatched paths is not capped and
	// carries no withheld count. (Its own project: the Go security scan refuses
	// files that do not parse.)
	var missing []string
	for i := range 25 {
		missing = append(missing, fmt.Sprintf("gone/m%02d.go", i))
	}
	secRoot := writeProj(t, map[string]string{"lib/lib.go": goLibPanic})
	sec := callTool(t, ctx, session, "codefit-scan-security",
		map[string]any{"root": secRoot, "language": "go", "changed_files": append(missing, "lib/lib.go")})
	if sec.IsError {
		t.Fatalf("codefit-scan-security: %s", resultText(sec))
	}
	secRaw, _ := json.Marshal(sec.StructuredContent)
	var secTop struct {
		Scope map[string]json.RawMessage `json:"scope"`
	}
	if err := json.Unmarshal(secRaw, &secTop); err != nil {
		t.Fatal(err)
	}
	var unmatched []string
	_ = json.Unmarshal(secTop.Scope["unmatched"], &unmatched)
	if len(unmatched) != 25 {
		t.Errorf("codefit-scan-security names %d unmatched paths, want all 25 (only practices caps)", len(unmatched))
	}
	if _, ok := secTop.Scope["unmatched_withheld"]; ok {
		t.Error("codefit-scan-security's scope block must not carry unmatched_withheld")
	}
}

// fixedPartFixture holds, per language the tool runs, a file with no practices
// finding, one that does not parse whole, and a generated one. A language that
// joins the tool without an entry here fails TC38 loudly.
var fixedPartFixture = map[string]struct{ clean, broken, generated string }{
	"go": {"package p\n", "package p\n\nfunc (\n", "// Code generated by x. DO NOT EDIT.\n\npackage p\n"},
	"typescript": {"export const a = 1;\n", "export const a = 1;\n}}}}\n",
		"// Code generated by x. DO NOT EDIT.\nexport const a = 1;\n"},
}

// TC38: the fixed-part lock. For every language the tool runs, a measured
// response with zero findings and every capped list at its cap — parse
// failures, generated files, oversize files and unmatched paths, each 25 deep
// with paths of about 57 bytes (a component four directories down), plus one
// file of every kind the walk skips by name — is at most
// practicesFixedPartCeiling bytes, and that ceiling leaves at least half the
// response budget to findings. Longer paths make a longer answer: past the
// budget, the answer says so (TestCheckPractices_FixedPartOverBudgetIsDeclared).
func TestPracticesFixedPart_StaysUnderItsCeilingForEveryLanguage(t *testing.T) {
	if 2*mcp.PracticesFixedPartCeiling > mcp.ResponseBudgetBytes {
		t.Fatalf("the ceiling %d leaves findings less than half of the %d-byte budget", mcp.PracticesFixedPartCeiling, mcp.ResponseBudgetBytes)
	}
	ran := 0
	for _, entry := range registry.All() {
		provider := entry.New(nil)
		if !entry.Exposure.PracticesCheck || len(provider.Capability().Practices.Declared) == 0 {
			continue
		}
		ran++
		lang := entry.Canonical
		t.Run(lang, func(t *testing.T) {
			fx, ok := fixedPartFixture[lang]
			if !ok {
				t.Fatalf("%s is run by codefit-check-practices but has no fixed-part fixture here: add one", lang)
			}
			ext := provider.FileExtensions()[0]
			policy := practices.PolicyOf(provider)
			root := t.TempDir()
			write := func(rel, content string) {
				abs := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			const deep = "src/features/billing/components"
			changed := []string{deep + "/clean" + ext}
			write(changed[0], fx.clean)
			for i := range 25 {
				broken := fmt.Sprintf("%s/partial_module_%02d%s", deep, i, ext)
				gen := fmt.Sprintf("%s/generated_client_%02d%s", deep, i, ext)
				big := fmt.Sprintf("%s/oversized_fixture_%02d%s", deep, i, ext)
				write(broken, fx.broken)
				write(gen, fx.generated)
				f, err := os.Create(filepath.Join(root, filepath.FromSlash(big)))
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(practices.MaxFileBytes + 1); err != nil {
					t.Fatal(err)
				}
				_ = f.Close()
				changed = append(changed, broken, gen, big, fmt.Sprintf("%s/deleted_component_%02d%s", deep, i, ext))
			}
			for _, dir := range policy.TestdataDirs {
				write(dir+"/skipped"+ext, fx.clean)
			}
			for _, dir := range policy.BuildDirs {
				write(dir+"/skipped"+ext, fx.clean)
			}
			for _, suf := range policy.DeclarationSuffixes {
				write("types/skipped"+suf, fx.clean)
			}
			for _, rel := range policy.RelatedExtensions {
				write("scripts/skipped"+rel, "")
			}
			write("README.md", "# x\n")

			ctx, session := connect(t)
			res := callTool(t, ctx, session, practicesTool, map[string]any{"root": root, "language": lang, "changed_files": changed})
			if res.IsError {
				t.Fatalf("%s", resultText(res))
			}
			raw, _ := json.Marshal(res.StructuredContent)
			var resp mcp.CheckPracticesResponse
			if err := json.Unmarshal(raw, &resp); err != nil {
				t.Fatal(err)
			}
			cap := mcp.MaxRenderedPracticesList
			if !resp.Measured || len(resp.Findings) != 0 || len(resp.ParseIncomplete) != cap || resp.Scope == nil ||
				len(resp.Scope.Unmatched) != cap || len(resp.Skipped.GeneratedFiles) != cap || len(resp.Skipped.Oversize) != cap {
				t.Fatalf("the fixture must give a measured answer with no finding and every list at its cap; got measured=%v "+
					"findings=%d parse=%d unmatched=%v generated=%d oversize=%d", resp.Measured, len(resp.Findings),
					len(resp.ParseIncomplete), resp.Scope, len(resp.Skipped.GeneratedFiles), len(resp.Skipped.Oversize))
			}
			t.Logf("%s: fixed part %d bytes (ceiling %d)", lang, len(raw), mcp.PracticesFixedPartCeiling)
			if len(raw) > mcp.PracticesFixedPartCeiling {
				t.Errorf("the %s fixed part is %d bytes, over the %d-byte ceiling", lang, len(raw), mcp.PracticesFixedPartCeiling)
			}
		})
	}
	if ran == 0 {
		t.Fatal("vacuum: no language is run by codefit-check-practices")
	}
}

// Go's answer keeps its S3 wire shape; the only field S4 adds to it is
// `skipped.oversize` (the per-file bound applies to every language, R7 point 11).
// The TypeScript-only kinds never appear for Go.
func TestCheckPractices_GoKeepsItsSkippedShape(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{"lib/lib.go": goLibPanic, "testdata/x.go": goLibPanic, "web/app.js": "x\n"})
	top := rawAnswer(t, ctx, session, map[string]any{"root": root, "language": "go"})
	var skipped map[string]json.RawMessage
	if err := json.Unmarshal(top["skipped"], &skipped); err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"declaration_files", "build_directory", "unread_related_extensions", "oversize_withheld", "generated_files_withheld"} {
		if _, ok := skipped[absent]; ok {
			t.Errorf("Go's skipped block carries %q", absent)
		}
	}
	if string(skipped["testdata"]) != "1" || string(skipped["other_extension"]) != "1" || string(skipped["oversize"]) != "[]" {
		t.Errorf("Go's skipped block: testdata %s other_extension %s oversize %s; want 1, 1, []",
			skipped["testdata"], skipped["other_extension"], skipped["oversize"])
	}
	var note string
	_ = json.Unmarshal(skipped["note"], &note)
	for _, w := range []string{"`testdata`", "generated-code header", "`oversize`"} {
		if !strings.Contains(note, w) {
			t.Errorf("Go's skipped note must say %q; got %q", w, note)
		}
	}
	// The note Go showed before S4 keeps its words: S4 only inserts the
	// `oversize` sentence (R7 point 11) before `other_extension`. Mutation: end
	// Go's policy note with "." instead of ";" — the first sentence changes.
	const before = "Files the language's own tooling does not build are not checked, and are counted here. " +
		"`testdata`: files with the provider's extensions under `testdata` directories, never opened and not in " +
		"`scope`. `generated`: in-scope files carrying the generated-code header, opened and counted as audited " +
		"in `scope`, but no practices rule ran on them; `generated_files` names the first 20 (sorted) and " +
		"`generated_files_withheld` the rest. `oversize`: "
	const after = "`other_extension`: files without the provider's extensions. Directories named .git, vendor, " +
		"node_modules, dist, bin and .codefit are not walked and not counted."
	if !strings.HasPrefix(note, before) || !strings.HasSuffix(note, after) {
		t.Errorf("Go's skipped note changed beyond the `oversize` sentence:\n got %q\nwant prefix %q\nwant suffix %q", note, before, after)
	}
	if _, ok := top["parse_incomplete_withheld"]; ok {
		t.Error("parse_incomplete_withheld must be absent when nothing is withheld")
	}
}
