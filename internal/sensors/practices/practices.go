package practices

import (
	"errors"
	"fmt"
	"io"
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

// MaxFileBytes is the per-file bound (R7 point 11): the practices walk does not
// analyse a file larger than 1 MiB. Such a file is counted as auditable and
// audited in `scope`, listed in Result.Oversize with its size, and never
// analysed — so never counted as clean. The bound is the sensor's, for every
// language. Its size is read before the file is (os.Stat), and the read itself
// is bounded too, so a file that grows in between is not loaded whole either.
const MaxFileBytes = 1 << 20

// OversizeFile is an in-scope file over MaxFileBytes: its path and byte size.
type OversizeFile struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
}

// PolicyOf returns the practices walk policy p declares, or the zero policy —
// no kind skipped beyond the shared never-walked directories — when p declares
// none (R7 point 7).
func PolicyOf(p providers.LanguageProvider) providers.PracticesWalkPolicy {
	if wp, ok := p.(providers.PracticesWalkPolicyProvider); ok {
		return wp.PracticesWalkPolicy()
	}
	return providers.PracticesWalkPolicy{}
}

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
// took up: the ones the rules ran on, the ones that failed to parse, the ones
// recognised as generated and the ones over the per-file bound.
//
// ParseIncomplete depends on the provider. One that implements
// providers.PracticesFileAnalyzer (an error-recovering parser: TypeScript)
// reports a parse status per file: a file read only in part keeps its findings,
// counts as analysed and is listed with the parser's reason and line, and
// ParseStatusReported is true once a file was analysed. One that does not (Go)
// reports a parse failure as an error from AnalyzePractices: the file is listed
// with ReasonParseError, no rule ran on it, and ParseStatusReported stays false.
type Result struct {
	findings.SensorResult
	// Analysed is how many files the rules actually ran on. It is incremented
	// in ONE place, after the provider's checks ran over the file's tree; the
	// measured decision reads it (R7 point 3, TC32).
	Analysed int
	// SkippedTestdata counts the files with the provider's extensions under a
	// directory the policy names in TestdataDirs, at any depth. They are not
	// auditable and never opened.
	SkippedTestdata int
	// SkippedBuildDirectory counts the files with the provider's extensions
	// under a directory the policy names in BuildDirs. Never opened.
	SkippedBuildDirectory int
	// SkippedDeclaration counts the files whose name ends in one of the
	// policy's DeclarationSuffixes. Never opened.
	SkippedDeclaration int
	// SkippedGenerated names, sorted, the in-scope files the provider
	// recognised as generated. They were opened, and no rule ran on them.
	SkippedGenerated []string
	// Oversize lists, sorted by path, the in-scope files over MaxFileBytes.
	Oversize []OversizeFile
	// UnreadRelated counts, per extension, the files with one of the policy's
	// RelatedExtensions — nil when the policy declares none.
	UnreadRelated map[string]int
	// SkippedOtherExtension counts the files outside a skipped directory whose
	// extension is neither the provider's nor a related one.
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
	statusAnalyzer, reportsStatus := s.provider.(providers.PracticesFileAnalyzer)
	policy := PolicyOf(s.provider)

	res := Result{Classification: source}
	if len(policy.RelatedExtensions) > 0 {
		res.UnreadRelated = make(map[string]int, len(policy.RelatedExtensions))
	}
	// dirCounter names the counter a directory the policy skips adds to, or nil.
	dirCounter := func(name string) *int {
		switch {
		case slices.Contains(policy.TestdataDirs, name):
			return &res.SkippedTestdata
		case slices.Contains(policy.BuildDirs, name):
			return &res.SkippedBuildDirectory
		}
		return nil
	}
	allReported := true
	var all []findings.Finding
	walkErr := filepath.WalkDir(ctx.ProjectRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			if path == ctx.ProjectRoot {
				return nil
			}
			if counter := dirCounter(d.Name()); counter != nil {
				n, countErr := countWithExtensions(path, exts)
				if countErr != nil {
					return countErr
				}
				*counter += n
				return filepath.SkipDir
			}
			return nil
		}
		if hasAnySuffix(d.Name(), policy.DeclarationSuffixes) {
			res.SkippedDeclaration++
			return nil
		}
		if ext := filepath.Ext(path); !slices.Contains(exts, ext) {
			if slices.Contains(policy.RelatedExtensions, ext) {
				res.UnreadRelated[ext]++
			} else {
				res.SkippedOtherExtension++
			}
			return nil
		}
		rel := relPath(ctx.ProjectRoot, path)
		res.AuditableTotal++
		if narrowed && !ctx.Scope.Includes(rel) {
			return nil // layer 0: out of scope, never opened
		}
		res.AuditedFiles = append(res.AuditedFiles, rel)

		raw, size, readErr := readBounded(path)
		if readErr != nil {
			return readErr
		}
		if raw == nil {
			res.Oversize = append(res.Oversize, OversizeFile{File: rel, Bytes: size})
			return nil
		}
		// Bytes become text before the provider sees them, as in the security
		// sensor: a byte-order mark must not reach the parser.
		content, _ := sourcetext.Decode(raw)
		src := providers.SourceFile{Path: rel, Content: content}
		if canDetect && detector.IsGenerated(src) {
			res.SkippedGenerated = append(res.SkippedGenerated, rel)
			return nil
		}
		var fileFindings []findings.Finding
		if reportsStatus {
			an, analyzeErr := statusAnalyzer.AnalyzePracticesFile(src)
			if analyzeErr != nil {
				// The parser recovers from errors and reports damage through the
				// status, so an error means the checks could not run at all: a
				// tool error, never a file "that failed to parse" (R7 point 6).
				return fmt.Errorf("analysing %s for practices: %w", rel, analyzeErr)
			}
			fileFindings = an.Findings
			if !an.Parse.Reported {
				allReported = false
			} else if !an.Parse.Complete {
				res.ParseIncomplete = append(res.ParseIncomplete, findings.IncompleteFile{
					File: rel, Reason: an.Parse.Reason, Line: an.Parse.Line,
				})
			}
		} else {
			var analyzeErr error
			fileFindings, analyzeErr = s.provider.AnalyzePractices(src)
			if analyzeErr != nil {
				res.ParseIncomplete = append(res.ParseIncomplete, findings.IncompleteFile{
					File: rel, Reason: ReasonParseError, Line: errorLine(analyzeErr),
				})
				return nil
			}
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
	sort.Slice(res.Oversize, func(i, j int) bool { return res.Oversize[i].File < res.Oversize[j].File })

	res.Sensor = s.Name()
	res.Findings = all
	res.Score = scoring.DimensionScore(all)
	// ADR 0090's definition: reported only when the provider reports a status
	// for every analysed file AND at least one file was analysed.
	res.ParseStatusReported = reportsStatus && allReported && res.Analysed > 0
	res.DurationMs = time.Since(start).Milliseconds()
	return res, nil
}

// readBounded reads the file at path unless it is over MaxFileBytes. It returns
// nil content and the size for a file over the bound: the size from os.Stat when
// that already exceeds it (the file is never opened), else from a read capped
// at one byte past the bound, so a file that grew after the Stat — or one whose
// Stat size says nothing, such as a device reached through a symlink — is never
// loaded whole.
func readBounded(path string) (content []byte, size int64, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if info.Size() > MaxFileBytes {
		return nil, info.Size(), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	raw, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > MaxFileBytes {
		return nil, max(info.Size(), int64(len(raw))), nil
	}
	if raw == nil {
		raw = []byte{}
	}
	return raw, int64(len(raw)), nil
}

// hasAnySuffix reports whether name ends in one of suffixes.
func hasAnySuffix(name string, suffixes []string) bool {
	for _, s := range suffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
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
// The file is split into lines once, not once per finding: a split per finding
// costs findings × file size, about 10 s on a dense 1 MiB TypeScript file.
func stampFingerprints(rel string, content []byte, fs []findings.Finding) {
	var lines []string
	for i := range fs {
		if fs[i].Fingerprint == "" {
			if lines == nil {
				lines = strings.Split(string(content), "\n")
			}
			fs[i].Fingerprint = findings.Fingerprint(string(fs[i].Dimension)+"/"+fs[i].ID, rel, lineAt(lines, fs[i].Line))
		}
	}
}

// lineAt returns the 1-based n-th of lines (empty when out of range).
func lineAt(lines []string, n int) string {
	if n <= 0 || n > len(lines) {
		return ""
	}
	return lines[n-1]
}
