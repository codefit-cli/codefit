package mcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/codefit-cli/codefit/internal/config"
	"github.com/codefit-cli/codefit/internal/core/baseline"
	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/scope"
	"github.com/codefit-cli/codefit/internal/core/scoring"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/sensors/practices"
)

// CheckPracticesRequest is the input to codefit-check-practices: a project root,
// a language, and optionally the files to narrow the check to (layer 0, the
// same contract as codefit-scan-security's changed_files).
type CheckPracticesRequest struct {
	Root         string   `json:"root"`
	Language     string   `json:"language"`
	ChangedFiles []string `json:"changed_files,omitempty"`
}

// CheckPracticesResponse is the standalone practices answer (docs/specs/
// practices-dimension.md R7, R8 point 1). It is NOT endpoint-shaped (R4): a flat
// finding list, never binned onto a handler.
//
// Measured is false whenever the run audited nothing — no practice rules for the
// language, nothing auditable, the dimension switched off, or no file analysed —
// and Note then says which. A measured: false answer is never a clean result:
// Score and Counts are null, never 100 and zeros.
//
// Practices never blocks, so the response has no `blocked` field at all.
type CheckPracticesResponse struct {
	Language string             `json:"language"`
	Measured bool               `json:"measured"`
	Note     string             `json:"note,omitempty"`
	Findings []PracticesFinding `json:"findings"`
	// Score is the practices dimension score over EVERY finding of the run,
	// withheld ones included; null when not measured.
	Score *int `json:"score"`
	// Counts are complete over the run, whatever the budget withheld; null when
	// not measured.
	Counts *PracticesCounts `json:"counts"`
	// Baseline is how the findings stand against .codefit-baseline, which this
	// tool reads and never writes. Absent when not measured or unreadable.
	Baseline      *PracticesBaselineBlock `json:"baseline,omitempty"`
	BaselineError string                  `json:"baseline_error,omitempty"`
	// Scope is the walk's account of how much it looked at, on the same contract
	// as every scanning tool. Absent only when no walk ran (no rules for the
	// language, or the dimension switched off).
	Scope   *ScopeBlock       `json:"scope,omitempty"`
	Skipped *PracticesSkipped `json:"skipped,omitempty"`
	ParseStatusBlock
	// ParseIncompleteWithheld counts the files not parsed whole that the capped
	// `parse_incomplete` list does not name (R8 point 3); the parse note's count
	// is the full count.
	ParseIncompleteWithheld int               `json:"parse_incomplete_withheld,omitempty"`
	Coverage                PracticesCoverage `json:"coverage"`
	Budget                  PracticesBudget   `json:"budget"`
}

// PracticesFinding is a practices finding plus its standing in
// .codefit-baseline: "known" (its fingerprint is tracked there) or "new".
// Empty — and absent on the wire — when the baseline could not be read.
type PracticesFinding struct {
	findings.Finding
	Baseline string `json:"baseline,omitempty"`
}

// PracticesCounts are the run's complete counts: per declared rule (every rule
// named, zero included) and per severity (all five named).
type PracticesCounts struct {
	Total      int            `json:"total"`
	ByRule     map[string]int `json:"by_rule"`
	BySeverity map[string]int `json:"by_severity"`
}

// PracticesBaselineBlock counts the findings against .codefit-baseline.
type PracticesBaselineBlock struct {
	New      int    `json:"new"`
	Known    int    `json:"known"`
	Accepted int    `json:"accepted"`
	Note     string `json:"note"`
}

