package practices_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/scope"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/golang"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
	"github.com/codefit-cli/codefit/internal/sensors/practices"
)

// Slice S4 plumbing (docs/specs/practices-dimension.md R7 points 6, 7, 10, 11).
// The walk-policy and bound tests drive the REAL providers through the REAL
// walk. The parse-status tests need a provider that returns a finding from a
// file its parser read only in part; until TypeScript has practice rules, the
// one such fixture is the real TypeScript provider with one finding added
// (statusProvider) — its parse status is the real parser's.

func auditWith(t *testing.T, p providers.LanguageProvider, root string, scp scope.Scope) (practices.Result, error) {
	t.Helper()
	ctx := auditctx.AuditContext{ProjectRoot: root, Language: p.Language(), Scope: scp}
	return practices.New(p).Audit(ctx)
}

// statusProvider is the real TypeScript provider whose practices analysis also
// reports one finding on line 1 of every file, so the test can see whether a
// file read in part keeps its findings. Its parse status is the real one.
type statusProvider struct{ *typescript.Provider }

func (s statusProvider) AnalyzePracticesFile(src providers.SourceFile) (providers.PracticesAnalysis, error) {
	an, err := s.Provider.AnalyzePracticesFile(src)
	if err != nil {
		return an, err
	}
	an.Findings = append(an.Findings, findings.Finding{ID: "PRAC-003", Dimension: findings.DimensionPractices,
		Severity: findings.SeverityInfo, File: src.Path, Line: 1, Confidence: 1})
	return an, nil
}

// TC31 (sensor half): a file the error-recovering parser read only in part
// keeps its findings, counts as analysed, and is listed with the parser's own
// reason and line; parse_status_reported is true. A file read whole is not
// listed. Mutation: analyse through AnalyzePractices instead of the new
// interface — the list is empty and parse_status_reported false.
func TestPracticesFileAnalyzer_FileReadInPartKeepsItsFindingsAndIsListed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/broken.ts", "let a = 1;\nlet b = 2;\n}}}}\n")
	writeFile(t, root, "src/clean.ts", "export const c = 1;\n")

	res, err := auditWith(t, statusProvider{typescript.New()}, root, scope.Of(nil))
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	want := []findings.IncompleteFile{{File: "src/broken.ts", Reason: findings.ParseReasonErrorNode, Line: 3}}
	if !slices.Equal(res.ParseIncomplete, want) {
		t.Errorf("parse_incomplete = %+v, want %+v (the real parser's reason and line)", res.ParseIncomplete, want)
	}
	if !res.ParseStatusReported {
		t.Error("parse_status_reported must be true: the provider reported a status for every analysed file")
	}
	if res.Analysed != 2 {
		t.Errorf("analysed = %d, want 2: a file read in part is analysed", res.Analysed)
	}
	if len(byRule(res.Findings, "src/broken.ts", "PRAC-003")) != 1 {
		t.Errorf("the file read in part must keep its findings; got %+v", res.Findings)
	}
}

// failingProvider is the real TypeScript provider whose practices analysis
// cannot run at all: it returns an error that is not a parse status.
type failingProvider struct{ *typescript.Provider }

var errCannotAnalyse = errors.New("practices checks could not run")

func (failingProvider) AnalyzePracticesFile(providers.SourceFile) (providers.PracticesAnalysis, error) {
	return providers.PracticesAnalysis{}, errCannotAnalyse
}

// TC30 (sensor half): an error from PracticesFileAnalyzer is a tool error that
// fails the run, never a file listed as failed to parse. Mutation: route the
// error to parse_error as the Go path does — Audit returns no error and the
// test fails.
func TestPracticesFileAnalyzer_ErrorFailsTheRun(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/a.ts", "export const a = 1;\n")
	res, err := auditWith(t, failingProvider{typescript.New()}, root, scope.Of(nil))
	if err == nil {
		t.Fatalf("an error from the practices analysis must fail the run; got a result %+v", res)
	}
	if !errors.Is(err, errCannotAnalyse) || !strings.Contains(err.Error(), "src/a.ts") {
		t.Errorf("the error must wrap the provider's and name the file; got %v", err)
	}
	if len(res.ParseIncomplete) != 0 {
		t.Errorf("a provider error is never a parse failure; parse_incomplete = %+v", res.ParseIncomplete)
	}
}

