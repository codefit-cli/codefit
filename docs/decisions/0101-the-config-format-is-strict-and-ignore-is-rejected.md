# 0101 — `.codefit.yaml` is a strict format, and `ignore` is rejected rather than implemented

Date: 2026-12-10
Status: accepted
Adds to [ADR 0011](0011-baseline-certainty-graduated-safeguard.md) (acceptance lives in the
baseline, not in the config) and [ADR 0100](0100-an-accepted-security-finding-stops-blocking.md)
(an accepted finding stops blocking). Append-only; neither is rewritten. Feature
`false-all-clears`, spec S8.

## Context

`config.Load` decoded `.codefit.yaml` through `yaml.Node.Decode`, which has no strict option,
so a key the format does not declare was dropped without a word. Measured on main `3c78534`,
end to end through `codefit mcp serve`, on a project holding one critical credential under
`src/`:

- Unknown and misspelled keys loaded with a nil error, at every depth: `knowledge`,
  `project.path_criticallity`, a top-level `path_criticality`, `sensors.db.check_indexes`.
- One misspelling was a **false all-clear**. With `project.path_criticality.test: ["src/**"]`,
  `sensors.security.test_severty: keep` answered `blocked: false`, security score 100, in
  `codefit-scan-security` and `codefit-scan-all`; the correctly spelled `test_severity: keep`
  blocks. The misspelled key was dropped and the default (`info`) applied.
- An unknown dimension under `report.score_weights` loaded too. `{security: 50, bogus: 50}`
  made `codefit-scan-all` list `bogus` as a dimension that was not measured and drop its
  weight; `{secuirty: 100}` made it fail saying `security` had no weight, which blames the
  wrong key; `codefit-scan-security` never reads the map.