// PracticesSkipped counts what the walk did not audit, so no skip is silent
// (R7 points 7, 10 and 11). A kind the provider's walk policy does not declare
// is absent, never shown as zero: `testdata` is Go's, `declaration_files` and
// `build_directory` are TypeScript's. The lists are capped (R8 point 3); each
// count is complete.
type PracticesSkipped struct {
	Testdata               *int                     `json:"testdata,omitempty"`
	DeclarationFiles       *int                     `json:"declaration_files,omitempty"`
	BuildDirectory         *int                     `json:"build_directory,omitempty"`
	Generated              int                      `json:"generated"`
	GeneratedFiles         []string                 `json:"generated_files"`
	GeneratedFilesWithheld int                      `json:"generated_files_withheld,omitempty"`
	Oversize               []practices.OversizeFile `json:"oversize"`
	OversizeWithheld       int                      `json:"oversize_withheld,omitempty"`
	UnreadRelated          map[string]int           `json:"unread_related_extensions,omitempty"`
	OtherExtension         int                      `json:"other_extension"`
	Note                   string                   `json:"note"`
}

// PracticesCoverage is the provider's practices coverage, served on every
// response, measured or not (R7 point 4). It is built from
// Capability().Practices, never from a list kept here.
type PracticesCoverage struct {
	Rules                  []string            `json:"rules"`
	Excluded               []PracticesExcluded `json:"excluded"`
	Limits                 []PracticesLimit    `json:"limits"`
	PathClassification     string              `json:"path_classification"`
	PathClassificationNote string              `json:"path_classification_note"`
	Note                   string              `json:"note"`
}

// PracticesExcluded is a rule the provider permanently does not implement.
type PracticesExcluded struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// PracticesLimit is a shape a declared rule does not cover.
type PracticesLimit struct {
	ID    string `json:"id"`
	Limit string `json:"limit"`
}

// PracticesBudget declares the response's byte budget and what it withheld
// (R8 point 1). FixedPartOverBudget is true when everything but `findings`
// alone does not fit the budget (R8 point 3): then no finding is rendered and
// the note says both sizes.
type PracticesBudget struct {
	Bytes               int    `json:"bytes"`
	Rendered            int    `json:"rendered"`
	Withheld            int    `json:"withheld"`
	Ordering            string `json:"ordering"`
	FixedPartOverBudget bool   `json:"fixed_part_over_budget,omitempty"`
	Note                string `json:"note"`
}

// maxRenderedList caps every list of a practices response that grows with the
// project — `parse_incomplete`, `skipped.generated_files`, `skipped.oversize`
// and `scope.unmatched` — at the cap slice S3 chose for `generated_files`; the
// rest of each is counted in its `…_withheld` field (R8 point 3).
const maxRenderedList = 20

// practicesFixedPartCeiling is the most the fixed part of a practices response —
// everything but `findings` — may weigh for any language the tool runs, with
// every capped list at its cap (R8 point 3). It is at most half the response
// budget, so findings always have the other half. Measured with the code that
// introduced it (ADR 0105) by
// TestPracticesFixedPart_StaysUnderItsCeilingForEveryLanguage, which locks it:
// 15,772 bytes for Go and 18,445 bytes for TypeScript, with 25-deep lists of
// 57-byte paths. It is set at its maximum, half the budget: a fixed part that
// grows past it must be decided, not absorbed.
const practicesFixedPartCeiling = 20000

// practicesOrdering is the declared order findings are rendered in, and the
// order the budget cuts the tail of.
const practicesOrdering = "severity (critical, high, medium, low, info), then rule id, file, line"

// notCleanSuffix closes every measured: false note: the one reading an agent
// must never take from an answer that audited nothing.
const notCleanSuffix = " Nothing was audited by practices rules, so this is not a clean result."

// HandleCheckPractices runs the practices sensor for one language (codefit-
// check-practices) under the standalone response budget.
func HandleCheckPractices(req CheckPracticesRequest) (CheckPracticesResponse, error) {
	return handleCheckPracticesBudgeted(req, ResponseBudgetBytes)
}

// practicesLanguage resolves the request's language for codefit-check-practices.
// It is registry.ByName, the one table; it is a variable only so a test can put
// a synthetic entry in front of the table (export_test.go) — a language with no
// practice rules, or one whose checks drifted from its declaration — without
// ever adding a fake language to the real registry.
var practicesLanguage = registry.ByName

