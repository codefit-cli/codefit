# 0105 — The TypeScript practice rules are hand-written checks, with the walk and the budget they need

Date: 2026-12-12
Status: accepted
Feature `phase3-practices`, slice S4 of [the practices spec](../specs/practices-dimension.md),
sections "The TypeScript rule set", R7 points 6, 7, 9–12, R8 point 3 and R11. Builds on
[ADR 0083](0083-detection-is-per-language-the-rule-engine-is-typescripts.md) (each language owns its
detection mechanism, decision D2), [ADR 0102](0102-practices-has-its-own-exposure-flag.md)
(the `PracticesCheck` exposure flag) and [ADR 0104](0104-the-go-practice-rule-set.md) (Go's
rule set). None of them is edited.

## Context

Until this slice `codefit-check-practices` ran for Go only; TypeScript's `AnalyzePractices`
was a stub and the tool answered `measured: false` for it. On 2026-12-12 the owner decided
TypeScript's set from primary sources (MDN, react.dev, the TypeScript handbook, `@types/node`)
and a census of four private TypeScript projects (feature log L21). The spec records each
rule's source, what it flags, the forms it does not see and its negative fixtures.

TypeScript is not Go. Its parser recovers from errors instead of failing, so "the file did not
parse" is not the only status; a TypeScript project carries build output, declaration files,
generated clients and JavaScript beside its source; and one file can be much larger than any Go
file. The S4 attack on the spec (its "Corrections from the S4 attack" section) found each of
these, and this slice built them with the rules.

## Decision

