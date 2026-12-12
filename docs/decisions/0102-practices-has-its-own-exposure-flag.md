# 0102 — Practices has its own exposure flag, and the standalone check never answers clean over nothing

Date: 2026-12-12
Status: accepted
Adds to [ADR 0064](0064-language-capability-and-exposure-registry.md) (capability and exposure
are declared, checkable facts behind one registry) and
[ADR 0065](0065-go-is-exposed-because-the-response-declares-what-it-lacks.md). Append-only;
neither is rewritten. Feature `phase3-practices`, slice S3 of
[the practices spec](../specs/practices-dimension.md), requirement R7 point 1.

## Context

`codefit-check-practices` runs a language's practices rules. It needs a resolver: given a
language name, which provider, if any, does it run? The registry's `Exposure` had three
flags, each naming the consumer it gates — `SecurityScan`, `SurfaceTools`, `InitDetect`.
None of them means "this language has practice rules".

The tempting reuse is `SecurityScan`: both tools take `{root, language}` and walk the
project. Measured on `main` at `27592c1`, it would be a false all-clear:

- TypeScript is exposed for security (`SecurityScan: true`), and its `AnalyzePractices` is a
  stub that returns `nil, nil` (`internal/providers/typescript/typescript.go`). Its
  `Capability().Practices.Declared` is empty.
- A practices tool resolving TypeScript through `SecurityScan` would walk every `.ts` file,
  call the stub on each, collect zero findings and answer a clean result — for a run that
  audited nothing. That is the worst answer an auditor can give, and the pre-code attack on
  the spec named it first (finding 1).

## Decision

- `Exposure` gains `PracticesCheck`, documented like the other three with the consumer it
  gates: `codefit-check-practices` (internal/mcp), and, at the dimension's closing step,
  codefit-scan-all's practices section.
- **Practices never rides on `SecurityScan`.** The tool resolves through
  `registry.ByName` and reads `PracticesCheck`; `registry.ExposedForPractices()` is the query
  that names the set.
- At this slice only Go sets it. Go declares four practices rules — `PRAC-001`, `PRAC-002`,
  `PRAC-003`, `PRAC-005` — and the tool runs exactly those, as they behave on `main`.
  TypeScript keeps it false.
- **A lock, not a convention.** `TestPracticesCheckRequiresDeclaredPracticesRules`
  (`internal/providers/registry/practices_exposure_test.go`) fails when an entry sets
  `PracticesCheck` while its provider's `Capability().Practices.Declared` is empty. Its
  positive control drives the real TypeScript entry with only the flag flipped and requires
  the check to name it.
- A registered language whose flag is false is **not** an error: the tool answers
  `measured: false` with the note "codefit has no practice rules for <language> yet". An
  unregistered language is an error (`unsupported language`), as in every other tool.

## Proof

- Mutation: TypeScript's `PracticesCheck` set to `true` in the table —
  `TestPracticesCheckRequiresDeclaredPracticesRules` fails naming `typescript`; restored, it
  passes.
- The snapshot `TestC5_ExposureSnapshot` freezes `PracticesCheck` per language (Go true,
  TypeScript false).
- In `internal/mcp`, `practicesExposed` is the one decision the handler and `deriveManifest`
  share. `TestPracticesExposed_FollowsPracticesCheckNotSecurityScan` copies the real Go entry
  with the two flags set apart; resolving through `SecurityScan` instead fails it (TC13). The
  TypeScript `measured: false` test does not catch that mutation on its own, because the
  defensive `len(Declared) > 0` half still refuses TypeScript — which is why the flag has a
  test of its own.

## Decisions the tool needed (technical gaps the spec left open)

The spec fixes the tool's contract (R7, R8 point 1); writing it met these questions, decided
here so the next reader does not have to rediscover them.

1. **Order of resolution.** The language resolves first (unregistered: error), then
   `.codefit.yaml` loads (present but invalid: error, as in every tool that reads it, ADR
   0101), and only then can the answer be `measured: false`. A broken config is therefore a
   tool error for TypeScript too, not a quiet "no rules yet".