// checkSetMismatch compares the ids of the checks a provider will run with the
// ids it declares (R7 point 12). It returns "" when they are the same non-empty
// set, else the reason the run must not start.
func checkSetMismatch(lang string, provider providers.LanguageProvider, declared []string) string {
	lister, ok := provider.(providers.PracticeCheckLister)
	if !ok {
		return ""
	}
	running := slices.Sorted(slices.Values(lister.PracticeCheckIDs()))
	want := slices.Sorted(slices.Values(declared))
	switch {
	case len(running) == 0:
		return fmt.Sprintf("codefit internal: the %s provider declares the practices rules %v but its check table "+
			"holds none — no practices check would run, so no answer is given", lang, want)
	case !slices.Equal(running, want):
		return fmt.Sprintf("codefit internal: the %s provider's practices checks %v differ from the rules it "+
			"declares %v — an answer would misstate which rules ran, so none is given", lang, running, want)
	}
	return ""
}

// practicesExposed is THE decision whether a registry entry is run for
// practices: its own exposure flag, never SecurityScan (R7 point 1, TC13), and
// — defensively, the registry lock already forbids it — never for a provider
// that declares no practices rule, which would answer an empty clean result.
func practicesExposed(e registry.Entry, rs providers.RuleSet) bool {
	return e.Exposure.PracticesCheck && len(rs.Declared) > 0
}

// handleCheckPracticesBudgeted is HandleCheckPractices with the budget as a
// parameter, so a test can exercise the cut without a 40 KB fixture.
//
// Order: the language resolves first (an unregistered one is an error), then
// the config loads (a present but invalid .codefit.yaml is an error, as in every
// tool that reads it), and only then can the answer be measured: false.
func handleCheckPracticesBudgeted(req CheckPracticesRequest, budget int) (CheckPracticesResponse, error) {
	entry, ok := practicesLanguage(req.Language)
	if !ok {
		return CheckPracticesResponse{}, fmt.Errorf("unsupported language %q", req.Language)
	}
	cfg, err := config.LoadOptional(filepath.Join(req.Root, ".codefit.yaml"))
	if err != nil {
		return CheckPracticesResponse{}, fmt.Errorf("loading project config: %w", err)
	}
	provider := entry.New(nil)
	rules := provider.Capability().Practices
	lang := entry.Canonical
	policy := practices.PolicyOf(provider)
	base := CheckPracticesResponse{
		Language: lang,
		Findings: []PracticesFinding{},
		Coverage: practicesCoverageFor(lang, rules, policy, practices.ClassificationSource(cfg), practicesExposed(entry, rules)),
	}

	if !practicesExposed(entry, rules) {
		return notMeasured(base, fmt.Sprintf("codefit has no practice rules for %s yet.", lang), budget), nil
	}
	if reason := checkSetMismatch(lang, provider, rules.Declared); reason != "" {
		return CheckPracticesResponse{}, fmt.Errorf("%s", reason)
	}
	if cfg != nil && cfg.Sensors.Practices.Enabled != nil && !*cfg.Sensors.Practices.Enabled {
		return notMeasured(base, "The practices dimension is switched off by `sensors.practices.enabled: false` "+
			"in .codefit.yaml.", budget), nil
	}

	prev, loadErr := baseline.Load(filepath.Join(req.Root, baseline.Name))
	scp := scope.Of(req.ChangedFiles)
	ctx := auditctx.AuditContext{ProjectRoot: req.Root, Language: lang, Config: cfg, Scope: scp}
	res, err := practices.New(provider).Audit(ctx)
	if err != nil {
		return CheckPracticesResponse{}, fmt.Errorf("practices check: %w", err)
	}

	block := practicesScopeBlock(scp, res)
	if err := block.Validate(); err != nil {
		return CheckPracticesResponse{}, err
	}
	base.Scope = &block
	base.Skipped = skippedBlockFor(res, policy)
	base.ParseStatusBlock, base.ParseIncompleteWithheld = practicesParseStatus(res)
	base.ParseStatusBlock = withOverriddenSettings(base.ParseStatusBlock, lang)

	if note := notMeasuredReason(lang, res, block, provider.FileExtensions(), policy); note != "" {
		return notMeasured(base, note, budget), nil
	}

	all := sortPractices(res.Findings)
	marked, bblock, berr := markAgainstBaseline(all, prev, loadErr)
	score := scoring.DimensionScore(res.Findings)
	base.Measured = true
	base.Score = &score
	base.Counts = countsFor(all, rules.Declared)
	base.Baseline = bblock
	base.BaselineError = berr
	return fitPractices(base, marked, budget), nil
}

