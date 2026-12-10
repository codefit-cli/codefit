// Package scoring computes the per-dimension scores (0-100) and the weighted
// global score from a set of findings, using the configurable weights from
// .codefit.yaml (PRD RF-07).
//
// [Compute] returns a [ScoreSummary] (per-dimension and weighted global score),
// and [IsBlocked] reports whether a critical security finding that is neither
// baselined nor suppressed must block the deploy. Baselined is what an
// acceptance recorded in .codefit-baseline sets (baseline.MarkAccepted, ADR
// 0100); Suppressed is set by nothing in production today.
package scoring