- `ignore.paths` and `ignore.findings` (the PRD's form) changed no finding, no score and no
  `blocked`, and no answer mentioned them. Nothing in the code read `Config.Ignore`. Since
  ADR 0011 the one place a decision to accept anything is recorded is `.codefit-baseline`.
- Wrong types, duplicate keys, syntax errors and an empty file already failed the load, and
  every tool that reads the config (`codefit-scan-security`, `-scan-all`, `-scan-endpoint`,
  `-scan-db`, `-baseline-prune`, `-baseline-record-verdict`) answered them as a tool error.
- With unknown keys rejected in a scratch copy, the whole suite passed: no fixture, the
  repository's own `.codefit.yaml`, no `codefit init` output and no YAML snippet in the living
  docs used an undeclared key.

## Decision

The owner chose, on 2026-12-10, to reject `ignore` with a clear error rather than implement
it. The rules:

1. **An undeclared key is an error.** `config.Load` fails for any mapping key the format does
   not declare, at any depth: top level, nested, inside the inline sensor toggle, inside a list
   item, a known key at the wrong nesting level, a key spelled in another case, an alias used as
   a key (reported as the key it decodes to). For a file that otherwise decodes, the error
   names every such key at once, each by its YAML path and line —
   `.codefit.yaml:9: unknown key "sensors.security.test_severty": it is not part of the .codefit.yaml format`
   — and closes with what to do. It never shows a Go type or field name. When the file also
   has a decode error (a wrong type, a duplicate key, a syntax error), only that error is shown,
   as before, and the undeclared keys are reported once it is fixed.
2. **Closed vocabularies in maps.** `report.score_weights` takes only codefit's dimensions
   (`security`, `review`, `db`, `complexity`, `tests`, `practices`); any other key is rejected
   the same way, naming the dimensions. The levels under `project.path_criticality` are struct
   fields, so rule 1 already closes them.
3. **`ignore` has its own message**, whatever it holds (paths, findings, both, empty, null):
   `ignore has no effect in this version of codefit: nothing reads it, so it hides no finding and
   unblocks nothing. Remove it from .codefit.yaml. To stop a finding from blocking, accept it with
   codefit-baseline-accept.` It carries the line, wins over the generic message for that key, and
   other undeclared keys in the same file are still reported in the same error. The dead
   `Ignore` and `IgnoreFinding` types are removed: nothing used them.
4. **One loader.** The strict pass lives inside `config.Load`, on the tree it already parsed,
   after the decode: no caller can skip it, and the errors the decode returned before keep their
   exact text and lines, with one exception. A top-level `ignore` whose value the removed
   `Ignore` type could not hold (`ignore: true`, a list, `paths: "x"`) failed on main `3c78534`
   with a decode error naming that type (``line 5: cannot unmarshal !!bool `true` into
   config.Ignore``); with the type gone it decodes, and it gets the `ignore` message of rule 3
   instead. The strict pass's messages come first, joined with validation's.
5. **The declared keys come from the struct.** The pass walks the parsed YAML against `Config`
   by reflection over its yaml tags (`,inline` included), so declaring a field is what makes a
   key legal and there is no second list to drift. Merge keys are expanded the way the decode
   expands them, so a key a merge brings in is checked where it lands; an alias used as a key is
   resolved to the value it stands for, as the decode reads it. A test cross-checks the pass
   against yaml.v3's own strict decoding (`KnownFields`) on a fixed corpus: on every body there,
   a key `KnownFields` rejects is rejected by the pass too, and the two agree on every
   undeclared-key case. It is a cross-check on the forms the corpus holds, not a proof for every
   YAML file: an alias used as a mapping key was outside the first corpus and loaded silently
   until it was resolved and added. The one hand-held list, `score_weights`' vocabulary, is
   tested equal to `scoring.DefaultWeights()`'s keys.
6. **The error reaches the agent as an error.** Every tool that reads the config answers a tool
   error, never a score or `blocked`.
7. **`codefit init --force` does not go quiet.** It reads the config it replaces to report the
   `schema_paths` it drops, and used to swallow a load error there. It now says, in its normal
   output, that the old file could not be loaded and why, and still regenerates.

## Why

- A dropped key is a setting the developer believes applies and does not; the measured
  `test_severty` case turned that into a false all-clear, which codefit exists to prevent.
- Implementing `ignore` would create a second acceptance path next to the baseline — one with
  no reason, no record of who decided, and, for `ignore.paths`, no fingerprint — after ADR 0011
  unified acceptance in `.codefit-baseline` and ADR 0100 made that acceptance unblock. Leaving it
  silently accepted keeps a key that looks like it hides findings and does nothing.

## Declared non-coverage

Measured on the head tree and pinned in `TestStrictLoadDeclaredNonCoverage`
(`internal/config`) and `TestConfigStrict_DeclaredNonCoverageStillHasNoEffect`
(`internal/mcp`); a row that starts failing has been caught by a later change and moves out of
this list:

- **A declared key no code reads still loads and still does nothing.**
  `sensors.security.enabled: false` loads and `codefit-scan-security` still scans and still
  answers `blocked: true`. `version: "9"`, `report.output`, `baseline.file`, `mcp.enabled`,
  `mcp.expose_tools` and `database.orm` load; none is read. Strictness is about the key's
  existence in the format, not about whether anything consumes it.
- **A second YAML document is never read.** A file whose second document (after `---`) holds
  `knowledge:` or `ignore:` loads; only the first document is parsed into the config.
- **A misspelled value is caught only where validation checks that value.** A
  `path_criticality` glob that matches nothing (`scr/**` for `src/**`) loads and classifies
  nothing, so the critical under `src/` still blocks; `report.output: jsn` and
  `database.orm: prsma` load.
- An anchor hosted on a key of its own (`defaults: &d …`) is an undeclared top-level key and
  is rejected. Anchors, aliases and merge keys on declared keys keep working.

Not in this decision, logged for later: implementing `ignore`; warning fields in answers;
removing or wiring the dead declared keys; a second-document check; showing config errors to
the developer outside the tool answer; "did you mean" suggestions; the `--config` flag being
read only by `status`.

## Consequences

- **Behaviour change:** a `.codefit.yaml` that loaded before may now be rejected, and then
  every tool that reads it answers an error until it is fixed. The differential check between a
  base and a head build found every config made only of declared keys — including the output
  of `codefit init` for a TypeScript/Next/Prisma project, a Go project, a SQL-migrations
  project and an undetected stack — answered byte-identically by all six tools, and every config
  with an undeclared key or `ignore` answered an error by all six.
- A developer who wrote `ignore` is told what it never did and what to use instead.
- A new key, a renamed key or a new dimension must be declared in `Config` (or in the scoring
  dimensions) before a config may use it; the format and the code cannot drift apart silently.