// notMeasured closes a run that audited nothing: the note with the not-clean
// suffix, no finding, null score and counts.
func notMeasured(base CheckPracticesResponse, note string, budget int) CheckPracticesResponse {
	base.Measured = false
	base.Note = note + notCleanSuffix
	base.Findings = []PracticesFinding{}
	base.Score = nil
	base.Counts = nil
	if base.Scope == nil {
		base.ParseStatusBlock = ParseStatusBlock{ParseIncomplete: []findings.IncompleteFile{}, ParseStatusNote: parseNoFileAnalysedNote}
	}
	base.Budget = PracticesBudget{Bytes: budget, Ordering: practicesOrdering,
		Note: "Nothing was measured, so there is nothing to withhold."}
	return base
}

// notMeasuredReason returns the note of the measured: false case the walk ran
// into, or "" when at least one file was analysed. The order matters: no
// auditable file at all is said before a scope that matched none of them.
//
// Every case reads res.Analysed, the one count only the branch that ran the
// checks increments (R7 point 3): a run that took up only files it could not
// analyse — generated, over the bound, failed to parse — is measured: false.
// The texts that describe a language's skips are its provider's (R7 point 7).
func notMeasuredReason(lang string, res practices.Result, block ScopeBlock, exts []string, policy providers.PracticesWalkPolicy) string {
	extList := strings.Join(exts, ", ")
	switch {
	case res.AuditableTotal == 0:
		hint := ""
		if policy.NoFileHint != "" {
			hint = " " + policy.NoFileHint
		}
		note := fmt.Sprintf("There is no file with the %s provider's extensions (%s) under root%s.", lang, extList, hint)
		if counts := policySkipCounts(res); counts != "" {
			note += " Not audited, and counted in `skipped`: " + counts + "."
		}
		return note
	case block.Mode == ScopeModePartial && block.Audited == 0:
		return fmt.Sprintf("changed_files named none of the %d auditable %s file(s) under root; the paths it named are "+
			"listed in `scope.unmatched`.", res.AuditableTotal, extList)
	case res.Analysed > 0:
		return ""
	case len(res.SkippedGenerated) == 0 && len(res.Oversize) == 0:
		return "Every auditable file in scope failed to parse; each is listed in `parse_incomplete`."
	default:
		generated := policy.GeneratedDescription
		if generated == "" {
			generated = "were recognised as generated"
		}
		note := fmt.Sprintf("No file in scope was analysed: %d %s and %d failed to parse", len(res.SkippedGenerated),
			generated, len(res.ParseIncomplete))
		if len(res.Oversize) == 0 {
			return note + " (named in `skipped.generated_files` and `parse_incomplete`)."
		}
		return note + fmt.Sprintf(", and %d are over the %d-byte per-file bound (named in `skipped.generated_files`, "+
			"`parse_incomplete` and `skipped.oversize`).", len(res.Oversize), practices.MaxFileBytes)
	}
}

// policySkipCounts lists the non-zero counts of what the walk skipped by name
// and never opened, in the response's words, or "" when there is none.
func policySkipCounts(res practices.Result) string {
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(res.SkippedTestdata, "under a `testdata` directory")
	add(res.SkippedDeclaration, "declaration file(s)")
	add(res.SkippedBuildDirectory, "under a build directory")
	related := 0
	for _, n := range res.UnreadRelated {
		related += n
	}
	if related > 0 {
		var per []string
		for _, ext := range slices.Sorted(maps.Keys(res.UnreadRelated)) {
			if n := res.UnreadRelated[ext]; n > 0 {
				per = append(per, fmt.Sprintf("%s %d", ext, n))
			}
		}
		parts = append(parts, fmt.Sprintf("%d with a related extension the provider does not read (%s)", related, strings.Join(per, ", ")))
	}
	return strings.Join(parts, ", ")
}

