package mcp

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/codefit-cli/codefit/internal/config"
	"github.com/codefit-cli/codefit/internal/core/baseline"
	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/coverage"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/scope"
	"github.com/codefit-cli/codefit/internal/core/scoring"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/sensors/security"
)

// ScanRequest is the input to codefit-scan-security: a project root, a language,
// and optionally the files to narrow the audit to.
type ScanRequest struct {
	Root     string `json:"root"`
	Language string `json:"language"`
	// ChangedFiles narrows the audit to these project-relative paths (layer 0 of
	// the filtering pyramid). codefit does not ask git which files changed — it
	// has no power over the user's git, and the calling agent already knows what
	// it touched. Absent or empty means a FULL audit, never "audit nothing", and
	// a narrowed run declares itself in the response's scope block.
	ChangedFiles []string `json:"changed_files,omitempty"`
}

// ScanResponse is the deterministic + surface result over the project (the §11
// contract): flat findings and surface, the dimension score, and whether the
// project is blocked (a critical security finding no valid acceptance in
// .codefit-baseline covers — ADR 0100).
// Scope declares how much of the project this result describes. It is ALWAYS
// present, so `blocked: false` is never read as a wider claim than it is.
type ScanResponse struct {
	Findings []findings.Finding     `json:"findings"`
	Surface  []findings.SurfaceItem `json:"surface"`
	Score    int                    `json:"score"`
	Blocked  bool                   `json:"blocked"`
	// Accepted names the security findings an acceptance in .codefit-baseline
	// covers, which therefore neither block nor lower `score` (ADR 0100). Absent
	// when none is accepted.
	Accepted *AcceptedBlock `json:"accepted,omitempty"`
	// BaselineError is present only when .codefit-baseline exists and could not
	// be read: no acceptance was applied (fail closed, ADR 0100 rule 7). A
	// missing file is not an error and leaves it absent.
	BaselineError string     `json:"baseline_error,omitempty"`
	Scope         ScopeBlock `json:"scope"`
	// SurfaceCoverage declares which of surface.ProviderCategories this
	// language's provider mapped and which it did not (R2,
	// docs/specs/declared-partial-language-exposure.md): a project whose
	// provider maps a narrow slice of the vocabulary (Go today: authz only)
	// must never report surface_items with no statement that the rest was
	// never searched for. ALWAYS present — HandleScanSecurity errors before
	// reaching this point when no provider resolves, so a returned response
	// always has one.
	SurfaceCoverage surface.CoverageStatement `json:"surface_coverage"`
	// RecognizedAuthzHelpers names the project-registered authz helper(s)
	// codefit recognized for this language (baseline.RecognizedAuthzHelpers).
	// ALWAYS present, no omitempty — mirrors SurfaceCoverage's own "ALWAYS
	// present" reasoning: HandleScanSecurity errors before reaching this
	// point when no provider resolves, so a returned response always has a
	// scan behind it. Non-nil even when zero, so it marshals `[]`, never
	// `null` (see the recognized_authz_helpers doc comment on SecuritySection
	// in scanall.go for the measured trap this guards against).
	RecognizedAuthzHelpers []string `json:"recognized_authz_helpers"`
	// RecognizedAuthzHelpersNote is scan-security's caption for the array
	// above, built by the SAME function scan-all's SecuritySection uses
	// (recognizedAuthzHelpersNote in scanall.go) so the two responses cannot
	// drift in phrasing.
	RecognizedAuthzHelpersNote string `json:"recognized_authz_helpers_note"`
	// ParseStatusBlock declares which analysed files the parser did not read
	// whole (parse_status_reported, parse_incomplete, parse_status_note; ADR
	// 0090). ALWAYS present: a run whose provider reports no status, or that
	// analysed no file, says so with false and a note — never an absence an
	// agent could read as "complete".
	ParseStatusBlock
}