1. **The rules are hand-written Go checks in the TypeScript provider, not YAML.** One table of
   `{id, node type, check}` in `internal/providers/typescript/practices.go`, walked once per
   file over the provider's own tree-sitter parse. No rule file and no
   `rules/typescript/practices/` directory exist, and the rule engine is not touched. Why:
   the engine compiles patterns as TypeScript, so a JSX pattern (PRAC-013) cannot be written;
   several rules need facts the engine has no operator for (a file-level import or binding of
   `fetch`, `process` or `useEffect`; "the nearest enclosing function is the first argument of
   `.map`"); and ADR 0083 D2 already lets each language own its detection. The shared parts
   stay shared: the neutral finding model, the practices sensor, the id space (R11).
2. **Seven rules, at the owner's severities:** `PRAC-003` explicit `any` (info), `PRAC-009`
   `useEffect` with no dependency array (info), `PRAC-010` `.forEach(async …)` (medium),
   `PRAC-011` `fetch` with no `signal` (low), `PRAC-012` `.catch` with an empty handler (low),
   `PRAC-013` JSX `key` equal to the `.map` index (low), `PRAC-014` `process.env.X!` (low).
   Each message states only the checked fact and what the rule did not check. `PRAC-003` is
   one id across Go and TypeScript, as R11 allows; `PRAC-004` stays retired.
3. **A per-file parse status for error-recovering parsers.** A provider may implement
   `providers.PracticesFileAnalyzer`, which returns the findings and the parse status of one
   file. A file the parser read only in part keeps its findings, counts as analysed and is
   listed in `parse_incomplete` with the parser's reason and line. An error from that method
   is a tool error, never a file "that failed to parse". Go keeps its error-only path.
4. **The walk policy is the provider's.** `providers.PracticesWalkPolicyProvider` declares
   what the walk does not audit and how the response says so. TypeScript: `.next` build
   directories and `.d.ts` files are counted and never opened; generated files (a
   `// Code generated … DO NOT EDIT.` line before the first non-comment token, or a
   `__generated__` path segment) are opened, counted as audited and not checked;
   JavaScript-family files (`.js`, `.jsx`, `.mjs`, `.cjs`, `.mts`, `.cts`) are counted per
   extension in `skipped.unread_related_extensions`. Go keeps `testdata` and its generated
   header. The sensor types no language's directory names.
5. **A 1 MiB per-file bound, kept after measurement.** A file over 1,048,576 bytes is opened
   only for its size, listed in `skipped.oversize`, counted as audited in `scope` and never
   analysed. Measured on this slice's code (one machine, 16 cores), whole walk: a real
   92 KB `.ts` fixture repeated to 920 KB in 0.29–0.33 s; a real 41 KB `.tsx` fixture repeated
   to 986 KB in 0.47–0.50 s; a dense synthetic file just under the bound with 22,545 findings
   in 1.15–1.20 s. The dense file first took about 10 s: the sensor split the whole file once
   per finding to read the finding's line for its fingerprint. It now splits once per file;
   the fingerprint formula is unchanged. Files of 1.9–2.0 MB are reported as oversize without
   being read. The bound is not raised.
6. **The fixed part of a practices response has a ceiling.** Every list that grows with the
   project (`parse_incomplete`, `skipped.generated_files`, `skipped.oversize`,
   `scope.unmatched`) is capped at 20 entries with a `…_withheld` count, and everything but
   `findings` must fit in 20,000 bytes, half the 40,000-byte budget, for every language the
   tool runs. Measured with 25-deep lists of 57-byte paths: 15,772 bytes for Go and 18,445
   bytes for TypeScript. A fixed part over the budget is declared
   (`budget.fixed_part_over_budget`), never truncated silently.
7. **The check set is locked to the declaration.** Statically, the ids in the check table
   equal `Capability().Practices.Declared` and every check fires on its positive fixture. At
   run time, a provider that implements `PracticeCheckIDs()` has its ids compared with
   `Declared` before the walk; an empty set or a difference is a tool error. Go does not
   implement the method: its checks are not table-driven, and a hand-typed list would only
   repeat `Declared`.
8. **TypeScript's coverage manifest serves the rules.** Each rule is an entry whose id is the
   rule id, built from `Capability().Practices`, plus three non-coverage entries: the default
   test paths, the candidates left out with their reasons, and what is left to the agent.
   `Capability().Practices` stays the one source for the tool's coverage block, the manifest
   and the skill.

### Technical gaps the attack left open, decided here

- `PRAC-011` abstains when `fetch` is called with a spread argument, or when the options
  literal has a spread or any computed key (`["signal"]` included): it cannot read them. A
  method or getter named `signal` counts as present. The file-level guard covers top-level
  bindings named `fetch`, `window` and `globalThis`.
- `PRAC-013` fires when a variable declared inside the callback shadows the index: the rule
  does not resolve that binding (declared noise).
- `PRAC-014` does not see a parenthesized operand (`(process.env.X)!`) or a computed index that
  is not a string literal (`process.env[name]!`).
- `PRAC-009`: `import type` and type-only specifiers bind no value, so they do not count as an
  import of `useEffect` from `"react"`.

### Left at the spec's default (a product decision, not taken here)

- Which paths TypeScript classifies as `test` without `project.path_criticality` (open
  decision (e)). The defaults stay `*.test.ts(x)` and `*.spec.ts(x)`; the limit is declared in
  the coverage block and the manifest.

## The census, re-measured by the real rules

Four TypeScript projects (three Next.js apps, one Vite React app), copied to a scratch
directory; files analysed: corpus A 740, B 298, C 346, D 115. Counts are non-test / test,
classified by the provider's default test globs (no corpus has a `.codefit.yaml`). These are
the counts of record; the spec keeps the replica's counts beside them.

| rule | A | B | C | D |
|---|---|---|---|---|
| PRAC-003 | 160 / 155 | 0 / 0 | 12 / 13 | 2 / 0 |
| PRAC-009 | 0 / 0 | 0 / 0 | 0 / 0 | 1 / 0 |
| PRAC-010 | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |
| PRAC-011 | 8 / 0 | 60 / 0 | 2 / 0 | 0 / 0 |
| PRAC-012 | 1 / 0 | 0 / 1 | 13 / 0 | 0 / 0 |
| PRAC-013 | 19 / 0 | 2 / 0 | 14 / 0 | 1 / 0 |
| PRAC-014 | 1 / 0 | 1 / 0 | 0 / 0 | 0 / 0 |

The real rules agree with the replica everywhere but one cell: `PRAC-012` in B is 0 / 1, a
`.catch` handler whose block holds only a comment, which the spec flags and the replica did not
count. `PRAC-011`'s totals equal the replica's two rows added (no options plus literal options
without `signal`).

## Consequences

- `codefit-check-practices` measures TypeScript projects. It is still not run by
  `codefit-scan-all`; that is the dimension's closing slice.
- `codefit-scan-security` and `codefit-scan-all` answers are byte-identical to `32aec1e` for
  the four corpora and for this repository; Go's practices findings are byte-identical too.
  Go's practices response gains `skipped.oversize: []` and one sentence in `skipped.note`, so
  one finding fewer fits its budget on this repository.
- A hand-written file over 1 MiB, or a minified bundle saved as `.ts`, is not audited, and the
  response says so.