// practicesCoverageFor builds the coverage block from the provider's declared
// practices RuleSet (R7 point 4) and the classification source.
func practicesCoverageFor(lang string, rs providers.RuleSet, policy providers.PracticesWalkPolicy, source string, exposed bool) PracticesCoverage {
	c := PracticesCoverage{
		Rules:              nonNilStrings(slices.Clone(rs.Declared)),
		Excluded:           []PracticesExcluded{},
		Limits:             []PracticesLimit{},
		PathClassification: source,
	}
	for _, ex := range rs.Excluded {
		c.Excluded = append(c.Excluded, PracticesExcluded{ID: ex.ID, Reason: ex.Reason})
	}
	for _, l := range rs.Limits {
		c.Limits = append(c.Limits, PracticesLimit{ID: l.ID, Limit: l.Limit})
	}
	if source == practices.ClassifiedByConfig {
		c.PathClassificationNote = "Test and example paths are classified by `project.path_criticality` in .codefit.yaml " +
			"(its globs win whole): a finding on a test or example path is reported at info."
	} else {
		c.PathClassificationNote = fmt.Sprintf("No `project.path_criticality` is set, so test and example paths are "+
			"classified by the %s provider's default globs (the ones `codefit init` writes): a finding on a test or "+
			"example path is reported at info.", lang)
		if policy.DefaultTestPathsLimit != "" {
			c.PathClassificationNote += " Declared limit: " + policy.DefaultTestPathsLimit
		}
	}
	c.PathClassificationNote += " `sensors.security.test_severity` belongs to the security sensor and does not apply here."
	if exposed {
		c.Note = fmt.Sprintf("`rules` are the practices rules this tool runs for %s; `excluded` are rules codefit will "+
			"never run, with the reason; `limits` are shapes a listed rule does not cover. codefit-scan-all does NOT run "+
			"practices rules yet: its score and by_dimension.practices do not include them. Practices findings are "+
			"deterministic, need no consent and never block.", lang)
	} else {
		c.Note = fmt.Sprintf("codefit has no practice rules for %s yet, so this tool runs none for it. codefit-scan-all "+
			"does NOT run practices rules for any language yet.", lang)
	}
	return c
}

// practicesScopeBlock is the scope block of a practices walk. The partial note
// is practices' own: the shared one speaks of `blocked`, which practices never
// sets. `unmatched` is capped (R8 point 3) and the rest counted in
// `unmatched_withheld`. A file not parsed whole adds practices' own caveat,
// which depends on what the provider reports: a file an error-recovering parser
// read only in part keeps its findings (ADR 0090's sentence, without `blocked`
// or surface); a file a provider rejected had no rule run on it at all.
func practicesScopeBlock(scp scope.Scope, res practices.Result) ScopeBlock {
	block := scopeBlockFor(scp, res.AuditedFiles, res.AuditableTotal)
	if block.Mode == ScopeModePartial {
		unmatched := len(block.Unmatched)
		if unmatched > maxRenderedList {
			block.UnmatchedWithheld = unmatched - maxRenderedList
			block.Unmatched = block.Unmatched[:maxRenderedList]
		}
		block.Note = fmt.Sprintf("Partial check: %d of %d auditable files were in scope. Findings, counts and score "+
			"describe only those files; the rest were not examined in this pass.", block.Audited, block.AuditableTotal)
		if unmatched > 0 {
			block.Note += fmt.Sprintf(" %d requested path(s) were never reached and are listed in `unmatched` (deleted, "+
				"not an auditable extension, or inside a skipped directory): they were NOT audited, which is not the "+
				"same as audited and clean.", unmatched)
			if block.UnmatchedWithheld > 0 {
				block.Note += fmt.Sprintf(" `unmatched` names the first %d (sorted); `unmatched_withheld` counts the "+
					"other %d.", maxRenderedList, block.UnmatchedWithheld)
			}
		}
	}
	block.ParseIncomplete = len(res.ParseIncomplete)
	if block.ParseIncomplete > 0 {
		if block.Note != "" {
			block.Note += " "
		}
		if res.ParseStatusReported {
			block.Note += fmt.Sprintf("%d audited file(s) were not parsed whole and are listed in `parse_incomplete`: "+
				"each still counts as analysed and in the score, but its findings cover only what the parser read — "+
				"from the listed line on, a missing finding is not evidence of a clean file.", block.ParseIncomplete)
		} else {
			block.Note += fmt.Sprintf("%d audited file(s) did not parse and are listed in `parse_incomplete`: no practices "+
				"rule ran on them, so a missing finding there is not evidence of a clean file.", block.ParseIncomplete)
		}
	}
	return block
}

