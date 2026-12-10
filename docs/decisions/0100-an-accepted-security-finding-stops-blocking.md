# 0100 — an accepted security finding stops blocking and stops lowering the score

Date: 2026-12-10
Status: accepted
Adds to [ADR 0081](0081-agent-verdicts-persist-in-the-baseline-and-never-silence.md) (who records what in
the baseline) and to the `blocked` census on `ScanAllResponse.Blocked` (S1 of the same
feature). Append-only; neither is rewritten. Feature `false-all-clears`, spec S2.

## Context

The design always said a critical accepted in the baseline does not block: `scoring.IsBlocked`
and `scoring.DimensionScore` skip a finding marked `Baselined` or `Suppressed`. Nothing in
production set either field. The acceptance lived only as `Item.Ack` in `.codefit-baseline`,
which the scoring never reads. Measured on `fc2f36b` through the real handlers: after
`codefit-baseline-accept`, `codefit-scan-security` and `codefit-scan-all` both answered
`blocked: true` and security score 80; scan-all reported `"acknowledged": 1` in the same
answer and listed the accepted finding nowhere. `TestScanAllBlocked_AcceptedCriticalStillBlocksToday`
locked that behaviour so it could only change in both tools at once.

Facts the decision rests on, from the census taken before it:

- The only producer of a critical today is the layer-1 credential rule SEC-001.
- A finding's fingerprint is a hash of `security/<rule>`, the file and the line's text with
  each run of whitespace collapsed to one space and its ends trimmed — no line number.
- `HandleScanSecurity` held no baseline object and passed through the sensor's own score;
  scan-all already loaded the baseline once and failed on a load error.
- The opt-in finding cache stores the sensor's findings; its key does not include the
  baseline.
- `Ack.By` is always the literal `human`; the accept request carries no identity; codefit
  cannot know who called the tool.

## Decision

The owner chose, on 2026-12-10, option A for each of two questions:

1. An accepted critical stops blocking **and** stops lowering the score (80 → 100 in the
   measured example), rather than only unblocking.
2. Because an AI agent can call the accept tool itself, codefit stops asserting that a human
   decided. The accept answer states the consequence and that codefit cannot verify who called
   the tool; the skill and the tool description tell the agent to accept only when the
   developer explicitly asked; the stored format does not change.

The rules:

1. **Accepted** means: a security finding whose fingerprint equals that of a baseline item
   carrying a valid acceptance — a reason not blank after trimming, and `by: human`, the only
   value the tool writes. If the file holds more than one entry with that fingerprint, the
   finding is accepted only when every such entry carries a valid acceptance. An empty
   fingerprint is never accepted. An item that is tracked but not accepted unblocks nothing.
2. **One function decides and marks**: `baseline.MarkAccepted`, in `internal/core/baseline`.
   It sets `Baselined = true` on each accepted finding, never `Suppressed`, and returns what
   the answer shows. Both handlers call it; neither re-implements the match.
3. **Where the mark is applied**: in the handlers only, after the security sensor returns,
   never inside the sensor or anything the cache stores. In scan-all, right after the security
   run, with the baseline already loaded once, before the endpoint aggregation, the summary and
   the scored slice copy the findings; `blocked` comes from the same marked findings. In
   scan-security the handler loads the baseline once, uses that one load for the authz helpers
   and for the mark, then computes the score with `scoring.DimensionScore` — the function the
   sensor uses — and `blocked` with `scoring.IsBlocked`, over the marked findings.
4. **Scope**: every security finding with a valid acceptance, whatever its severity — an
   accepted high also stops lowering the score. Database and code×schema findings are not
   marked; agent-verdict findings keep their behaviour.
