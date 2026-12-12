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
- A code comment in `internal/mcp/scanall.go:1129-1130` still says Go is "registered-but-unexposed
  … (go today)". It is stale like the spec premise was; it is outside this spec and is
  corrected with the S3 code.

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
`TestOwnedCategories_NoOverlap` (`internal/mcp/scope_test.go:33`) iterates the hand-maintained
`registeredSensors()` list (`scope_test.go:16-28`), whose own comment records that a sensor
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

`codefit-check-practices` — its constant exists in `internal/mcp/mcp.go:12`, unregistered.
Input `{root, language, changed_files?}`, honouring layer 0 like every other scanning tool,
and returning the scope block on the same contract.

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
7. **Files the Go tool does not build are not audited.** The practices walk skips `testdata`
   directories (`go help packages`) and files carrying the generated-code header
   (`go/ast.IsGenerated`, which needs `parser.ParseComments`; the provider's `parse` does not
   set it today, `parse.go:23`). Both skips are counted in the response, never silent. The
   security walk is not changed.
8. **Response budget**: R8.
9. **Coverage manifest, once S3 ships.** `codefit-coverage` serves each Go practices id as
   run by `codefit-check-practices`, and states on the same entry that `codefit-scan-all`
   does not run it until the closing step. The guard
   `TestCoverage_NoPracticesIDIsDeterministicWhileNothingRunsPractices`
   (`internal/mcp/coverage_practices_guard_test.go`) and
   `TestHandleCoverage_Go_DeclaredPracticesAreServedAsNotRun`
   (`internal/mcp/coverage_practices_test.go`) are rewritten to check that narrower fact, as
   the guard's own comment requires; deleting them is not the update. At the closing step the
   "not run by scan-all" clause goes, for the languages scan-all runs practices for.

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

## Open decisions (owner)

These are the owner's. The spec does not decide them; every requirement and test that
depends on one is marked **[depends on (b)]** or **[depends on (c)]**. Decision (d) is closed.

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

## Inherited limits (declared, not fixed here)

- **Identical lines share one identity** (finding 12): two hits of the same rule on two lines
  with the same text in one file get the same fingerprint, and the baseline keeps one of them.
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
| **S4** | The TypeScript rules — `rules/typescript/practices/*.yaml`, killing the `AnalyzePractices` stub, with its own sources and census round first. TypeScript's `PracticesCheck` is set when its rules exist. | `internal/providers/typescript/coverage.go` and `capability.go`; registry exposure; `server.go` description; skill; `COVERAGE.md`; `docs/guide/languages.md`; `docs/guide/tools.md`; `CHANGELOG.md`. |
| **S5** | The per-rule severity config (R10). | `internal/config/` (struct, validation, strict keys); the guide page that documents `.codefit.yaml` keys; the coverage block (rules switched off); `CHANGELOG.md`. |
| **DoD** | Wired into `scan-all` with its own section and its `by_dimension` entry (R4, R6, R8 point 2, R9). Per ADR 0016 the dimension is not ready until `scan-all` runs it. **[depends on (b), (c)]** | `server.go` scan-all description and its lock tests; the skill; `internal/mcp/score_test.go`; the coverage claims lose "not run by scan-all"; `COVERAGE.md`; `docs/guide/tools.md`; `CHANGELOG.md` with the score change (S6 of the feature); the ADR for the practices budget share and the prune scope. |

## Test contract

Each proven by **mutation** — break the behavior, watch it fail, restore, watch it pass — with
both runs written where a reviewer sees them. Each detector test also carries the negative
fixtures listed for its rule in [The Go rule set](#the-go-rule-set). The slice that owns each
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