// practicesParseStatus is the parse block of a practices run, with
// `parse_incomplete` capped (R8 point 3) and the number it does not name.
//
// A provider that reports a parse status per file (an error-recovering parser,
// TypeScript) gets ADR 0090's account: `parse_status_reported` true once a file
// was analysed, each listed file read only in part with the parser's reason.
// One that does not (Go) reports files it could not parse (reason `parse_error`,
// with the line of the first error), not files read in part — so
// `parse_status_reported` stays false and the note says what the list means.
func practicesParseStatus(res practices.Result) (ParseStatusBlock, int) {
	total := len(res.ParseIncomplete)
	listed := nonNilIncomplete(res.ParseIncomplete)
	withheld := 0
	if total > maxRenderedList {
		withheld = total - maxRenderedList
		listed = slices.Clone(listed[:maxRenderedList])
	}
	cap := ""
	if withheld > 0 {
		cap = fmt.Sprintf(" `parse_incomplete` names the first %d (sorted); `parse_incomplete_withheld` counts the "+
			"other %d.", maxRenderedList, withheld)
	}
	block := ParseStatusBlock{ParseIncomplete: listed}
	if res.ParseStatusReported {
		block.ParseStatusReported = true
		if total > 0 {
			block.ParseStatusNote = fmt.Sprintf("%d analysed file(s) were not parsed whole and are listed in "+
				"`parse_incomplete` with the reason and the first affected line. Each still counts as analysed and in "+
				"the score; its findings cover only what the parser read. %s", total, parseReasonsLegend)
			if total == res.Analysed {
				block.ParseStatusNote += " No file in scope was read whole."
			}
			block.ParseStatusNote += cap
		}
		return block, withheld
	}
	switch {
	case total > 0:
		block.ParseStatusNote = fmt.Sprintf("%d file(s) did not parse and are listed in `parse_incomplete` with reason "+
			"`%s` and the line of the first error. No practices rule ran on them: they count as audited in `scope` but "+
			"contribute no finding and nothing to the score.", total, practices.ReasonParseError) + cap
	case res.Analysed == 0:
		block.ParseStatusNote = parseNoFileAnalysedNote
	default:
		block.ParseStatusNote = "No audited file failed to parse."
	}
	if total > 0 || res.Analysed > 0 {
		block.ParseStatusNote += " `parse_status_reported` is false because this tool records files the parser " +
			"rejected, not files an error-recovering parser read only in part; a file not listed parsed without an " +
			"error the provider reported."
	}
	return block, withheld
}

