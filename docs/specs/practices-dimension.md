# Spec — The `practices` dimension (RF-05)

**Status:** draft · **Phase:** 3, thread H1 · **Target:** `v0.3.0` line (alphas on the way;
the MINOR lands only when Phase 3 is complete)

**Revision 2026-12-12.** Corrected after an adversarial pass over this spec, before the
remaining slices are coded. Every claim the pass made was checked against the code on
`main` at `0742b5b` first; the verdicts and what each one changed are in
[Corrections from the pre-code attack](#corrections-from-the-pre-code-attack). The Go rule
set chosen afterwards from primary sources and a census is in
[The Go rule set](#the-go-rule-set). Like every spec in `docs/specs/`, this is a design
contract: it states what the slices must do, not what has shipped. Facts about the code
below are premises, quoted with the commit they were read at.

**Revision 2026-12-12, slice S4 (TypeScript).** Corrected again before the TypeScript rules are
coded, after a second adversarial pass aimed at slice S4. Every finding was re-read against
`main` at `32aec1e` first; the verdicts are in
[Corrections from the S4 attack](#corrections-from-the-s4-attack). The TypeScript rule set the
owner decided is in [The TypeScript rule set](#the-typescript-rule-set). Requirements added for
S4 are marked **(S4)** in R1, R2, R3, R7, R8, R10 and the new R11; their test-contract entries
are tagged **[S4]**. Line references in the S4 additions are to `32aec1e`.

A dimension, per [ADR 0016](../decisions/0016-dimension-lifecycle-standalone-then-wired-to-scan-all.md):
a **sensor + its rules + a permanent standalone MCP tool** (`codefit-check-practices`),
developed standalone until complete, whose mandatory close is being wired into `scan-all`.

## What this thread actually is

It is not "add a sensor to run rules that already exist". The rules that exist do not meet
the project's own doctrine, and one of them is a **false affirmation** — the class of defect
this whole tool exists to catch in other people's code.

`internal/providers/golang/practices.go`, five rules, all emitted at `Confidence: 1.0` with
no `Probabilistic` flag — every one an affirmation:

| id | what its message CLAIMS | what the code CHECKS |
|---|---|---|
| PRAC-004 | "started without a visible WaitGroup or channel to synchronize it" | **every `go` statement.** No WaitGroup/errgroup/channel detection exists in the file |
| PRAC-001 | "**Possibly** ignored error" | last LHS is `_` and RHS is a call — and it says "possibly" at certainty 1.0 |
| PRAC-003 | "interface{}/any discards type information" | every empty interface, including generic constraints and variadic sinks where `any` is idiomatic |
| PRAC-005 | "library code should return errors instead" | any `panic` outside a `_test.go` file — it does not distinguish a library from a `main` |
| PRAC-002 | defer governed by a loop | matches its claim |

PRAC-004 asserts a fact it never established. ADR 0017 forbids exactly this. Shipping it
would make codefit an auditor that does the thing it audits for.

> **Correction (S2, measured against the real parser — this table's PRAC-003 row was wrong).**
> The row above says the rule fires on "generic constraints and variadic sinks where `any` is
> idiomatic". It did not. **`any` is a predeclared identifier, not a keyword**, so it parses
> as an `*ast.Ident` and never as an `*ast.InterfaceType` — and `*ast.InterfaceType` was the
> only case the rule matched. Before S2 the rule **never fired on the `any` spelling at all**,
> in any position; only the `interface{}` spellings fired.
>
> This inverts the diagnosis for that one rule. The defect was not only over-firing on
> idiomatic positions — the message "interface{}/any discards type information" was also
> claiming a coverage the code did not have, which is the same R1 violation pointing the
> other way. So S2 did both: it excluded the idiomatic positions **and** taught the rule to
> recognise `any` in a type position, guarded by a file-scoped check that the file has not
> redeclared `any`. PRAC-003 is therefore the one rule in this thread that ends up firing
> **more** than before, which is not what "the rules audit" sounds like and is why it is
> written down here rather than left to the ADR. Details and declared limits: ADR 0056.
>
> The rest of the table held up against the parser. Left uncorrected above so the original
> reasoning stays legible.

## Corrections from the pre-code attack

The pass returned 13 findings. Each was re-read against `main` at `0742b5b` before anything
here changed. A refuted finding changed nothing; a finding the reading could not settle is
written as an open point with what would settle it.

| # | finding (short) | verdict | evidence | corrected in |
|---|---|---|---|---|
| 1 | the tool as written can answer "clean" with zero rules run | CONFIRMED | `internal/providers/typescript/typescript.go:192-194` returns `nil, nil`; `internal/config/config.go:69` `Practices` is a bare `SensorToggle`; R7 said nothing about a run that audits nothing | R7, TC9–TC12 |
| 1b | practices has no exposure flag of its own | CONFIRMED | `internal/providers/registry/registry.go:21-25` has `SecurityScan`, `SurfaceTools`, `InitDetect` only | R7, TC13 |
| 2a | stale premise: "Go is unreachable through MCP" | CONFIRMED | `registry.go:56` exposes Go with `SecurityScan: true`; ADR 0065 | Out of scope (rewritten), R7 |
| 2b | stale premise: "`ScoreWeights` is never read" | CONFIRMED | `internal/mcp/scanall.go:784-794` reads `cfg.Report.ScoreWeights` through `scoring.ResolveWeights` | R6 |
| 2c | stale premise: one fingerprint-stamping boundary | CONFIRMED | `internal/sensors/security/security.go:392` and `internal/sensors/db/db.go:685` each have their own `stampFingerprints` | R3 |
| 2d | the coverage manifest must say what runs the rules | CONFIRMED | `internal/mcp/scan.go:405-435` serves declared practices ids as `not_covered`; the guard `TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices` fails on purpose the day production code calls `AnalyzePractices` | R7, slice S3 |
| 3 | at the closing step a partial user `score_weights` becomes a hard error and `score.global` moves | CONFIRMED | `scanall.go:806-811` (error when the user map misses a measured dimension); `internal/core/scoring/scoring.go:108-131` (`Compute` averages over measured dimensions only) | R6, Open decision (c) |
| 4 | no response budget for practices; a flood keeps scan-all over budget, the baseline is never saved and endpoints are withheld first | CONFIRMED | `internal/mcp/scanall_budget.go:42-62` withholds endpoints only and governs "the ENDPOINT LISTS only" (`:194-196`); `scanall.go:583-587` saves the baseline only when the response fits | R8, TC14–TC16 |
| 5 | test contract #4 (accept round trip) cannot be met in S3 | CONFIRMED | `internal/core/baseline/baseline.go:663-674` refuses a fingerprint not already in the baseline; the only writer of observed findings is scan-all (`scanall.go:584`); `codefit-baseline-record-verdict` can create an item, but only for a surface item it re-analyses (`internal/mcp/recordverdict.go:107-124`), never for a finding; the other `Save` calls in `internal/mcp/baseline.go` change existing items or authz helpers | R9, TC20 moved to the closing step |
| 6 | the `TestOwnedCategories_NoOverlap` / `registeredSensors()` lock does not exist | **REFUTED** | it exists at `internal/mcp/scope_test.go:16-35` | nothing (R5 stands) |
| 7 | prune re-scans security only, so practices items could never be pruned | CONFIRMED | `internal/mcp/baseline.go:740-765`: `runSecurity` then `securityScope`; items of any other category are skipped | R9, TC21 |
| 8 | path criticality does nothing without `.codefit.yaml`; the mode is a security key | CONFIRMED | `config.LoadOptional` returns `nil` when the file is absent (`internal/config/config.go:193-197`); `applyCriticality` returns early on `nil` (`security.go:535-538`); `DefaultPathCriticality()` has one production caller, `internal/scaffold/detect.go:213`; `TestSeverityMode` reads `Sensors.Security.TestSeverity` (`internal/config/paths.go:54-65`). PRAC-005 is `medium` and fires in test files of non-`main` packages (`practices.go:55-59`) | R2, TC17–TC18 |
| 9 | one unparsable file aborts the whole scan | CONFIRMED | Go `parse` returns the `go/parser` error (`internal/providers/golang/parse.go:21-27`); the walk returns any per-file error (`security.go:173-176`) and the run fails (`security.go:198-199`) | R7, TC19 |
| 10 | per-rule severity underspecified | CONFIRMED (spec content) | the old "Out of scope" bullet and slice S5 named the key only; `SensorToggle`'s own doc forbids adding sensor-specific knobs to it (`config.go:73-87`); the config is strict (ADR 0101), so `sensors.practices.rules` is a load error today | R10, TC22–TC25 |
| 11 | no non-coverage per rule, no census, no documentation blast radius | CONFIRMED (spec content) | the old spec had none of the three. Forms the pass named, re-checked: `_ = f()` and a bare call are not `AssignStmt` with two LHS (`practices.go:89-99`); a user-defined `panic` matches by name (`practices.go:230-233`); a loop built with `goto` is not a `ForStmt`/`RangeStmt` (`practices.go:264`); generated files are not skipped (no `Code generated` check in production code; the walk skips only `.git`, `vendor`, `node_modules`, `dist`, `bin`, `.codefit`, `security.go:102-105`) | [The Go rule set](#the-go-rule-set), [Slicing](#slicing) |
| 12 | identical lines share one fingerprint | CONFIRMED, inherited | identity is `dimension/ID` + file + line text (`security.go:392-401`); `observedFrom` keeps the first of equal fingerprints (`internal/mcp/baseline.go:364-366`) | [Inherited limits](#inherited-limits-declared-not-fixed-here) |
| 13 | `root` not validated; symlinked files read; other languages' files skipped without notice | CONFIRMED, inherited | `runSecurity` passes `root` straight to the walk (`internal/mcp/scan.go:153-165`); a symlink to a file is not a directory, so its target is read with `os.ReadFile` (`security.go:139-160`); files whose extension the provider does not declare are skipped without a count (`security.go:145-147`) | [Inherited limits](#inherited-limits-declared-not-fixed-here) |

Two more facts surfaced while checking, and are corrected here too:

- The census below excluded `testdata` directories, as the Go tool does (`go help packages`:
  directories named `testdata` are ignored). The sensor walk does not skip them
  (`security.go:102-105`). R7 settles which one practices follows.
- A code comment in `internal/mcp/scanall.go:1129-1130` still said Go is "registered-but-unexposed
  … (go today)". It was stale like the spec premise was; it was outside this spec and was
  corrected with the S3 code. *(S4 re-check, `32aec1e`: `internal/mcp/scanall.go` no longer
  holds "(go today)" nor "registered-but-unexposed"; done.)*

## Corrections from the S4 attack

The second pass (aimed at slice S4) returned two blockers (B1, B2), thirteen fix-in-spec
findings (F1–F13) and four advisories (A1–A4). An earlier pass over this same spec contained a
false claim (finding 6 above), so each finding was re-read against `main` at `32aec1e` before
anything changed. Where a claim was probed rather than read, the probe ran on a `git archive`
copy of `32aec1e` in a scratch directory, never in the repository.

| # | finding (short) | verdict | evidence at `32aec1e` | corrected in |
|---|---|---|---|---|
| B1 | the sensor learns that a file did not parse only from an error, and the TypeScript parser never returns one, so a partly-parsed file counts as analysed and clean while `codefit-scan-security` names it | CONFIRMED | `internal/sensors/practices/practices.go:172-178` (only an error marks a file); `internal/providers/typescript/typescript.go:100-110` (`parseTree` errors only when the parser itself fails; ADR 0089: the parser "never fails" on a form it does not accept); the parse marks are read only by `parseStatusOf`, reached only through `AnalyzeFile` (`typescript.go:172-189`), which returns security findings, not practices ones | R7 point 6, TC31 |
| B2 | TypeScript serves a hand-written coverage manifest with `ts.*` ids, so the practices coverage guard cannot see a TypeScript practices entry | CONFIRMED | `internal/mcp/scan.go:265-275` serves a hand-written `CoverageManifest()` unchanged and calls `deriveManifest` only without one; the guard (`internal/mcp/coverage_practices_guard_test.go:137-200`) checks `deriveManifest`, which TypeScript never serves, and matches served index ids against `Declared` — a `ts.*` id never equals a `PRAC-` id, so the served-manifest half passes vacuously | R7 point 9, TC39 |
| F1 | a rule-load failure would be reported as "every file failed to parse" | CONFIRMED, mechanism changed | any error from `AnalyzePractices` becomes `parse_error` (`practices.go:172-177`) and the run is answered "Every auditable file in scope failed to parse" (`internal/mcp/practices.go:253-254`). With hand-written checks there is no rule file to load, but any provider error that is not a parse failure takes the same path | R7 point 6, TC30 |
| F2 | an empty rule directory compiles to zero rules and answers measured and clean | CONFIRMED for YAML, superseded | `ruleengine.LoadFS` over a directory with no `.yaml` returns no rule and no error (`internal/core/ruleengine/loader.go:29-60`); `practicesExposed` checks `Declared`, never what runs (`internal/mcp/practices.go:156-158`). The hand-written twin is an empty or drifted check table | R7 point 12, TC28, TC29 |
| F3 | `patterns` with `pattern`, and `pattern-either` with `pattern`, load and are silently ignored | CONFIRMED | `internal/core/ruleengine/engine.go:223-245` (`pattern` wins; `either` is read only when `pattern` is nil); the `Patterns` field (`internal/core/ruleengine/ruleengine.go:19`) is decoded and consumed nowhere in `engine.go` | [Out of scope](#out-of-scope-stated) (affects the shipped security rules; the owner's decision) |
| F4 | YAML-only cannot deliver several of the decided rules | CONFIRMED | patterns are parsed as `pattern.ts` with the `.ts` grammar (`typescript.go:141-146`); probe: the pattern `<$E key={$I} />` is rejected at compile ("does not parse"); no negated containment, no general ellipsis, exact arity (`internal/core/ruleengine/matcher.go:124-135`) | mechanism: hand-written checks (R7 point 12, [The TypeScript rule set](#the-typescript-rule-set)) |
| F5 | forms with comments or whitespace are invisible to the engine | CHANGED | comments CONFIRMED by probe: against `fetch($U)`, `fetch(u)` hits, `fetch(/* c */ u)` and `fetch(u /* c */)` do not (a comment is a named child, and arity is exact, `matcher.go:135`; leaves compare text exactly, `matcher.go:124-125`). Whitespace NOT reproduced: `fetch( u )` and a call spread over three lines with a trailing comma both hit | Out of scope for the security rules (owner); every S4 check carries a comment fixture (TC44) |
| F6 | TypeScript's default test paths miss `__tests__/**`, `*-spec.ts`, stories, cypress, mocks | CONFIRMED | `typescript.go:77-83` lists `**/*.test.ts`, `**/*.test.tsx`, `**/*.spec.ts`, `**/*.spec.tsx` only | R2 point 4, [Open decision (e)](#open-decisions-owner) |
| F7 | the skips are Go's: `.d.ts`, `.next` and generated TypeScript are audited, and the response's `testdata` note is false for TypeScript | CONFIRMED | `practices.go:46-55` (`testdata`, the shared skip set); `.d.ts` ends in `.ts`, so the extension check admits it (`practices.go:149`); `.next` is not in the skip set; TypeScript implements no generated-file detector; the response notes speak of `testdata` and of "the language's own tooling" (`internal/mcp/practices.go:246-247`, `:362-366`) | R7 point 7, TC34 |
| F8 | `.js/.jsx/.mjs/.cjs/.mts/.cts` are lumped into `other_extension` | CONFIRMED | `practices.go:149-151` | R7 point 10, TC35 |
| F9 | the id namespace and R10's vocabulary are undefined across languages; the loader accepts any dimension and `critical` in a practices directory | CONFIRMED | `loader.go:118-148` accepts every dimension and `critical`; probe: a `critical` practices rule compiles. Moot for the loader (S4 writes no YAML); the id space and R10 across languages are not | R10, R11 |
| F10 | `fitPractices` answers over budget silently when the fixed part alone exceeds it | CONFIRMED | `internal/mcp/practices.go:454-486`: `render(0)` is never compared with the budget, so `lo = 0` is returned even when it does not fit, and the note says only that findings "did not fit". Sizes reported by the pass (Go fixed part 8,988 B, of which limits 5,222 B) were not re-measured here | R8 point 3, TC37, TC38 |
| F11 | several hits of one rule on one line share a fingerprint | CONFIRMED | identity is `dimension/ID` + file + the text of the line (`practices.go:291-296`) | R3, [Inherited limits](#inherited-limits-declared-not-fixed-here), TC43 |
| F12 | tests that rely on TypeScript having no practice rules break, or stop testing anything, once it has some | CONFIRMED | `internal/mcp/checkpractices_test.go:129-152`; `internal/providers/registry/practices_exposure_test.go:41-57` (its precondition fails the day TypeScript declares a rule) and `:59-70` (`TestExposedForPractices_IsExactlyGo`); `internal/providers/registry/exposure_test.go:33-34`; `internal/scaffold/skill_practices_test.go:52-60` (the "no rules" branch loses its only language); the comment at `internal/mcp/config_strict_test.go:42-44` | [Slicing](#slicing) S4, TC42 |
| F13 | stale premises in the spec | CONFIRMED | R7 said the tool constant is "unregistered" (registered at `internal/mcp/server.go:162`); R5 cited `scope_test.go:16-28` / `:33` (now `:24` / `:36`); R7 point 7 said the Go provider's parse cannot see the generated header (S3 added `internal/providers/golang/generated.go:22-29`); R7 point 9 named the S3 guard by its old name; `internal/providers/registry/registry.go:66-68` says Go declares four practices rules (seven, `internal/providers/golang/capability.go:63`) — outside this spec, assigned to the S4 code | fixed in place (R5, R7); `registry.go` in the [Slicing](#slicing) S4 row |
| A1 | analysis cost grows faster than file size, with no per-file bound | CHANGED | the pass timed parse **plus security** on one-line input (20 KB 0.39 s, 100 KB 7.3 s, 300 KB 59.8 s). Parse alone, measured here on `32aec1e` through the provider's `parseTree`, grows linearly: a real 92 KB fixture repeated to 1.0 MB parsed in 0.27 s and to 2.0 MB in 0.54 s; a 41 KB `.tsx` fixture repeated to 1.0 MB in 0.40 s and 2.0 MB in 0.82 s; a single 100 KB line in 0.16 s. The superlinear part is in the security matching, not in the parser | R7 point 11, TC36 |
| A2 | `pattern-not` cannot use the base pattern's bindings | CONFIRMED, moot for S4 | `engine.go:206` matches `pattern-not` with a fresh empty binding map | nothing (no YAML in S4) |
| A3 | object-subset matching backtracks | CONFIRMED by reading, moot for S4 | `matcher.go:340-380` (`assign` recurses over every member for every pattern element); not timed here | nothing (security engine; backlog) |
| A4 | `root` not validated, symlinked files read | CONFIRMED, inherited | `practices.go:131` walks `ctx.ProjectRoot` as given; `practices.go:160` reads a symlinked file's target | already in [Inherited limits](#inherited-limits-declared-not-fixed-here) |

Found while building S4, and decided there (technical gaps; ADR 0105):

- The fingerprint stamp split the whole file once per finding (cost findings × size): about
  10 s on a dense 1 MiB file. It now splits once per file; the identity formula is unchanged
  (R7 point 11).
- `PRAC-011` could not read a spread argument or a computed key in the options literal; it now
  abstains on both, and a method or getter named `signal` counts as present
  ([PRAC-011](#prac-011--fetch-with-no-signal)).
- The differential against `32aec1e` found Go's `skipped.note` changed by one character (";"
  became ".") when its sentences moved into the Go walk policy; restored, and pinned by a test.
- Go does not implement `PracticeCheckIDs()` (R7 point 12 requires it only of a provider that
  implements it): its checks are not table-driven, and a hand-typed list would only repeat
  `Declared`.

## R1 — A practices rule affirms only what it checked

The dimension stays **deterministic**, as RF-05 and the PRD tool table declare — no
`codefit-surface-practices` family. That is the right call: `any` is present or it is not,
`console.log` is there or it is not, an async function has a catch or it does not. These are
decidable by shape.

The consequence is a rule-level bar, applied to every rule this thread ships or keeps:

**A rule's message may state only what its code established.** A rule that cannot check what
its message claims has two honest outcomes — teach it to check, or drop it. There is no third
one, and "soften the wording to match the weaker check" is not an escape: a finding nobody
can act on is noise, and noise in an affirmation channel is worse than silence.

Applied to what exists: PRAC-004 either detects synchronization or goes. PRAC-003 either
excludes the idiomatic positions (generic constraints, variadic parameters, marker
interfaces) or goes. PRAC-001 drops "Possibly" and narrows to what it can prove, or goes.
PRAC-005 stops hardcoding `_test.go`.

Each decision is recorded, including the drops. A rule removed for being unsound is a
coverage fact and belongs in the manifest, exactly as `DB-012` and `DW-022` are recorded as
permanently not covered.

**(S4) A message states a fact, never a verdict.** codefit is impartial: it states what it
checked and what it cannot see; the agent using the tool has the project's context and judges
(owner, 2026-12-12). Every TypeScript message is written as the fact the check established and,
where the check cannot see something that would change the reading (the receiver's type, a
check elsewhere in the file, a `Request` carrying its own signal), the message says so. The
examples in the first paragraph of this section predate the TypeScript decision: `console.log`
is not a TypeScript rule (see [Candidates left out](#candidates-left-out-with-their-reason)).

## R2 — Test-path handling goes through the machinery that already exists, and works without a config file

No rule carries its own notion of a test file: the practices sensor applies path
criticality on the way out, like the security sensor (RF-10). Three corrections to how:

1. **Without `.codefit.yaml` the practices sensor still classifies paths.** Today a missing
   file means `cfg == nil` and no criticality at all, for security as well (finding 8). For
   practices that would leave PRAC-005 at `medium` on every test helper of a library. When
   no config file exists, the practices sensor classifies paths with the provider's own
   `DefaultPathCriticality()` — the same globs `codefit init` writes (`**/*_test.go` is test
   for Go). A config file that sets `project.path_criticality` wins. The response states
   which source classified the paths (`config` or `provider defaults`). The security sensor
   keeps its current behaviour; that it differs is declared in the response coverage, and
   aligning security is not part of this thread.
2. **The test mode is not read from `sensors.security.test_severity`.** That key belongs to
   the security sensor and its consequence text speaks of blocking, which practices never
   does. Until slice S5 adds practices' own config, practices applies the RF-10 default:
   a finding on a `test` or `example` path is forced to `info`. S5 decides whether practices
   gets its own `test_severity` (R10).
3. **This extends criticality past the security sensor**, which
   [ADR 0070](../decisions/0070-path-criticality-is-configurable-and-reaches-only-the-security-sensor.md)
   records as its only reach. ADRs are append-only: the new reach is recorded in a new ADR
   written with the S3 code, and ADR 0070 is not edited.
4. **(S4) TypeScript's default test globs are a declared limit until Open decision (e).**
   TypeScript's `DefaultPathCriticality()` classifies `**/*.test.ts`, `**/*.test.tsx`,
   `**/*.spec.ts` and `**/*.spec.tsx` as `test` (`internal/providers/typescript/typescript.go:77-83`).
   Files under `__tests__/`, named `*-spec.ts`, `*.stories.tsx`, `*.cy.ts`, or under `cypress/`
   or `__mocks__/` are not classified `test` by those globs. Until the owner decides
   [(e)](#open-decisions-owner), the shared defaults do not change in S4: a practices finding in
   those paths keeps its natural severity, and TypeScript's practices coverage declares it as a
   limit (the globs that classify `test`, and the common test locations they miss). A project
   whose `.codefit.yaml` sets `project.path_criticality` is classified by its own globs (R2
   point 1).

## R3 — Findings without a fingerprint never reach the baseline

`observedFrom` (`internal/mcp/baseline.go:360-379`) drops any observation whose `FP` is
empty, and files every finding under the category `string(f.Dimension)` — `practices` for
this dimension. Practices findings get no fingerprint from the provider, so **wiring the
sensor without stamping would produce a dimension the baseline silently cannot track** —
every run reporting the same findings as new, forever, with `baseline-accept` unable to hold
them.

The practices sensor stamps fingerprints. There is no single stamping boundary to join:
the security sensor and the DB sensor each own one (finding 2c), with different identity
inputs. Practices uses the security sensor's finding identity —
`findings.Fingerprint(dimension + "/" + ID, file, text of the finding's line)` — so two rules
on one line never share an identity. Whether the helper is shared or copied is an
implementation choice; the identity formula is not. The limit that identity inherits is
declared under [Inherited limits](#inherited-limits-declared-not-fixed-here).

**(S4) Several hits of one rule on one line share one identity.** The formula has the line's
text, not a column, so two `any` annotations on one line, or every hit in a minified one-line
file, get one fingerprint, and the baseline keeps one item for them. The response still lists
and counts every hit; only the baseline identity collapses. Declared, not fixed in S4 (TC43
pins it so a change is deliberate).

## R4 — Practices is not endpoint-shaped

`AggregateEndpoints` anchors only on `idor`/`authz` surface items and bins findings onto the
nearest preceding anchor, defaulting to line 0 = module scope. A practices finding in a file
with no handler would become an `EndpointReport` at line 0 and land in the **actionable**
bucket at the top of the sort order — a `console.log` presented with the same weight as a
missing ownership check.

ADR 0016 settled this: a non-endpoint dimension gets **its own section**, never the
endpoint-centric bucketing. Practices follows the DB precedent — its own section in
`ScanAllResponse`, `omitempty`, absent entirely when the sensor did not run.

## R5 — The dimension declares its categories, and the disjointness lock knows it exists

`OwnedCategories()` returns the dimension string, `practices`. The enforcement test
`TestOwnedCategories_NoOverlap` (`internal/mcp/scope_test.go:36` at `32aec1e`; `:33` when first
written) iterates the hand-maintained `registeredSensors()` list (`scope_test.go:24` at
`32aec1e`), which lists the practices sensor since S3, and whose own comment records that a sensor
added without being listed there is the one gap Go cannot close automatically. **Registering
the practices sensor in that list is part of S3, not a follow-up** — an unregistered sensor
is exactly how a category silently escapes baseline scope.

## R6 — The weight re-balance, and what the closing step does to the score

`practices` is a dimension of its own, with its own weight. Approved: **complexity 15 → 10,
practices 5**, keeping the sum at 100. On `main` at `0742b5b`, `scoring.DefaultWeights()`
already carries those numbers (`internal/core/scoring/scoring.go:46-55`); slice S1 needs
nothing more from this spec.

It carries the smallest weight by doctrine. codefit's rector principle is that it audits what
the developer never sees; `any`, `console.log` and a missing catch are the *most* visible
things in normal development — a linter flags them in the editor. That the dimension exists is
right; that it should weigh like `db` is not.

The re-balance moved no score produced at the time, because `Compute` accumulates
`totalWeight` only over measured dimensions and neither `complexity` nor `practices` is
measured. The old R6 also declared that `cfg.Report.ScoreWeights` "is never read". That
premise is **false** (finding 2b): scan-all resolves the weights from the user map when one
is set (`scanall.go:784-794`). The declared limit that rested on it is withdrawn, and the
conclusion "the re-balance moves no score" is restated with its real boundary: it holds
only while `practices` is unmeasured.

**What the closing step changes (requirement for the DoD slice).**

- `by_dimension.practices` goes from `null` to a number on every scan-all run where the
  practices sensor ran, and `score.global` moves for existing users. Example: a project
  whose security score is 100 and whose practices score is 60 has `global` 100 today and
  `(35·100 + 5·60) / 40 = 95` after the closing step (integer division as in `Compute`). The
  release notes of the version that wires it say so (S6 of the feature).
- **A user `score_weights` map that does not name `practices`** makes every scan-all that
  measures practices fail with the config error at `scanall.go:806-811`, today's behaviour
  for any measured dimension missing from a user map. Whether that stays an error or becomes
  "practices not weighted" with a note is **Open decision (c)**; every requirement and test
  that depends on it is marked. A map that already names `practices` is valid today
  (validation checks only the sum, `internal/config/validate.go:112-120`).
- Whether practices runs by default in scan-all is **Open decision (b)**; the score moves
  only for the users it runs for.

## R7 — The tool is standalone and permanent, and never answers clean for a run that audited nothing

`codefit-check-practices` — its constant is in `internal/mcp/mcp.go:12`. When this spec was
first written it was unregistered; S3 registered it (`internal/mcp/server.go:162` at `32aec1e`).
Input `{root, language, changed_files?}`, honouring layer 0 like every other scanning tool,
and returning the scope block on the same contract.

**(S4) TypeScript joins at slice S4.** The S4 points below are additions; Go's behaviour under
each existing point is unchanged by S4 (TC33). Where a point says "the provider declares", the
declaration is an optional provider interface resolved by type assertion, as `FileAnalyzer`,
`QueryExtractor` and `GeneratedFileDetector` already are: a provider that does not implement it
keeps today's behaviour.

**Decided by the owner (2026-12-12): the tool ships at slice S3 for Go only.** It is not held
until the TypeScript rules exist. A language whose provider declares no practices rules
answers `measured: false`, with a note saying there are no practice rules for that language
yet.

Requirements:

1. **Exposure of its own.** The registry `Exposure` gains a practices flag (named
   `PracticesCheck` in this spec), documented like the other three with the consumer it
   gates: `codefit-check-practices`, and at the closing step scan-all's practices section.
   Practices never rides on `SecurityScan`. At S3 only Go sets it. A lock test fails when an
   entry sets the flag while its provider's `Capability().Practices.Declared` is empty. The
   flag is a decision recorded in a new ADR written with the S3 code (ADR 0064 is not edited).
   **(S4)** TypeScript sets it in the same change that gives its provider a non-empty check set
   (point 12), never before.
2. **Language resolution.** An unregistered language is an error, worded like the other tools'
   (`unsupported language`). A registered language whose `PracticesCheck` is false — TypeScript
   at S3 — answers `measured: false` with the note "codefit has no practice rules for
   <language> yet", never an empty clean result.
3. **`measured: false`, each case with its own note**, never a clean result with zero
   findings:
   - the language has no practices rules (point 2);
   - nothing auditable was found: no file with the provider's extensions under `root`, or
     `changed_files` named none of them — the note says which;
   - the dimension is switched off: `sensors.practices.enabled: false` in `.codefit.yaml` —
     the note names that key;
   - every auditable file failed to parse (point 6).
   An unset `enabled` means on for this tool, which the caller invoked explicitly.

   **(S4) For TypeScript a `measured: true` answer is impossible when no check ran, when the
   file set was empty, or when only files that could not be analysed were found.** Concretely:
   - *no check ran*: a provider exposed for practices whose run-time check set is empty, or
     differs from `Declared`, is a **tool error** before the walk, never an answer (point 12);
   - *the file set was empty*: no `.ts`/`.tsx` file under `root` (a project of only `.js` files
     included — they are counted, point 10), or `changed_files` named none: `measured: false`
     with the existing notes;
   - *only files that could not be analysed*: every file in scope was skipped by the provider's
     declared policy (declaration files, the build directory, generated files — point 7), was
     over the per-file bound (point 11), or failed to parse outright: `measured: false`, and the
     note gives each count. A file is *analysed* only when the provider's checks ran over its
     tree; a TypeScript file read in part is analysed (point 6), a skipped or oversize file
     is not.

   The `measured` decision reads one count, `Analysed`, which only the branch that ran the
   checks increments (TC32: every case above, with the mutation "count skipped and
   oversize files as analysed").
4. **Every response carries the provider's practices coverage**, measured or not: the
   declared rule ids, the excluded rules with their reason (PRAC-004 for Go), the per-rule
   limits, the source that classified test paths (R2), and — once S5 ships — the rules
   switched off by config. The block is built from `Capability().Practices`, never from a
   hand-written list in `internal/mcp`.
5. **The baseline is read, never written.** Like `codefit-scan-security`, the tool marks
   findings against `.codefit-baseline` (known / new / accepted) when the file exists and
   never saves it. Only scan-all writes observed items (finding 5); practices items reach the
   baseline at the closing step.
6. **A file that does not parse is recorded, not fatal.** The run continues; the file is
   listed with its reason in the same shape scan responses already use for files the parser
   did not read whole ([ADR 0090](../decisions/0090-scan-responses-name-the-files-the-parser-did-not-read-whole.md)),
   and the rules that ran say they did not run on it. The security sensor's abort-on-error
   behaviour is not changed by this thread.

   **(S4) A provider whose parser recovers from errors reports the parse status per file.**
   TypeScript's parser never fails on a form its grammar does not accept: it returns a tree
   with the damage marked in it (ADR 0089), so the error-only path above
   (`internal/sensors/practices/practices.go:172-178`) would count a file read in part as
   analysed and clean while `codefit-scan-security` lists the same file (B1). Requirements:
   - A new optional provider interface (named `PracticesFileAnalyzer` in this spec) returns,
     from ONE parse, the practices findings and the `findings.ParseStatus` of that same tree —
     the contract `providers.FileAnalyzer` keeps for security (ADR 0089 D1, "one parse, one
     truth"). `FileAnalyzer` itself is not reused: its `Findings` are the security findings and
     calling it would run the security rules. The TypeScript provider implements the new
     interface with `parseTree` and `parseStatusOf`, the same code `AnalyzeFile` uses, and its
     `AnalyzePractices` returns exactly the same findings in the same order (a test pins it,
     as ADR 0089 pins the security pair).
   - The sensor uses the interface when the provider implements it. A file whose status is
     incomplete **keeps its findings** and is listed in `parse_incomplete` with the provider's
     reason (`stopped:<reason>`, `error_root`, `error_node`, `missing_node`, `error_flag`) and
     first line — the behaviour of `codefit-scan-security` (ADR 0090). It counts as analysed
     and in the score, and is **never counted as clean**: the scope note carries the ADR 0090
     sentence ("from the listed line on, a missing finding is not evidence of a clean file"),
     adapted to practices (no `blocked`, no surface).
   - `parse_status_reported` is true only when the provider implements the interface **and**
     at least one file was analysed, as ADR 0090 defines it. For Go it stays false with the S3
     note (Go reports rejected files, not files read in part).
   - **An error from the interface is a tool error**, never a parse failure: the error-recovering
     parser reports damage through the status, so an error means the provider could not run at
     all. It fails the run with the error and is never answered "every auditable file in scope
     failed to parse" (F1, TC30). The error-is-a-parse-failure path stays for a provider that
     does not implement the interface (Go), whose `AnalyzePractices` errors only on a parse
     failure.
   - The parse status of a practices run is not cached; practices has no cache.
   - When every analysed file was read only in part, the answer stays `measured: true` (the
     checks ran and their findings are facts), and the parse note says that no file in scope
     was read whole. *(Spec default; it mirrors `codefit-scan-security`. Making it
     `measured: false` would drop findings the checks did produce.)*
7. **Files that are not the developer's source are not audited, by a policy the provider
   declares.** **(S4)** The skip policy moves out of the sensor, where it is Go's today
   (`practices.go:46-55`), into an optional provider interface (named `PracticesWalkPolicy`
   here) that declares: directory names to skip and count, file-name suffixes to skip and
   count, whether the provider detects generated files, and the one-sentence note the response
   shows for that language. The sensor keeps the shared never-walked set (`.git`, `vendor`,
   `node_modules`, `dist`, `bin`, `.codefit`). **Every skip the policy adds is counted in the
   response, by kind, and the opened-but-skipped kinds name their files (capped, R8 point 3).**
   - **Go** (unchanged from S3): `testdata` directories (`go help packages`) and files carrying
     the generated-code header, detected by `internal/providers/golang/generated.go:22-29`
     (`go/ast.IsGenerated` over a header-only parse with `parser.ParseComments`; the shared
     parse is untouched). The premise this point used to state — "the provider's `parse` does
     not set it today, `parse.go:23`" — was true at `0742b5b` and was resolved in S3 by that
     separate header parse.
   - **TypeScript (S4):**
     - *declaration files*, any name ending in `.d.ts`. Source: the TypeScript handbook, "Type
       Declarations": "`.d.ts` files are _declaration_ files that contain _only_ type
       information."
       (https://www.typescriptlang.org/docs/handbook/2/type-declarations.html); GitHub Linguist
       also classifies `(.*?)\.d\.ts$` as vendored (`lib/linguist/vendor.yml`,
       https://github.com/github-linguist/linguist). Consequence, declared in PRAC-003's limits:
       an `any` written in a hand-made `.d.ts` is not seen.
     - *the build directory* `.next`, at any depth. Source: Next.js `distDir`: "Set a custom
       build directory to use instead of the default .next directory."
       (https://nextjs.org/docs/app/api-reference/config/next-config-js/distDir), and Next.js
       generates TypeScript there: "Next.js will generate a link definition in `.next/types`"
       (https://nextjs.org/docs/app/api-reference/config/typescript). A custom `distDir` is not
       seen (declared). Vite's default output, `dist` ("**Default:** `dist`",
       https://vite.dev/config/build-options), is already in the shared set. No other build
       directory is added: none was found documented as holding `.ts` output.
     - *generated files*: a file with a line matching `^// Code generated .* DO NOT EDIT\.$`
       before its first token that is not a comment — the convention `go help generate` states
       (`src/cmd/go/internal/generate/generate.go` in the Go sources), which GitHub Linguist
       records TypeScript generators using ("// Code generated by protoc-gen-ts_proto. DO NOT
       EDIT.", `lib/linguist/generated.rb`, `generated_typescript_protocol_buffer?`) — and every
       file under a `__generated__/` directory, the location Linguist records for the Relay
       compiler (`generated_graphql_relay?`: `name.match(/__generated__\//)`). Other generators'
       banners (for example `@generated` comments or a tool's own wording) are not recognised:
       those files are audited, and the limit is declared. Like Go's, a generated file is
       opened, counted as audited in `scope`, named in `skipped`, and gets no check (ADR 0102
       point 3).
   - **The note must be true for the language it is shown with.** The S3 sentence "Files the
     language's own tooling does not build are not checked" and the `testdata` wording in the
     no-file note (`internal/mcp/practices.go:246-247`, `:362-366`) come from the provider's
     policy, never from a constant in `internal/mcp`; TypeScript's note never says `testdata`
     and says "declaration files, the `.next` build directory and generated files". TC34.
   The security walk is not changed.
8. **Response budget**: R8.
9. **Coverage manifest, once S3 ships.** `codefit-coverage` serves each Go practices id as
   run by `codefit-check-practices`, and states on the same entry that `codefit-scan-all`
   does not run it until the closing step. The guard written for this point in S3 is
   `TestCoverage_PracticesIDsAreDeterministicExactlyWhereCheckPracticesRunsThem`
   (`internal/mcp/coverage_practices_guard_test.go`; this point first named its predecessor,
   `TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices`), with
   `TestHandleCoverage_Go_DeclaredPracticesAreServedAsRunByCheckPractices`
   (`internal/mcp/coverage_practices_test.go`). At the closing step the
   "not run by scan-all" clause goes, for the languages scan-all runs practices for.

   **(S4) TypeScript serves a hand-written manifest, so its practices entries are written in it,
   and the guard reads what is served (B2).** `HandleCoverage` serves TypeScript's
   `CoverageManifest()` unchanged and never `deriveManifest` (`internal/mcp/scan.go:265-275`).
   Requirements:
   - `internal/providers/typescript/coverage.go` gains one deterministic entry per declared
     TypeScript practices id. Each entry's `ID` is the rule id itself (`PRAC-003`, …), as Go's
     derived entries are, so `detail: ["PRAC-003"]` works the same for both languages; its
     claim says the rule is run by `codefit-check-practices` and that `codefit-scan-all` does
     NOT run it; its detail carries the rule's forms not seen and its known noise (the same
     text the check's limit const holds, referenced, never retyped). The test-path limit of R2
     point 4 is one more entry.
   - The guard is rewritten to read, for every registered language that
     `codefit-check-practices` runs, the index `HandleCoverage` actually serves, and to require
     each declared practices id there, `deterministic`, with both claim phrases. A
     served-manifest check that matches no id fails rather than passing vacuously: the guard
     counts the ids it checked per language and requires that count to equal `len(Declared)`.
     Mutation: delete one TypeScript practices entry from `coverage.go` — the guard fails
     (TC39).
   - `COVERAGE.md` mirrors the new entries, in the same change, as the mirror rule requires.
10. **(S4) Related extensions the provider does not read are counted on their own.** Practices
    audits the extensions the TypeScript provider reads today, `.ts` and `.tsx`
    (`typescript.go:75`). `.js`, `.jsx`, `.mjs`, `.cjs`, `.mts` and `.cts` are out of scope for
    S4. A file with one of them is counted in its own `skipped` field (named
    `unread_related_extensions` in this spec, with a per-extension count), separate from
    `other_extension`, and the note says practices did not check them, so the agent can see how
    much JavaScript went unchecked. The list is declared by the provider's walk policy (point 7),
    never typed in the sensor. Go declares none. TC35.
11. **(S4) A per-file size bound.** The practices walk does not analyse a file larger than
    **1 MiB (1,048,576 bytes)**. Such a file is opened only to read its size (`os.Stat` before
    `os.ReadFile`), counted as auditable, listed in `skipped.oversize` with its byte size
    (capped, R8 point 3), never counted as analysed, never counted as clean, and named in the
    `measured: false` note when it leaves nothing analysed (point 3). The bound is the sensor's,
    for every language. *Why 1 MiB, measured on `32aec1e` (one machine, 16 cores, the
    provider's own `parseTree`):* parse time is linear in size — 1.0 MB in 0.27–0.40 s and
    2.0 MB in 0.54–0.82 s for two real fixtures repeated, and a single 100 KB line in 0.16 s —
    so 1 MiB keeps one file's parse under half a second on that machine while admitting any
    hand-written source file seen in this repository's fixtures (the largest is 92,023 bytes).
    The superlinear times in A1 come from the security matcher, which practices does not run.
    The code slice re-measures with the real checks on the same inputs and records the result
    in its ADR; it may lower the bound on that evidence, never raise it silently. *Re-measured
    in S4 (ADR 0105), whole practices walk with the real checks:* the 92 KB fixture repeated to
    920 KB in 0.29–0.33 s, the 41 KB `.tsx` fixture repeated to 986 KB in 0.47–0.50 s, and a
    dense synthetic file just under the bound with 22,545 findings in 1.15–1.20 s — after the
    sensor stopped splitting the file once per finding to stamp fingerprints, which had made
    that file take about 10 s. The bound stays 1 MiB. Declared
    consequence: a hand-written file over 1 MiB, or a minified bundle saved as `.ts`, is not
    audited, and the response says so. TC36.
12. **(S4) The check set is locked to the declared ids, statically and at run time (F2).**
    TypeScript's practice rules are hand-written Go checks in the provider (ADR 0083 D2), held
    in one table of `{id, check}`; there is no rule file to fail to load, and
    `rules/typescript/practices/` is not created. The equivalent of a rule set that did not run
    is a table that is empty or has drifted from `Declared`. Two locks:
    - *Static, the practices twin of Control A*
      (`internal/providers/typescript/control_a_test.go`): the ids in the check table equal
      `Capability().Practices.Declared`, both directions, and every check fires through the
      real `AnalyzePractices` on its positive fixture, so an id whose check never fires fails
      too. `Practices.Enumerable` stays `false` (there is no loader to enumerate, ADR 0066);
      the twin is what grounds the ids. TC28.
    - *Run time*: the provider exposes the ids of the checks it will run (an optional method,
      named `PracticeCheckIDs()` here). Before walking, the handler compares them with
      `Declared` for any provider that implements the method: an empty set, or any difference,
      is a tool error naming the provider and the ids — never `measured: false` (that would
      read as "no rules yet"), and never a measured answer. `practicesExposed` keeps its
      `len(Declared) > 0` half. TC29.

## R8 — Practices has a response budget, and it never costs the baseline or a security endpoint

A practices finding is cheap to produce and the census shows hundreds per project (PRAC-001
alone, counted by the real rule after slice T3: 131 in corpus A, 141 in corpus B — see
[The Go rule set](#the-go-rule-set)). Unbounded, they break two things (finding 4).

1. **Standalone tool.** The response has a byte budget of its own, declared in the response
   like scan-all's. Findings are rendered in a stable order — severity (high first), then rule
   id, file, line — and the tail that does not fit is withheld. The response always carries
   the complete count per rule and per severity, computed over the whole run, and a
   `withheld` count with a note that says how to narrow the request (`changed_files`). The
   score is computed over every finding, never over what fit.
2. **scan-all (closing step).** The practices section is fitted to a **fixed share** of the
   response budget **before** endpoints are fitted, and only that share. Consequences, each a
   requirement with a test:
   - a flood of practices findings never withholds an endpoint: endpoint fitting runs over the
     budget minus the practices share, which is the same for every project;
   - a flood of practices findings never makes the response over budget, so it never stops the
     baseline from being saved (`scanall.go:583-587`, ADR 0061);
   - a practices finding withheld from the response is **not recorded as seen**: it keeps its
     previous stored state, so the next scan still reports it as new — the rule
     [ADR 0092](../decisions/0092-scan-all-records-only-what-its-response-named.md) already
     applies to endpoints.
   The size of the share is chosen with the code of the closing step and recorded in its ADR.
3. **(S4) The response never exceeds its declared budget silently (F10).** The *fixed part* is
   everything but `findings`: the scope block, `skipped`, the parse block, `coverage` (declared
   ids, exclusions, every rule's limits), `counts`, `score`, the baseline block and `budget`.
   - **Lists that grow with the project are capped with a count**, each at 20 entries (the
     cap S3 chose for `generated_files`), sorted, the rest counted in a `…_withheld` field:
     `parse_incomplete`, `skipped.generated_files`, `skipped.oversize` and `scope.unmatched`.
     Kinds skipped by name without being opened (`testdata`, `.d.ts`, `.next`, the related
     extensions) are counts only and never listed. For `scope.unmatched`
     the practices response adds `unmatched_withheld`; the shared `ScopeBlock` invariant
     becomes `Requested = Audited + len(Unmatched) + UnmatchedWithheld` for practices only, and
     the other tools' blocks are byte-identical (they never set it). The parse note's count is
     the full count, not the rendered one.
   - **When the fixed part alone does not fit**, the response renders no finding, says so in
     `budget.note` with both sizes ("the fixed part of this response is N bytes, over the
     B-byte budget; no finding is rendered; `counts` and `score` cover every finding"), and sets
     `budget.fixed_part_over_budget: true`. It never says the findings "did not fit" as if the
     fixed part had. The serialized response is then over budget by the fixed part's excess,
     and says so; the answer is not cut further, because cutting the coverage block would hide
     what was not checked.
   - **A lock test pins the fixed part per language**: for every language the tool runs, the
     serialized size of a measured response with zero findings, a full `coverage` block and
     every capped list at its cap, is at most a ceiling declared beside the budget
     (`practicesFixedPartCeiling`, chosen by the code slice from a measurement, recorded in its
     ADR, and at most half of `ResponseBudgetBytes`). Mutation: append 20,000 bytes to one
     TypeScript limit text — the lock fails. TC37, TC38.

## R9 — The baseline at the closing step

- **Round trip.** The accept round trip (observed by scan-all, accepted with a reason, then
  reported as `known`) is tested at the closing step, where scan-all writes practices items.
  It cannot be tested earlier: `Accept` refuses a fingerprint that is not already in the
  baseline (finding 5).
- **Prune scope.** `codefit-baseline-prune` re-scans security only and skips every other
  category (finding 7). At the closing step, the prune re-scan also runs the practices sensor
  (full scope, as prune already requires) and adds `practices` to the scanned categories, so a
  resolved practices item can be pruned. Until then no practices item exists in a baseline,
  so nothing is stranded. Category scope stays disjoint (R5).

## R10 — Per-rule severity (slice S5)

The PRD sketches `sensors.practices.rules` with names (`no_any`) and values (`"error"`,
`"warn"`) that match nothing in codefit's model. The PRD is a design document exempt from
reflect-today; this spec decides the shape, and the PRD is not edited.

- **A dedicated struct.** `Sensors.Practices` becomes a `PracticesSensor` that embeds
  `SensorToggle` inline (as `SecuritySensor` does) and adds the practices-only keys.
  `SensorToggle` itself does not grow (its own doc forbids it, `config.go:73-87`).
- **Closed key vocabulary.** A key under `rules` is a rule id declared by a registered
  provider's `Capability().Practices.Declared` (`PRAC-001`, …). Any other key — a typo, a
  retired id such as `PRAC-004`, a PRD-style name — stops the load with a located error, like
  every undeclared key ([ADR 0101](../decisions/0101-the-config-format-is-strict-and-ignore-is-rejected.md)).
- **Values.** `off`, `info`, `low`, `medium`, `high`. `critical` is rejected: practices never
  claims the severity reserved for findings that require consent.
- **Order.** The configured value replaces the rule's natural severity first; path
  criticality (R2) applies on top. A rule set to `high` on a test path is still `info` under
  the default test mode.
- **`off`** means the rule does not run. The response coverage lists it as switched off by
  config, so a clean result cannot be read as "checked".
- **`enabled: false`** switches the whole dimension off: R7 point 3.
- **Test mode.** S5 decides whether practices gets its own `test_severity`, with the same
  three values as security; it never reads the security key (R2).
- **(S4) Across languages.** The key vocabulary is the union of every registered provider's
  `Capability().Practices.Declared`, read from the registry, never typed in `internal/config`.
  - A key is **valid** when any registered provider declares it (`PRAC-011` is valid in a Go
    project's file, because TypeScript declares it).
  - A **shared id** (`PRAC-003`, declared by Go and TypeScript, R11) applies to every language
    that declares it: `PRAC-003: off` switches off the empty-interface rule in Go and the `any`
    rule in TypeScript.
  - A key that **no provider for the project's language declares** has no effect on that run,
    and the coverage block of every practices response reports it under a list of configured
    keys with no effect for this language, naming each key — never silently accepted, never a
    load error (the file may serve a polyglot repository, and the config is loaded before the
    language is known).
  - A retired id (`PRAC-004`) and any id no provider declares stay load errors.
  Tests, in S5: TC22 extended with a TypeScript-only id in a Go project (valid, reported as
  without effect) and with `PRAC-004` (error).

## R11 — (S4) One `PRAC-` id space for every language

- **One numbering.** Practices rule ids are `PRAC-` followed by three digits, one sequence
  shared by every language, as `SEC-` ids already are (`SEC-001` names the hardcoded-secret
  rule in Go and in TypeScript).
- **One concept, one id.** A rule that states the same fact in two languages takes the same id.
  TypeScript's `any` rule is **`PRAC-003`**, the id of Go's empty-interface rule: both state
  that a type position carries a type that discards type information, both are `info`. Each
  language keeps its own forms and limits, served per language.
- **New concepts take the next free id**, in the order the owner's table lists them; the six new
  TypeScript rules take `PRAC-009` to `PRAC-014` ([The TypeScript rule set](#the-typescript-rule-set)).
  A future language that implements one of these concepts reuses its id.
- **`PRAC-004` is retired in every language, for good** (ADR 0056). No provider may declare it,
  and a lock test fails if any registered provider's `Declared` contains it. Every retired id
  stays retired: an id names one rule for its whole life (coverage ids are append-only).
- A provider's `Excluded` list names `PRAC-004` only if that language ever shipped it (Go).
  TypeScript never did, and does not list it.
- Configuration across languages: R10.

## The Go rule set

**History.** Slice S2 (the rules audit) added no rule: it taught the existing rules to check
what they claim and dropped PRAC-004 ([ADR 0056](../decisions/0056-a-practices-rule-affirms-only-what-it-checked-and-prac-004-is-dropped.md)).
Nobody had decided which rules Go should have. On 2026-12-12 the set was chosen from Go's
primary sources and a census, and the owner decided it: four rules kept (two refined) and
three new ones. This section is the target of the Go slices; slice T3 of the feature
implements the refinements and the new rules.

**Rule ids.** The three new rules take `PRAC-006`, `PRAC-007` and `PRAC-008`, following the
existing numbering. `PRAC-004` is permanently retired by ADR 0056 and is never reused: an id
names one rule for its whole life (coverage ids are append-only).

**The census.** A stdlib `go/ast` program, with a positive control, counted forms in two
corpora: **corpus A** = codefit itself (172 non-test / 364 test files) and **corpus B** = a
small private Go project (50 non-test / 38 test files). The program skipped `vendor`, `.git`
and `testdata` directories. Counts are of syntactic forms as the census program replicates
them, not the output of the rules themselves; where the two differ it is said. Rule slices
re-measure with the real rule before they close.

| rule | corpus A non-test / test | corpus B non-test / test |
|---|---|---|
| PRAC-001 (replica) | 24 / 110 | 41 / 107 |
| of which RHS is a `strings` function (all were `strings.Cut`) | 3 / 6 | 2 / 5 |
| PRAC-002 (defer directly in a loop) | 0 / 0 | 1 / 0 |
| PRAC-003 (`any` in a type position + `interface{}`) | 10 / 92 | 17 / 57 |
| PRAC-005 (`panic` outside `package main`) | 1 / 8 | 3 / 11 |
| PRAC-006 (process exit outside `main`) | 0 / 0 | 1 / 0 |
| PRAC-007, PRAC-008 (HTTP) | 0 / 0 | 0 / 0 |

**Re-measured by the real rule (slice T3).** The table above is the replica census, kept as
the record the rule list was decided on. The numbers below are the real Go provider run
through the practices sensor (`testdata` and generated files skipped, R7 point 7) over a
scratch copy of corpus A at `658e4b0` and over the same copy of corpus B, before and after the
T3 rules — non-test / test files. **Where they differ from the replica, these are the counts
of record.**

| rule | A before T3 | A after T3 | B before T3 | B after T3 |
|---|---|---|---|---|
| PRAC-001 | 26 / 114 | 23 / 108 | 41 / 107 | 39 / 102 |
| PRAC-002 | 0 / 0 | 0 / 0 | 1 / 0 | 1 / 0 |
| PRAC-003 | 7 / 116 | 7 / 116 | 5 / 56 | 5 / 56 |
| PRAC-005 | 1 / 8 | 1 / 8 | 3 / 11 | 3 / 11 |
| PRAC-006 | — | 0 / 0 | — | 1 / 0 |
| PRAC-007 | — | 0 / 0 | — | 0 / 0 |
| PRAC-008 | — | 0 / 0 | — | 0 / 0 |

The replica and the real rule differ on PRAC-001 in A (replica 24 / 110, real 26 / 114) and on
PRAC-003 in both corpora (replica 10 / 92 and 17 / 57, real 7 / 116 and 5 / 56: the replica
counted forms, the rule reports positions). The PRAC-001 refinement removed 3 / 6 hits in A
and 2 / 5 in B, exactly the `strings.Cut` calls the replica found. No PRAC-005 hit in either
corpus falls under the `init` or `Must` exemptions or the user-defined-`panic` guard. PRAC-002
and PRAC-003 produce byte-identical findings before and after T3 on both corpora.

**The honest limit of the evidence.** No study of Go-specific practice mistakes in
LLM-written code was found, so "the LLM gets this wrong" is unsourced for every rule below.
PRAC-007 and PRAC-008 had zero hits in both measured corpora. The set rests on Go's official
guidance and on detection that is certain from syntax with the file's imports resolved — not
on measured frequency in generated code.

**How each rule is specified.** Source, what it flags, severity, census, forms it sees, forms
it does NOT see with the reason, and the negative fixtures its tests must carry. Every rule
test is proven by mutation: break the exact behaviour, watch the test fail, restore, watch it
pass, and leave both runs where a reviewer sees them. Every list of forms not seen is
mirrored to the provider's coverage limits and to `COVERAGE.md` when the rule ships — done in
T3 for all seven rules, PRAC-002 and PRAC-003 included, which had shipped without one.

**Import resolution, shared by every rule below.** A selector `pkg.F` is resolved through the
file's import table (`parse.go:30-43`): an aliased import (`str "strings"`) resolves; a dot
import (`. "strings"`, the call reads `Cut(...)`) and a blank import do not, and a local
variable that shadows a package name (`os := …`) is not detected, so the selector would be
resolved to the import. Rules that resolve imports declare these three limits.

### PRAC-001 — discarded trailing return value (kept, refined)

- **Source.** errcheck does not cover it by default: its README documents a `-blank` flag
  that "enables checking for assignments of errors to the blank identifier"
  (https://github.com/kisielk/errcheck), so blank assignments are unchecked unless the flag
  is passed. errcheck is one of the five linters golangci-lint enables by default (errcheck,
  govet, ineffassign, staticcheck, unused — `golangci-lint help linters`, v2.12.2).
- **Flags.** `v, _ := f()` / `v, _ = f()`: an assignment with two or more LHS, one RHS that is a
  call, and `_` as the last LHS. The message states that syntactic fact only (R1); it does not
  say the value is an error.
- **Severity.** `low` (unchanged).
- **Refinement.** No hit when the call resolves, through the file's imports, to a standard
  library function whose last result is a `bool`. The table, each signature confirmed from
  the Go 1.26.12 standard library documentation (`go doc`):
  `strings.Cut`, `strings.CutPrefix`, `strings.CutSuffix`, `bytes.Cut`, `bytes.CutPrefix`,
  `bytes.CutSuffix`, `os.LookupEnv`, `slices.BinarySearch`, `slices.BinarySearchFunc`,
  `sort.Find`, `runtime.Caller`, `runtime/debug.ReadBuildInfo`, `net/netip.AddrFromSlice`.
  In both corpora every `strings` call in a PRAC-001 hit was `strings.Cut` (9 in A, 7 in B).
- **Sees.** The form above, in any function, test files included (criticality re-weights
  them, R2). A table function reached through an explicit instantiation
  (`slices.BinarySearch[[]int](…)`) is resolved like a plain call.
- **Does NOT see.** `_ = f()` (a single LHS; census 12 / 27 in A, 9 / 27 in B) and a bare
  call statement `f()` — neither is a two-LHS assignment; deciding whether the dropped value
  is an error needs `go/types`, which the provider does not use. Comma-ok forms on a non-call
  (`v, _ := m[k]`, `v, _ := x.(T)`, `v, _ := <-ch`) are not calls and are deliberately not
  flagged. A package-level `var v, _ = f()` is a `ValueSpec`, not an assignment statement,
  and is not seen.
- **Fires on, known noise.** A method or local function whose last result is a `bool` or
  any other non-error value (`m.Load(k)` on a `sync.Map`) — not resolvable without types.
  The table above covers package functions only. The import-resolution limits apply: a
  dot-imported table function (`Cut(…)` under `. "strings"`) is not resolved and fires.
- **Negative fixtures.** Each table function, called through a plain and an aliased import;
  `_ = f()`; bare `f()`; `v, _ := m[k]`; `v, _ := x.(T)`; `v, _ := <-ch`; package-level
  `var v, _ = f()` (declared not seen). Positive control in
  the same test: `v, _ := os.ReadFile(p)` fires.

### PRAC-002 — defer inside a loop (kept)

- **Source.** Effective Go, "Defer": the statement "schedules a function call (the deferred
  function) to be run immediately before the function executing the defer returns"
  (https://go.dev/doc/effective_go#defer) — not at the end of the loop iteration.
- **Overlap, declared.** staticcheck SA9001 "Defers in range loops may not run when you expect
  them to" and SA5003 "Defers in infinite loops will never execute"
  (https://staticcheck.dev/docs/checks/), both default-enabled in staticcheck, which
  golangci-lint enables by default. By their titles, a three-clause `for` loop with a
  condition is named by neither; PRAC-002 covers it.
- **Flags.** A `defer` whose nearest enclosing loop (`for`, `range`) comes before the nearest
  enclosing function literal.
- **Severity.** `low` (unchanged).
- **Census.** 0 / 0 in A, 1 / 0 in B (the real rule agrees with the replica).
- **Does NOT see.** A loop built with `goto` and a label (not a `ForStmt`/`RangeStmt`); a
  function called from a loop body that defers (correct per iteration, so not flagged).
- **Negative fixtures.** `defer` inside an immediately invoked `func() { … }()` in a loop
  body; `defer` in a function called from a loop; a `goto` loop (declared not seen).

### PRAC-003 — empty interface (kept by the owner, current severity)

- **Owner's decision (2026-12-12).** Kept, at `info`. The rule informs that a position uses the
  empty interface; it does not assert a defect, and its message must not say one.
- **What the sources say.**
  - The Go Proverbs: "interface{} says nothing." (https://go-proverbs.github.io/)
  - Google Go Style Guide, Decisions, "Use any": "Prefer to use `any` in new code"; and under
    Generics: "instead of relying on the `any` type and excessive type switching, consider
    generics." (https://google.github.io/styleguide/go/decisions)
  - Effective Go uses the empty interface where it is the right type: `Printf`'s
    `...interface{}` parameter, type switches, and type assertions on a value "provided by
    caller" (https://go.dev/doc/effective_go).
  - `encoding/json`: "To unmarshal JSON into an interface value, Unmarshal stores one of
    these in the interface value", listing `[]any` for arrays and `map[string]any` for objects
    (https://pkg.go.dev/encoding/json#Unmarshal).
- **When it is a legitimate type.** Decoding JSON (or YAML) of unknown shape; printf-style
  variadic sinks; generic constraints; type switches over values whose type the caller
  decides; containers of heterogeneous values. None of the sources calls the empty interface
  a defect; the proverb says it carries no information, which is exactly what the rule's
  message states ("interface{}/any discards type information").
- **Flags.** `interface{}` (an `InterfaceType` with no methods) and the predeclared `any` in a
  type position, except generic constraints and variadic element types.
- **Census.** The real rule (T3): 7 / 116 in A, 5 / 56 in B. The replica's form counts were
  10 / 92 and 17 / 57; they included constraint and variadic positions the rule skips
  (variadic alone: 0 / 2 in A, 11 / 0 in B) and are not the rule's output — in A's test files
  the real rule fires more often than the replica counted. Map key or value positions such as
  `map[string]any`, which the rule does flag, were 1 / 70 in A and 0 / 43 in B (replica).
- **Does NOT see.** `any` in a generic instantiation (`F[any]`), a conversion (`any(x)`), a
  type-switch case (`case any:`), and uses of a named alias (`type Any = interface{}` fires
  once at its declaration, never at its uses). A redeclaration of `any` in another file of
  the same package is not seen (file-scoped guard, ADR 0056).
- **Negative fixtures.** A constraint (`[T any]`), a variadic `...any`, a file that redeclares
  `any`, `any(x)`, `F[any]`, `case any:`; positive controls `map[string]any` and a struct field
  of type `interface{}`.

### PRAC-005 — panic outside `package main` (kept, refined)

- **Sources.** Effective Go, "Panic": "real library functions should avoid `panic`", with
  initialization as the counterexample ("if the library truly cannot set itself up, it might be
  reasonable to panic") (https://go.dev/doc/effective_go#panic). Google Go Style Guide,
  Decisions, "Must functions": "Setup helper functions that stop the program on failure follow
  the naming convention `MustXYZ` (or `mustXYZ`)", called "early on program startup" and
  "not on things like user input" (https://google.github.io/styleguide/go/decisions). Google
  best practices: "If you must die in a package initialization function … a panic is
  acceptable" (https://google.github.io/styleguide/go/best-practices).
- **Flags.** A call to the builtin `panic` in a file whose package is not `main`.
- **Severity.** `medium` (unchanged); re-weighted on test paths (R2).
- **Refinement.**
  - No hit inside a function declared `init` with no receiver.
  - No hit inside a function or method whose name is `Must`, or starts with `Must` or `must`
    followed by an upper-case letter (`MustParse`, `mustLoad`). `Mustard` is not exempt, and
    neither is a bare `must` (this spec's default; the Google guide names `MustXYZ` and
    `mustXYZ` only).
  - **User-defined `panic`: guarded, not just declared.** A file that declares its own
    top-level `panic` (function, type, variable or constant — a type turns `panic(x)` into a
    conversion) gets no PRAC-005 hit, with the same
    file-scoped guard PRAC-003 uses for `any`. Chosen over a bare declaration because the
    message ("panic aborts the program") would be false for such a function — an R1
    violation — and the guard already exists and is tested. Limits of the guard: a
    redeclaration in another file of the package, or a local `panic := …` inside a
    function, is not seen.
- **Census.** 1 / 8 in A, 3 / 11 in B, before the refinement. Re-measured by the real rule in
  T3: the same after it — none of those hits falls under the `init` or `Must` exemptions or
  the user-defined-`panic` guard.
- **Does NOT see / fires on.** A panic recovered inside the same package (Effective Go allows
  it as an implementation detail) still fires; a panic in a package-level variable initializer
  outside any function still fires; a function literal defined inside `init` or a `Must…`
  function is exempt even when it runs later.
- **Negative fixtures.** `panic` in `init`; in `MustParse` and `mustLoad`; in `package main`; in a
  file that declares its own `panic`. Positive controls: `panic` in `Mustard` and in an
  ordinary library function.

### PRAC-006 — process exit outside `main` (new)

- **Source.** Uber Go Style Guide, "Exit in Main": "Call one of `os.Exit` or `log.Fatal*`
  **only in `main()`**. All other functions should return errors to signal failure" — because
  control flow becomes hard to follow, the function cannot be tested, and deferred calls are
  skipped (https://github.com/uber-go/guide/blob/master/style.md#exit-in-main). `os.Exit`'s
  documentation: "The program terminates immediately; deferred functions are not run."
  (https://pkg.go.dev/os#Exit); `log.Fatal` "is equivalent to Print followed by a call to
  os.Exit(1)" (https://pkg.go.dev/log#Fatal).
- **Sources disagree, declared.** Google best practices propagates initialization errors to
  `main`, but for an invariant violation says "The most reliable way to do this in the Google
  codebase is to call `log.Fatal`" (https://google.github.io/styleguide/go/best-practices).
  The rule therefore states the fact — this call exits the process from a function other than
  `main`, and deferred calls do not run — and never calls it a defect.
- **Flags.** A call to `os.Exit`, `log.Fatal`, `log.Fatalf` or `log.Fatalln`, resolved through
  the file's imports to the standard `os` and `log` packages, whose nearest enclosing function
  declaration is not `func main()` of `package main`.
- **Exempt.** `func TestMain(m *testing.M)`: the `testing` documentation says `m.Run` returns
  "an exit code to pass to os.Exit" (`go doc testing.M.Run`, Go 1.26.12). It is recognised by
  its signature, with `testing` resolved through the file's imports — **never by the file
  name**: R2 says no rule decides test-ness from the path. (This bullet first said "in a
  `_test.go` file", which contradicted R2; corrected in T3. `go test` only runs a `TestMain`
  from a `_test.go` file, so the two readings differ only for a function nobody runs.)
- **Also flags.** `init` of package `main` (the Uber guide says only in `main()`), a method
  named `main`, a function named `main` in a package that is not `main`, and a package-level
  function literal.
- **Severity.** `low` (proposed).
- **Census.** 0 / 0 in A, 1 / 0 in B (the real rule agrees with the replica).
- **Does NOT see.** Helper functions that exit on the caller's behalf (the hit lands inside the
  helper, never at its call sites); methods on a `*log.Logger` value (`logger.Fatal`, needs
  types); third-party loggers' fatal calls (a logger imported under the name `log` is resolved
  by its path and not flagged); `syscall.Exit`; `os.Exit` taken as a value; the
  import-resolution limits.
  A function literal inside `main` that exits is not flagged (its nearest declaration is
  `main`).
- **Negative fixtures.** `os.Exit` in `main`; `log.Fatal` in a goroutine literal started from
  `main`; `os.Exit(m.Run())` in `TestMain`, in a `.go` and in a `_test.go` file alike; a local
  type with a method named `Fatal`; a third-party logger imported as `log`. Positive controls:
  `log.Fatalf` in a library function; `os.Exit` in a helper of `package main`; `os.Exit`
  through an aliased import; a `TestMain` whose `M` is not `testing.M`.

### PRAC-007 — HTTP request through the default client (new)

- **Source.** `net/http`: `Client.Timeout` — "A Timeout of zero means no timeout";
  `DefaultClient` is `&Client{}` and "is used by Get, Head, and Post"; `Get`, `Head`, `Post` and
  `PostForm` are each documented "a wrapper around DefaultClient" and build a request with no
  context (https://pkg.go.dev/net/http; confirmed in the Go 1.26.12 sources with
  `go doc -src`).
- **Flags.** A call to the package functions `http.Get`, `http.Head`, `http.Post`,
  `http.PostForm`, or to the same four methods on `http.DefaultClient`, resolved through the
  file's imports to `net/http`. The message states what the code established: the request goes
  through `http.DefaultClient`, whose `Timeout` is zero unless the program sets it or replaces
  `http.DefaultClient` (the package functions read the variable at call time); `net/http`
  documents a zero `Timeout` as no timeout; and these calls cannot carry a per-request context
  deadline. It also says that the default transport bounds only dialing and the TLS handshake
  (`http.DefaultTransport`: a 30-second dial timeout and a 10-second TLS handshake timeout,
  `go doc net/http.DefaultTransport`), so it never claims the request cannot time out at all —
  the earlier wording "(no timeout)" did. Corrected in T3.
- **`http.DefaultClient.Do` is not flagged — decided (owner, 2026-12-12, Open decision (d)).**
  A request passed to `Do` can carry a context deadline, so "cannot carry a timeout" would be
  an affirmation the rule did not check (R1). It is declared as a form the rule does not see.
- **Severity.** `medium` (proposed).
- **Overlap, declared.** golangci-lint's `noctx` ("Detects function and method with missing
  usage of context.Context") is disabled by default.
- **Census.** 0 / 0 in both corpora.
- **Does NOT see.** `http.DefaultClient.Do` (decision (d)); custom clients, including
  `&http.Client{}` with no `Timeout` (needs dataflow); a program that assigns
  `http.DefaultClient.Timeout` or replaces `http.DefaultClient` elsewhere (the rule cannot see
  other files; the message is conditioned on it); transport-level timeouts; third-party HTTP
  clients; these functions taken as a value; the import-resolution limits.
- **Negative fixtures.** `http.DefaultClient.Do(req)`; `client.Get(u)` on a local
  `&http.Client{Timeout: …}`; `http.NewRequestWithContext` plus a custom client's `Do`; a local
  function named `Get`; a package from another module imported as `http`; a field named
  `DefaultClient` on a local value; an assignment to `http.DefaultClient.Timeout`.
  Positive controls: `http.Get(u)`; `http.DefaultClient.Post(…)`; an aliased `net/http`
  import.

### PRAC-008 — package-level `ListenAndServe` (new)

- **Source.** `net/http`: the package-level `ListenAndServe` and `ListenAndServeTLS` build
  `&Server{Addr: addr, Handler: handler}` (Go 1.26.12 sources, `go doc -src`), so every
  timeout field is zero; the `Server` documentation says a zero `ReadTimeout` or
  `WriteTimeout` "means there will be no timeout", and that `ReadHeaderTimeout` and
  `IdleTimeout` fall back to `ReadTimeout` (https://pkg.go.dev/net/http#Server).
- **Flags.** A call to `http.ListenAndServe` or `http.ListenAndServeTLS`, resolved through the
  file's imports to `net/http`. The message states that the server is created with no read,
  header, write or idle timeout.
- **Severity.** `medium` (proposed).
- **Overlap, declared.** gosec G114 "Use of `net/http` serve function that has no support for
  setting timeouts" (https://github.com/securego/gosec/blob/master/RULES.md); gosec is disabled
  by default in golangci-lint.
- **Census.** 0 / 0 in both corpora.
- **Does NOT see.** `http.Server{}` literals whose fields are set later, or never (needs
  dataflow); third-party routers that start their own server; the package-level `http.Serve`
  and `http.ServeTLS`, which also build a `Server` with no timeouts (`&Server{Handler:
  handler}`) but are not in the decided list — recorded as candidates; these functions taken
  as a value; the import-resolution limits.
- **Negative fixtures.** `srv := &http.Server{ReadHeaderTimeout: …}; srv.ListenAndServe()`; a
  local function named `ListenAndServe`; a package from another module imported as `http`;
  `http.Serve` and `http.ServeTLS` (declared not seen). Positive controls:
  `http.ListenAndServe(":8080", nil)`, `http.ListenAndServeTLS(…)`, and
  `log.Fatal(http.ListenAndServe(…))` in `func main`, which is PRAC-008 and not PRAC-006.

### Candidates left out, recorded

- `context.Background()` / `context.TODO()` inside a function that already receives a
  `context.Context` — 0 hits in both corpora, and an intentional detach exists.
- A struct field of type `context.Context` — 2 / 1 in B, no row in A.
- `http.Serve` / `http.ServeTLS` (see PRAC-008).

### Corrections from the T3 attack

The owner's rule — every spec that is read is attacked before code — was applied to this
section when slice T3 read it. What the pass found and what changed:

| # | finding | kind | what changed |
|---|---|---|---|
| 1 | PRAC-007's message, "whose `Timeout` is zero (no timeout)", over-claimed: `http.DefaultTransport` bounds dialing (30 s) and the TLS handshake (10 s); and the package functions read `http.DefaultClient` at call time, so a program that *replaces* the client also changes the answer | R1 (message claims more than it checks) | the message is conditioned on both and names the transport bound (PRAC-007) |
| 2 | PRAC-006 exempted `TestMain` "in a `_test.go` file", which makes the rule consult the path — R2 forbids it | inconsistency | exempt by signature, `testing` resolved through the imports (PRAC-006) |
| 3 | PRAC-005's guard listed "function, variable or constant"; a top-level `type panic` turns `panic(x)` into a conversion, and the shared guard already treats a type as a redeclaration of `any` | false affirmation | the guard counts a type too (PRAC-005) |
| 4 | an explicit instantiation `slices.BinarySearch[[]int](…)` wraps the selector in an index expression; without unwrapping it a table function would still fire | technical gap | the call is unwrapped before resolution (PRAC-001) |
| 5 | a dot-imported table function is not resolved, so it fires — the shared import limits say so, PRAC-001's section did not | undeclared noise | declared (PRAC-001) |
| 6 | PRAC-002 and PRAC-003 had shipped without their forms-not-seen in the provider's coverage limits | undeclared limit | every rule now declares one |
| 7 | the census rows were the replica's; the real rule differs on PRAC-001 (A) and PRAC-003 | evidence | the real rule's counts are recorded above |

Left at this spec's default, because they decide what the user is told or which code is
flagged (owner's decisions): a bare `must` is not exempt from PRAC-005; `http.Serve` and
`http.ServeTLS` are not flagged by PRAC-008; PRAC-006 flags `init` of package `main`; the
severities of PRAC-006, PRAC-007 and PRAC-008 stay the proposal.

### What stays with the agent, stated as non-coverage

These need types, dataflow or intent, which a deterministic `go/ast` rule cannot establish:
a missing `%w` when wrapping an error, swallowed errors, unclosed response bodies, rows or
files, unbounded reads, goroutine lifetimes, error shadowing, misuse of `errors.Is` /
`errors.As`.

### Out of scope because the default tools already show it

`go vet`'s `lostcancel`, `waitgroup`, `copylocks` and `loopclosure` (loop-variable capture)
passes (`go tool vet help`); `time.Tick`; `time.After` in a loop — since Go 1.23 "the garbage collector
can recover unreferenced, unstopped timers" (`time.After` documentation; release notes
https://go.dev/doc/go1.23).

## The TypeScript rule set

**Decided by the owner (2026-12-12, feature log L21): seven rules**, chosen from primary sources
and a census of four real TypeScript projects. This section is the target of slice S4.

| id | rule | fact the message states | severity |
|---|---|---|---|
| PRAC-003 | `any` in a type position | a type position uses `any` | info |
| PRAC-009 | `useEffect` with no dependency array | the Effect re-runs after every commit | info |
| PRAC-010 | `.forEach(async …)` | `forEach` does not wait for the returned promises | medium |
| PRAC-011 | `fetch` with no `signal` | the call passes no AbortSignal | low |
| PRAC-012 | `.catch(() => {})` with an empty handler | the rejection is caught and discarded | low |
| PRAC-013 | JSX `key` equal to the `.map` callback's index parameter | the key is the array index | low |
| PRAC-014 | `process.env.X!` | the environment read is asserted non-null | low |

**Mechanism (approved with the list).** Hand-written Go checks in the TypeScript provider, over
the syntax tree its parser already builds (ADR 0083 D2), one table of `{id, check}` (R7 point
12). Not YAML rules: the rule engine compares leaf text exactly, counts comments as children
(probe in [Corrections from the S4 attack](#corrections-from-the-s4-attack), F5), has no negated
containment or general ellipsis, and parses patterns with the `.ts` grammar only (F4), so
PRAC-011's "an object with no `signal` property", PRAC-013's JSX attribute and PRAC-009's
"exactly one argument, resolved to React's hook" cannot be written in it, and the others would
miss commented code. `rules/typescript/practices/` is not created. A new ADR, written with the
code, records the mechanism and amends nothing (ADR 0083 already allows it).

**Every check is comment-proof and spacing-proof.** A check reads node types, field names and
identifier text, and skips comment nodes when it counts arguments or properties. Each rule's
fixtures include the flagged form with a comment inside it and spread over several lines
(TC44).

**`.ts` and `.tsx`.** The provider parses `.tsx` with the TSX grammar and `.ts` with the
TypeScript grammar (`typescript.go:100-104`). Every rule runs on both, except PRAC-013, which
needs JSX: a `.ts` file cannot hold JSX (it does not parse as JSX with the `.ts` grammar), so
PRAC-013 is `.tsx`-only by construction. Angle-bracket assertions (`<any>x`) exist only in
`.ts`.

**Resolving a name, shared by PRAC-009, PRAC-011 and PRAC-014.** The provider has no import
table for TypeScript today; these checks read the file's own top-level `import` declarations and
top-level declarations, nothing else. Not seen, for every rule that resolves a name: a binding
re-exported through a local module (`import { useEffect } from "@/hooks"`), `require(…)`, a
dynamic `import()`, a global declared in another file (`declare global`), and a shadowing
binding declared inside a function or block (only file-level shadowing is detected).

**The census.** Four TypeScript projects, private, copied to a scratch directory (`.ts`/`.tsx`
and config files only; no `.git`, no `node_modules`): three Next.js apps and one Vite React app,
`strict: true` in every app's `tsconfig`, three of the four lint configs without the
typescript-eslint layer. Non-test / test files: **A** 446 / 294, **B** 158 / 140, **C** 237 / 109,
**D** 67 / 48. Counted by a **census replica** — a Go program over the provider's own parser,
with a positive control — not by the rules; **the real rules re-measure in S4** and their counts
become the counts of record, as T3 did for Go. Where the census reported one number, the
non-test / test split was not recorded.

| rule | A | B | C | D |
|---|---|---|---|---|
| PRAC-003 `any` | 160 / 155 | 0 | 12 / 13 | 2 / 0 |
| PRAC-009 `useEffect` without array | 0 / 0 | 0 / 0 | 0 / 0 | 1 / 0 |
| PRAC-010 `.forEach(async …)` | 0 | 0 | 0 | 0 |
| PRAC-011 `fetch` with no options | 1 | 25 | 2 | 0 |
| PRAC-011 `fetch` with literal options and no `signal` | 7 | 35 | 0 | 0 |
| PRAC-012 `.catch(() => {})` | 1 | 0 | 13 | 0 |
| PRAC-013 `key` = map index | 19 | 2 | 14 | 1 |
| PRAC-014 `process.env.X!` | 1 | 1 | 0 | 0 |

In B the `fetch` calls are mostly in browser code.

**Re-measured by the real rules (S4).** The seven checks, run through the practices sensor over
scratch copies of the same four corpora (files analysed: A 740, B 298, C 346, D 115; the
`.d.ts` files are skipped and counted). Non-test / test, classified by the provider's default
test globs — no corpus has a `.codefit.yaml`. **These are the counts of record**; the table above
is the replica's, kept for comparison.

| rule | A | B | C | D |
|---|---|---|---|---|
| PRAC-003 | 160 / 155 | 0 / 0 | 12 / 13 | 2 / 0 |
| PRAC-009 | 0 / 0 | 0 / 0 | 0 / 0 | 1 / 0 |
| PRAC-010 | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 |
| PRAC-011 | 8 / 0 | 60 / 0 | 2 / 0 | 0 / 0 |
| PRAC-012 | 1 / 0 | 0 / 1 | 13 / 0 | 0 / 0 |
| PRAC-013 | 19 / 0 | 2 / 0 | 14 / 0 | 1 / 0 |
| PRAC-014 | 1 / 0 | 1 / 0 | 0 / 0 | 0 / 0 |

The real rules and the replica agree except for `PRAC-012` in B (0 / 1 against 0): a handler
whose block holds only a comment, flagged by design and not counted by the replica. `PRAC-011`
equals the replica's two rows added.

**Sources were re-read verbatim** for this revision, from the source files each page is built
from (the repository and branch are named in
[What the default tools already show](#what-the-default-tools-already-show-typescript)); each
URL below is the published page, checked to resolve. Where the source markup wraps a word in a
link macro, the quote gives the plain text.

### PRAC-003 — `any` in a type position (TypeScript)

- **Fact.** A type position uses `any`. Severity `info`, as Go's `PRAC-003` (R11).
- **Sources.** typescript-eslint, `no-explicit-any`: "Using `any` disables many type checking
  rules and is generally best used only as a last resort or when prototyping code."
  (https://typescript-eslint.io/rules/no-explicit-any/). The TypeScript handbook, "Everyday
  Types": "TypeScript also has a special type, `any`, that you can use whenever you don't want a
  particular value to cause typechecking errors."
  (https://www.typescriptlang.org/docs/handbook/2/everyday-types.html). The rule states the
  fact; the handbook's own sentence shows `any` is a deliberate tool, so the message never calls
  it a defect.
- **Flags.** Every `any` type node (the parser's `predefined_type` whose text is `any`) in a
  type position: annotations of variables, parameters, rest parameters (`...args: any[]`),
  returns, properties and index signatures; type arguments (`Array<any>`, `Promise<any>`,
  `Record<string, any>`); array and tuple element types; union and intersection members; type
  alias right-hand sides; type-parameter constraints and defaults (`<T extends any>`,
  `<T = any>`); `catch (e: any)`; the targets of `x as any`, `x satisfies any` and, in `.ts`,
  `<any>x`.
- **Differs from Go's PRAC-003, declared.** Go's rule exempts generic constraints and variadic
  element types (ADR 0056) because `any` is the idiomatic spelling there. TypeScript has
  `unknown` for every one of those positions, and typescript-eslint reports rest arguments
  unless its `ignoreRestArgs` option is set, so the TypeScript rule exempts nothing.
- **Does NOT see.** An implicit `any` (an unannotated parameter — the domain of `tsc`'s
  `noImplicitAny`); `any` that arrives through types (`JSON.parse`, a library typed `any`) —
  needs the type checker; the uses of an alias (`type Loose = any` fires once, at the
  declaration); `any` in a `.d.ts` file (skipped, R7 point 7); `any` inside a JSDoc comment or a
  string; `@ts-ignore`, `@ts-expect-error` and `@ts-nocheck` comments, which switch checking off
  without writing `any`; `Function`, `Object` and `{}`; `as unknown as T` (left out, below).
- **Negative fixtures.** `unknown` in each position above; a value named `any`
  (`const any = 1; f(any)`); a property named `any` (`{ any: 1 }`, `o.any`); `"any"` in a
  string; `// any` and `/** @param {any} x */` comments; an unannotated parameter; a `.d.ts`
  file with `any` (skipped, counted). Positive controls: `let x: any`, `as any`,
  `Record<string, any>`, `...args: any[]`, `<T = any>`, with a comment inside
  (`let x: /* c */ any`).
- **Census.** 160 / 155 in A, 0 in B, 12 / 13 in C, 2 / 0 in D (replica). Real rule (S4): the
  same, 160 / 155, 0 / 0, 12 / 13, 2 / 0.

### PRAC-009 — `useEffect` with no dependency array

- **Fact.** The Effect re-runs after every commit of the component. Severity `info`.
- **Source.** react.dev, `useEffect`, the `dependencies` parameter: "If you omit this argument,
  your Effect will re-run after every commit of the component."
  (https://react.dev/reference/react/useEffect). The same page shows the no-array form as a
  deliberate choice ("If you pass no dependency array at all, your Effect runs **after every
  single commit** of your component."), so the message states the behaviour, not a defect.
- **Flags.** A call with exactly one argument, that argument not a spread, whose callee is
  - the identifier `useEffect` imported from `"react"` by a named import (an alias included:
    `import { useEffect as useE } from "react"` flags `useE(fn)`), or
  - a member `X.useEffect` where `X` is the default or namespace import of `"react"`
    (`import React from "react"`, `import * as React from "react"`).
- **Overlap, declared.** `react-hooks/exhaustive-deps` (in eslint-plugin-react-hooks'
  recommended set, as `warn`) reports a missing array only when the Effect calls a state setter
  directly ("Without a list of dependencies, this can lead to an infinite chain of updates.",
  `ExhaustiveDeps.ts`, facebook/react `main`); otherwise it is silent on a missing array.
- **Does NOT see.** `useLayoutEffect` and `useInsertionEffect` (same dependency semantics, not in
  the decided list — recorded as candidates); `useEffect(fn, undefined)` (a second argument is
  present); `useEffect(...args)`; a custom hook that wraps `useEffect`; a global `React` with no
  import; `preact/hooks` or any module other than `"react"`; the name-resolution limits above.
  An `import type` declaration or a `type` specifier binds no value, so it is not an import of
  `useEffect` *(decided in S4)*.
- **Negative fixtures.** `useEffect(fn, [])`; `useEffect(fn, [a])`; `useEffect(fn, deps)`;
  `useEffect(fn, undefined)`; a local function named `useEffect` with no React import;
  `useEffect` imported from `"preact/hooks"`; `useLayoutEffect(fn)`. Positive controls: each of
  the three spellings above, and `useEffect(/* c */ () => {})` spread over several lines.
- **Census.** 0 / 0 in A, B and C; 1 / 0 in D (replica). Real rule (S4): the same.

### PRAC-010 — an async callback passed to `forEach`

- **Fact.** An `async` function is passed to a method named `forEach`; `Array.prototype.forEach`
  does not wait for the promises its callback returns. The message says the receiver's type is
  not checked. Severity `medium`.
- **Source.** MDN, `Array.prototype.forEach()`: "`forEach()` expects a synchronous function — it
  does not wait for promises. Make sure you are aware of the implications while using promises
  (or async functions) as `forEach` callbacks."
  (https://developer.mozilla.org/en-US/docs/Web/JavaScript/Reference/Global_Objects/Array/forEach).
- **Flags.** A call whose callee is a member access with the property name `forEach` (optional
  chaining `a?.forEach(…)` included) and whose first argument is an `async` arrow function or a
  non-generator `async function` expression.
- **Overlap, declared.** typescript-eslint `no-misused-promises` (option `checksVoidReturn`) in
  `recommended-type-checked`: needs type information, so it runs only in a project that set up
  typed linting.
- **Does NOT see.** An async function passed by name (`arr.forEach(handler)` — needs dataflow);
  an async callback wrapped in another call (`arr.forEach(wrap(async …))`); computed access
  (`arr["forEach"](…)`); `Array.prototype.forEach.call(arr, async …)`; library iterators
  (`_.forEach`, `_.each`, `$.each`); `async function*` callbacks; `.map(async …)` without
  `Promise.all` and floating promises in general (left with the agent, below).
- **Fires on, declared.** A user-defined `forEach` method that does await its callback: the
  receiver's type is not checked, and the message says so.
- **Negative fixtures.** A synchronous arrow and function expression; `for (const x of a) await
  f(x)`; `await Promise.all(a.map(async …))`; `a.forEach(handler)`; `a["forEach"](async …)`;
  `a.forEachAsync(async …)`; `"a.forEach(async"` in a string. Positive controls:
  `a.forEach(async (x) => …)`, `a?.forEach(async function (x) {…})`, and the arrow with a
  comment between `async` and its parameters.
- **Census.** 0 in all four corpora (replica; the real rule in S4 agrees). Kept by the owner's
  decision for its severity, not its frequency.

### PRAC-011 — `fetch` with no `signal`

- **Fact.** The call passes no `AbortSignal` in its options: the options argument is absent, or
  is an object literal with no `signal` property. The message says that a signal carried by a
  `Request` passed as the first argument is not checked, and it never says the request cannot
  time out. Severity `low`.
- **Source.** MDN, `RequestInit`, `signal`: "An AbortSignal. If this option is set, the request
  can be canceled by calling abort() on the corresponding `AbortController`."
  (https://developer.mozilla.org/en-US/docs/Web/API/RequestInit; the page's markup links
  `AbortSignal` and `abort()`, quoted here as plain text). No source was found that documents a
  default request timeout for browsers, so the message states only that no signal is passed.
- **Flags.** A call whose callee is the identifier `fetch`, `globalThis.fetch` or `window.fetch`,
  where the file neither imports nor declares a top-level binding named `fetch`, and whose
  arguments are either
  - one argument (no options), the first argument not a `new Request(…)` expression; or
  - two arguments, the second an object literal with no spread element, no computed key and no
    property whose key is `signal` (identifier key, string key `"signal"`, shorthand `signal`,
    or a method or getter named `signal`).

  A call with a spread argument (`fetch(...args)`) is not flagged, and neither is an options
  literal with a computed key (`{ [k]: v }`, `{ ["signal"]: s }` included): the rule cannot read
  them *(decided in S4, a technical gap: the attack listed only identifier, string and shorthand
  keys)*. The file-level guard also covers top-level bindings named `window` and `globalThis`,
  for the two member spellings.
- **Does NOT see.** Options passed through a variable, a function call, a conditional or a
  spread (`fetch(u, opts)`, `fetch(u, { ...base })`) — not flagged, the rule cannot read them;
  a `Request` built elsewhere and passed by name (flagged with the message's caveat — known
  noise); `fetch` rebound (`const f = fetch`) or called through `.call`/`.apply`; wrappers and
  clients (`axios`, `ky`, `ofetch`, a project's `apiFetch`); a file that imports or declares its
  own `fetch` (not flagged, guarded); whether a passed signal is ever aborted; `signal: undefined`
  or `signal: null` (a `signal` property is present, so not flagged); runtime default timeouts.
- **Negative fixtures.** `fetch(u, { signal })`; `fetch(u, { signal: AbortSignal.timeout(5000) })`;
  `fetch(u, { "signal": s })`; `fetch(u, opts)`; `fetch(u, { ...opts })`;
  `fetch(new Request(u, { signal }))`; a file with `import fetch from "node-fetch"`; a top-level
  `function fetch() {}`; `obj.fetch(u)`. Positive controls: `fetch(u)`, `fetch(u, { method:
  "POST" })`, `window.fetch(u)`, `fetch(/* c */ u)`, and an options literal spread over several
  lines with a comment inside.
- **Census.** No options: 1 in A, 25 in B, 2 in C, 0 in D; literal options without `signal`: 7
  in A, 35 in B, 0 in C, 0 in D (replica). Real rule (S4), both forms together: 8 / 0 in A,
  60 / 0 in B, 2 / 0 in C, 0 in D — the replica's two rows added.

### PRAC-012 — `.catch` with an empty handler

- **Fact.** The rejection is caught by a handler with an empty body and discarded: the promise
  `catch` returns fulfils with `undefined`. The message says the receiver's type is not checked.
  Severity `low`.
- **Source.** MDN, `Promise.prototype.catch()`: "If `onRejected` is called, the returned promise
  will resolve based on the return value of this call, or reject with the thrown error from this
  call." (https://developer.mozilla.org/en-US/docs/Web/JavaScript/Reference/Global_Objects/Promise/catch).
- **Flags.** A call whose callee is a member access with the property name `catch` (optional
  chaining included) and whose only argument is an arrow function or function expression, with
  any parameters, whose body is a block holding no statement. A block holding only a comment
  is flagged too: the fact (the rejection is discarded) holds, and the comment is the
  developer's note for the agent to read.
- **Overlap, declared.** ESLint `no-empty` (in `eslint:recommended`) reports empty block
  statements and ignores blocks with a comment, but not empty function bodies; typescript-eslint
  `no-empty-function` reports empty functions and is in its `stylistic` set, not in
  `recommended`.
- **Does NOT see.** Expression bodies that also discard (`() => null`, `() => undefined`,
  `() => void 0`); a named no-op (`.catch(noop)`); the second argument of `.then(ok, () => {})`;
  an empty `catch {}` clause of a `try` statement (ESLint's `no-empty`); `async` handlers with
  an empty body are flagged like any other.
- **Fires on, declared.** A method named `catch` on something that is not a promise.
- **Negative fixtures.** `.catch((e) => log(e))`; `.catch(handle)`; `.catch(() => null)`
  (declared not seen); `.then(ok, () => {})`; `try { … } catch {}`; `.finally(() => {})`.
  Positive controls: `.catch(() => {})`, `.catch((_e) => {})`, `.catch(function () {})`,
  `p?.catch(() => {})`, and `.catch(() => { /* ignore */ })`.
- **Census.** 1 in A, 0 in B, 13 in C, 0 in D (replica). Real rule (S4): 1 / 0 in A, **0 / 1 in
  B**, 13 / 0 in C, 0 in D. The B hit is a handler whose block holds only a comment, which this
  section flags and the replica did not count.

### PRAC-013 — JSX `key` equal to the `.map` index

- **Fact.** The `key` is the second parameter of a `.map` callback, which for
  `Array.prototype.map` is the element's index. The message says the receiver's type is not
  checked. Severity `low`.
- **Source.** react.dev, "Rendering Lists": "But the order in which you render items will change
  over time if an item is inserted, deleted, or if the array gets reordered. Index as a key often
  leads to subtle and confusing bugs." (https://react.dev/learn/rendering-lists). The same page
  names an exception: "(This is a rare case where index as a key is acceptable because a poem's
  lines will never reorder.)" — which is why the message states the fact and the agent judges.
- **Flags.** In a `.tsx` file, a JSX attribute `key` whose value is an expression container
  holding exactly one identifier, where that identifier is the second parameter of the nearest
  enclosing arrow function or function expression, and that function is the first argument of a
  call whose callee is a member access with the property name `map` (optional chaining
  included). The element may be nested anywhere in the callback's body, `<Fragment key={i}>` and
  `<React.Fragment key={i}>` included, as long as no inner function stands between it and the
  callback.
- **Overlap, declared.** eslint-plugin-react `no-array-index-key` is not in that plugin's
  `recommended` configuration (which does include `react/jsx-key`).
- **Does NOT see.** Keys derived from the index (`` key={`row-${i}`} ``, `key={String(i)}`,
  `key={i.toString()}`, `key={i + 1}`); `Array.from(a, (x, i) => …)`, `.flatMap`,
  `React.Children.map(children, (c, i) => …)`; elements built in a `for` loop or `forEach` and
  pushed to an array; a callback passed by name; `.ts` files (no JSX); `.jsx` files (out of
  scope, R7 point 10).
- **Fires on, declared.** A `.map` method on something that is not an array; a variable declared
  inside the callback that shadows the index (`const i = x.id; … key={i}`) — the rule does not
  resolve that binding *(declared in S4)*.
- **Negative fixtures.** `key={item.id}`; `key={i}` inside an inner function nested in the
  callback whose own parameters shadow `i`; `key={i}` where `i` is the FIRST parameter;
  `` key={`row-${i}`} `` (declared not seen); `Array.from(a, (x, i) => <li key={i} />)`; a `.ts`
  file. Positive controls: `a.map((x, i) => <li key={i} />)`, `a.map(function (x, i) { return
  <li key={i} /> })`, `a?.map(({ id }, index) => <Row key={index} />)`, and
  `<li key={/* c */ i} />`.
- **Census.** 19 in A, 2 in B, 14 in C, 1 in D (replica). Real rule (S4): the same, all in
  non-test files.

### PRAC-014 — `process.env.X!`

- **Fact.** An environment variable read is asserted non-null with `!`; `@types/node` types each
  `process.env` entry as possibly `undefined`, and the assertion does not change runtime
  behaviour. The message says the rule does not look for a check elsewhere. Severity `low`.
- **Sources.** The TypeScript handbook, "Non-null Assertion Operator (Postfix `!`)": "Just like
  other type assertions, this doesn't change the runtime behavior of your code, so it's
  important to only use `!` when you know that the value _can't_ be `null` or `undefined`."
  (https://www.typescriptlang.org/docs/handbook/2/everyday-types.html). `@types/node`
  (DefinitelyTyped, `types/node`): `interface ProcessEnv extends Dict<string> {}`, with
  `interface Dict<T> { [key: string]: T | undefined; }`
  (https://github.com/DefinitelyTyped/DefinitelyTyped/tree/master/types/node).
- **Wording changed from the decision table.** The table's fact reads "asserted non-null
  without a check". The rule cannot see a check made earlier
  (`if (!process.env.X) throw …; use(process.env.X!)`), so "without a check" would affirm
  something it did not establish (R1). The message says the assertion is there and that a check
  elsewhere is not examined.
- **Flags.** A non-null assertion whose operand is `process.env.NAME` or `process.env["NAME"]`,
  where `process` is the global or is imported from `"process"` or `"node:process"`, and the
  file declares no other top-level binding named `process`.
- **Overlap, declared.** typescript-eslint `no-non-null-assertion` reports every `!` and is in
  its `strict` set, not in `recommended`.
- **Does NOT see.** A destructured read (`const { X } = process.env; X!`); an alias
  (`const env = process.env; env.X!`); `import.meta.env.X!` (Vite's environment object); `Bun.env`
  and `Deno.env.get`; `process.env.X as string` (an `as` assertion, also unchecked at run time);
  wrappers (`env("X")!`); validation libraries; a check elsewhere that makes the assertion safe;
  a parenthesized operand (`(process.env.X)!`) and an index that is not a string literal
  (`process.env[name]!`) *(declared in S4)*.
- **Negative fixtures.** `process.env.X ?? "d"`; `process.env.X || "d"`; `process.env.X as string`
  (declared not seen); `const { X } = process.env`; `other.env.X!`; a file with its own top-level
  `const process = …`. Positive controls: `process.env.X!`, `process.env["X"]!`, the same with
  `import process from "node:process"`, and `process.env./* c */X!`.
- **Census.** 1 in A, 1 in B, 0 in C, 0 in D (replica). Real rule (S4): the same, both in
  non-test files.

### Candidates left out, with their reason

Each is declared as non-coverage in TypeScript's practices coverage, with this reason.

- **`console.*`.** Censused at 473 / 2 in A, 197 in B, 31 in C, 2 in D (`console.log` alone 120,
  101, 1, 0). ESLint's `no-console`, which is not in `eslint:recommended`, says: "If you're using
  Node.js, however, `console` is used to output information to the user and so is not strictly
  used for debugging purposes. If you are developing for Node.js then you most likely do not
  want this rule enabled." (https://eslint.org/docs/latest/rules/no-console). Whether a file
  runs in a browser or a server is not visible from its syntax in a mixed Next.js app.
- **`await` inside a loop.** Censused at 58 / 2 in A, 2 / 2 in B, 1 / 0 in C, 2 / 0 in D. ESLint's
  `no-await-in-loop`, not in `eslint:recommended`, says: "In many cases the iterations of a loop
  are not actually independent of each other, and awaiting in the loop is correct."
  (https://eslint.org/docs/latest/rules/no-await-in-loop). Whether the iterations are
  independent is intent.
- **A `catch` that only logs.** Censused at 49 in A, 11 in B, 38 / 2 in C, 3 in D. No primary
  source was found that calls it a defect; for Go, swallowed errors were declared as the agent's
  (see [What stays with the agent](#what-stays-with-the-agent-stated-as-non-coverage)).
- **The two Next.js environment rules** (a client module reading a non-public variable; a
  dynamic `process.env[name]` lookup). 0 hits in every corpus (the second 0 in non-test code);
  telling a client module from a server one needs the module graph, not one file.
- **`as unknown as T`.** Censused at 31 / 170 in A, 3 / 28 in B, 4 / 10 in C, 0 / 3 in D. The
  TypeScript handbook presents the double assertion as the sanctioned escape: "If this happens,
  you can use two assertions, first to `any` (or `unknown`, which we'll introduce later), then
  to the desired type" (https://www.typescriptlang.org/docs/handbook/2/everyday-types.html). The
  source does not call it a defect.
- **What `tsc` strict or the recommended lint sets already show** — untyped props and hook
  dependencies — see [What the default tools already show](#what-the-default-tools-already-show-typescript).
- **Also recorded as candidates, not decided:** `useLayoutEffect` and `useInsertionEffect` with
  no dependency array (PRAC-009); `.catch(() => null)` and the other expression-body forms
  (PRAC-012).

### What stays with the agent (TypeScript)

These need types, dataflow or intent, which a deterministic syntax check cannot establish:
floating promises (a promise neither awaited nor handled); `.map(async …)` without
`Promise.all`; `fetch` without a `response.ok` check; races and missing cleanups in Effects;
validation of environment variables; whether a `Request` passed by name carries a signal;
whether an `any` is a deliberate boundary.

### What the default tools already show (TypeScript)

Read on 2026-12-12 from each project's own source, on the branch named: typescript-eslint
`main` (`packages/eslint-plugin/src/configs/flat/*.ts` and the rule docs); ESLint `main`
(`packages/js/src/configs/eslint-recommended.js`, `docs/src/rules/*.md`); eslint-plugin-react
`master` (`index.js`, `docs/rules/no-array-index-key.md`); eslint-plugin-react-hooks in
facebook/react `main` (`packages/eslint-plugin-react-hooks/src/index.ts`,
`src/rules/ExhaustiveDeps.ts`); the TypeScript website `v2` (handbook and TSConfig reference);
react.dev `main`; mdn/content `main`; Next.js `canary` (`docs/`); Vite `main` (`docs/`); GitHub
Linguist `main` (`lib/linguist/generated.rb`, `vendor.yml`); DefinitelyTyped `master`
(`types/node`); Go `master` (`src/cmd/go/internal/generate/generate.go`). Release versions were
not pinned; the lists can change upstream.

| what | tool and rule | in its recommended set? |
|---|---|---|
| explicit `any` | typescript-eslint `no-explicit-any` | yes: `recommended` (also `strict`, `recommended-type-checked`) — but three of the four censused projects do not run the typescript-eslint layer |
| implicit `any`, untyped props | `tsc` `noImplicitAny`, part of the `strict` family ("Turning this on is equivalent to enabling all of the _strict mode family_ options", TSConfig reference, `strict`; the reference's own data links `strict` to `noImplicitAny`) | `strict: true` was set in every censused app |
| hook dependencies | eslint-plugin-react-hooks `exhaustive-deps` | yes, as `warn` (`rules-of-hooks` as `error`) |
| a missing dependency array | the same rule, only when the Effect calls a state setter directly | — |
| async callback to `forEach`, floating promises | typescript-eslint `no-misused-promises`, `no-floating-promises` | `recommended-type-checked` only (needs typed linting) |
| empty function bodies | typescript-eslint `no-empty-function` | `stylistic` only |
| empty block statements | ESLint `no-empty` | yes, `eslint:recommended` |
| non-null assertions | typescript-eslint `no-non-null-assertion` | `strict` only |
| index as `key` | eslint-plugin-react `no-array-index-key` | no (`recommended` has `jsx-key`) |
| `console.*`, `await` in a loop | ESLint `no-console`, `no-await-in-loop` | no |

### The honest limit of the evidence (TypeScript)

One study speaks of LLM-written TypeScript: Lee, Ul Hassan and Hindle, "Mining Type Constructs
Using Patterns in AI-Generated Code" (MSR '26, arXiv:2602.17955v2,
https://arxiv.org/abs/2602.17955). Its abstract: "Our findings show that, in contrast to humans,
AI agents are 9x more prone to use the 'any' keyword." It measured pull requests of the AIDev
dataset (545 agent and 269 human TypeScript pull requests after its filtering; mean `any`
additions per pull request 2.16 against 0.24). Its own stated limits (this and the next quotes
are from the PDF's extracted text, with its line-end hyphenation rejoined): "our data filtering
framework relies on custom regex-based parsers to identify type-related PRs", which "may
under-report the usage of novel or complex type features", and "the influence of user-specified
type safety requirements on agent performance remains outside our study’s scope." The same
paper reports agent pull requests "are also more likely to introduce overly type-related
anti-patterns, such as non-null assertions and type assertions" — about non-null assertions in
general, not about `process.env`.

So `any` (PRAC-003) has TypeScript-specific evidence about LLM-written code; PRAC-014 has
indirect evidence (non-null assertions in general); **nothing ties PRAC-009, PRAC-010, PRAC-011,
PRAC-012 or PRAC-013 to LLM output.** Three of the seven rules had zero or one hit per corpus in
the replica. The set rests on the official documentation quoted above and on detection that is
certain from syntax, not on measured frequency in generated code.

## Open decisions (owner)

These are the owner's. The spec does not decide them; every requirement and test that
depends on one is marked **[depends on (b)]** or **[depends on (c)]**. Decision (d) is closed.
Decision (e) is open; until it is decided S4 implements its default (R2 point 4).

**(b) Practices in `codefit-scan-all`: by default, or opt-in.**
- *By default:* every existing user's `score.global` moves on upgrade (R6), and a user
  `score_weights` map without `practices` hits (c) at once. The dimension is seen without
  configuration.
- *Opt-in* (for example `sensors.practices.enabled: true` required for scan-all): no score
  moves until the user asks; the dimension is invisible to whoever never reads the release
  notes. The standalone tool is unaffected either way.

**(c) A user `score_weights` map that does not name `practices`, once practices is measured.**
- *Hard error* (today's code, `scanall.go:806-811`): the user learns at once and must edit
  `.codefit.yaml`; until they do, scan-all returns no result at all.
- *"Practices not weighted" with a note:* scan-all keeps working; `by_dimension.practices` is
  reported and `score.global` is computed without it; the note names the missing key. This
  makes practices the one dimension a partial map may omit, which `MissingWeights`'s current
  contract (ADR 0021) does not allow, so it needs its own ADR.

**(d) `http.DefaultClient.Do` in PRAC-007 — decided (owner, 2026-12-12).** Leave it out:
PRAC-007 does not flag `http.DefaultClient.Do`, and the rule's coverage limit declares it as a
form not seen, because the request passed to `Do` may carry a context deadline the rule cannot
see. (The other option was to flag it with a message that could only say the client has no
`Timeout`.)

**(e) TypeScript's default test paths (raised by the S4 attack, F6). Open — the spec does not
decide it.** TypeScript's `DefaultPathCriticality()` classifies only `**/*.test.ts`,
`**/*.test.tsx`, `**/*.spec.ts` and `**/*.spec.tsx` as `test`
(`internal/providers/typescript/typescript.go:77-83`). Common test locations it misses:
`__tests__/**`, `*-spec.ts`, `*.stories.tsx`, `cypress/**`, `*.cy.ts`, `__mocks__/**`.
- *Widen the shared defaults:* practices findings in those paths become `info` without any
  config, as Go's `_test.go` ones are. But the same globs are what `codefit init` writes into a
  new `.codefit.yaml` (`internal/scaffold/detect.go:213`), so every project initialised
  afterwards also gets its **security** findings in those paths re-weighted (a finding on a
  `test` path is forced to `info` under the default test mode, RF-10) — a security change made
  by a practices slice. Existing config files are not rewritten.
- *Keep the shared defaults (the spec's default until decided):* nothing changes for security
  or for `codefit init`; a practices finding in those paths keeps its natural severity
  (`medium` for PRAC-010, `low` for four rules), and TypeScript's practices coverage declares the
  limit (R2 point 4). A developer can classify them with `project.path_criticality`.

## Out of scope, stated

- **`codefit-review-code` and `codefit-scan-tests`** are threads H3 and H2 — not this one.
- **The old statement "the Go provider is unreachable through MCP" is withdrawn.** It was
  true when written; Go is exposed for security scanning and the surface tools
  (`registry.go:56`, [ADR 0065](../decisions/0065-go-is-exposed-because-the-response-declares-what-it-lacks.md)).
  The conclusion drawn from it — that only TypeScript rules make the dimension a product — is
  withdrawn with it: the tool ships for Go first (R7). Go still has no
  `internal/providers/golang/coverage.go`; `codefit-coverage` derives Go's answer from its
  `Capability()` (ADR 0065).
- **Aligning the security sensor** with practices on criticality without a config file (R2),
  on parse failures (R7 point 6) and on `testdata`/generated files (R7 point 7) is not part of
  this thread; each difference is declared in the practices response.
- **(S4) The rule engine's defects found by the S4 attack are not fixed in S4.** They affect the
  SHIPPED TypeScript security rules, so fixing or declaring them is a separate decision for the
  owner (backlog): `patterns` and `pattern-either` set beside `pattern` load and are silently
  ignored (F3, `internal/core/ruleengine/engine.go:223-245`); a comment inside a matched node
  makes the match fail, because comments are named children and arity is exact (F5, probe
  above; this is a false all-clear class for the security rules); `pattern-not` cannot use the
  base bindings (A2); object-subset matching backtracks over every member (A3); and analysis
  time on long one-line input grows faster than size (A1). S4 writes no YAML and depends on
  none of them.
- **(S4) JavaScript grammars.** `.js`, `.jsx`, `.mjs`, `.cjs`, `.mts` and `.cts` are not parsed
  for practices in S4; they are counted (R7 point 10). Reading them needs grammar and extension
  decisions of their own.
- **(S4) `useLayoutEffect`, `useInsertionEffect`, the expression-body forms of an empty
  `.catch` handler, and keys derived from the index** are recorded as candidates, not built.

## Inherited limits (declared, not fixed here)

- **Identical lines share one identity** (finding 12): two hits of the same rule on two lines
  with the same text in one file get the same fingerprint, and the baseline keeps one of them.
- **(S4) Several hits of one rule on one line share one identity** (F11): the identity has the
  line's text and no column, so two `any` on one line, or every hit of one rule in a minified
  one-line file (under the 1 MiB bound), are one baseline item. The response lists and counts
  each hit. Computing the line text for each finding re-splits the file today
  (`internal/sensors/practices/practices.go:300-309`); on a long one-line file with many hits
  that cost grows with hits × size, which the per-file bound (R7 point 11) caps.
- **`root` is not validated, symlinked files are read, other languages' files are skipped
  without a count** (finding 13), as in the security walk. The practices response counts the
  files it skipped for extension; the other two are declared limits.

## Slicing

| slice | content | documentation blast radius |
|---|---|---|
| **S1** | The weight re-balance (R6) alone: `DefaultWeights`, the inverted test, the score-shape test, the ADR + its superseding note. No sensor yet. | — |
| **S2** | The rules audit (R1): each existing Go PRAC rule taught to check what it claims, or dropped with its reason recorded in the manifest. It added no rule (see [The Go rule set](#the-go-rule-set)). | — |
| **S3** | The sensor + the standalone tool, Go only (R2, R3, R5, R7, R8 point 1): walk with `testdata`/generated skips and per-file parse failures, criticality with the provider-defaults fallback, fingerprints, `OwnedCategories`, registration in `registeredSensors()`, the `PracticesCheck` exposure flag, `codefit-check-practices` with its `measured: false` cases, coverage block and budget. New ADRs written with the code: criticality reach (supersedes nothing, adds to ADR 0070), the exposure flag. | `internal/mcp/server.go` (register the tool; its description names Go only and the `measured: false` cases); `internal/scaffold/skill.go`, with `TestSkillNamesEveryRegisteredTool`, `TestSkillNamesEveryRegisteredTool_ForEveryLanguage` and `TestSkillOmissionAllowlistHasNoGhosts` (`internal/mcp/skill_tools_test.go`) — the tool is taught or allowlisted with its reason; `internal/mcp/scan.go` `deriveManifest` and the two coverage guards (R7 point 9); `internal/providers/registry/registry.go` and its exposure tests; `COVERAGE.md` (the Go practices paragraph); `docs/guide/languages.md` and `docs/guide/tools.md`; `CHANGELOG.md`. The stale comment at `internal/mcp/scanall.go:1129-1130`. |
| **T3** | The Go rule set: PRAC-001 and PRAC-005 refinements, PRAC-006, PRAC-007, PRAC-008, each with its census re-measured by the real rule. | `internal/providers/golang/capability.go` (`Declared`, `Limits`); `COVERAGE.md`; `docs/guide/languages.md`; `CHANGELOG.md`; the skill if it enumerates rules. |
| **S4** | The TypeScript rule set ([The TypeScript rule set](#the-typescript-rule-set)): `PRAC-003` and `PRAC-009`–`PRAC-014` as hand-written Go checks in the TypeScript provider (ADR 0083 D2), replacing the `AnalyzePractices` stub (`internal/providers/typescript/typescript.go:191-194`); **no YAML, `rules/typescript/practices/` is not created**. With them: the per-file parse status for error-recovering parsers and the tool error for non-parse provider errors (R7 point 6); the provider-declared walk policy for TypeScript (R7 point 7); the related-extension counts (R7 point 10); the 1 MiB per-file bound (R7 point 11); the check-set locks (R7 point 12); TypeScript's practices entries in its hand-written manifest and the guard that reads the served manifest (R7 point 9); the fixed-part budget rule, list caps and the per-language lock (R8 point 3); R11's id rules and the `PRAC-004` lock; each rule's census re-measured by the real rule. TypeScript's `PracticesCheck` is set in the same change as its non-empty check set. **Tests that relied on TypeScript having no practice rules move to a synthetic registry entry** (a provider declaring no practices rule, built in the test, never added to the real table): `internal/mcp/checkpractices_test.go:129-152` (`TestCheckPractices_TypeScriptIsNotMeasured`); `internal/providers/registry/practices_exposure_test.go:41-57` (`TestPracticesCheckLock_CatchesAnEntryWithNoRules`, whose precondition fails the day TypeScript declares a rule) and `:59-70` (`TestExposedForPractices_IsExactlyGo`, which becomes "is exactly Go and TypeScript"); `internal/scaffold/skill_practices_test.go:52-60` (the "no rules" branch); the snapshot `internal/providers/registry/exposure_test.go:33-34` is updated; the comment at `internal/mcp/config_strict_test.go:42-44` is corrected (its TypeScript row stays: a broken config is a tool error either way). New ADR(s) written with the code: the mechanism; the practices parse status and the walk policy; the bound and the fixed-part budget rule. ADRs 0083, 0089, 0090, 0102 and 0104 are not edited. | Code (verified at `32aec1e`): `internal/providers/typescript/typescript.go` (stub `:191-194`; extensions `:75`; test globs `:77-83` unchanged unless (e)); `internal/providers/typescript/capability.go` (`Practices` empty and its doc "AnalyzePractices is a stub", `:8-17`, `:27-30`); a new checks file and the twin of `internal/providers/typescript/control_a_test.go`; the new optional interfaces beside `internal/providers/fileanalyzer.go`; `internal/sensors/practices/practices.go` (error-only parse path `:172-178`, Go-only skips `:46-55` and `:136-151`, extension lump `:149-151`); `internal/mcp/practices.go` (`practicesExposed` `:156-158`, notes `:246-257`, `:330-345`, `:362-366`, `fitPractices` `:454-486`); `internal/mcp/scopeblock.go` (`unmatched_withheld`); `internal/mcp/coverage_practices_guard_test.go`; `internal/providers/registry/registry.go` (TypeScript entry and comment `:78-81`, and the stale "four practices rules" `:66-68`). Documentation: `internal/providers/typescript/coverage.go` (practices entries, R7 point 9) and its mirror `COVERAGE.md`; `internal/mcp/server.go:162-180` (the description says "Today only Go has practice rules", "every language but Go", and names `testdata`); `internal/scaffold/skill.go` and the regenerated `.claude/skills/codefit/SKILL.md` (TypeScript gains its rule ids and the best-practice trigger, `TestSkillTeachesPracticesPerLanguage`); `docs/guide/languages.md`; `docs/guide/tools.md`; `CHANGELOG.md`; `README.md` if its status strip names the languages practices covers. |
| **S5** | The per-rule severity config (R10). | `internal/config/` (struct, validation, strict keys); the guide page that documents `.codefit.yaml` keys; the coverage block (rules switched off); `CHANGELOG.md`. |
| **DoD** | Wired into `scan-all` with its own section and its `by_dimension` entry (R4, R6, R8 point 2, R9). Per ADR 0016 the dimension is not ready until `scan-all` runs it. **[depends on (b), (c)]** | `server.go` scan-all description and its lock tests; the skill; `internal/mcp/score_test.go`; the coverage claims lose "not run by scan-all"; `COVERAGE.md`; `docs/guide/tools.md`; `CHANGELOG.md` with the score change (S6 of the feature); the ADR for the practices budget share and the prune scope. |

## Test contract

Each proven by **mutation** — break the behavior, watch it fail, restore, watch it pass — with
both runs written where a reviewer sees them. Each detector test also carries the negative
fixtures listed for its rule in [The Go rule set](#the-go-rule-set) or
[The TypeScript rule set](#the-typescript-rule-set). The slice that owns each
entry is in brackets; elsewhere in this spec entry *n* is cited as TC*n*.

1. **[S1]** The weight re-balance moves **no** score produced today: same findings, same
   measured set, identical `ScoreSummary` before and after. *(Mutation: give `complexity` a
   measured value.)*
2. **[S1]** `MissingWeights` still fails loudly for a genuinely unweighted measured dimension.
3. **[S2, T3]** Every rule this thread keeps: a fixture that has the thing the message names,
   and a fixture that has the *shape* but not the claimed property, which must NOT fire.
4. **[S3]** A practices finding carries a non-empty fingerprint, and two rules on one line get
   different fingerprints.
5. **[S3]** A practices finding in a path classified `test` is re-weighted by criticality, with
   no rule consulting the filename itself.
6. **[S3]** Practices findings never enter `AggregateEndpoints`: a project with a practices
   finding and no handler produces no endpoint at line 0.
7. **[S3]** `TestOwnedCategories_NoOverlap` includes the practices sensor, and fails if its
   categories collide with another sensor's.
8. **[DoD]** `scan-all` without the practices sensor is **byte-identical** to today — the
   section is absent, not empty, and `by_dimension.practices` is `null`, never `100`.
9. **[S3]** A registered language with no practices rules (TypeScript at S3) answers
   `measured: false` with the note that codefit has no practice rules for it yet, and no
   findings. *(Mutation: answer `measured: true` for it.)*
10. **[S3]** A Go project with no `.go` file under `root`, and a request whose `changed_files`
    names none, each answer `measured: false` with their own note.
11. **[S3]** `sensors.practices.enabled: false` answers `measured: false` with a note naming the
    key.
12. **[S3]** Every response — measured and each `measured: false` case — carries the practices
    coverage block: declared ids, PRAC-004 excluded with its reason, the limits, the path
    classification source.
13. **[S3]** The registry lock: an entry with `PracticesCheck` set and an empty
    `Practices.Declared` fails; Go is resolved for practices through `PracticesCheck`, not
    `SecurityScan`. *(Mutation: resolve through `SecurityScan`.)*
14. **[S3]** The standalone response over its budget withholds the tail in the declared order,
    keeps the complete per-rule and per-severity counts, and says what it withheld.
15. **[DoD]** A project with a practices flood larger than the whole response budget: every
    endpoint the same project renders without practices is still rendered, and the baseline is
    saved. *(Mutation: fit practices after endpoints.)* **[depends on (b)]**
16. **[DoD]** A practices finding withheld by the budget keeps its previous stored state and is
    reported as new on the next scan.
17. **[S3]** With no `.codefit.yaml`, a `panic` in a Go `_test.go` file of a library package is
    `info`, and the response says the classification came from provider defaults.
18. **[S3]** `sensors.security.test_severity: keep` does not change a practices finding's
    severity.
19. **[S3]** A Go project with one file that does not parse: the run completes, that file is
    listed with its reason, the other files' findings are reported. A project whose every file
    fails answers `measured: false`.
20. **[DoD]** The baseline round trip: a practices finding observed by scan-all, accepted with a
    reason, then reported as `known` rather than `new`.
21. **[DoD]** `codefit-baseline-prune` prunes a resolved practices item and never prunes one
    still present.
22. **[S5]** A `rules` key that is not a declared practices id (including `PRAC-004` and
    `no_any`) stops the load with a located error.
23. **[S5]** `critical` is rejected as a value.
24. **[S5]** A rule set to `off` produces no finding and is listed as switched off in the
    coverage block.
25. **[S5]** A rule set to `high` on a test path is `info` under the default test mode.
26. **[DoD]** With practices measured and a user `score_weights` map without `practices`, the
    behaviour chosen in (c). **[depends on (c)]**
27. **[DoD]** `score.global` with practices measured equals `Compute` over the measured set
    with the practices weight (the R6 example as a fixture). **[depends on (b)]**
28. **[S4]** The check-set twin of Control A: the ids in TypeScript's check table equal
    `Capability().Practices.Declared`, both directions, and each check fires through the real
    `AnalyzePractices` on its positive fixture. Its own positive control seeds a wrong set and
    requires the comparison to fail. *(Mutations: remove one check from the table with
    `Declared` unchanged; add an id to `Declared` with no check; make one check return nothing —
    each fails.)* (R7 point 12)
29. **[S4]** A provider exposed for practices whose `PracticeCheckIDs()` is empty, or differs from
    `Declared`, is a tool error naming the ids, through the real handler with a synthetic
    registry entry — never `measured: true` with zero findings, never `measured: false`.
    *(Mutation: drop the comparison in the handler — the synthetic provider answers measured and
    clean, and the test fails.)* (R7 points 3 and 12)
30. **[S4]** An error from `PracticesFileAnalyzer` that is not a parse status fails the run as a
    tool error; it is never listed in `parse_incomplete` and the answer never says "every
    auditable file in scope failed to parse". *(Mutation: route the error to `parse_error` as
    the Go path does.)* (R7 point 6)
31. **[S4]** A TypeScript project with `let a: any` on line 1 of one file, `}}}}` on line 3 of the
    same file, and a second clean file: the PRAC-003 finding on line 1 is reported, the file is
    listed with reason `error_node` and line 3, `parse_status_reported` is true, the scope note
    carries the "not evidence of a clean file" sentence, and `measured` is true. A project whose
    only file is read in part answers `measured: true` with the "no file was read whole" note.
    *(Mutation: analyse through `AnalyzePractices` instead of the new interface — the list is
    empty and the test fails.)* (R7 point 6)
32. **[S4]** TypeScript answers `measured: false`, each with its own note and counts, for: only
    `.d.ts` files; only files over the bound; only `.js` files; only generated files; an empty
    root. *(Mutation: increment `Analysed` for skipped or oversize files.)* (R7 point 3)
33. **[S4]** Go is unchanged: the existing Go practices tests pass unmodified, and a differential
    against `32aec1e` of `codefit-check-practices` for `go` on the S3/T3 fixtures (and on a
    scratch copy of this repository) is byte-identical except for fields S4 adds by
    requirement (named in the commit). (R7)
34. **[S4]** TypeScript's walk policy: `types.d.ts` holding `any` gives no finding and is counted
    in `skipped`; `.next/types/x.ts` holding `any` is not walked and is counted; a file whose
    first line is `// Code generated by protoc-gen-ts_proto. DO NOT EDIT.` and a file under
    `__generated__/` are named as generated and get no check; a file with a `// @generated`
    banner is audited (declared limit). The TypeScript response's notes never contain
    `testdata`; Go's still do. *(Mutations: drop `.d.ts` from the policy; hard-code the Go note
    in `internal/mcp` — each fails.)* (R7 point 7)
35. **[S4]** One file each of `.js`, `.jsx`, `.mjs`, `.cjs`, `.mts`, `.cts` is counted per
    extension in `unread_related_extensions`, and a `.md` file in `other_extension`; neither
    count includes the other's. *(Mutation: lump them back into `other_extension`.)* (R7 point 10)
36. **[S4]** A `.ts` file of 1,048,577 bytes holding `any` gives no finding, is listed in
    `skipped.oversize` with its size, and is not analysed; one of exactly 1,048,576 bytes is
    analysed. *(Mutation: remove the bound check.)* (R7 point 11)
37. **[S4]** With a budget below the fixed part, the response renders no finding, sets
    `budget.fixed_part_over_budget`, and its note names both sizes; it never says the findings
    "did not fit" alone. With 25 parse-incomplete files and 25 unmatched paths, each list holds
    20 entries and its `…_withheld` count is 5, and `ScopeBlock.Validate` holds the practices
    invariant. Other tools' scope blocks are byte-identical. *(Mutation: drop the fixed-part
    check in `fitPractices`.)* (R8 point 3)
38. **[S4]** The fixed-part lock: for every language the tool runs, the serialized size of a
    measured response with zero findings and every capped list at its cap is at most
    `practicesFixedPartCeiling`. *(Mutation: append 20,000 bytes to one TypeScript limit.)*
    (R8 point 3)
39. **[S4]** The coverage guard reads the manifest each language actually serves: every declared
    practices id of every language the tool runs is in `HandleCoverage`'s index, deterministic,
    with "run by codefit-check-practices" and "codefit-scan-all does NOT run it", and the number
    of ids checked per language equals `len(Declared)`. *(Mutation: delete one TypeScript
    practices entry from `coverage.go`.)* (R7 point 9)
40. **[S4]** Each TypeScript rule, driven through the real provider (never a hand-built tree):
    its positive controls fire with the message, severity and line stated in
    [The TypeScript rule set](#the-typescript-rule-set), and every negative fixture listed for it
    does not fire, each with its reason written in the test. *(Mutation per rule: break the one
    condition the rule's section names — e.g. PRAC-011 ignoring a shorthand `signal`, PRAC-013
    accepting the first parameter, PRAC-009 dropping the `"react"` import check.)*
41. **[S4]** The census is re-measured by the real rules over scratch copies of corpora A–D and
    recorded in the ADR and here, counts and forms only (not a test; an evidence step, like
    T3's).
42. **[S4]** The "no practice rules" path keeps its tests through a synthetic registry entry:
    `measured: false` with "codefit has no practice rules for <language> yet", the registry
    lock's positive control, and the skill's "no rules" branch. *(Mutation: answer
    `measured: true` for the synthetic entry.)*
43. **[S4]** Two `any` annotations on one line produce two findings with one fingerprint
    (pinning the declared limit, R3), so a change to the identity formula is deliberate.
44. **[S4]** Comment-proof: for each rule, the flagged form with a comment inside it and spread
    over several lines still fires. *(Mutation: count comment nodes when a check counts
    arguments or properties.)*
45. **[S4]** No registered provider declares `PRAC-004`, and the TypeScript and Go `PRAC-003`
    entries both exist with severity `info`. *(Mutation: add `PRAC-004` to TypeScript's
    `Declared`.)* (R11)
