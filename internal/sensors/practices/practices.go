package practices

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/codefit-cli/codefit/internal/config"
	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/scoring"
	"github.com/codefit-cli/codefit/internal/core/sourcetext"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/sensors"
)

// The two sources that can classify a path (R2 point 1). The response states
// which one did.
const (
	// ClassifiedByConfig: .codefit.yaml sets project.path_criticality (any of
	// production, test or example), and its globs classify every path.
	ClassifiedByConfig = "config"
	// ClassifiedByProviderDefaults: there is no .codefit.yaml, or it sets no
	// path_criticality, so the provider's DefaultPathCriticality globs — the
	// ones `codefit init` writes — classify the paths.
	ClassifiedByProviderDefaults = "provider defaults"
)

// ReasonParseError is the reason a file is listed with when the provider could
// not analyse it because it does not parse. No practices rule ran on such a
// file: it has no findings, which is not evidence that it is clean.
const ReasonParseError = "parse_error"

// GeneratedFileDetector is implemented by a provider that can recognise its
// ecosystem's generated-code header (the Go provider: go/ast.IsGenerated). It
// is optional: a provider without it has no file skipped as generated.
type GeneratedFileDetector interface {
	IsGenerated(src providers.SourceFile) bool
}

// testdataDir is the directory name the Go tool ignores (`go help packages`);
// the practices walk skips it and counts its files (R7 point 7).
const testdataDir = "testdata"

// skipDirs are never walked, the same set the security sensor skips
// (internal/sensors/security). Their files are not counted anywhere.
var skipDirs = map[string]bool{
	".git": true, "vendor": true, "node_modules": true,
	"dist": true, "bin": true, ".codefit": true,
}

// Sensor runs the practices dimension against a project, driven by a language
// provider's AnalyzePractices.
type Sensor struct {
	provider providers.LanguageProvider
}

// New builds a practices sensor backed by a language provider.
func New(p providers.LanguageProvider) *Sensor {
	return &Sensor{provider: p}
}

func (*Sensor) Name() string                  { return "practices" }
func (*Sensor) Dimension() findings.Dimension { return findings.DimensionPractices }

// OwnedCategories is the one baseline category the practices sensor produces:
// its dimension string. Practices maps no surface. The disjointness lock
// (internal/mcp's TestOwnedCategories_NoOverlap) lists this sensor (R5).
func (*Sensor) OwnedCategories() []string {
	return []string{string(findings.DimensionPractices)}
}

// compile-time check that the practices sensor satisfies the Sensor contract.
var _ sensors.Sensor = (*Sensor)(nil)

// Result is the sensor's whole account of a run: the SensorResult every sensor
// returns, plus what a practices response must declare and SensorResult has no
// field for.
//
// In the embedded SensorResult, AuditedFiles are the in-scope files the walk
// OPENED: the ones the rules ran on, the ones that failed to parse, and the
// ones recognised as generated. ParseIncomplete lists the files that failed to
// parse (reason ReasonParseError); ParseStatusReported stays false, because a
// provider's AnalyzePractices reports an error, not whether a file it did parse
// was read whole.
type Result struct {
	findings.SensorResult
	// Analysed is how many opened files the rules actually ran on.
	Analysed int
	// SkippedTestdata counts the files with the provider's extensions under a
	// testdata directory, at any depth. They are not auditable and never opened.
	SkippedTestdata int
	// SkippedGenerated names, sorted, the in-scope files the provider
	// recognised as generated. They were opened, and no rule ran on them.
	SkippedGenerated []string
	// SkippedOtherExtension counts the files outside a skipped directory whose
	// extension the provider does not declare.
	SkippedOtherExtension int
	// Classification is ClassifiedByConfig or ClassifiedByProviderDefaults.
	Classification string
}

// Run executes the sensor and returns its SensorResult (the sensors.Sensor
// contract). Audit returns the same result with everything else it counted.
func (s *Sensor) Run(ctx auditctx.AuditContext) (findings.SensorResult, error) {
	res, err := s.Audit(ctx)
	return res.SensorResult, err
}

