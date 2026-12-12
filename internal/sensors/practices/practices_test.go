package practices_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/config"
	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/scope"
	"github.com/codefit-cli/codefit/internal/core/scoring"
	"github.com/codefit-cli/codefit/internal/providers/golang"
	"github.com/codefit-cli/codefit/internal/sensors"
	"github.com/codefit-cli/codefit/internal/sensors/practices"
)

// Every test here drives the REAL Go provider through the REAL walk, on a tree
// built in t.TempDir(). Nothing is read from a testdata tree: the practices walk
// skips testdata directories, so a fixture kept there would pass by vacuum.

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// loadConfig writes yaml as the project's .codefit.yaml and loads it through
// the real strict loader, so a config a test relies on is one codefit accepts.
func loadConfig(t *testing.T, root, yaml string) *config.Config {
	t.Helper()
	writeFile(t, root, ".codefit.yaml", yaml)
	cfg, err := config.LoadOptional(filepath.Join(root, ".codefit.yaml"))
	if err != nil {
		t.Fatalf("loading config: %v", err)
	}
	return cfg
}

func audit(t *testing.T, root string, cfg *config.Config, scp scope.Scope) practices.Result {
	t.Helper()
	ctx := auditctx.AuditContext{ProjectRoot: root, Language: "go", Config: cfg, Scope: scp}
	res, err := practices.New(golang.New()).Audit(ctx)
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	return res
}

func byRule(fs []findings.Finding, file, id string) []findings.Finding {
	var out []findings.Finding
	for _, f := range fs {
		if f.File == file && f.ID == id {
			out = append(out, f)
		}
	}
	return out
}

// libPanic is a library package (not main) whose only practices hit is a
// builtin panic — PRAC-005, natural severity medium.
const libPanic = "package lib\n\nfunc F() {\n\tpanic(\"x\")\n}\n"

// TestSensorContract: the sensor is a sensors.Sensor of the practices
// dimension, and it owns exactly the practices category (R5).
func TestSensorContract(t *testing.T) {
	var s sensors.Sensor = practices.New(golang.New())
	if s.Name() != "practices" {
		t.Errorf("Name() = %q, want practices", s.Name())
	}
	if s.Dimension() != findings.DimensionPractices {
		t.Errorf("Dimension() = %q, want %q", s.Dimension(), findings.DimensionPractices)
	}
	if got := s.OwnedCategories(); !slices.Equal(got, []string{"practices"}) {
		t.Errorf("OwnedCategories() = %v, want [practices]", got)
	}
}

// TC4: every practices finding carries a fingerprint, and two rules on ONE
// line get different ones. The line below is both a defer governed by a loop
// (PRAC-002) and a builtin panic in a library package (PRAC-005).
func TestFingerprints_PresentAndDistinctPerRuleOnOneLine(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/two.go", "package lib\n\nfunc G() {\n\tfor range 3 { defer panic(1) }\n}\n")
	res := audit(t, root, nil, scope.Full())

	defer2 := byRule(res.Findings, "lib/two.go", "PRAC-002")
	panic5 := byRule(res.Findings, "lib/two.go", "PRAC-005")
	if len(defer2) != 1 || len(panic5) != 1 {
		t.Fatalf("want one PRAC-002 and one PRAC-005 on lib/two.go, got %+v", res.Findings)
	}
	if defer2[0].Line != panic5[0].Line {
		t.Fatalf("precondition: both rules must fire on the same line, got %d and %d", defer2[0].Line, panic5[0].Line)
	}
	for _, f := range res.Findings {
		if f.Fingerprint == "" {
			t.Errorf("%s at %s:%d has no fingerprint: the baseline could never track it", f.ID, f.File, f.Line)
		}
	}
	if defer2[0].Fingerprint == panic5[0].Fingerprint {
		t.Errorf("two rules on one line share fingerprint %s: accepting one would silence the other", defer2[0].Fingerprint)
	}
	// The identity is R3's formula, the security sensor's: dimension/ID, file,
	// the finding's line text.
	want := findings.Fingerprint("practices/PRAC-005", "lib/two.go", "\tfor range 3 { defer panic(1) }")
	if panic5[0].Fingerprint != want {
		t.Errorf("PRAC-005 fingerprint = %s, want R3's identity %s", panic5[0].Fingerprint, want)
	}
}