// HandleScanSecurity runs the security sensor over the project and returns the
// flat findings + surface. A thin adapter: it resolves the provider, runs the
// sensor (the deterministic rules + the surface queries, already wired there),
// and returns its result — no detection logic lives here.
//
// The baseline is loaded ONCE and that one load serves both the registered
// authz helpers and the acceptances (ADR 0100). A file that cannot be read is
// not fatal here, as before: the scan runs with the built-in helpers only,
// marks nothing accepted, and says so in `baseline_error`. The acceptances are
// applied AFTER the sensor returns — never inside it, so the finding cache
// stores no acceptance — and `score` and `blocked` are computed from the
// marked findings with the same scoring functions the sensor uses.
func HandleScanSecurity(req ScanRequest) (ScanResponse, error) {
	scp := scope.Of(req.ChangedFiles)
	prev, loadErr := baseline.Load(filepath.Join(req.Root, baseline.Name))
	var helpers []string
	if loadErr == nil {
		helpers = prev.RecognizedAuthzHelpers(req.Language)
	}
	res, err := runSecurity(req.Root, req.Language, helpers, scp)
	if err != nil {
		return ScanResponse{}, err
	}
	block := scopeBlockFor(scp, res.AuditedFiles, res.AuditableTotal).withParseIncomplete(len(res.ParseIncomplete))
	if err := block.Validate(); err != nil {
		return ScanResponse{}, err
	}
	var accepted []baseline.Acceptance
	baselineErr := ""
	if loadErr == nil {
		accepted = baseline.MarkAccepted(prev, res.Findings)
	} else {
		baselineErr = baselineUnreadableNote(loadErr)
	}
	return ScanResponse{
		Findings:                   res.Findings,
		Surface:                    res.Surface,
		Score:                      scoring.DimensionScore(res.Findings),
		Blocked:                    scoring.IsBlocked(res.Findings),
		Accepted:                   acceptedBlockFor(accepted, 0),
		BaselineError:              baselineErr,
		Scope:                      block,
		SurfaceCoverage:            surfaceCoverageFor(req.Language),
		RecognizedAuthzHelpers:     nonNilStrings(helpers),
		RecognizedAuthzHelpersNote: recognizedAuthzHelpersNote(helpers),
		ParseStatusBlock:           withOverriddenSettings(parseStatusFor(res), req.Language),
	}, nil
}

// surfaceCoverageFor computes the surface coverage statement for the
// language's resolved provider (R2): which of surface.ProviderCategories it
// mapped, and which it did not. Returns the zero CoverageStatement when no
// provider resolves — every production caller only reaches this after a
// provider has already been proven to resolve (runSecurity itself errors
// otherwise), so the zero case is unreachable in practice, not silently
// papered over.
func surfaceCoverageFor(language string) surface.CoverageStatement {
	p := providerForLanguage(language, nil)
	if p == nil {
		return surface.CoverageStatement{}
	}
	return surface.DeriveCoverage(p.Capability().Surface)
}

// runSecurity resolves the provider (recognizing the project's registered authz
// helpers) and runs the security sensor over the project root — the shared body of
// codefit-scan-security, -scan-all, and -scan-endpoint.
// scp is layer 0: the files this pass may analyse. The walk still counts every
// auditable file, so the caller can say how much of the project it left out.
func runSecurity(root, language string, helpers []string, scp scope.Scope) (findings.SensorResult, error) {
	provider := providerForLanguage(language, helpers)
	if provider == nil {
		return findings.SensorResult{}, fmt.Errorf("unsupported language %q", language)
	}
	// A missing config is fine (nil → defaults); a PRESENT but invalid one is a
	// hard error — scanning silently with no path_criticality would be a false
	// "all good", the very anti-pattern codefit exists to catch.
	cfg, err := config.LoadOptional(filepath.Join(root, ".codefit.yaml"))
	if err != nil {
		return findings.SensorResult{}, fmt.Errorf("loading project config: %w", err)
	}
	ctx := auditctx.AuditContext{ProjectRoot: root, Language: language, Config: cfg, Scope: scp}
	// The sensor is told the SAME helpers the provider was built with, so the
	// finding cache keys on them (false-all-clears S3).
	res, err := security.New(provider, security.WithAuthzHelpers(helpers)).Run(ctx)
	if err != nil {
		return findings.SensorResult{}, fmt.Errorf("security scan: %w", err)
	}
	return res, nil
}

// securityScope is the baseline category scope of a security-only run: the
// categories the security sensor owns, unioned by the adapter (ADR 0019). It is
// passed to the unified baseline diff/prune so items from a sensor that did not
// run are never marked gone. The provider is irrelevant to OwnedCategories, so a
// default resolution is enough.
func securityScope(language string) map[string]bool {
	return scannedCategories(security.New(providerForLanguage(language, nil)))
}

// CoverageRequest is the input to codefit-coverage.
type CoverageRequest struct {
	Language string `json:"language"`
	// Detail names the entries whose full prose the caller wants. Many ids in
	// one call: an agent that has to make one round trip per declared limit
	// stops asking. Omit it and the answer is the index alone.
	Detail []string `json:"detail,omitempty"`
}