// skippedBlockFor counts what the walk did not audit. The language's own
// sentences come from its walk policy; the rest is the sensor's, for every
// language.
func skippedBlockFor(res practices.Result, policy providers.PracticesWalkPolicy) *PracticesSkipped {
	gen := nonNilStrings(slices.Clone(res.SkippedGenerated))
	genWithheld := 0
	if len(gen) > maxRenderedList {
		genWithheld = len(gen) - maxRenderedList
		gen = gen[:maxRenderedList]
	}
	oversize := slices.Clone(res.Oversize)
	if oversize == nil {
		oversize = []practices.OversizeFile{}
	}
	overWithheld := 0
	if len(oversize) > maxRenderedList {
		overWithheld = len(oversize) - maxRenderedList
		oversize = oversize[:maxRenderedList]
	}
	declared := func(kinds []string, n int) *int {
		if len(kinds) == 0 {
			return nil
		}
		return &n
	}
	note := policy.SkippedNote
	if note != "" {
		note += " "
	}
	note += fmt.Sprintf("`generated_files` names the first %d (sorted) and `generated_files_withheld` the rest. "+
		"`oversize`: in-scope files over the %d-byte per-file bound, counted as audited in `scope` but never analysed "+
		"(no practices rule ran on them), each with its size; the first %d (sorted) are named and `oversize_withheld` "+
		"counts the rest. `other_extension`: files without the provider's extensions", maxRenderedList,
		practices.MaxFileBytes, maxRenderedList)
	if len(policy.RelatedExtensions) > 0 {
		note += " and not in `unread_related_extensions`"
	}
	note += ". Directories named .git, vendor, node_modules, dist, bin and .codefit are not walked and not counted."
	return &PracticesSkipped{
		Testdata:               declared(policy.TestdataDirs, res.SkippedTestdata),
		DeclarationFiles:       declared(policy.DeclarationSuffixes, res.SkippedDeclaration),
		BuildDirectory:         declared(policy.BuildDirs, res.SkippedBuildDirectory),
		Generated:              len(res.SkippedGenerated),
		GeneratedFiles:         gen,
		GeneratedFilesWithheld: genWithheld,
		Oversize:               oversize,
		OversizeWithheld:       overWithheld,
		UnreadRelated:          res.UnreadRelated,
		OtherExtension:         res.SkippedOtherExtension,
		Note:                   note,
	}
}

// severityOrder ranks severities for the declared rendering order.
var severityOrder = map[findings.Severity]int{
	findings.SeverityCritical: 0,
	findings.SeverityHigh:     1,
	findings.SeverityMedium:   2,
	findings.SeverityLow:      3,
	findings.SeverityInfo:     4,
}