// TC5 + TC17: with NO .codefit.yaml, the provider's default globs classify
// paths (**/*_test.go is test for Go): a panic in a test file of a library
// package is info, the same panic in a production file stays medium, and the
// result says the classification came from provider defaults.
func TestCriticality_NoConfigUsesProviderDefaults(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/lib.go", libPanic)
	writeFile(t, root, "lib/lib_test.go", libPanic)
	res := audit(t, root, nil, scope.Full())

	if res.Classification != practices.ClassifiedByProviderDefaults {
		t.Errorf("Classification = %q, want %q", res.Classification, practices.ClassifiedByProviderDefaults)
	}
	prod := byRule(res.Findings, "lib/lib.go", "PRAC-005")
	test := byRule(res.Findings, "lib/lib_test.go", "PRAC-005")
	if len(prod) != 1 || len(test) != 1 {
		t.Fatalf("want one PRAC-005 per file, got %+v", res.Findings)
	}
	if prod[0].Severity != findings.SeverityMedium {
		t.Errorf("production PRAC-005 = %s, want medium (natural severity)", prod[0].Severity)
	}
	if test[0].Severity != findings.SeverityInfo {
		t.Errorf("test-path PRAC-005 = %s, want info (RF-10 default, provider-default globs)", test[0].Severity)
	}
	if test[0].RequiresConsent || prod[0].RequiresConsent {
		t.Error("a practices finding never requires consent")
	}
}

// TC5: the classification is the config's globs, never the file name. A config
// that classifies lib/** as test re-weights a file whose name says nothing
// about tests; a config that names only production keeps a *_test.go file at
// its natural severity, because no rule consults the name.
func TestCriticality_ConfigGlobsWinAndNoRuleReadsTheFileName(t *testing.T) {
	t.Run("a test glob over a plain file name", func(t *testing.T) {
		root := t.TempDir()
		cfg := loadConfig(t, root, "version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    test: [\"lib/**\"]\n")
		writeFile(t, root, "lib/lib.go", libPanic)
		writeFile(t, root, "other/other.go", strings.Replace(libPanic, "package lib", "package other", 1))
		res := audit(t, root, cfg, scope.Full())
		if res.Classification != practices.ClassifiedByConfig {
			t.Errorf("Classification = %q, want %q", res.Classification, practices.ClassifiedByConfig)
		}
		if got := byRule(res.Findings, "lib/lib.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityInfo {
			t.Errorf("lib/lib.go is test by the config glob, want one PRAC-005 at info; got %+v", got)
		}
		if got := byRule(res.Findings, "other/other.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityMedium {
			t.Errorf("other/other.go matches no glob, want one PRAC-005 at medium; got %+v", got)
		}
	})
	t.Run("a config with production only keeps a _test.go file at its natural severity", func(t *testing.T) {
		root := t.TempDir()
		cfg := loadConfig(t, root, "version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    production: [\"**/*.go\"]\n")
		writeFile(t, root, "lib/lib_test.go", libPanic)
		res := audit(t, root, cfg, scope.Full())
		if got := byRule(res.Findings, "lib/lib_test.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityMedium {
			t.Errorf("the config classifies every .go file as production, want PRAC-005 at medium; got %+v", got)
		}
	})
	t.Run("an example glob forces info", func(t *testing.T) {
		root := t.TempDir()
		cfg := loadConfig(t, root, "version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    example: [\"examples/**\"]\n")
		writeFile(t, root, "examples/ex.go", strings.Replace(libPanic, "package lib", "package ex", 1))
		res := audit(t, root, cfg, scope.Full())
		if got := byRule(res.Findings, "examples/ex.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityInfo {
			t.Errorf("an example path forces info; got %+v", got)
		}
	})
	t.Run("a config without path_criticality falls back to provider defaults", func(t *testing.T) {
		root := t.TempDir()
		cfg := loadConfig(t, root, "version: \"1\"\nproject:\n  name: t\n  language: go\n")
		writeFile(t, root, "lib/lib_test.go", libPanic)
		res := audit(t, root, cfg, scope.Full())
		if res.Classification != practices.ClassifiedByProviderDefaults {
			t.Errorf("Classification = %q, want %q", res.Classification, practices.ClassifiedByProviderDefaults)
		}
		if got := byRule(res.Findings, "lib/lib_test.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityInfo {
			t.Errorf("want PRAC-005 at info under provider defaults; got %+v", got)
		}
	})
}

// TC18: sensors.security.test_severity belongs to the security sensor. Set to
// keep, it must not stop a practices finding on a test path from going to info.
func TestCriticality_SecurityTestSeverityDoesNotReachPractices(t *testing.T) {
	root := t.TempDir()
	cfg := loadConfig(t, root, "version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    test: [\"**/*_test.go\"]\n"+
		"sensors:\n  security:\n    test_severity: keep\n")
	if cfg.TestSeverityMode() != config.TestSeverityKeep {
		t.Fatalf("precondition: the security mode must be keep, got %q", cfg.TestSeverityMode())
	}
	writeFile(t, root, "lib/lib_test.go", libPanic)
	res := audit(t, root, cfg, scope.Full())
	if got := byRule(res.Findings, "lib/lib_test.go", "PRAC-005"); len(got) != 1 || got[0].Severity != findings.SeverityInfo {
		t.Errorf("security's keep mode reached practices: want PRAC-005 at info, got %+v", got)
	}
}