// CoverageResponse carries the coverage index: every entry codefit declares for
// the language, as an id, a one-line claim, its answer class, and whether it has
// more prose to give. The prose itself is served only when asked for by id.
type CoverageResponse struct {
	Language string `json:"language"`
	// Index holds EVERY entry the manifest carries, always. The response budget
	// authorizes withholding for scan-all; for coverage it authorizes nothing,
	// so an over-budget index is reported as over budget and stays complete.
	Index []coverage.IndexEntry `json:"index"`
	// Entries, Bytes and IndexBytes let the caller check the facts it would
	// otherwise have to take on trust: how many entries arrived, and how large
	// this response's payload was on the wire.
	//
	// Bytes is the WHOLE payload — the index plus any detail that was asked for
	// — and never the index alone. It used to be the index alone, which made a
	// detail request answer with a size verdict scoped to something smaller than
	// what it was returning: a 182,440-byte response declaring 21,951 bytes and
	// "within budget". A response that misreports its own size is the defect
	// PR #128 fixed for scan-all's budget note, and it is not allowed here either.
	Entries    int `json:"entries"`
	Bytes      int `json:"bytes"`
	IndexBytes int `json:"index_bytes"`
	// Withheld is always zero, and WithheldNote says so in words. "No mention of
	// truncation" and "nothing was truncated" are not the same bytes, and an
	// agent cannot tell a complete answer from a quiet one without being told.
	Withheld     int    `json:"withheld"`
	WithheldNote string `json:"withheld_note"`
	// OverBudget reports that the index exceeded the response budget. Nothing is
	// dropped when it does — the instruction is to shorten a claim.
	OverBudget bool   `json:"over_budget,omitempty"`
	BudgetNote string `json:"budget_note,omitempty"`
	// Detail carries the full prose of the requested entries, byte for byte as
	// authored.
	Detail []coverage.Entry `json:"detail,omitempty"`
	// Unrecognized names every requested id that matched no entry. Naming it is
	// the point: an empty success would say the entry has nothing to declare,
	// which is a different and false answer from "there is no such entry".
	Unrecognized     []string `json:"unrecognized,omitempty"`
	UnrecognizedNote string   `json:"unrecognized_note,omitempty"`
	// Derived is true when the answer was COMPUTED from the provider's
	// Capability() rather than served from a hand-written CoverageManifest()
	// (R1, docs/specs/declared-partial-language-exposure.md): the derived
	// answer is the FLOOR every registered, exposed language gets; a
	// hand-written prose manifest (TypeScript today) stays authoritative and
	// is never replaced by this.
	Derived bool `json:"derived"`
}

// HandleCoverage returns the coverage manifest for the language. A provider
// with a hand-written CoverageManifest() serves it unchanged (Derived: false)
// — the prose manifest stays authoritative. A registered, resolvable provider
// with NO prose manifest still gets a truthful, DERIVED answer from its
// Capability() (Derived: true) — "no coverage manifest for language X" is the
// wrong answer to "what do you cover", not the absence of an error. Only a
// language that resolves NO provider at all (unregistered, or registered but
// not exposed for security scanning) still errors: there is nothing to
// derive from.
func HandleCoverage(req CoverageRequest) (CoverageResponse, error) {
	return handleCoverageBudgeted(req, ResponseBudgetBytes)
}

// handleCoverageBudgeted is HandleCoverage with the response budget made an
// argument instead of a constant. It is a SEAM, not an option: production has
// exactly one caller and it passes the declared ResponseBudgetBytes.
//
// It exists because the over-budget INDEX branch is unreachable at the shipped
// budget — the real 68-entry index is 21,951 bytes against 40,000 — and the only
// other way to exercise it would be to synthesise a manifest big enough, which
// tests a fixture's arithmetic instead of the answer codefit actually serves.
// Lowering the budget drives the REAL manifest through the REAL handler. Same
// reasoning, and the same shape, as handleScanAllBudgeted.
func handleCoverageBudgeted(req CoverageRequest, budget int) (CoverageResponse, error) {
	p := providerForLanguage(req.Language, nil)
	if p == nil {
		return CoverageResponse{}, fmt.Errorf("no coverage manifest for language %q", req.Language)
	}
	if cm, ok := p.(interface {
		CoverageManifest() coverage.Manifest
	}); ok {
		return coverageResponse(cm.CoverageManifest(), false, req.Detail, budget), nil
	}
	return coverageResponse(deriveManifest(p), true, req.Detail, budget), nil
}

