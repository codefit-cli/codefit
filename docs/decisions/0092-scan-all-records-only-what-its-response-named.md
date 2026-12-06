# 0092 — scan-all records only what its response named

Date: 2026-12-05
Status: accepted
Lifts the limit [ADR 0091](0091-scan-all-reopens-known-surface-whose-gap-opened.md) declared
under "The response budget" (ADR 0091 is append-only and is not rewritten). Builds on
[ADR 0061](0061-the-baseline-write-is-gated-on-every-check-codefit-can-perform.md), which gates
the write on the response passing its checks, and adds the alternative it rejected as a
*replacement* for that gate as a step *after* it. Feature `false-all-clears`, spec S11.

## Context

`codefit-scan-all` builds the next baseline inside `baseline.Diff`, over every item the pass
observed, and does so **before** the response budget decides which endpoints the response
names (ADR 0054, ADR 0062). Whenever the response was not still over budget, that baseline was
saved whole. Every observed item was therefore recorded as seen — also the items on endpoints
the budget withheld. The next scan returned them as `known`, and `known` surface is hidden: a
reader who never received an item would never receive it.

ADR 0091 declared the effect on reopened items ("shown once" held only for endpoints the
response named) and noted that new items on a first scan already behaved this way. The verifier
of that change measured it, and the native review of the same change confirmed it: on a
project whose first response does not fit, the endpoints the budget withheld never come back.
The reopened case is worse, because the record is advanced to "gap" and the next scan has
nothing left to compare.

ADR 0061 considered writing only the items in the rendered subset and rejected it, because the
defect it fixed was writing *at all* before codefit knew whether the response would arrive, and
a partial write would still advance memory for a response the client never received. That
reasoning stands, and the gate stays: a still-over response writes nothing. What it did not
address is the response that *does* arrive, cut: there the write is correct to happen, and
wrong to include what the cut left out.

## Decision

The owner approved seven points (feature document `false-all-clears`, S11):

1. **The rule lives in the core.** `DiffResult.NextNaming(named)` decides what to persist from
   the set of items the response named; it does not re-run `Diff` on a reduced observation.
   `Diff` keeps deciding every item's state over the complete observation and records, beside
   `Next`, the old item each changed item was paired with and the previous item of each
   reopened one. A shown item the response did not name keeps its previous stored state: a
   **new** item is not added; a **changed** item keeps its old paired item verbatim, in the
   place the new one would have taken, and the new one is not added; a **reopened** item keeps
   its previous item verbatim, gate record and acknowledgement untouched. Items that are never
   shown (known, acknowledged, a strengthened refresh, an unrecorded item with no gap stamped
   silently), a shown known affirmation (shown on every scan until accepted), gone items and
   out-of-scope items persist exactly as before. `internal/mcp` computes the named set after the
   budget step: every concern of every endpoint the rendered response names in any bucket,
   matched to the complete endpoint reports by the endpoint key (file and line, which the
   aggregation groups by), plus every item of the DB dimension, whose section the budget never
   withholds. A still-over response saves nothing, as before (ADR 0061).
2. **No format or key change.** The `.codefit-baseline` format, its `version` and the response
   keys are unchanged. The `baseline.*` counts keep counting every observed item, named or not:
   they are the complete analysis (R4 of the budget change).
3. **Convergence is proven.** Repeated full scans of one project under a small budget each name
   a batch not named before, record nothing before the scan that names it, and end with nothing
   withheld and every endpoint named exactly once — except an endpoint carrying a
   deterministic finding, which the budget never withholds and which is named on every scan.
