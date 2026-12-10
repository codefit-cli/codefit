// Package baseline implements the adoption baseline (PRD RF-08): a committed
// snapshot of a project's findings and surface, so a re-scan can tell what is
// new, changed, known, acknowledged or gone.
//
// An ACCEPTED security finding (codefit-baseline-accept, a valid Ack on every
// entry for its fingerprint) is marked baselined: true by [MarkAccepted], and
// then neither blocks nor lowers the security score, in codefit-scan-security
// and codefit-scan-all alike (ADR 0100). A finding the baseline merely TRACKS
// is not accepted and still blocks. Database and code×schema findings are not
// marked: an acceptance silences them in scan-all's db section and leaves the
// database score unchanged.
//
// Status: BUILT (Fase 1). The snapshot/diff logic and the on-disk format are
// implemented. The file is named by [Name] — ".codefit-baseline" at the repo
// root, a committed plain file, NOT ".codefit/baseline.json" as an earlier draft
// of this comment claimed.
package baseline