5. **The answers say so**: both tools carry an `accepted` block whenever at least one finding
   is accepted, and none otherwise: the complete count of accepted findings and, per
   acceptance, its fingerprint, rule, current severity, file, every line it covers in the run,
   reason (cut at 200 runes, as `codefit-baseline-list` cuts it) and date, plus one fixed
   sentence: these findings do not block and do not lower the score because they were
   accepted; codefit cannot verify who called the accept tool; the acceptance is recorded in
   `.codefit-baseline`. In scan-all the block is outside the byte budget that withholds
   endpoints: it prints at most `MaxRenderedAccepted` (10) acceptances — ten worst-case entries
   measure 4,780 bytes, 11.9% of the 40,000-byte budget — keeps its count complete, and
   declares a cut in `withheld` and `withheld_note`. scan-security has no byte budget and lists
   every acceptance.
6. **Everything else scan-all renders stays**: acknowledged items stay out of the actionable
   buckets (the diff still treats any recorded acknowledgement as acknowledged, valid or not),
   the baseline counters keep their meaning, the summary counts the raw population.
7. **Fail closed**: an unreadable or malformed baseline makes scan-all answer an error, as
   before; scan-security keeps answering, marks nothing, and says in `baseline_error` that the
   baseline could not be read so no acceptance was applied. A blank reason, a `by` other than
   `human`, or contradictory duplicate entries accept nothing. None of these is ever read as
   "everything accepted". A missing baseline file is not an error: nothing is accepted.
   **Known limit:** contradictory duplicates fail closed only until the next scan-all saves the
   baseline. The save keeps the last entry for a fingerprint (behaviour already on `fc2f36b`),
   so an unaccepted entry followed by an accepted one becomes one valid acceptance after one
   save, and later scans stop blocking; the opposite order stays blocked.
8. **The accept tool**: its answer says what the acceptance does on later scans, that codefit
   cannot verify who called the tool, and that the record lives in `.codefit-baseline`. The
   stored format does not change: no new field, `by: human` is still what is written.
9. **Not changed**: the persisted format, what the baseline diff or the bucket filters show,
   the database scoring, and consent through `.codefit.yaml`.

## Declared behaviours

- Identical lines in one file share one acceptance, including a copy added after it; the
  answer lists every covered line.
- An accepted line that is deleted and later written again identically is still accepted
  until its item is pruned.
- The acceptance follows the line, not the severity: a finding accepted while it was not
  critical stays accepted if configuration later makes it critical, and the block shows the
  current severity.
- Moving the accepted line within its file keeps the acceptance, and so does changing how much
  whitespace sits where the line already had a gap (indentation, trailing whitespace, a tab for
  a space, a wider or narrower gap). Any other edit to the line loses it — including adding a
  space where there was none or removing one, as a formatter may — and so does moving or
  renaming its file: the finding counts and blocks again until it is accepted again.
- Only the reported line is fingerprinted. For a finding whose value sits on a following line
  (a high-severity TypeScript finding written over two lines), changing that value keeps the
  acceptance. A critical comes only from a credential matched on a single line, so this cannot
  unblock a critical.
- An accepted database finding does not change the database score.
- `codefit-scan-endpoint` applies no baseline state: an accepted finding appears there
  unmarked.
- An acceptance recorded while a scan-all is running can be overwritten by that scan's save.
  This is present on `fc2f36b` and is declared, not fixed.
- `ignore.findings` and `ignore.paths` in `.codefit.yaml` are not consent: nothing reads them.
- A skill installed by an older codefit binary still says acceptance does not unblock; the
  answers explain themselves.

## Consequences

- `codefit-scan-security`'s `score` is now computed by the handler over the marked findings.
  With no acceptance it equals the sensor's own score, so those answers do not change.
- Every answer over a project with no acceptance and a readable or missing baseline is
  byte-identical to `fc2f36b`; the differential that checks it is recorded with the change.
- `blocked: false` beside a critical now always comes with that critical counted in
  `accepted`: scan-security names every acceptance; scan-all names at most 10 and counts the
  rest under `withheld`.
- The mutation "`blocked` recomputed from the rendered buckets" used to be caught by the test
  that locked the old behaviour. It is now caught by the invalid and contradictory acceptance
  tests (acknowledged in the buckets, not accepted) and by the severity re-weighting fixtures.