2. **A run that analysed no file is `measured: false`**, not only one whose files all failed to
   parse (the spec's case): a scope whose every file carries the generated-code header ran no
   rule either. Its note gives both numbers. Score and counts are `null` in every
   `measured: false` answer; the note always ends "not a clean result".
3. **Generated files are opened, so they count as audited** in `scope` (the walk has to read
   the header to know), are named in `skipped.generated_files` (first 20, the rest counted in
   `generated_files_withheld`) and get no rule. Files under `testdata` are never opened and are
   not in `scope`; they are counted in `skipped.testdata`.
4. **A file that does not parse** is listed in `parse_incomplete` with the reason
   `parse_error` and the line of the first error (the Go provider's error carries it; the
   sensor reads it through a language-neutral interface). `parse_status_reported` stays false:
   the provider reports files it rejected, not files an error-recovering parser read in part,
   and the note says so. The shared ADR 0090 sentences describe a file read in part ("its
   findings cover only what the parser read"), which is false here — no rule ran on the file —
   so the practices response carries its own sentences in `scope.note` and
   `parse_status_note`. `ScopeBlock.Validate` still holds them to the count.
5. **The partial-scope note is practices' own**: the shared one speaks of `blocked`, and
   practices never blocks. The response has no `blocked` field at all.
6. **The baseline is read, never written**, and nothing is accepted: `baseline.MarkAccepted`
   applies to security findings only (ADR 0100), so `accepted` is always 0, a practices item
   acknowledged by hand is still reported and still counts, and each finding is `known` or
   `new` by fingerprint alone. An unreadable baseline is declared in `baseline_error` and marks
   nothing.
7. **`changed_files` is accepted**, making this the third tool that publishes it. The rule it
   joins (`TestOnlyTheScanningToolsAcceptChangedFiles`) protects pruning; this tool never
   writes the baseline, so a partial check cannot forget anything.
8. **The budget** reuses scan-all's `ResponseBudgetBytes` (40,000) and cuts by serialized
   bytes, rendering the longest prefix of the declared order that fits. Counts, score and the
   baseline block are computed before the cut.
9. **The coverage manifest** serves Go's four practices ids as deterministic, each claim
   saying `codefit-check-practices` runs it and `codefit-scan-all` does NOT (R7 point 9). A
   language whose flag is false keeps any declared id `not_covered` with the "not run"
   statement. The guard `TestCoverage_PracticesIDsAreDeterministicExactlyWhereCheckPracticesRunsThem`
   pins the one production importer of the sensor (`internal/mcp/practices.go`), so the day
   scan-all runs it the guard fails on purpose.
10. **The generated skill teaches the tool per language.** `internal/scaffold/skill.go` builds
    its text from the same two facts the resolver reads — the registry's `PracticesCheck` flag
    and the provider's declared practices rules — never from a list typed there. A project whose
    language has practice rules (Go) is told the rule ids, that `codefit-scan-all` does not run
    them, `changed_files` and `budget.withheld`; any other language is told codefit has no
    practice rules for it yet and the tool answers `measured: false`; every language is told a
    `measured: false` answer is not a clean result. Only a project whose language has practice
    rules gains the description's best-practice trigger, because the description decides
    whether the skill loads at all. The committed `.claude/skills/codefit/SKILL.md` is
    regenerated with it (`TestCommittedSkillMatchesRenderedSkill`), and
    `TestSkillTeachesPracticesPerLanguage` checks every registered language.

## Consequences

- A language becomes reachable for practices only by flipping this flag, and only while its
  provider declares rules. TypeScript's flag is set by the slice that writes its rules (S4).
- The defensive path stays in the handler too: an entry exposed for practices whose provider
  declares nothing is answered `measured: false`, never run, so even a lock bypassed by a
  hand-built table cannot produce a clean answer over zero rules.
