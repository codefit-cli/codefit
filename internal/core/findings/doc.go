// Package findings defines the universal, language-agnostic vocabulary of an
// audit: the [Finding] hallazgo, its [Severity] and [Dimension], the
// [ConsentRecord] shape of a consent that nothing produces today, and the
// [SensorResult] every sensor returns. A critical security finding is
// unblocked by an acceptance recorded in .codefit-baseline (ADR 0100), never
// through .codefit.yaml: ADR 0011 removed the consent-in-the-config path from
// the design and it was never built, and the config's `ignore` section is
// rejected on load (ADR 0101).
//
// This package is a leaf: it has no dependencies on other codefit packages so
// that every layer (core, sensors, providers, cli, mcp) can import it without
// risking an import cycle.
package findings
