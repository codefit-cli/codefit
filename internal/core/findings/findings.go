package findings

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Fingerprint is the BASELINE identity of a finding or surface item: a short hash
// of (category, file, normalized content), deliberately WITHOUT the line so it is
// stable when code moves (e.g. an import added above) and re-detects only when the
// item's own content changes. The content is hashed, never stored, so a fingerprint
// of a hardcoded-secret finding can be committed to .codefit-baseline without
// leaking the secret. Whitespace is normalized so re-indentation does not churn it.
func Fingerprint(category, file, content string) string {
	h := sha256.Sum256([]byte(category + "\x00" + file + "\x00" + normalizeContent(content)))
	return hex.EncodeToString(h[:])[:12]
}

// normalizeContent collapses runs of whitespace to a single space and trims, so a
// reformat that only changes spacing does not change the fingerprint.
func normalizeContent(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Severity ranks how serious a finding is. Higher severities can block a deploy
// (see the report's blocked field and the --fail-on flag).
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
	SeverityInfo     Severity = "info"
)

// Dimension is the audit axis a finding belongs to. Each sensor maps to exactly
// one dimension, and the global score is a weighted average across dimensions.
type Dimension string

const (
	DimensionSecurity   Dimension = "security"
	DimensionReview     Dimension = "review"
	DimensionDB         Dimension = "db"
	DimensionComplexity Dimension = "complexity"
	DimensionPractices  Dimension = "practices"
	DimensionTests      Dimension = "tests"
)