// TC19: one file that does not parse is recorded with its reason and line, and
// the run goes on: the other file's findings are still reported.
func TestParseFailure_IsRecordedNotFatal(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/good.go", libPanic)
	writeFile(t, root, "lib/bad.go", "package lib\n\nfunc broken( {\n")
	res := audit(t, root, nil, scope.Full())

	if got := byRule(res.Findings, "lib/good.go", "PRAC-005"); len(got) != 1 {
		t.Errorf("the parsable file's finding must still be reported; got %+v", res.Findings)
	}
	if len(res.ParseIncomplete) != 1 {
		t.Fatalf("want exactly one file listed as not parsed, got %+v", res.ParseIncomplete)
	}
	inc := res.ParseIncomplete[0]
	if inc.File != "lib/bad.go" || inc.Reason != practices.ReasonParseError || inc.Line != 3 {
		t.Errorf("listed %+v, want {lib/bad.go %s 3}", inc, practices.ReasonParseError)
	}
	if res.ParseStatusReported {
		t.Error("the Go provider reports no partial-read status, so parse_status_reported must stay false")
	}
	if res.Analysed != 1 {
		t.Errorf("Analysed = %d, want 1 (the rules ran on good.go only)", res.Analysed)
	}
	if !slices.Equal(res.AuditedFiles, []string{"lib/bad.go", "lib/good.go"}) {
		t.Errorf("AuditedFiles = %v: both files were opened", res.AuditedFiles)
	}
}

// TC19, second half: a project whose every file fails has nothing analysed —
// the caller turns that into measured: false.
func TestParseFailure_EveryFileFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.go", "package a\nfunc (\n")
	writeFile(t, root, "b.go", "not go at all\n")
	res := audit(t, root, nil, scope.Full())
	if res.Analysed != 0 || len(res.ParseIncomplete) != 2 || len(res.Findings) != 0 {
		t.Errorf("want 0 analysed, 2 listed, 0 findings; got analysed=%d listed=%+v findings=%d",
			res.Analysed, res.ParseIncomplete, len(res.Findings))
	}
}

// R7 point 7: testdata directories are skipped, at any depth, and counted.
// The provider's other files are counted as skipped for extension.
func TestWalk_SkipsTestdataAndCountsIt(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/lib.go", libPanic)
	writeFile(t, root, "testdata/top.go", libPanic)
	writeFile(t, root, "lib/testdata/nested/deep.go", libPanic)
	writeFile(t, root, "lib/testdata/fixture.json", "{}")
	writeFile(t, root, "README.md", "# x\n")
	writeFile(t, root, "vendor/v/v.go", libPanic)
	res := audit(t, root, nil, scope.Full())

	if res.SkippedTestdata != 2 {
		t.Errorf("SkippedTestdata = %d, want 2 (.go files under testdata/)", res.SkippedTestdata)
	}
	if res.AuditableTotal != 1 || !slices.Equal(res.AuditedFiles, []string{"lib/lib.go"}) {
		t.Errorf("want only lib/lib.go auditable and audited, got total=%d audited=%v", res.AuditableTotal, res.AuditedFiles)
	}
	for _, f := range res.Findings {
		if strings.Contains(f.File, "testdata") || strings.HasPrefix(f.File, "vendor/") {
			t.Errorf("a skipped file was audited: %s", f.File)
		}
	}
	// README.md is the one file outside a skipped directory whose extension the
	// Go provider does not declare (.codefit.yaml is absent here).
	if res.SkippedOtherExtension != 1 {
		t.Errorf("SkippedOtherExtension = %d, want 1 (README.md)", res.SkippedOtherExtension)
	}
}