const (
	coverageWithheldNote = "Nothing was withheld: every entry this manifest holds is named in the index. " +
		"The response budget authorizes withholding for scan-all; for coverage it authorizes nothing."
	coverageOverBudgetNote = "This index is over the response budget and is still complete. " +
		"Shorten a claim, never drop an entry."
	coverageDetailOverBudgetNote = "This response is over the response budget because of the detail you " +
		"asked for, and it is still complete: every entry you named came back whole and nothing was " +
		"withheld. The budget authorizes withholding for scan-all; for coverage it authorizes nothing, " +
		"so this is stated rather than acted on. Ask for fewer ids per call if your client caps a response."
	coverageUnrecognizedNote = "These ids matched no entry in this language's manifest. " +
		"They are named rather than skipped: an empty result would say the entry has nothing to declare, " +
		"which is a different answer from there being no such entry. Read the index for the ids that exist."
)

// coverageResponse projects a manifest into the answer the agent receives. It is
// the ONLY place that shape is built, so the index and the detail are two views
// of one value rather than two code paths that have to agree.
func coverageResponse(m coverage.Manifest, derived bool, want []string, budget int) CoverageResponse {
	index := m.Index()
	resp := CoverageResponse{
		Language:     m.Language,
		Index:        index,
		Entries:      len(index),
		Withheld:     0,
		WithheldNote: coverageWithheldNote,
		Derived:      derived,
	}
	if raw, err := json.Marshal(index); err == nil {
		resp.IndexBytes = len(raw)
	}
	if len(want) > 0 {
		resp.Detail, resp.Unrecognized = m.Resolve(want)
		if len(resp.Unrecognized) > 0 {
			resp.UnrecognizedNote = coverageUnrecognizedNote
		}
	}
	// The size is declared LAST, over everything the response is actually
	// carrying. Measuring before the detail is attached is how a 182,440-byte
	// answer came to declare 21,951 bytes and "within budget".
	resp.Bytes = resp.IndexBytes
	if len(resp.Detail) > 0 {
		if raw, err := json.Marshal(resp.Detail); err == nil {
			resp.Bytes += len(raw)
		}
	}
	if resp.Bytes > budget {
		resp.OverBudget = true
		// Which note is the truthful one depends on what crossed the budget, and
		// the difference is the instruction. An over-budget INDEX is an authoring
		// problem: shorten a claim, never drop an entry. An over-budget DETAIL is
		// not — nothing was authored too long, the caller asked for a lot at once
		// — so telling them to shorten a claim would send them to fix the wrong
		// thing. Neither note withholds anything; both say so.
		resp.BudgetNote = coverageOverBudgetNote
		if len(resp.Detail) > 0 {
			resp.BudgetNote = coverageDetailOverBudgetNote
		}
	}
	return resp
}

// deriveManifest builds the FLOOR coverage answer (R1) from a provider's
// Capability(): the security/practices rule ids it declares (practices ones as
// not_covered, see the comment on deriveManifest itself), prose for each
// surface category it maps, and prose for each it does NOT — the not-mapped
// half derived from surface.DeriveCoverage against the locked
// surface.ProviderCategories vocabulary, never a literal list of category
// names (test contract item 4).
// withLimits appends every declared limit for id to that rule's OWN
// Deterministic line, rather than collecting limits into a separate field.
//
// The placement is the point. An agent reading "SEC-001 (security rule,
// declared)" must not be able to reach that claim without its caveat: they are
// one string, so no summariser between codefit and the model can keep the claim
// and drop the qualification. A sibling array is exactly that droppable, and a
// coverage answer that over-claims is the failure this repo's source-to-mirror
// chain exists to prevent. See ADR 0075.
func withLimits(line, id string, rs providers.RuleSet) string {
	for _, l := range rs.Limits {
		if l.ID == id {
			line += " — declared limit: " + l.Limit
		}
	}
	return line
}

// surfaceEntryID derives a surface entry's id from the locked
// surface.ProviderCategories vocabulary rather than from a hand-typed list, so a
// category that is renamed cannot leave a stale id behind.
func surfaceEntryID(c surface.Category) string {
	return "surface." + string(c)
}

// ruleEntry builds one declared rule's entry. A rule with no declared limit says
// everything in its claim and carries no detail. A rule WITH one keeps ADR
// 0075's placement: the qualification stays welded to that rule's own entry and
// appears on no other, and because the full limit text is far longer than a
// claim may be, the claim states that a limit exists and the detail carries it.
// An agent cannot read the claim and come away thinking the rule is unqualified.
func ruleEntry(id, family string, rs providers.RuleSet) coverage.Entry {
	line := fmt.Sprintf("%s (%s rule, declared)", id, family)
	full := withLimits(line, id, rs)
	if full == line {
		return coverage.Entry{ID: id, Claim: line}
	}
	return coverage.Entry{
		ID:     id,
		Claim:  line + " — carries a DECLARED LIMIT; read this entry's detail before reading it as complete",
		Detail: full,
	}
}

