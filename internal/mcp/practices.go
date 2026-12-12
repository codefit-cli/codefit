package mcp

import (
	"encoding/json"
	"fmt"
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
	Coverage PracticesCoverage `json:"coverage"`
	Budget   PracticesBudget   `json:"budget"`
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
// (R7 point 7).
type PracticesSkipped struct {
	Testdata               int      `json:"testdata"`
	Generated              int      `json:"generated"`
	GeneratedFiles         []string `json:"generated_files"`
	GeneratedFilesWithheld int      `json:"generated_files_withheld,omitempty"`
	OtherExtension         int      `json:"other_extension"`
	Note                   string   `json:"note"`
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
// (R8 point 1).
type PracticesBudget struct {
	Bytes    int    `json:"bytes"`
	Rendered int    `json:"rendered"`
	Withheld int    `json:"withheld"`
	Ordering string `json:"ordering"`
	Note     string `json:"note"`
}

// maxRenderedGeneratedFiles caps the generated-file list; the count stays
// complete.
const maxRenderedGeneratedFiles = 20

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
	entry, ok := registry.ByName(req.Language)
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
	base := CheckPracticesResponse{
		Language: lang,
		Findings: []PracticesFinding{},
		Coverage: practicesCoverageFor(lang, rules, practices.ClassificationSource(cfg), practicesExposed(entry, rules)),
	}

	if !practicesExposed(entry, rules) {
		return notMeasured(base, fmt.Sprintf("codefit has no practice rules for %s yet.", lang), budget), nil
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
	base.Skipped = skippedBlockFor(res)
	base.ParseStatusBlock = withOverriddenSettings(practicesParseStatus(res), lang)

	if note := notMeasuredReason(lang, res, block, provider.FileExtensions()); note != "" {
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
func notMeasuredReason(lang string, res practices.Result, block ScopeBlock, exts []string) string {
	extList := strings.Join(exts, ", ")
	switch {
	case res.AuditableTotal == 0:
		return fmt.Sprintf("There is no file with the %s provider's extensions (%s) under root (files under `testdata` "+
			"directories are not audited and are counted in `skipped`).", lang, extList)
	case block.Mode == ScopeModePartial && block.Audited == 0:
		return fmt.Sprintf("changed_files named none of the %d auditable %s file(s) under root; the paths it named are "+
			"listed in `scope.unmatched`.", res.AuditableTotal, extList)
	case res.Analysed > 0:
		return ""
	case len(res.SkippedGenerated) == 0:
		return "Every auditable file in scope failed to parse; each is listed in `parse_incomplete`."
	default:
		return fmt.Sprintf("No file in scope was analysed: %d carry the generated-code header and %d failed to parse "+
			"(named in `skipped.generated_files` and `parse_incomplete`).", len(res.SkippedGenerated), len(res.ParseIncomplete))
	}
}

// practicesCoverageFor builds the coverage block from the provider's declared
// practices RuleSet (R7 point 4) and the classification source.
func practicesCoverageFor(lang string, rs providers.RuleSet, source string, exposed bool) PracticesCoverage {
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
// sets. A file that did not parse adds practices' own caveat: no rule ran on
// it at all, where the shared sentence describes a file read in part.
func practicesScopeBlock(scp scope.Scope, res practices.Result) ScopeBlock {
	block := scopeBlockFor(scp, res.AuditedFiles, res.AuditableTotal)
	if block.Mode == ScopeModePartial {
		block.Note = fmt.Sprintf("Partial check: %d of %d auditable files were in scope. Findings, counts and score "+
			"describe only those files; the rest were not examined in this pass.", block.Audited, block.AuditableTotal)
		if len(block.Unmatched) > 0 {
			block.Note += fmt.Sprintf(" %d requested path(s) were never reached and are listed in `unmatched` (deleted, "+
				"not an auditable extension, or inside a skipped directory): they were NOT audited, which is not the "+
				"same as audited and clean.", len(block.Unmatched))
		}
	}
	block.ParseIncomplete = len(res.ParseIncomplete)
	if block.ParseIncomplete > 0 {
		if block.Note != "" {
			block.Note += " "
		}
		block.Note += fmt.Sprintf("%d audited file(s) did not parse and are listed in `parse_incomplete`: no practices "+
			"rule ran on them, so a missing finding there is not evidence of a clean file.", block.ParseIncomplete)
	}
	return block
}

// practicesParseStatus is the parse block of a practices run. The provider
// reports files it could not parse (reason `parse_error`, with the line of the
// first error), not files an error-recovering parser read only in part — so
// `parse_status_reported` stays false and the note says what the list means.
func practicesParseStatus(res practices.Result) ParseStatusBlock {
	listed := nonNilIncomplete(res.ParseIncomplete)
	block := ParseStatusBlock{ParseIncomplete: listed}
	switch {
	case len(listed) > 0:
		block.ParseStatusNote = fmt.Sprintf("%d file(s) did not parse and are listed in `parse_incomplete` with reason "+
			"`%s` and the line of the first error. No practices rule ran on them: they count as audited in `scope` but "+
			"contribute no finding and nothing to the score.", len(listed), practices.ReasonParseError)
	case res.Analysed == 0:
		block.ParseStatusNote = parseNoFileAnalysedNote
	default:
		block.ParseStatusNote = "No audited file failed to parse."
	}
	if len(listed) > 0 || res.Analysed > 0 {
		block.ParseStatusNote += " `parse_status_reported` is false because this tool records files the parser " +
			"rejected, not files an error-recovering parser read only in part; a file not listed parsed without an " +
			"error the provider reported."
	}
	return block
}

// skippedBlockFor counts what the walk did not audit.
func skippedBlockFor(res practices.Result) *PracticesSkipped {
	gen := nonNilStrings(slices.Clone(res.SkippedGenerated))
	withheld := 0
	if len(gen) > maxRenderedGeneratedFiles {
		withheld = len(gen) - maxRenderedGeneratedFiles
		gen = gen[:maxRenderedGeneratedFiles]
	}
	return &PracticesSkipped{
		Testdata:               res.SkippedTestdata,
		Generated:              len(res.SkippedGenerated),
		GeneratedFiles:         gen,
		GeneratedFilesWithheld: withheld,
		OtherExtension:         res.SkippedOtherExtension,
		Note: fmt.Sprintf("Files the language's own tooling does not build are not checked, and are counted here. "+
			"`testdata`: files with the provider's extensions under `testdata` directories, never opened and not in "+
			"`scope`. `generated`: in-scope files carrying the generated-code header, opened and counted as audited in "+
			"`scope`, but no practices rule ran on them; `generated_files` names the first %d (sorted) and "+
			"`generated_files_withheld` the rest. `other_extension`: files without the provider's extensions. "+
			"Directories named .git, vendor, node_modules, dist, bin and .codefit are not walked and not counted.",
			maxRenderedGeneratedFiles),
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
		b, err := json.Marshal(r)
		if err != nil {
			return r, budget + 1
		}
		return r, len(b)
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