4. **Accepting an item that was never named does not cost the acknowledgement.** Before this
   change, accepting a weakened item whose endpoint was withheld left the stored record saying
   "no gap"; the next scan reopened it as `weakened` and dropped the acknowledgement just given.
   Now, when an acknowledgement is set on an item whose stored record says no gap, the record
   is reset to unrecorded: the next scan shows the item as `unrecorded` if it has a gap, until
   a scan-all response names its endpoint, keeping the acknowledgement, or stamps it silently if it has none. A record that says gap,
   or no record, is left alone. The only operation that sets an acknowledgement is
   `Baseline.Accept` (`codefit-baseline-accept`); `codefit-baseline-record-verdict` never sets
   one (ADR 0081), and no other operation writes `Ack`.
5. **Texts that would be false are corrected.** The delta note no longer says "Each is known
   again on the next scan": it says each reopened item the response names is recorded and
   known on the next scan, and one on a withheld endpoint is not recorded and is shown again;
   on a still-over response it says the baseline is not saved. The count of dropped
   acknowledgements counts only reopened items the rendered response names, in `actionable` or
   in `frontier_pending`; the note is rebuilt for every candidate rendering the budget search
   measures, so its bytes are measured with the rest. The reopen reasons say an item is shown
   until a response names its endpoint, and an acknowledgement is dropped when it is named.
   The budget note states that withheld endpoints are not recorded and are returned again.
6. **One limit remains, declared** (below).
7. **Documentation in the same change**, including the two inexact doc comments the review
   flagged: `BaselineDelta.Reopened` and `report.ReopenedConcern` now say that frontier
   endpoints carry `reopened[]` too, that a resolved-clean endpoint never can, and that an item
   is named only when its endpoint is rendered.

Two questions the points left open were decided in the change:

- **The agent-reasoning block** (`reasoned_by_agent`, `reasoned_items`, `in_conflict`) is still
  computed from `Diff`'s `Next`, the complete analysis, not from the baseline actually saved.
  The two differ only for a changed item on a withheld endpoint whose old item carried agent
  verdicts: the saved file keeps the old item, the block does not count it. Computing the block
  from the saved file would make a conclusion depend on the rendering, which R4 forbids.
- **The order of items in the stored file** stays derived from the observation, as before; the
  old item of an unnamed change takes the new one's place. No golden depends on stored item
  order beyond `diff_full_golden.json`, which `Diff` still produces byte for byte.

## Not covered (declared)

- **No room for any droppable endpoint.** When a response fits its budget but names no endpoint
  the budget may withhold — only the endpoints carrying a deterministic finding fit — the full
  scan records nothing new, and repeating it makes no progress. The way forward is a scan
  narrowed with `changed_files`, which after this change returns the withheld items as new, not
  known, or `codefit-scan-endpoint`. Pinned by
  `TestScanAllNamed_NoRoomForAnyDroppableEndpointMakesNoProgress`.
- **Accepting a new item no response named.** `codefit-baseline-accept` on it fails with "not
  in the baseline", because the item is not stored. Pinned by
  `TestScanAllNamed_AcceptingANeverNamedNewItemIsNotInTheBaseline`.

Both are declared in `COVERAGE.md` (`ts.baseline-reopen-limits`, limit 5), in
`docs/guide/tools.md` and in the skill `codefit init` generates.

## Consequences

- A project whose first response does not fit its budget is audited in batches: each full scan
  names the next part of the ranking, and the withheld part is never hidden as known.
- An acknowledgement given and then followed by a weakening before any scan is shown as
  `unrecorded`, until a scan-all response names its endpoint, with the acknowledgement kept, not as `weakened` with it dropped: the reset in
  point 4 removes the record a weakening is measured against. After a scan stamps the record
  again, ADR 0091's point 6 applies unchanged.
- The budget note on a response that withholds endpoints is 128 bytes longer. What the budget
  withholds, and in which order, is unchanged; but the bytes it fits are measured with the
  longer note, so at a budget within 128 bytes of a fit a response withholds more than before,
  or ends still over budget. With nothing withheld the response and the stored file are
  byte-identical to before, apart from the reopen texts.
- A withheld reopened item is reopened again on every scan until a response names it, and so
  is counted in `baseline.reopened` each time.