// sortPractices returns the findings in the declared order (practicesOrdering).
func sortPractices(fs []findings.Finding) []findings.Finding {
	out := slices.Clone(fs)
	slices.SortStableFunc(out, func(a, b findings.Finding) int {
		if d := severityOrder[a.Severity] - severityOrder[b.Severity]; d != 0 {
			return d
		}
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return out
}

// markAgainstBaseline marks each finding known or new against the baseline,
// read only (R7 point 5). An unreadable baseline marks nothing and is declared.
// No acceptance applies: baseline.MarkAccepted covers security findings only.
func markAgainstBaseline(fs []findings.Finding, prev *baseline.Baseline, loadErr error) ([]PracticesFinding, *PracticesBaselineBlock, string) {
	out := make([]PracticesFinding, len(fs))
	if loadErr != nil {
		for i, f := range fs {
			out[i] = PracticesFinding{Finding: f}
		}
		return out, nil, fmt.Sprintf(".codefit-baseline exists but could not be read (%v): no finding is marked known or "+
			"new. The check itself ran and its findings are complete.", loadErr)
	}
	tracked := make(map[string]bool, len(prev.Items))
	for _, it := range prev.Items {
		tracked[it.FP] = true
	}
	block := &PracticesBaselineBlock{Note: "Findings are marked against .codefit-baseline, which this tool reads and " +
		"never writes: `known` means the finding's fingerprint is tracked there, `new` that it is not. `accepted` is " +
		"always 0: codefit's acceptance rule applies to security findings only, so a practices item acknowledged in " +
		"the baseline is still reported and still counts in the score. No codefit tool records practices items in " +
		"the baseline yet (codefit-scan-all does not run practices), so a finding reads `known` only when an item " +
		"with its fingerprint was written there otherwise."}
	for i, f := range fs {
		state := "new"
		if f.Fingerprint != "" && tracked[f.Fingerprint] {
			state = "known"
			block.Known++
		} else {
			block.New++
		}
		out[i] = PracticesFinding{Finding: f, Baseline: state}
	}
	return out, block, ""
}

// countsFor counts every finding per rule (every declared rule named) and per
// severity (all five named).
func countsFor(fs []findings.Finding, declared []string) *PracticesCounts {
	c := &PracticesCounts{Total: len(fs), ByRule: map[string]int{}, BySeverity: map[string]int{}}
	for _, id := range declared {
		c.ByRule[id] = 0
	}
	for sev := range severityOrder {
		c.BySeverity[string(sev)] = 0
	}
	for _, f := range fs {
		c.ByRule[f.ID]++
		c.BySeverity[string(f.Severity)]++
	}
	return c
}

// fitPractices renders the longest prefix of the ordered findings whose whole
// response fits the byte budget (R8 point 1). Counts and score were computed
// over every finding before this, so the cut never changes them.
//
// When the fixed part alone — everything but `findings` — does not fit, no
// finding is rendered and the response says so with both sizes (R8 point 3). It
// is then over its budget by the fixed part's excess, and is not cut further:
// cutting the coverage block would hide what was not checked.
func fitPractices(base CheckPracticesResponse, all []PracticesFinding, budget int) CheckPracticesResponse {
	render := func(k int) (CheckPracticesResponse, int) {
		r := base
		r.Findings = all[:k]
		r.Budget = PracticesBudget{Bytes: budget, Rendered: k, Withheld: len(all) - k, Ordering: practicesOrdering}
		if k == len(all) {
			r.Budget.Note = fmt.Sprintf("Every finding fit the %d-byte response budget: nothing was withheld.", budget)
		} else {
			r.Budget.Note = fmt.Sprintf("%d of %d findings did not fit the %d-byte response budget and are withheld: "+
				"`findings` is the first %d in `ordering`. `counts` and `score` cover every finding, withheld ones "+
				"included. To see the rest, narrow the request with `changed_files`.", len(all)-k, len(all), budget, k)
		}
		return r, marshaledSize(r, budget)
	}
	if r, n := render(0); n > budget {
		return fixedPartOverBudget(r, budget)
	}
	if r, n := render(len(all)); n <= budget {
		return r
	}
	lo, hi := 0, len(all) // invariant: the answer is in [lo, hi); hi does not fit
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if _, n := render(mid); n <= budget {
			lo = mid
		} else {
			hi = mid
		}
	}
	r, _ := render(lo)
	return r
}

// fixedPartOverBudget is the answer whose fixed part alone is over the budget:
// no finding rendered, the flag set, and a note that names the response's own
// size and the budget. The size is measured with the note in place (the note's
// digits are part of it), repeated until it is stable.
func fixedPartOverBudget(r CheckPracticesResponse, budget int) CheckPracticesResponse {
	r.Findings = r.Findings[:0]
	r.Budget.Rendered = 0
	r.Budget.FixedPartOverBudget = true
	size := marshaledSize(r, budget)
	for range 4 {
		r.Budget.Note = fmt.Sprintf("The fixed part of this response (everything but `findings`: scope, skipped, the "+
			"parse block, coverage, counts, score, baseline and budget) is %d bytes, over the %d-byte budget; no "+
			"finding is rendered (%d withheld). `counts` and `score` cover every finding. This response is over its "+
			"budget by that excess and is not cut further, because cutting `coverage` would hide what was not "+
			"checked. Narrow the request with `changed_files`.", size, budget, r.Budget.Withheld)
		next := marshaledSize(r, budget)
		if next == size {
			break
		}
		size = next
	}
	return r
}

// marshaledSize is the serialized size of r, or more than budget when it
// cannot be serialized (so an unserializable answer never reads as fitting).
func marshaledSize(r CheckPracticesResponse, budget int) int {
	b, err := json.Marshal(r)
	if err != nil {
		return budget + 1
	}
	return len(b)
}
