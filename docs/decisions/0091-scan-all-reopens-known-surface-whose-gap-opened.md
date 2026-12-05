# 0091 — scan-all reopens known surface whose gap opened

Date: 2026-12-05
Status: accepted
Amends the stated consequences of
[ADR 0013](0013-custom-authz-helper-registry.md) (the fingerprint "does NOT include the
facts") and of [ADR 0011](0011-baseline-certainty-graduated-safeguard.md) (a `known` surface
item is auto-silenced). Feature `false-all-clears`, spec S10.

## Context

`codefit-scan-all` hides a surface item once the baseline knows it (ADR 0010, ADR 0011). The
item is identified by its fingerprint: category, file and a short anchor of its content —
the handler's first line in TypeScript, `func` plus the handler's name in Go, the call's first
line for an over-fetch or an N+1. ADR 0013 chose on purpose that the fingerprint "does NOT
include the facts", so that registering a helper would not churn the baseline: items stay
`known` and only their fact flips.

That choice has a direction it did not weigh. A fact can flip the other way, and the anchor
does not see the body. Reproduced on `main`: after a registered authz helper is unregistered,
the next `codefit-scan-all` puts the now-unguarded endpoint in **no bucket**. The same happens
when a guard call is removed from the handler body below its first line, when a guard's result
stops being used, and when a `select` is removed from a find whose first line stays the same.
In every case the gap codefit itself computes is open, and the response says nothing. That is
the false all-clear this project calls unforgivable: an absent item reads as a clean one.

`blocked` is not part of this. It comes only from deterministic security criticals and does
not change here.

## Decision

The owner approved seven points (feature document `false-all-clears`, L38):

1. Each baseline item records whether it had a gap when it was last observed, plus the
   structural facts behind it, in one optional field, `gate: {gap, facts}`. It is omitted when
   empty, outside the fingerprint, and the fingerprint does not change: existing baselines
   keep matching, and `version` stays `"1"`.
2. An item that goes from **no gap** to **a gap** under the same fingerprint is shown again,
   with baseline state `reopened`, `cause: "weakened"`, a count and a reason naming the facts
   that changed.
3. It applies to every surface category that has a gap notion — the gate the endpoint buckets
   classify by (`report.SurfaceGate`, the same function `surfaceGap` uses, never a second
   implementation): `authz`, `idor`, `overfetch`, `nplus1`. A category with no gate (the DB
   schema categories) records nothing and keeps the previous behaviour.
4. An entry written before the change (no record) is shown again only if it has a gap now,
   with `cause: "unrecorded"` and a reason that says codefit cannot tell whether it changed;
   without a gap now it is stamped silently. This is also the fail-safe for an older binary,
   which drops the unknown per-item field when it re-saves the file: its items come back as
   unrecorded, never as "no gap".
5. A reopened item is shown once: the scan records the new state, and the next scan reports
   it as `known` again, like new surface today.
6. An acknowledged item that weakens loses its acknowledgement, as already happens when its
   fingerprint changes.
7. An item that gets stronger stays hidden, and its record is refreshed.

Two cases the points leave open were decided in the writer's change and are stated here so
they are reviewable:

- **An acknowledged entry with no record and a gap now** (point 4 applied to an acknowledged
  item) is shown once with `cause: "unrecorded"` and **keeps** its acknowledgement. Point 6
  drops an acknowledgement on a proven weakening; an unrecorded entry proves none.
- **`codefit-baseline-record-verdict`** writes the record only when it creates the item. On an
  existing item it leaves the record as the last scan wrote it: overwriting a recorded "no
  gap" with a current gap there would hide the weakening the next `scan-all` must report.

The response adds no list of its own. `baseline.reopened` (all reopened items) and
`baseline.reopened_unrecorded` (the part with the second cause) are always present, like the
other counts; the note mentions reopening only when something reopened; and each reopened
concern is named on the endpoint it belongs to (`actionable.endpoints[].reopened[]` and
`frontier_pending.endpoints[].reopened[]`: `fingerprint`, `category`, `cause`, `reason`), so it
is withheld with its endpoint by the response budget.

## Not covered (declared)

None of these changes a fact codefit reads in the handler body, so the record cannot see them:

- the **body of a registered helper** no longer checking anything — a helper is recognized by
  name at the call site, and its body is never read;
- one recognized guard **swapped** for another, or one of two recognized guards removed — the
  facts say that a recognized guard gates the handler, not which one;
- authorization in **app-level middleware or global guards** — never read as the handler's
  guard, so a handler relying on it already had a gap and stays known when it goes;
- the **DB schema** categories — no gap notion.

Each is pinned by a negative test through the real scan-all handler and declared in
`COVERAGE.md` (`ts.baseline-reopen-limits`): `TestScanAll_HelperBodyChangeIsNotCovered`,
`TestScanAll_RecognizedGuardSwappedOrOneOfTwoRemovedIsNotCovered`,
`TestScanAll_AppLevelMiddlewareRemovalIsNotCovered` (Next.js `middleware.ts`),
`TestScanAll_NestGlobalGuardRemovalIsNotCovered` (`app.useGlobalGuards`) and
`TestScanAll_DBSchemaItemKeepsThePreviousBaselineBehaviour`; the core decision for a
gate-less observation is also pinned by `TestDiff_ObservationWithoutAGateKeepsThePreviousBehaviour`.

Two further limits of the record itself, stated as the code behaves:

- **The response budget.** scan-all records every observed item's state, including the
  reopened ones, whenever it saves the baseline — also when the response budget withheld the
  endpoint the item belongs to. A reopened item on a withheld endpoint is therefore recorded
  as seen and is not named on a later scan: "shown once" holds only for endpoints the response
  names. New items on a first scan already behave this way; this change does not alter the
  budget step.
- **Mixed binary versions.** An older codefit that re-saves the baseline strips the records.
  Every later scan by a newer codefit then shows again, once, every item that has a gap, as
  `unrecorded`; a weakening that happened in between is reported as `unrecorded`, not
  `weakened`.

## Consequences

- ADR 0013's consequence "items stay `known`, their fact just flips" now holds only in the
  strengthening direction. Registering a helper still churns nothing; **unregistering** it
  reopens the endpoints that relied on it, once.
- ADR 0011's "a `known` surface item is auto-silenced" gains an exception: it is silenced
  until its gap opens under the same fingerprint, and then shown once.
- The first `scan-all` after upgrading shows, once, every known gated item that has a gap now —
  every known N+1 and every known IDOR with a local access among them — as `unrecorded`. That
  is the price of point 4: an entry with no record cannot be told apart from one that
  weakened.
- The baseline file grows by a few lines per gated item (`gate`, `gap`, `facts`). Mixed binary
  versions on one repository keep working: an older binary drops the field, and the newer
  one treats those items as unrecorded — with the cost stated above under the record's limits.
- The README claim that editing the code makes stale knowledge expire on its own was true only
  for edits to the fingerprint's anchor; it is corrected in the same change.