// R7 point 7: a file carrying the generated-code header before its package
// clause is opened, recognised and not audited, and named. A header-like
// comment after the package clause, or one without "DO NOT EDIT.", is not the
// convention and the file is audited.
func TestWalk_SkipsGeneratedFilesAndNamesThem(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "gen/gen.go", "// Code generated by protoc-gen-go. DO NOT EDIT.\n\n"+libPanic)
	writeFile(t, root, "gen/late.go", "package lib\n\n// Code generated by x. DO NOT EDIT.\n\nfunc L() {\n\tpanic(1)\n}\n")
	writeFile(t, root, "gen/almost.go", "// Code generated by hand, edit freely.\n\n"+strings.Replace(libPanic, "func F", "func A", 1))
	res := audit(t, root, nil, scope.Full())

	if !slices.Equal(res.SkippedGenerated, []string{"gen/gen.go"}) {
		t.Errorf("SkippedGenerated = %v, want [gen/gen.go]", res.SkippedGenerated)
	}
	if got := byRule(res.Findings, "gen/gen.go", "PRAC-005"); len(got) != 0 {
		t.Errorf("a generated file was audited: %+v", got)
	}
	for _, f := range []string{"gen/late.go", "gen/almost.go"} {
		if got := byRule(res.Findings, f, "PRAC-005"); len(got) != 1 {
			t.Errorf("%s is not generated by the convention and must be audited; got %+v", f, got)
		}
	}
	if res.Analysed != 2 {
		t.Errorf("Analysed = %d, want 2", res.Analysed)
	}
	if res.AuditableTotal != 3 || len(res.AuditedFiles) != 3 {
		t.Errorf("a generated file is still opened and counted: total=%d audited=%v", res.AuditableTotal, res.AuditedFiles)
	}
}

// Layer 0: under a scope, only the named files are opened; the denominator
// still counts every auditable file.
func TestScope_NarrowsWhatIsOpenedNotTheDenominator(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/a.go", strings.Replace(libPanic, "package lib", "package a", 1))
	writeFile(t, root, "b/b.go", strings.Replace(libPanic, "package lib", "package b", 1))
	res := audit(t, root, nil, scope.Of([]string{"a/a.go"}))
	if res.AuditableTotal != 2 || !slices.Equal(res.AuditedFiles, []string{"a/a.go"}) {
		t.Errorf("want total 2, audited [a/a.go]; got %d %v", res.AuditableTotal, res.AuditedFiles)
	}
	for _, f := range res.Findings {
		if f.File != "a/a.go" {
			t.Errorf("an out-of-scope file was analysed: %s", f.File)
		}
	}
}

// The score is the dimension score over every finding, and Run returns the
// same SensorResult Audit carries.
func TestRun_ReturnsTheAuditSensorResult(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "lib/lib.go", libPanic)
	ctx := auditctx.AuditContext{ProjectRoot: root, Language: "go"}
	s := practices.New(golang.New())
	full, err := s.Audit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sensor != "practices" || res.Score != full.Score || len(res.Findings) != len(full.Findings) {
		t.Errorf("Run = %+v, Audit = %+v", res, full.SensorResult)
	}
	if res.Score != scoring.DimensionScore(res.Findings) {
		t.Errorf("Score = %d, want DimensionScore over every finding = %d", res.Score, scoring.DimensionScore(res.Findings))
	}
	if res.Score >= 100 {
		t.Errorf("a medium finding must lower the score, got %d", res.Score)
	}
}

// A root that does not exist is a run error, never an empty clean result.
func TestRun_MissingRootIsAnError(t *testing.T) {
	ctx := auditctx.AuditContext{ProjectRoot: filepath.Join(t.TempDir(), "absent"), Language: "go"}
	if _, err := practices.New(golang.New()).Audit(ctx); err == nil {
		t.Fatal("auditing a root that does not exist must fail, not answer clean")
	}
}

// ClassificationSource names the source without running the sensor, and agrees
// with what a run reports for the same config — the tool states it even when
// nothing runs (R7 point 4).
func TestClassificationSource_AgreesWithTheRun(t *testing.T) {
	cases := map[string]struct {
		yaml string
		want string
	}{
		"no config":                {"", practices.ClassifiedByProviderDefaults},
		"config without globs":     {"version: \"1\"\nproject:\n  name: t\n  language: go\n", practices.ClassifiedByProviderDefaults},
		"config with a test glob":  {"version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    test: [\"x/**\"]\n", practices.ClassifiedByConfig},
		"config with example only": {"version: \"1\"\nproject:\n  name: t\n  language: go\n  path_criticality:\n    example: [\"ex/**\"]\n", practices.ClassifiedByConfig},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "lib/lib.go", libPanic)
			var cfg *config.Config
			if c.yaml != "" {
				cfg = loadConfig(t, root, c.yaml)
			}
			if got := practices.ClassificationSource(cfg); got != c.want {
				t.Errorf("ClassificationSource = %q, want %q", got, c.want)
			}
			if res := audit(t, root, cfg, scope.Scope{}); res.Classification != c.want {
				t.Errorf("the run reported %q, want %q", res.Classification, c.want)
			}
		})
	}
}