// notRunEntry builds the entry of a rule the provider implements but no
// production path runs. It is ruleEntry's entry with the "not run" statement
// appended to the claim and, when the rule carries a declared limit, to the
// detail too, so neither view of the entry can be read without it and the limit
// stays reachable from the same entry.
func notRunEntry(id, family, language string, rs providers.RuleSet) coverage.Entry {
	e := ruleEntry(id, family, rs)
	notRun := fmt.Sprintf(" — implemented in the %s provider but NOT run: no codefit tool runs %s rules for %s "+
		"today, so no scan reports it and a clean scan says nothing about it", language, family, language)
	e.Claim += notRun
	if e.Detail != "" {
		e.Detail += notRun
	}
	return e
}

// checkOnlyEntry builds the entry of a practices rule codefit-check-practices
// runs and codefit-scan-all does not (slice S3, R7 point 9). It is ruleEntry's
// entry with that statement appended to the claim and, when the rule carries a
// declared limit, to the detail too, so neither view can be read as "a clean
// scan-all checked this".
func checkOnlyEntry(id, family string, rs providers.RuleSet) coverage.Entry {
	e := ruleEntry(id, family, rs)
	runBy := " — run by codefit-check-practices only; codefit-scan-all does NOT run it yet, so a clean scan-all " +
		"says nothing about it"
	e.Claim += runBy
	if e.Detail != "" {
		e.Detail += runBy
	}
	return e
}

// deriveManifest serves a declared PRACTICES rule by who runs it. Declared says
// what the provider implements (ADR 0064), not what codefit runs. For a
// language codefit-check-practices runs (practicesExposed: the registry's
// PracticesCheck flag and a non-empty Declared — Go since slice S3) each id is
// deterministic, with a claim naming that tool and saying codefit-scan-all does
// NOT run it. For any other language a declared id stays not_covered with the
// "not run" statement: nothing runs it. Pinned by
// TestCoverage_PracticesIDsAreDeterministicExactlyWhereCheckPracticesRunsThem.
func deriveManifest(p providers.LanguageProvider) coverage.Manifest {
	cap := p.Capability()
	cs := surface.DeriveCoverage(cap.Surface)

	det := make([]coverage.Entry, 0, len(cap.Security.Declared)+len(cap.Practices.Declared))
	for _, id := range cap.Security.Declared {
		det = append(det, ruleEntry(id, "security", cap.Security))
	}
	entry, registered := registry.ByName(p.Language())
	practicesRun := registered && practicesExposed(entry, cap.Practices)
	if practicesRun {
		for _, id := range cap.Practices.Declared {
			det = append(det, checkOnlyEntry(id, "practices", cap.Practices))
		}
	}

	reasoning := make([]coverage.Entry, 0, len(cs.Mapped))
	for _, c := range cs.Mapped {
		reasoning = append(reasoning, coverage.Entry{
			ID: surfaceEntryID(c),
			Claim: fmt.Sprintf(
				"Surface category %q is mapped for %s: the provider enumerates this structural surface for the agent to reason about.",
				c, p.Language()),
		})
	}

	notCovered := make([]coverage.Entry, 0,
		len(cap.Practices.Declared)+len(cs.NotMapped)+len(cap.Security.Excluded)+len(cap.Practices.Excluded))
	if !practicesRun {
		for _, id := range cap.Practices.Declared {
			notCovered = append(notCovered, notRunEntry(id, "practices", p.Language(), cap.Practices))
		}
	}
	for _, c := range cs.NotMapped {
		notCovered = append(notCovered, coverage.Entry{
			ID: surfaceEntryID(c),
			Claim: fmt.Sprintf(
				"Surface category %q is NOT mapped for %s — never searched for, not merely absent from this scan.",
				c, p.Language()),
		})
	}
	for _, ex := range append(append([]providers.ExcludedRule{}, cap.Security.Excluded...), cap.Practices.Excluded...) {
		notCovered = append(notCovered, coverage.Entry{
			ID:    ex.ID,
			Claim: fmt.Sprintf("%s is permanently NOT covered: %s", ex.ID, ex.Reason),
		})
	}

	return coverage.Manifest{
		Language:      p.Language(),
		Deterministic: det,
		Reasoning:     reasoning,
		NotCovered:    notCovered,
	}
}
