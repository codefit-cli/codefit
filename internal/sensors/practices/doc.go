// Package practices is the universal practices sensor (dimension "practices",
// RF-05). It walks a project's source files, asks the active LanguageProvider
// for its deterministic best-practice findings (AnalyzePractices), stamps each
// finding's baseline fingerprint, and re-weights its severity by the file's path
// criticality on the way out. It never decides what a rule checks — the
// provider owns its rules — and it never calls an LLM.
//
// What it does differently from the security sensor, on purpose
// (docs/specs/practices-dimension.md R2 and R7; ADRs 0102 and 0103):
//
//   - A file that does not parse is RECORDED, not fatal: it is listed with the
//     reason ReasonParseError and the parser's first error line, no rule runs
//     on it, and the walk goes on. The security sensor still aborts.
//   - Directories named testdata are skipped and their files counted, as the Go
//     tool ignores them (`go help packages`); so are in-scope files the
//     provider recognises as generated (an optional GeneratedFileDetector).
//     The security walk audits both.
//   - Without a path_criticality in .codefit.yaml, the provider's own default
//     globs classify paths, and the result says which source classified them.
//     A test or example path forces a finding to info (the RF-10 default); the
//     security key sensors.security.test_severity is never read.
//
// What it does NOT see, declared rather than fixed here (the spec's "Inherited
// limits"): two hits of one rule on two lines with the same text in one file
// share a fingerprint; the root is not validated and a symlink to a file is
// read like the file. Directories and files whose names begin with "." or "_",
// which the Go tool also ignores, ARE walked — the spec names testdata and
// generated files only.
package practices
