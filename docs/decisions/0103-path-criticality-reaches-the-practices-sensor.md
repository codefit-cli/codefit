# 0103 — Path criticality reaches the practices sensor, with the provider's defaults when there is no config

Date: 2026-12-12
Status: accepted
Adds to [ADR 0070](0070-path-criticality-is-configurable-and-reaches-only-the-security-sensor.md),
which records the security sensor as criticality's only reach. Append-only; ADR 0070 is not
edited and its statement stays true of the security sensor. Feature `phase3-practices`, slice S3
of [the practices spec](../specs/practices-dimension.md), requirement R2.

## Context

RF-10 weights a finding's severity by where its file lives: a finding on a `test` or `example`
path is forced to `info` by default. ADR 0070 implemented it for the security sensor and
declared that nothing else applies it. The practices sensor
(`internal/sensors/practices`) is the second sensor whose findings live in source files, so the
question returns.

Three facts on `main` at `27592c1` shaped the answer:

- Without `.codefit.yaml`, `config.LoadOptional` returns `nil`, and the security sensor's
  `applyCriticality` returns early on `nil`: no path is classified at all. For practices that
  would leave `PRAC-005` (a builtin `panic` outside `package main`, natural severity `medium`)
  at `medium` on every test helper of a library — and `_test.go` files of non-`main` packages
  are exactly where Go code panics on purpose.
- `DefaultPathCriticality()` exists on every provider (`**/*_test.go` is `test` for Go) and
  its only production caller is `codefit init`, which writes those globs into a new config.
- The test mode `sensors.security.test_severity` (`info | downgrade | keep`) is the security
  sensor's key, and its `keep` consequence text speaks of blocking, which a practices finding
  never does.

## Decision

1. **The practices sensor applies criticality on the way out**, after the provider's rules
   ran and the fingerprint was stamped. No rule consults a path; the classifier does.
2. **The classifier's source.** When `.codefit.yaml` sets `project.path_criticality` — any of
   its `production`, `test` or `example` lists — those globs classify every path, whole. In
   every other case (no config file, or a config that sets none of the three) the provider's
   `DefaultPathCriticality()` globs classify them. The sensor's result names the source —
   `config` or `provider defaults` — and `codefit-check-practices` states it in every response.
   A config that names only `production` therefore classifies nothing as `test`, and a
   `_test.go` finding keeps its natural severity: the developer's globs win (the autonomy
   principle), and the response says which globs applied.
3. **The test mode is RF-10's default, fixed.** A finding on a `test` or `example` path is
   forced to `info`. `sensors.security.test_severity` is never read for practices; whether
   practices gets a `test_severity` of its own is slice S5's decision (spec R10).
4. **A practices finding never requires consent**, whatever its severity: `RequiresConsent`
   is false on every practices finding the sensor returns.

## What does not change

- The security sensor keeps ADR 0070's behaviour exactly: without a config it classifies
  nothing, and it reads `test_severity`. That the two sensors differ is declared in the
  practices response, not hidden; aligning security is outside the practices thread (spec,
  "Out of scope").
- The DB sensor still applies no criticality (ADR 0070, section 3).

## Proof

Through the real Go provider and the real walk (`internal/sensors/practices/practices_test.go`):

- No config: a `panic` in `lib/lib_test.go` is `info`, the same `panic` in `lib/lib.go` stays
  `medium`, and the source is `provider defaults` (TC5, TC17). Mutation: the provider-default
  globs replaced by an empty classifier — the test fails; restored, it passes.
- A config `test: ["lib/**"]` re-weights `lib/lib.go`, whose name says nothing about tests;
  a config naming only `production: ["**/*.go"]` keeps `lib/lib_test.go` at `medium`
  (TC5). Mutation: a check on the `_test.go` suffix added before the classifier — the test
  fails; restored, it passes.
- `sensors.security.test_severity: keep` leaves a test-path practices finding at `info` (TC18).
  Mutation: the sensor returning early when the security mode is `keep` — the test fails;
  restored, it passes.

## Consequences

- RF-10's "cada finding" now holds for two sensors out of three; the DB gap stays declared.
- A project with no `.codefit.yaml` gets the same practices severities it would get after
  `codefit init` wrote the default globs: running init does not change a practices answer.
