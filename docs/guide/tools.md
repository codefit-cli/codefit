# The tools, scoping, and the cache

> The complete MCP tool reference: what each tool does, how to narrow a scan to
> the files you changed, and the opt-in finding cache.

## The tools

codefit exposes its capabilities as MCP tools in three roles:

**The engine** — run the analysis and read the result.

| Tool | What it does |
| --- | --- |
| `codefit-scan-all` | The per-endpoint synthesis: three buckets (`actionable` / `resolved_clean` / `frontier_pending`) + the baseline delta (including `reopened` — known surface shown again because its gap opened, see [Reopened surface](#reopened-surface) — and `reasoned_by_agent` / `reasoned_items` / `in_conflict` — what agents already concluded, so nothing is reasoned twice), plus a parallel `db` section (database-structure findings/surface), a per-dimension `score`, `blocked` (the same gate `scan-security` reports — see [Reading `blocked`](#reading-blocked)) and, when something is accepted, the `accepted` block (see [Accepted findings](#accepted-findings)). Every bucket **names** its endpoints with what it takes to rank them; the concern text is fetched on demand (deterministic findings come back in full). Carries a declared byte `budget` and says how many endpoints it withheld, if any; a withheld endpoint is not recorded in the baseline, so the next scan returns its items again. The main entry point. Optional `changed_files` narrows the audit — see [Scoping a scan](#scoping-a-scan-to-the-files-you-changed). |
| `codefit-scan-endpoint` | Full detail of one file on demand — the concerns `scan-all` named but did not spell out, for **any** bucket. It applies no baseline state: an accepted finding appears there like any other. |
| `codefit-scan-security` | The deterministic findings + mapped surface over a project (the flat result), with `score`, `blocked` and the same `accepted` block as `scan-all`; an accepted finding also carries `baselined: true`. Also takes the optional `changed_files`. Like `scan-all` and `scan-endpoint`, it names the files the parser did not read whole — see [Files not parsed whole](#files-not-parsed-whole). |
| `codefit-scan-db` | The database-structure audit over the configured schema (`database.schema_paths` — a Prisma `schema.prisma` or SQL-DDL migrations in PostgreSQL, MySQL, or SQL Server dialect per `database.type`): affirmations (e.g. a table with no primary key) + surface (un-indexed FKs, duplicate indexes, …). Returns `measured: false` with a note when there is no schema or parser — and equally when every configured schema source was found but none of them could be read, so an unreadable schema is never reported as a clean one. The schema is reconstructed from the **up** parts of migrations: a recognized migration down part (a goose, dbmate, sql-migrate, node-pg-migrate or tern down section; a `.down.sql`, diesel `down.sql` or Flyway `U<n>__` undo file) is not applied, and the note names each one it skipped (*"codefit did NOT apply …"*) — see `db.migration-down-parts` in [COVERAGE.md](../../COVERAGE.md). An `ALTER TABLE … DROP CONSTRAINT` (or T-SQL's bare `DROP <name>`) or a standalone `DROP INDEX` removes an object only when its name resolves to exactly one recorded object. MySQL's `ALTER TABLE … DROP INDEX | KEY | PRIMARY KEY | FOREIGN KEY` always marks the table not proven; a name that is unresolved, or that two or more recorded objects (differing only in letter case where the dialect leaves case to a setting) or tables could carry, marks the table or tables it can affect not proven, the rules that read their indexes, keys and foreign keys abstain, and the note names the table and the reason; a `DROP INDEX` no table could hold is only declared in the note. An `ALTER TABLE … DROP COLUMN` takes the indexes, keys and foreign keys holding the column only as the configured dialect documents (PostgreSQL drops them with it, MySQL takes the column out of plain indexes) and otherwise marks the tables involved not proven — see `db.sqlddl-drop-index-and-constraint`. |
| `codefit-surface-idor` / `-authz` / `-overfetch` | Enumerate one surface category for the agent to reason. |
| `codefit-surface-nplus1` | Enumerate the N+1 surface: query call sites sitting inside a loop, ordered by structural certainty (the cross-function frontier last, never dropped). |
| `codefit-check-practices` | **Go and TypeScript.** For Go, runs seven deterministic best-practice rules — `PRAC-001` (a call's trailing return value discarded with `_`), `PRAC-002` (`defer` inside a loop), `PRAC-003` (the empty interface), `PRAC-005` (`panic` outside package `main`), `PRAC-006` (`os.Exit` or `log.Fatal*` outside `func main`), `PRAC-007` (`http.Get`/`Head`/`Post`/`PostForm` or those methods on `http.DefaultClient`: a request through the default client with no context), `PRAC-008` (the package-level `http.ListenAndServe`/`ListenAndServeTLS`: a server with no timeouts). For TypeScript (`.ts` and `.tsx`), runs seven — `PRAC-003` (an explicit `any`), `PRAC-009` (`useEffect` with no dependency array), `PRAC-010` (`.forEach` with an `async` callback), `PRAC-011` (`fetch` with no `signal`), `PRAC-012` (`.catch` with an empty handler), `PRAC-013` (a JSX `key` equal to the `.map` index), `PRAC-014` (`process.env.X!`). It returns flat findings, `counts` per rule and per severity, a `score`, and a `coverage` block (the rules, the excluded `PRAC-004` with its reason, each rule's declared limits, and which source classified test paths). **Not run by `codefit-scan-all`**, and it never blocks. `measured: false`, with a note and a null score, is never a clean result: it answers that way when the language has no practice rules (every language but Go and TypeScript), when there is no file with the language's extensions or `changed_files` named none, when `sensors.practices.enabled: false` is set, or when no file in scope was analysed. A file that does not parse is listed in `parse_incomplete` and the run continues (a TypeScript file the parser reads only in part is listed there and keeps its findings); what the language does not audit is counted in `skipped`, not checked — `testdata` and generated files for Go; `.d.ts` files, `.next` build output, generated files and, per extension, JavaScript-family files for TypeScript. A file over 1 MiB is listed in `skipped.oversize` and not analysed. Every list that grows with the project is capped at 20 with a `…_withheld` count. A finding on a test or example path is `info`. Findings are marked `known`/`new` against `.codefit-baseline`, which it never writes. A declared byte `budget` withholds the tail of the findings (the counts and score still cover all of them). Takes the optional `changed_files`. |
| `codefit-check-cves` | Check the project's dependencies against OSV.dev (free, no API key). Reads exact versions from lockfiles / `go.mod`; reports the vulnerable deps with id, severity and fixed version. |

**Baseline** — the project's audit memory (see below).

| Tool | What it does |
| --- | --- |
| `codefit-baseline-list` | List tracked items (fingerprint, file, category, state, and any agent verdicts with their reasoning) — `filter: known` for what's still pending. |
| `codefit-baseline-record-verdict` | Persist what an agent concluded about a surface item, so the answer survives the conversation. Re-validates each verdict against a fresh re-analysis first: one whose item is no longer there is **refused and named**, never silently dropped. Recording never *accepts* an item — only a human does, with `-accept`. Two agents disagreeing keeps **both** verdicts and flags the item in conflict. |
| `codefit-baseline-accept` | Accept an item (false positive / accepted debt) with a reason. An accepted security finding stops blocking and stops lowering the score in `scan-security` and `scan-all` (see [Accepted findings](#accepted-findings)). The agent is told to call it only for a finding the developer explicitly asked to accept; codefit cannot verify who called it, and records every acceptance as `by: human` in `.codefit-baseline`. The acceptance holds until the item changes: a code edit that changes its fingerprint, or a gap that opens under the same fingerprint ([reopened](#reopened-surface)), drops it once a `scan-all` response names it. Accepting resets a recorded "no gap" to no record, so a weakening no response named does not cost the acceptance. Only items in the baseline can be accepted: a new item on an endpoint the budget withheld is not there until a response names it ("not in the baseline"). |
| `codefit-baseline-prune` | Drop items a refactor resolved (re-scans to confirm they're gone first). The re-scan is **always full** — it accepts no `changed_files`. |
| `codefit-baseline-register-authz-helper` | Register a project-specific authorization helper so later scans recognize it (`known_authz_detected` becomes true where it is called). Clears the **authz** gap only — an IDOR/ownership item stays actionable. Requires a human decision and a reason. |
| `codefit-baseline-unregister-authz-helper` | Reverse the above: the next scan stops recognizing that helper, and `scan-all` reports the known endpoints that relied on it as [reopened](#reopened-surface). |

**Auxiliary** — feed results back and introspect.

| Tool | What it does |
| --- | --- |
| `codefit-confirm-surface` | Integrate the agent's verdicts for one call: a confirmed item becomes a probabilistic finding anchored to it. **Stateless** — it persists nothing and takes no `root`. To make a verdict outlive the conversation use `codefit-baseline-record-verdict` instead. |
| `codefit-coverage` | The coverage manifest for a language — what codefit audits vs. reasons over vs. does not cover. |

## Scoping a scan to the files you changed

`codefit-scan-all`, `codefit-scan-security` and `codefit-check-practices` take an optional
`changed_files`: a list of project-relative paths. Only those files are analysed. **codefit never asks git** which
files changed — it has no power over your git, and the agent calling it already knows what
it touched. Omitting `changed_files` (or passing an empty list) is a **full** audit; an
empty list is never read as "audit nothing".

A partial audit that looks like a full one would be a lying auditor, so the narrowing is
declared in the response. Every scan — full or partial — carries a `scope` block:

```json
"scope": {
  "mode": "partial",
  "requested": 3,
  "audited": 2,
  "auditable_total": 412,
  "unmatched": ["src/deleted.ts"],
  "note": "Partial audit: 2 of 412 auditable files were in scope. …"
}
```

What a partial scan does **not** claim:

- **`blocked: false` means *no critical in the audited slice*, not *no critical*** — and the
  same goes for `score` and `by_dimension`. `blocked: true` needs no caveat. The blocking
  rule itself is unchanged and stays non-configurable.
- **`unmatched` is not "clean".** A requested path the audit never reached — deleted, not an
  auditable extension, inside a skipped directory — is listed there. It is the difference
  between *audited and clean* and *never looked*.
- **The database dimension reports `null` (not measured), never `100`,** when no configured
  `database.schema_paths` entry is in scope. When it does run it reads all of them.
- **A partial scan cannot prune the baseline.** An item is a `gone` candidate only if its
  category ran **and** its file was in scope, so a narrowed pass never proposes dropping the
  memory of a file it did not open — and `codefit-baseline-prune` accepts no scope at all.
  Scanning may be partial; forgetting may not.

A full scan's `note` is empty, with one exception: when audited files were not parsed
whole (next section), the note says so — under a partial scan that sentence is appended
to the partial note.

This decides **which files get audited**, not which results get reused — that is the
[finding cache](#the-finding-cache-opt-in) below, and the two are independent.

## Reading `blocked`

`codefit-scan-security` and `codefit-scan-all` both report `blocked`, computed by the same
rule over the run's security findings, so for the same files they agree:

- **`true`** means a critical security finding no acceptance covers is present. A finding
  re-weighted below critical on a test or example path (`path_criticality`) does not count,
  an [accepted](#accepted-findings) one does not count, and the database dimension never
  blocks.
- **It covers only what was measured.** Under `changed_files` it describes the audited slice
  (above). In `codefit-scan-all` it is **`null` when the security dimension was not
  measured** — no security provider for the `language`, `security.measured: false` — and
  `null` is never a `false`: nobody looked at the code.
- **An agent's verdict never moves it.** A recorded `vulnerable` verdict lowers the score; it
  does not block.
- **`false` never hides an accepted critical.** A critical that does not block because it
  was accepted is counted in the answer's `accepted` block. `scan-security` names every
  acceptance; `scan-all` names at most 10 and counts the rest under `withheld`
  (`codefit-baseline-list` with filter `acknowledged` lists them all).
- codefit **informs**; it has no power over your git. Whether `blocked` stops a commit is
  your policy, not codefit's.

## Accepted findings

A security finding accepted with `codefit-baseline-accept` **stops blocking and stops lowering
the security score**, in `codefit-scan-security` and `codefit-scan-all` alike
([ADR 0100](../decisions/0100-an-accepted-security-finding-stops-blocking.md)). Both answers
then carry an `accepted` block — absent when nothing is accepted:

```json
"accepted": {
  "count": 3,
  "items": [
    { "fingerprint": "7194a11a8bf9", "rule": "SEC-001", "severity": "critical",
      "file": "src/lib/keys.ts", "lines": [1, 3, 5],
      "reason": "test fixture, not a real key", "at": "2026-12-10" }
  ],
  "note": "These security findings do not block and do not lower the score because they were accepted …"
}
```

- `count` is the complete number of accepted findings in the run; each item is one
  acceptance with **every line it covers** and the finding's **current** severity.
- In `scan-all` the block is **not cut by the byte budget**: it prints at most 10 acceptances,
  and `withheld` / `withheld_note` declare the rest. `scan-security` lists every acceptance,
  and marks each accepted finding `baselined: true`.
- What counts as accepted: the finding's fingerprint matches a `.codefit-baseline` entry
  whose acceptance has a non-blank reason and `by: human`, and **every** entry with that
  fingerprint is accepted. A blank reason, another `by`, or a contradicting duplicate entry
  accepts nothing — until the next `scan-all` saves the baseline, which keeps only the **last**
  entry for a fingerprint: an unaccepted entry followed by an accepted one becomes one valid
  acceptance and later scans stop blocking; the opposite order keeps blocking. An item the
  baseline only **tracks** is not accepted and still blocks.
- **Fail closed.** If `.codefit-baseline` exists but cannot be read, `scan-all` answers an
  error (as before) and `scan-security` keeps answering, applies no acceptance, and says so in
  `baseline_error`. A missing file is not an error: nothing is accepted.
- **It follows the line.** The fingerprint is the rule, the file and the line's text, without
  the line number. So identical lines in one file share one acceptance, including a copy added
  later. Moving the line within its file keeps it, and so does changing **how much** whitespace
  sits where the line already had a gap: indentation, trailing whitespace, a tab for a space, a
  wider or narrower gap. A line deleted and written again identically is still accepted until
  its item is pruned. **Any other edit to the line loses the acceptance — including adding a
  space where there was none or removing one, as a formatter may — and so does moving or
  renaming its file**: the finding counts and blocks again until it is accepted again. A
  finding accepted while it was not critical stays accepted if configuration later makes it
  critical (`test_severity: keep` on a test path); the block shows the current severity.
- **Only the reported line is fingerprinted.** For a finding whose value sits on a following
  line (a high-severity TypeScript finding written over two lines), changing that value keeps
  the acceptance. A critical comes only from a credential matched on a single line, so this
  cannot unblock a critical.
- **Who called accept is not known.** codefit records `by: human` whoever calls the tool; the
  skill tells the agent to accept only what the developer explicitly asked to accept, and to
  say what it does.
- Not covered by this: an accepted **database** or code×schema finding is silenced in
  `scan-all`'s `db` section as before and **does not change the database score**.
  `codefit-scan-endpoint` applies no baseline state. `.codefit.yaml` holds no consent: an
  `ignore` section there is **rejected**, and every tool that reads the config answers an
  error until it is removed ([`.codefit.yaml` is strict](getting-started.md#codefityaml-is-strict)).
  An acceptance recorded while a
  `scan-all` is running can be overwritten by that scan's save. A skill installed by an older
  codefit still says acceptance does not unblock; the answers explain themselves.

## When a tool answers an error

If codefit's code panics while a tool call runs, the call is answered with an MCP tool error
(`isError: true`) instead of a result, and the server keeps running for the next call. The
error's text names the tool, says the call **audited NOTHING** — no finding, no surface, no
`blocked` — carries the internal failure, and asks for a report; the stack trace goes to
codefit's log on stderr, not into the answer.

Treat what that call was asked to audit as **not audited**: it is not a clean result and not a
reason to consider a change unblocked. Report it at
<https://github.com/codefit-cli/codefit/issues> with the input that triggered it. Every
registered tool answers a panic this way ([ADR 0097](../decisions/0097-a-tool-failure-is-answered-as-not-audited.md)).

Not every failure can be answered. A fatal runtime error — stack exhaustion, running out of
memory, concurrent map writes — is not a panic and no recovery catches it, and a panic in the
MCP SDK's own code after the tool's handler returns is outside the recovery point: either still
ends the server, and the call gets no answer. Treat a call that was never answered the same
way: **not audited**.

A `.codefit.yaml` codefit cannot load is also answered as a tool error, not as a result: a
syntax error, a wrong type, a duplicate key, an invalid value, a key the format does not
declare, or an `ignore` section. The error carries `loading project config:` and names the
file, the line and what to change. Every tool that reads the config — `codefit-scan-security`,
`codefit-scan-all`, `codefit-scan-endpoint`, `codefit-scan-db`, `codefit-baseline-prune` and
`codefit-baseline-record-verdict` — answers it the same way, so nothing is audited until the
config is fixed ([`.codefit.yaml` is strict](getting-started.md#codefityaml-is-strict)).

## Reopened surface

`codefit-scan-all` stops showing a surface item once the baseline knows it. An item's
identity (its fingerprint) is its category, its file and its first line, so a change
further down the body — a guard call removed, a guard's result no longer used (TypeScript), a `select`
dropped — or a registered helper being unregistered leaves the identity unchanged. To keep
such a change from staying hidden, the baseline also records, per item, whether it had a gap
when it was last observed and the structural facts behind that (ADR 0091). On the next
`scan-all`:

- an item that had **no gap** when last recorded and **has one now** is shown again with
  baseline state `reopened` and `cause: "weakened"`. If a human had accepted it, the
  acceptance is dropped when a response names it — the same thing a code edit that changes
  its fingerprint already does;
- an item with **no record** that **has a gap now** is shown with `cause: "unrecorded"`:
  codefit does not claim it changed, because it has nothing to compare against. No record
  means it was recorded before codefit stored this, an older codefit re-saved the file, or
  `codefit-baseline-accept` reset it: accepting an item turns a recorded "no gap" into no
  record, so a weakening that no response named does not cost the acceptance just given. An
  acceptance on it is kept. Without a gap now it is recorded silently;
- an item whose gap **closed** stays hidden, and its record is updated.

A reopened item lands in the bucket its current gap puts it in, and is named on its endpoint
in `reopened[]` with its `fingerprint`, `category`, `cause` and a `reason` naming the facts
that changed. `baseline.reopened` counts them all (always present, `0` included) and
`baseline.reopened_unrecorded` the part with the second cause; both count every reopened
item, named or not. Each is shown until a response **names its endpoint**: that scan records
the new state, and the next one reports it as `known`. One on an endpoint the budget withheld
is not named and not recorded, so the next scan reopens it again (ADR 0092).

It applies to every surface category with a gap notion — authorization, IDOR, over-fetching
and N+1 (N+1 is always a gap, so it can only be reopened as `unrecorded`). **Not caught**,
because none of them changes what codefit reads in the handler body:

- the **body of a registered helper** no longer checking anything — codefit recognizes a
  helper by name at the call site and never reads its body;
- one recognized guard **swapped** for another, or one of two removed — the record says
  that a recognized guard gates the handler, not which one;
- authorization in **app-level middleware or global guards** — never read as the handler's
  guard in the first place;
- the **database schema** items in the `db` section — they have no gap notion, so the baseline
  keeps hiding them by fingerprint alone, as before.

Two limits of the record itself:

- **The response budget.** `scan-all` records an item as seen only when its response names
  the item's endpoint (ADR 0092): a new, changed or reopened item on an endpoint the
  [budget](#the-tools) withheld keeps its previous stored state and comes back on the next
  scan, so repeated full scans name the ranking batch by batch. When a response fits its
  budget but has room for **no** endpoint the budget may withhold, repeating the full scan
  makes no progress: narrow it with `changed_files` (the withheld items then come back as
  new, not known) or read one endpoint with `codefit-scan-endpoint`. A new item no response
  has named yet is not in the baseline, so `codefit-baseline-accept` on it fails with "not in
  the baseline".
- **Mixed codefit versions.** An older codefit that re-saves `.codefit-baseline` strips the
  records. Every later `scan-all` by a newer codefit then shows again every item that has a gap,
  as `unrecorded`, until a response names its endpoint, and a weakening that happened in between is reported as
  `unrecorded`, not `weakened`.

`blocked` is unaffected: a reopened surface item is a question, never a block.

## Files not parsed whole

The TypeScript parser never fails: given a form it does not accept, it returns a tree
with the damage marked in it, and every rule and surface query walks that tree. A file
it stopped reading, or read around an error, yields fewer findings — which looks exactly
like a cleaner file. So `codefit-scan-security`, `codefit-scan-endpoint` and
`codefit-scan-all` (inside `security`, present only when security was measured) say
which files those are
([ADR 0090](../decisions/0090-scan-responses-name-the-files-the-parser-did-not-read-whole.md)):

```json
"scope": {
  "mode": "full",
  "requested": 0,
  "audited": 2,
  "auditable_total": 2,
  "note": "1 audited file(s) were not parsed whole and are listed in `parse_incomplete`: each still counts as audited and in the score, but its findings and surface cover only what the parser read — from the listed line on, a missing finding is not evidence of a clean file."
},
"parse_status_reported": true,
"parse_incomplete": [{ "file": "src/broken.ts", "reason": "error_node", "line": 3 }],
"parse_status_note": "1 analysed file(s) were not parsed whole and are listed in `parse_incomplete` … Reasons: …"
```

- **`parse_incomplete`** lists each file with its reason — `stopped:<reason>` (the parser
  stopped early, e.g. a memory budget), `error_root`, `error_node`, `missing_node` or
  `error_flag` — and its first affected line. It is always present, `[]` when nothing is
  listed. A listed file **still counts** in `audited` and in the score: the list is a
  caveat, never an exclusion. The list is not capped: in `codefit-scan-all` it counts
  against the response budget, so several hundred listed files make scan-all withhold
  endpoints sooner, and skip the baseline write if even that does not fit.
- **`parse_status_reported: false` means nobody checked**, and `parse_status_note` says why:
  the language's provider reports no parse status (Go), or the pass analysed no file. An
  empty list then is not a clean read. A clean TypeScript run shows `true`, `[]`, and no
  note.
- **`codefit-scan-endpoint`** narrows the list to the requested file.
- **The `codefit-surface-*` tools do not check:** they always answer `false`, `[]`, and a
  note pointing to `codefit-scan-security` / `codefit-scan-all`.
- **`parser_settings_overridden`** (absent when none) names the parser settings set in the
  codefit process — `GOT_`, `GOTREESITTER_` or `GTS_` variables — never their values. Under
  a non-default setting, some broken code reads as parsed whole.

What it does **not** catch, declared in ADR 0089 and ADR 0090: a broken form the parser
accepts with no mark (a double comma inside an object literal reads as complete), and the
code×schema cross in `db`, which parses the code separately and reports no status.

## The finding cache (opt-in)

codefit can remember what it computed for a file and skip re-analysing it when nothing that
matters has changed. **It is off unless you ask for it** — a project with no `cache:` section
in `.codefit.yaml` has no cache, and `codefit init` does not write one. To turn it on:

```yaml
cache:
  enabled: true
  # dir: .codefit/cache   # the default; a relative dir resolves against the project root
```

`.codefit/cache` is gitignored and skipped by the scan — the cache is local scratch, never
shared knowledge like `.codefit.yaml` or the baseline.

**It never changes what codefit reports.** A warm scan and a cold scan are *byte-identical*,
not merely equivalent — that is the property the implementation is tested against, and a
cache that could change the output would be a blind spot, not an optimization. Every file is
still opened, still counted and still reported; the cache decides only what is **recomputed**.

A few things worth knowing:

- **It exists so the full scan stays affordable, not for speed as such.** The full scan is
  the honest one: it is the only scan that can prune the baseline and the only one whose
  `blocked: false` means what it appears to mean. If the full scan were expensive and the
  narrowed one cheap, everyone would narrow forever.
- **A new codefit binary invalidates everything, on purpose.** An entry is keyed on the
  analyzer's own bytes as well as the file's path and content, so a codefit that ships new
  rules can never serve you a verdict computed under the old ones. The cost of that
  guarantee is that **every new binary orphans the previous generation of entries** — which
  is why the store cleans up after itself.
- **Changing the registered authorization helpers is a miss, not a reuse.** The key also
  covers the parser settings codefit reads from the environment (TypeScript) and the set of
  authorization helpers registered for the project's language in the baseline. Registering or
  unregistering one with `codefit-baseline-register-authz-helper` or
  `codefit-baseline-unregister-authz-helper` makes every file a miss on the next scan, so an
  endpoint whose only recognized guard was a helper you just removed is re-analysed and reads
  as unguarded. The order of the helpers and a repeated name do not change the key. Entries
  written under the previous set are not deleted at that moment: they age out with the
  cleanup below, and are reused if the same set comes back. Path criticality and the test
  severity mode are not part of the key because they are applied after the cache, to cached
  and fresh results alike.
- **The store bounds itself, and only touches what it wrote.** Entries are grouped by the
  binary that produced them, and opening the cache keeps **three groups** — the current one
  always, plus the two most recently *written* others — drops entries in the current group
  **not written in 30 days**, and clears the layout its predecessor left behind. A hit does
  not rewrite an entry, so a file you have not edited in a month is re-analysed once and
  re-cached. That is a **retention** bound, not a size limit: codefit does not measure the
  directory or evict by size. The cleanup only ever recognises the two filename shapes
  codefit writes itself, so **anything else you keep in `.codefit/cache` is never touched, at
  any age**, and it is best effort — it can never be the reason a scan fails. One residue
  follows from that rule and is worth knowing rather than finding: a `.entry-*.tmp` left by a
  crashed write is not entry-shaped either, so a stray one inside the *current* group stays
  until that group is superseded. `rm -rf .codefit/cache` is still always safe — it costs
  only time, which is exactly what makes it different from the baseline — you just should not
  need it routinely.
- **A cache failure is never an audit failure.** A missing, unreadable or corrupt entry just
  means the file gets analysed; a failed write is logged and the scan reports normally.
- **An entry has to prove it is the answer to the key that was asked for.** Each entry
  records its own key, and a read that does not match it is a miss. This matters because
  `.codefit/cache` is an ordinary directory in your project: valid JSON that simply is not a
  codefit entry — a stray `{}`, an editor or sync artifact, a half-restored backup, another
  tool's file at an entry's path — would otherwise parse into an *empty* entry and be served
  as "analysed, nothing found". Entries written before codefit started stamping the key are
  re-analysed once and rewritten.
- **The cache barely warms under concurrent tool calls on Windows.** Windows will not let the
  atomic write replace an entry file another reader is holding open, so with two codefit
  tools running over one project at once the write fails and logs a warning per file. The
  direction is safe — a failed write is just a miss and the audit is unaffected — but the
  cache does not fill up the way it does elsewhere. Not yet addressed.

Not cached: the database dimension. Its inputs are the configured `database.schema_paths`
rather than a repository walk, and a schema reconstructed from an ordered set of migrations
does not obviously invalidate per file.