// Go keeps its S3 behaviour: it reports rejected files, not files read in part,
// so parse_status_reported stays false.
func TestParseStatusReported_StaysFalseForGo(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/lib.go", "package lib\n")
	res, err := auditWith(t, golang.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.ParseStatusReported || res.Analysed != 1 {
		t.Errorf("Go: parse_status_reported = %v (want false), analysed = %d (want 1)", res.ParseStatusReported, res.Analysed)
	}
}

// TC34 (sensor half): TypeScript's walk policy. Each skip is counted by kind;
// generated files are opened, named and get no check; an `@generated` banner is
// NOT recognised (declared limit), so that file is analysed. Mutation: drop
// `.d.ts` from the policy — the declaration file is analysed and the count is 0.
func TestWalkPolicy_TypeScript(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/types.d.ts", "declare const x: any;\n")
	writeFile(t, root, "web/.next/types/x.ts", "let a: any;\n")
	writeFile(t, root, ".next/server/y.tsx", "let a: any;\n")
	writeFile(t, root, "src/proto.ts", "// Code generated by protoc-gen-ts_proto. DO NOT EDIT.\nlet a: any;\n")
	writeFile(t, root, "src/__generated__/q.graphql.ts", "let a: any;\n")
	writeFile(t, root, "src/banner.ts", "// @generated\nlet a: any;\n")
	writeFile(t, root, "src/app.ts", "let a = 1;\n")

	res, err := auditWith(t, typescript.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.SkippedDeclaration != 1 {
		t.Errorf("declaration files = %d, want 1 (src/types.d.ts)", res.SkippedDeclaration)
	}
	if res.SkippedBuildDirectory != 2 {
		t.Errorf("build directory = %d, want 2 (.next at any depth)", res.SkippedBuildDirectory)
	}
	if res.SkippedTestdata != 0 {
		t.Errorf("TypeScript declares no testdata kind; got %d", res.SkippedTestdata)
	}
	wantGen := []string{"src/__generated__/q.graphql.ts", "src/proto.ts"}
	if !slices.Equal(res.SkippedGenerated, wantGen) {
		t.Errorf("generated = %v, want %v", res.SkippedGenerated, wantGen)
	}
	// Opened files: the two generated ones and the two analysed ones.
	if res.AuditableTotal != 4 || res.Analysed != 2 {
		t.Errorf("auditable = %d (want 4), analysed = %d (want 2: banner.ts and app.ts)", res.AuditableTotal, res.Analysed)
	}
	if slices.Contains(res.AuditedFiles, "src/types.d.ts") {
		t.Error("a declaration file is never opened, so it is not audited")
	}
}

// TC35 (sensor half): every related extension is counted on its own, and an
// unrelated one in other_extension; neither count includes the other's.
// Mutation: lump them back into other_extension.
func TestWalkPolicy_RelatedExtensionsAreCountedApart(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a.js", "b.jsx", "c.mjs", "d.cjs", "e.mts", "f.cts", "g.js"} {
		writeFile(t, root, "src/"+f, "export {};\n")
	}
	writeFile(t, root, "README.md", "# x\n")
	res, err := auditWith(t, typescript.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{".js": 2, ".jsx": 1, ".mjs": 1, ".cjs": 1, ".mts": 1, ".cts": 1}
	if len(res.UnreadRelated) != len(want) {
		t.Errorf("unread related = %v, want %v", res.UnreadRelated, want)
	}
	for ext, n := range want {
		if res.UnreadRelated[ext] != n {
			t.Errorf("unread related %s = %d, want %d", ext, res.UnreadRelated[ext], n)
		}
	}
	if res.SkippedOtherExtension != 1 {
		t.Errorf("other extension = %d, want 1 (README.md only)", res.SkippedOtherExtension)
	}
	if res.AuditableTotal != 0 {
		t.Errorf("no .ts/.tsx file: auditable = %d, want 0", res.AuditableTotal)
	}

	goRes, err := auditWith(t, golang.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	if goRes.UnreadRelated != nil || goRes.SkippedOtherExtension != 8 {
		t.Errorf("Go declares no related extension: unread = %v (want nil), other = %d (want 8)",
			goRes.UnreadRelated, goRes.SkippedOtherExtension)
	}
}

// padTo returns src followed by line comments so the result is exactly n bytes.
func padTo(t *testing.T, src string, n int) string {
	t.Helper()
	var b strings.Builder
	b.WriteString(src)
	for b.Len() < n {
		rest := n - b.Len()
		if rest < 4 {
			b.WriteString(strings.Repeat("\n", rest))
			break
		}
		line := min(rest-1, 200)
		b.WriteString("//")
		b.WriteString(strings.Repeat("x", line-2))
		b.WriteString("\n")
	}
	if b.Len() != n {
		t.Fatalf("padTo produced %d bytes, want %d", b.Len(), n)
	}
	return b.String()
}

// TC36 (sensor half, on Go: the bound is the sensor's, for every language): a
// file one byte over the bound gives no finding, is listed with its size, is
// auditable and audited but not analysed; a file of exactly the bound is
// analysed. Mutation: remove the bound check — the oversize file is analysed.
func TestPerFileBound(t *testing.T) {
	root := t.TempDir()
	panicSrc := "package lib\n\nfunc F() {\n\tpanic(\"x\")\n}\n"
	writeFile(t, root, "lib/at.go", padTo(t, panicSrc, practices.MaxFileBytes))
	writeFile(t, root, "lib/over.go", padTo(t, panicSrc, practices.MaxFileBytes+1))

	res, err := auditWith(t, golang.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := []practices.OversizeFile{{File: "lib/over.go", Bytes: practices.MaxFileBytes + 1}}
	if !slices.Equal(res.Oversize, want) {
		t.Errorf("oversize = %+v, want %+v", res.Oversize, want)
	}
	if res.Analysed != 1 || res.AuditableTotal != 2 || len(res.AuditedFiles) != 2 {
		t.Errorf("analysed = %d (want 1), auditable = %d (want 2), audited = %v (want both)",
			res.Analysed, res.AuditableTotal, res.AuditedFiles)
	}
	if len(byRule(res.Findings, "lib/over.go", "PRAC-005")) != 0 {
		t.Error("an oversize file must give no finding")
	}
	if len(byRule(res.Findings, "lib/at.go", "PRAC-005")) != 1 {
		t.Error("a file of exactly the bound must be analysed")
	}
}

// The bound is applied from the file's size before it is read: a 64 MiB sparse
// file is listed with its size and never loaded. (The read itself is bounded
// too, for a file that grows between the two.)
func TestPerFileBound_SparseFileIsNeverRead(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "big.ts")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	res, err := auditWith(t, typescript.New(), root, scope.Of(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Oversize) != 1 || res.Oversize[0].Bytes != 64<<20 || res.Analysed != 0 {
		t.Errorf("a 64 MiB file must be listed oversize with its size and not analysed; got %+v, analysed %d", res.Oversize, res.Analysed)
	}
}