// Finding is a single hallazgo produced by a sensor. The JSON tags define the
// canonical report contract; consumers (dashboards, CI, MCP clients) depend on
// it, so changes here are governed by the report's schema_version.
type Finding struct {
	ID          string    `json:"id"`
	Dimension   Dimension `json:"dimension"`
	Severity    Severity  `json:"severity"`
	File        string    `json:"file,omitempty"`
	Line        int       `json:"line,omitempty"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Suggestion  string    `json:"suggestion"`
	// Reasoning explains why the finding was flagged. Only set for findings the
	// agent reasoned from mapped surface; it records the agent's rationale so it
	// survives beyond the conversation (PRD section 11).
	Reasoning string `json:"reasoning,omitempty"`
	// Confidence is 1.0 for deterministic (regex/AST) findings and < 1.0 for
	// findings the agent reasoned from surface.
	Confidence float64 `json:"confidence"`
	// Probabilistic is true when the finding comes from the agent's reasoning
	// over mapped surface rather than a deterministic match.
	Probabilistic bool `json:"probabilistic"`
	// RequiresConsent is true for critical security findings, which cannot be
	// silenced with a plain ignore. What unblocks one today is an acceptance
	// recorded with codefit-baseline-accept (see Baselined), not a
	// ConsentRecord: nothing in production builds one.
	RequiresConsent bool `json:"requires_consent"`
	// Baselined is true when a valid acceptance in .codefit-baseline covers the
	// finding (baseline.MarkAccepted, ADR 0100), set by the scan handlers after
	// the sensor returns. A baselined finding neither triggers the block nor
	// lowers its dimension's score (scoring.IsBlocked, scoring.DimensionScore).
	Baselined bool `json:"baselined,omitempty"`
	// Suppressed, when non-nil, holds a consent under which a finding was
	// accepted and silenced. Nothing in production sets it today: the
	// `.codefit.yaml` consent path was never built, and `ignore.findings` /
	// `ignore.paths` are read by nothing (ADR 0100). scoring honours it if set.
	Suppressed *ConsentRecord `json:"suppressed,omitempty"`
	// Fingerprint is the content identity used by the baseline (see Fingerprint).
	// It is a one-way hash, safe to commit. Empty until stamped at the scan boundary.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ConsentRecord is the shape of a consent that would suppress a critical
// security finding. It is declared, not produced: no code path reads one from
// .codefit.yaml or builds one today. The acceptance codefit does record lives
// in .codefit-baseline as baseline.Ack and reaches a finding as Baselined
// (ADR 0100).
type ConsentRecord struct {
	AcceptedBy string `json:"accepted_by"`
	AcceptedAt string `json:"accepted_at"`
	Reason     string `json:"reason"`
}

// SurfaceItem is one element of the auditable surface a sensor enumerates for
// the agent to reason about (PRD section 10). codefit does not decide whether a
// surface item is vulnerable — it maps the complete structural surface of a
// category (IDOR endpoints, protectable handlers, data serializations, ...) so
// the agent reasons over each with its own LLM, with no blind spots.
type SurfaceItem struct {
	// ID is a stable anchor derived from (file, line, category) — see
	// core/surface.StableID. The agent returns it in a verdict, and codefit
	// recomputes it to validate the verdict statelessly.
	ID string `json:"id"`
	// Category is the surface class: "idor" | "authz" | "overfetch" | ...
	Category string `json:"category"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	// Snippet is the relevant source fragment for the agent to read.
	Snippet string `json:"snippet"`
	// StructuralSignals are verifiable syntactic FACTS about the item ("reads
	// params.id", "no call to a known authz helper was detected in the body"),
	// never judgments ("is vulnerable", "missing authorization"). They are what
	// the agent reasons over.
	StructuralSignals []string `json:"structural_signals"`
	// StructuralFacts is the queryable form of the same facts: boolean detections
	// a consumer can filter/sort by without parsing prose (e.g. authz →
	// "known_authz_detected", idor → "local_access_detected"). They are FACTS
	// ("a known pattern was/wasn't detected"), never judgments and never severity:
	// known_authz_detected=false means "no known authz pattern was seen", NOT "this
	// is unauthorized". Ordering by a fact is allowed; concluding from it is the
	// agent's.
	StructuralFacts map[string]bool `json:"structural_facts"`
	// IndirectCall names the external function a handler delegates to when the
	// resource access is NOT local to the body (e.g. an Express controller calling
	// a service that owns the Prisma query). It is paired with the structural fact
	// indirect_access=true. codefit does NOT follow the call across files — it
	// names the callee so the agent can reason about where the access happens
	// (cross-file option C). Empty when the access is local.
	IndirectCall string `json:"indirect_call,omitempty"`
	// ReasonToReview is the QUESTION the agent must answer about this item, never
	// a conclusion.
	ReasonToReview string `json:"reason_to_review"`
	// Fingerprint is the content identity used by the baseline (see Fingerprint).
	// Empty until stamped at the scan boundary.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ParseStatus is a provider's account of whether it read a WHOLE file: whether
// the tree its findings and surface were computed from covers the file, or the
// parser gave up on part of it.
//
// It exists because an error-recovering parser never fails loudly. Given a form
// its grammar does not accept, it returns a tree anyway — with an ERROR node, a
// MISSING node, or a stop before the end — and every rule and surface query then
// reads that tree. A file whose later half was never read reports no findings
// there, and "no findings" is indistinguishable from "clean" unless something
// says the read was partial (issue #189, ADR 0089).
//
// Three states, and the zero value is the SAFE one:
//
//   - not reported (Reported false): the provider does not report parse status
//     (the Go provider today). It never means complete. The zero value is in
//     this state, so a status nobody set can never pass for a clean read.
//   - complete (Reported true, Complete true): the provider's own parse check
//     found nothing wrong with the tree.
//   - incomplete (Reported true, Complete false): the parse check found a
//     problem; Reason names which one and Line where it starts.
//
// Reason is one of the ParseReason* values, or ParseReasonStoppedPrefix
// followed by the parser's own stop reason (e.g. "stopped:memory_budget"). Line
// is the 1-based line of the first affected node, 0 when unknown.
//
// Reproducible is the provider's word that the same bytes, analysed by the same
// binary under the same settings, give the same analysis and the same status —
// so the result may be cached and served to a later run. A parse stopped for a
// reason that depends on the state of the process rather than on the input (a
// wall-clock timeout, a cancellation, a ceiling on the whole process's heap) is
// reported in its own run exactly like any other, but it is NOT reproducible,
// and the security sensor does not cache it: a warm run must equal a cold run,
// and caching a transient stop would freeze it until the file or the analyzer
// changed (ADR 0089). Every constructor below sets it to true except
// ParseIncompleteNotReproducible. Its zero value is false, so a status built by
// hand that never said otherwise is not cached — the safe direction: an extra
// parse costs time, a frozen transient result costs the truth. The zero value of
// the whole struct is therefore not reported AND not reproducible.
//
// What a status does NOT see: valid code the parser misreads into an
// error-free tree of the wrong shape is reported complete — the check trusts
// the parser's own error marks and has nothing else to compare against.
type ParseStatus struct {
	Reported     bool   `json:"reported"`
	Complete     bool   `json:"complete"`
	Reason       string `json:"reason,omitempty"`
	Line         int    `json:"line,omitempty"`
	Reproducible bool   `json:"reproducible"`
}

// The reasons a provider gives for an incomplete parse. A provider applies them
// in a FIXED order — the first that holds is the reason — so each one is
// observable in a result and a test can catch its removal (the TypeScript
// provider documents its order beside the check).
const (
	// ParseReasonStoppedPrefix precedes the parser's own stop reason when the
	// parse stopped before accepting the input (a memory budget, a node limit,
	// a timeout): "stopped:memory_budget".
	ParseReasonStoppedPrefix = "stopped:"
	// ParseReasonErrorRoot: the root of the tree is itself an error node — the
	// whole file is unread.
	ParseReasonErrorRoot = "error_root"
	// ParseReasonErrorNode: an error node sits somewhere under a healthy root;
	// how much of the file it hides depends on the form.
	ParseReasonErrorNode = "error_node"
	// ParseReasonMissingNode: the parser inserted a node the source does not
	// have (a zero-width MISSING token) to keep going.
	ParseReasonMissingNode = "missing_node"
	// ParseReasonErrorFlag: the tree is flagged as holding an error but no
	// error or missing node could be located. It exists so an unlocated error
	// is never reported complete (the TypeScript provider documents the one
	// shape measured to produce it).
	ParseReasonErrorFlag = "error_flag"
)

// ParseNotReported is the status of a file whose provider does not report parse
// status. It is the zero value with Reproducible set: the analysis of such a
// provider is cached exactly as it was before parse status existed (the Go
// provider, the only one without it today, parses with go/ast, which has no
// run-time budget to stop it).
func ParseNotReported() ParseStatus { return ParseStatus{Reproducible: true} }

// ParseComplete is the status of a file whose tree the provider found whole.
func ParseComplete() ParseStatus {
	return ParseStatus{Reported: true, Complete: true, Reproducible: true}
}

// ParseIncomplete is the status of a file the provider did not read whole, for
// the given reason, starting at line (1-based; 0 when unknown), when the same
// input under the same settings is known to give the same result.
func ParseIncomplete(reason string, line int) ParseStatus {
	return ParseStatus{Reported: true, Complete: false, Reason: reason, Line: line, Reproducible: true}
}

// ParseIncompleteNotReproducible is ParseIncomplete for a parse whose stop the
// provider cannot vouch for: one that may fall elsewhere, or not at all, on
// another run over the same bytes and settings. It is reported in its run and
// never cached (see Reproducible).
func ParseIncompleteNotReproducible(reason string, line int) ParseStatus {
	return ParseStatus{Reported: true, Complete: false, Reason: reason, Line: line}
}

// SensorResult is what a single sensor returns after a run: its deterministic
// findings, the surface to be reasoned by the agent, the dimension score, how
// long it took, and an error string if it failed (kept as a string so partial
// results survive serialization).
//
// AuditableTotal and AuditedFiles are the sensor's own account of what it looked
// at, and they exist so a PARTIAL audit cannot pass itself off as a full one. A
// sensor that WALKS the project reports both; under a full audit they agree. A
// sensor whose inputs are CONFIGURED rather than walked (the DB dimension)
// reports the sources it read in AuditedFiles and leaves AuditableTotal zero:
// there is no file census to be a denominator of, and whether that dimension ran
// at all is answered by its own measured/not-measured flag.
type SensorResult struct {
	Sensor   string        `json:"sensor"`
	Score    int           `json:"score"`
	Findings []Finding     `json:"findings"`
	Surface  []SurfaceItem `json:"surface,omitempty"`
	// AuditableTotal is how many files the walk COULD have audited — every file
	// matching the provider's extensions outside a skipped directory, counted
	// whether or not the scope let it be analysed. Narrowing must not shrink the
	// denominator, or "3 of 412" becomes "3 of 3" and the narrowing disappears.
	AuditableTotal int `json:"auditable_total"`
	// AuditedFiles are the project-relative paths the walk actually ANALYSED,
	// sorted. It is the difference between "audited and clean" and "never
	// looked": a requested path missing from here was never examined.
	AuditedFiles []string `json:"audited_files,omitempty"`
	// ParseStatusReported is true when the sensor's provider reported a parse
	// status for EVERY analysed file AND at least one file was analysed (ADR
	// 0089). When it is false, an empty ParseIncomplete means "nobody
	// checked" — the provider reports no status, or no file was analysed in this
	// pass — not "every file was read whole".
	ParseStatusReported bool `json:"parse_status_reported"`
	// ParseIncomplete lists the analysed files whose parse the provider reported
	// incomplete, sorted by path. Their findings and surface are still in the
	// result, but they cover only what the parser read: an absent finding in one
	// of these files is not evidence of its absence.
	ParseIncomplete []IncompleteFile `json:"parse_incomplete,omitempty"`
	DurationMs      int64            `json:"duration_ms"`
	Error           string           `json:"error,omitempty"`
}

// IncompleteFile is one file a provider reported it did not parse whole: the
// project-relative path, and the reason and first affected line of its
// ParseStatus.
type IncompleteFile struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
	Line   int    `json:"line,omitempty"`
}
