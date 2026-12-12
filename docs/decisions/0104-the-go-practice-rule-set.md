# 0104 — The Go practice rule set: seven rules, chosen from primary sources and a census

Date: 2026-12-12
Status: accepted
Feature `phase3-practices`, slice T3 of [the practices spec](../specs/practices-dimension.md),
section "The Go rule set". Builds on [ADR 0056](0056-a-practices-rule-affirms-only-what-it-checked-and-prac-004-is-dropped.md)
(a practices rule affirms only what it checked; `PRAC-004` dropped for good),
[ADR 0102](0102-practices-has-its-own-exposure-flag.md) (the exposure flag that makes
`codefit-check-practices` run Go) and [ADR 0103](0103-path-criticality-reaches-the-practices-sensor.md)
(criticality re-weights test paths). None of them is edited.

## Context

Slice S2 taught the four existing Go rules to check what they claim and dropped `PRAC-004`;
it added no rule. Nobody had decided which rules Go should have. On 2026-12-12 the owner
decided the set from Go's primary sources and a census of two corpora (codefit itself, and a
small private Go project): keep `PRAC-001` (refined), `PRAC-002`, `PRAC-003` (at `info`, by the
owner's word) and `PRAC-005` (refined), and add three rules. The spec records each rule's
source, what it flags, the forms it does not see and the negative fixtures its tests carry.

No study of Go-specific practice mistakes in LLM-written code was found, so "the LLM gets this
wrong" is unsourced for every rule. The set rests on the official guidance and on detection
that is certain from syntax with the file's imports resolved, not on measured frequency in
generated code. Two of the new rules had zero hits in both corpora.

## Decision

1. **Seven rules for Go**, `PRAC-001`, `002`, `003`, `005`, `006`, `007`, `008`.
   `PRAC-004` stays permanently retired and its id is never reused.
2. **`PRAC-001` refined.** No hit when the discarded trailing value is the bool result of one
   of 13 standard-library functions — `strings` and `bytes` `Cut`, `CutPrefix`, `CutSuffix`;
   `os.LookupEnv`; `slices.BinarySearch`, `slices.BinarySearchFunc`; `sort.Find`;
   `runtime.Caller`; `runtime/debug.ReadBuildInfo`; `net/netip.AddrFromSlice` — each signature
   confirmed with `go doc` on Go 1.26.12. The call is resolved through the file's imports
   (aliases and explicit instantiations included). The message is unchanged.
3. **`PRAC-005` refined.** No hit inside `func init()` (Effective Go, "Panic") or a function or
   method named `Must`, or `Must`/`must` followed by an upper-case letter (Google Go Style
   Guide, "Must functions"); a file that declares its own top-level `panic` — function, type,
   variable or constant — gets no hit, through the file-scoped guard `PRAC-003` already used
   for `any`, now one helper (`fileDeclaresTopLevel`).
4. **`PRAC-006` — process exit outside `func main`.** `os.Exit`, `log.Fatal`, `log.Fatalf`,
   `log.Fatalln` anywhere but `func main` of package `main` (Uber Go Style Guide, "Exit in
   Main"). The sources disagree on `log.Fatal` (Google's best practices call it the reliable
   way to stop on an invariant violation), so the message states the fact — the process ends
   there and deferred functions do not run — and never calls it a defect. `func TestMain(m
   *testing.M)` is exempt by its signature, never by the file name (R2).
5. **`PRAC-007` — a request through `http.DefaultClient`.** `http.Get`, `Head`, `Post`,
   `PostForm`, and the same four methods on `http.DefaultClient`. The message says the
   client's `Timeout` is zero unless the program sets it or replaces the client, that
   `net/http` documents a zero `Timeout` as no timeout, that the default transport bounds only
   dialing and the TLS handshake, and that the call takes no context.
6. **Decision (d), closed by the owner on 2026-12-12: `PRAC-007` does not flag
   `http.DefaultClient.Do`.** The request passed to `Do` may carry a context deadline the rule
   cannot see, so "cannot carry a timeout" would be an affirmation it did not check. It is a
   declared form not seen.
7. **`PRAC-008` — the package-level `http.ListenAndServe` / `ListenAndServeTLS`.** Both build
   `&Server{Addr: addr, Handler: handler}` (`go doc -src`, Go 1.26.12); the message says the four
   timeout fields are zero, which `net/http` documents as no timeout. `http.Serve` and
   `http.ServeTLS` are not flagged (not in the decided list; recorded as candidates).
8. **Severities.** `PRAC-006` `low`, `PRAC-007` `medium`, `PRAC-008` `medium` are the spec's
   proposal, pending the owner. Each lives in one const in
   `internal/providers/golang/practices.go` and one test (`TestPracticeNewRuleSeverities`).
9. **Every rule declares its limit.** `Capability().Practices.Limits` carries one limit per
   rule — the forms it does not see and the noise it is known to fire on — cited by reference
   from consts beside the code. `codefit-coverage` serves each Go practices entry with "carries
   a DECLARED LIMIT" and the detail; `codefit-check-practices` serves them in `coverage.limits`.
   `PRAC-002` and `PRAC-003` gain theirs here; they had shipped without.

## What each rule does not see

The authoritative text is the rule's limit in `internal/providers/golang/practices.go`
(mirrored in `COVERAGE.md`); in short:

- shared by the rules that resolve imports (`001`'s table, `006`, `007`, `008`): a dot or blank
  import is not resolved; a local variable that shadows a package name is not detected;
- `PRAC-001`: `_ = f()`, a bare call, a package-level `var v, _ = f()`; methods and non-table
  functions whose last result is a bool still fire;
- `PRAC-002`: a `goto` loop; a deferring function called from a loop;
- `PRAC-003`: `any` in an instantiation, a conversion, a type-switch case; an alias's uses;
- `PRAC-005`: a redeclaration of `panic` in another file or inside a function; a recovered
  panic and a package-level initializer still fire;
- `PRAC-006`: an exiting helper's call sites, `(*log.Logger).Fatal`, third-party loggers,
  `syscall.Exit`, `os.Exit` taken as a value;
- `PRAC-007`: `http.DefaultClient.Do`, custom clients, a program that sets or replaces
  `http.DefaultClient` elsewhere, transport timeouts, third-party clients;
- `PRAC-008`: `http.Server` literals (dataflow), third-party routers, `http.Serve`/`ServeTLS`.

## Evidence: the census re-measured by the real rule

Through the practices sensor, over a scratch copy of codefit at `658e4b0` (corpus A) and of
the small private project (corpus B), non-test / test files, before → after:

| rule | corpus A | corpus B |
|---|---|---|
| PRAC-001 | 26 / 114 → 23 / 108 | 41 / 107 → 39 / 102 |
| PRAC-002 | 0 / 0 → 0 / 0 | 1 / 0 → 1 / 0 |
| PRAC-003 | 7 / 116 → 7 / 116 | 5 / 56 → 5 / 56 |
| PRAC-005 | 1 / 8 → 1 / 8 | 3 / 11 → 3 / 11 |
| PRAC-006 | — → 0 / 0 | — → 1 / 0 |
| PRAC-007, PRAC-008 | — → 0 / 0 | — → 0 / 0 |

`codefit-check-practices` through the server's handler: corpus A 272 → 263 findings, score
43 → 49; corpus B 224 → 218 findings, score 1 → 3. `PRAC-002` and `PRAC-003` findings are
byte-identical before and after on both corpora. The served limits take about 5 KB of the
tool's 40,000-byte response, so fewer findings are rendered before the budget cuts the tail
(corpus A 80 → 69 rendered, corpus B 82 → 70); the counts and the score still cover every
finding.

## Consequences

- An agent asking `codefit-coverage` for Go sees seven practices entries, each qualified by
  its limit, and `codefit-check-practices` names the same seven in its description, its
  `coverage` block and the generated skill.
- `codefit-scan-all` is unchanged: it still does not run practices, so none of these rules
  reaches its score (the closing step of the spec does that).
- The three new severities may change on the owner's word; the change is one const per rule,
  one test and the documents that name them.
- The spec's own attack in T3 corrected three statements before the code: `PRAC-007`'s
  message (the transport bound and a replaced client), `PRAC-006`'s `TestMain` exemption (by
  signature, not by file name), and `PRAC-005`'s guard (a type declaration counts).