// Audit walks the project and runs the provider's practices rules over every
// in-scope file. Layer 0 (ctx.Scope) decides which files are OPENED; the walk
// still counts every auditable file, so a narrowed run can say "3 of 412".
//
// A file that cannot be read, or a walk error, fails the run: that is a tool
// error, never a result. A file that does not PARSE is recorded and the walk
// goes on (R7 point 6).
func (s *Sensor) Audit(ctx auditctx.AuditContext) (Result, error) {
	start := time.Now()
	exts := s.provider.FileExtensions()
	narrowed := ctx.Scope.Narrows()
	classifier, source := classifierFor(ctx.Config, s.provider)
	detector, canDetect := s.provider.(GeneratedFileDetector)

	res := Result{Classification: source}
	var all []findings.Finding
	walkErr := filepath.WalkDir(ctx.ProjectRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			if d.Name() == testdataDir && path != ctx.ProjectRoot {
				n, countErr := countWithExtensions(path, exts)
				if countErr != nil {
					return countErr
				}
				res.SkippedTestdata += n
				return filepath.SkipDir
			}
			return nil
		}
		if !slices.Contains(exts, filepath.Ext(path)) {
			res.SkippedOtherExtension++
			return nil
		}
		rel := relPath(ctx.ProjectRoot, path)
		res.AuditableTotal++
		if narrowed && !ctx.Scope.Includes(rel) {
			return nil // layer 0: out of scope, never opened
		}
		res.AuditedFiles = append(res.AuditedFiles, rel)

		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		// Bytes become text before the provider sees them, as in the security
		// sensor: a byte-order mark must not reach the parser.
		content, _ := sourcetext.Decode(raw)
		src := providers.SourceFile{Path: rel, Content: content}
		if canDetect && detector.IsGenerated(src) {
			res.SkippedGenerated = append(res.SkippedGenerated, rel)
			return nil
		}
		fileFindings, analyzeErr := s.provider.AnalyzePractices(src)
		if analyzeErr != nil {
			res.ParseIncomplete = append(res.ParseIncomplete, findings.IncompleteFile{
				File: rel, Reason: ReasonParseError, Line: errorLine(analyzeErr),
			})
			return nil
		}
		res.Analysed++
		stampFingerprints(rel, content, fileFindings)
		applyCriticality(classifier, rel, fileFindings)
		all = append(all, fileFindings...)
		return nil
	})
	if walkErr != nil {
		res.Sensor = s.Name()
		res.Error = walkErr.Error()
		return res, walkErr
	}
	sort.Strings(res.AuditedFiles)
	sort.Strings(res.SkippedGenerated)
	sort.Slice(res.ParseIncomplete, func(i, j int) bool { return res.ParseIncomplete[i].File < res.ParseIncomplete[j].File })

	res.Sensor = s.Name()
	res.Findings = all
	res.Score = scoring.DimensionScore(all)
	res.ParseStatusReported = false
	res.DurationMs = time.Since(start).Milliseconds()
	return res, nil
}

// countWithExtensions counts the files under dir whose extension is one of
// exts. Skipped directories inside it are not entered.
func countWithExtensions(dir string, exts []string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if slices.Contains(exts, filepath.Ext(path)) {
			n++
		}
		return nil
	})
	return n, err
}

func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	return filepath.ToSlash(rel)
}

// positionedError is what a provider's parse error may implement to say on
// which line the parse first failed (the Go provider's does). The sensor asks
// for the method, never for a parser's type, so it stays language-agnostic.
type positionedError interface{ ErrorLine() int }

// errorLine is the 1-based line of the provider's first parse error when the
// error carries one, 0 ("unknown") otherwise.
func errorLine(err error) int {
	var p positionedError
	if errors.As(err, &p) {
		return p.ErrorLine()
	}
	return 0
}

// ClassificationSource names the source that classifies paths for cfg (R2
// point 1) without running the sensor, so a caller can state it even when
// nothing runs: ClassifiedByConfig when cfg sets any path_criticality glob,
// ClassifiedByProviderDefaults otherwise (no config file included). It is the
// one decision classifierFor applies, so the two cannot disagree.
func ClassificationSource(cfg *config.Config) string {
	if cfg != nil {
		pc := cfg.Project.PathCriticality
		if len(pc.Production)+len(pc.Test)+len(pc.Example) > 0 {
			return ClassifiedByConfig
		}
	}
	return ClassifiedByProviderDefaults
}

// classifierFor returns the config whose globs classify paths, and which source
// they came from (R2 point 1). A config that sets any path_criticality glob wins
// whole; otherwise the provider's defaults apply, config file or not.
func classifierFor(cfg *config.Config, p providers.LanguageProvider) (*config.Config, string) {
	if ClassificationSource(cfg) == ClassifiedByConfig {
		return cfg, ClassifiedByConfig
	}
	return &config.Config{Project: config.Project{PathCriticality: p.DefaultPathCriticality()}}, ClassifiedByProviderDefaults
}

// applyCriticality forces a finding on a test or example path to info — the
// RF-10 default, applied without reading sensors.security.test_severity, which
// belongs to the security sensor (R2 point 2). No rule consults the path: the
// classifier does, on the way out. A practices finding never requires consent.
func applyCriticality(classifier *config.Config, rel string, fs []findings.Finding) {
	switch classifier.PathCriticalityFor(rel) {
	case config.CriticalityTest, config.CriticalityExample:
		for i := range fs {
			fs[i].Severity = findings.SeverityInfo
		}
	}
	for i := range fs {
		fs[i].RequiresConsent = false
	}
}

// stampFingerprints sets each finding's baseline identity with R3's formula —
// the security sensor's: the dimension and rule id, the file, and the text of
// the finding's line. Two rules on one line therefore never share an identity.
func stampFingerprints(rel string, content []byte, fs []findings.Finding) {
	for i := range fs {
		if fs[i].Fingerprint == "" {
			fs[i].Fingerprint = findings.Fingerprint(string(fs[i].Dimension)+"/"+fs[i].ID, rel, lineAt(content, fs[i].Line))
		}
	}
}

// lineAt returns the 1-based n-th line of content (empty when out of range).
func lineAt(content []byte, n int) string {
	if n <= 0 {
		return ""
	}
	lines := strings.Split(string(content), "\n")
	if n > len(lines) {
		return ""
	}
	return lines[n-1]
}
