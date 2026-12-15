package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codefit-cli/codefit/internal/version"
)

// recognizedAuthzHelpersDescNote is the agent-facing declaration shared by
// codefit-scan-security's and codefit-scan-all's tool descriptions (spec
// "Tool descriptions declare the fields exist"): it must be read BEFORE the
// agent concludes "no authorization" from a run of known_authz_detected:
// false across many endpoints, so it is worded to be found there first, not
// buried after the fact.
const recognizedAuthzHelpersDescNote = " `recognized_authz_helpers` names the project-registered authz " +
	"helper(s) codefit recognized for this language, and `recognized_authz_helpers_note` explains the " +
	"count; a low or zero count there reflects codefit's KNOWLEDGE, not the project's actual guarding — " +
	"read it before concluding known_authz_detected: false means unauthorized. Also read authz_result_used (TypeScript): known_authz_detected TRUE beside authz_result_used FALSE means a recognized guard was CALLED and its result went NOWHERE, so it gates nothing at that site — the item stays actionable. That is a fact, not a verdict: a helper that throws or redirects gates correctly with its result unused, and codefit cannot see the helper body from the handler. Check what the helper does on failure. The key is ABSENT for languages that do not compute it, and an absent fact is never read as false."

// parseStatusDescNote is the agent-facing declaration of the parse-status
// fields (ParseStatusBlock, ADR 0090), shared by codefit-scan-security's and
// codefit-scan-all's descriptions so the two cannot drift. It is worded to be
// read BEFORE the agent reports a file as clean: fewer findings in a file the
// parser did not read whole is indistinguishable from a cleaner file unless the
// agent knows to look here.
const parseStatusDescNote = " `parse_status_reported`, `parse_incomplete` and `parse_status_note` declare which " +
	"analysed files the parser did NOT read whole: each `parse_incomplete` entry gives the file, the reason " +
	"(`stopped:<reason>`, `error_root`, `error_node`, `missing_node`, `error_flag`) and the first affected line. " +
	"Such a file still counts in `scope.audited` and in the score, but its findings and surface cover only what " +
	"the parser read — from that line on, a missing finding is NOT evidence of a clean file, and `scope.note` " +
	"says so whenever the list is non-empty. `parse_status_reported: false` means nobody checked (the language's " +
	"provider reports no parse status, or no file was analysed) and `parse_status_note` says which: an empty list " +
	"then is not a clean read. `parser_settings_overridden` (absent when none) names the parser settings set in " +
	"the codefit process, never their values: under one, a file can read as parsed whole when it was not."

// acceptedDescNote is the agent-facing declaration of the `accepted` block
// (ADR 0100), shared by codefit-scan-security's and codefit-scan-all's
// descriptions so the two cannot drift.
const acceptedDescNote = " A security finding accepted with codefit-baseline-accept does not block and does not lower the " +
	"security score, and is named under `accepted` — absent when nothing is accepted: `count` is the complete number " +
	"of accepted findings, and each item gives the acceptance's fingerprint, rule, CURRENT severity, file, every line " +
	"it covers in this run (identical lines in one file share one acceptance), reason and date. An acceptance is " +
	"ignored — the finding blocks and counts — when its reason is blank, its `by` is not `human`, or .codefit-baseline " +
	"holds another entry for the same fingerprint that is not accepted. It follows the line, not the severity: editing " +
	"the line ends it, even adding or removing one space between two tokens (as a formatter may), and so does moving " +
	"or renaming its file; indentation, trailing whitespace and the whitespace inside an existing gap do not. codefit " +
	"cannot verify who called the accept tool."

// NewServer builds the codefit MCP server with its tools registered. Each tool is
// a THIN adapter: it hands the SDK's typed request to the core handler that
// already exists and is tested, and returns the core's result as structured
// output. No audit logic lives here — the MCP layer only connects the protocol
// to the engine (PRD §15). The server is stateless: every tool call is
// independent and carries everything it needs.
func NewServer() *mcpsdk.Server {
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "codefit", Version: version.Version}, nil)

	addTool(s, string(ToolScanSecurity),
		"Run the deterministic security rules and the mapped surface over a project. Input: {root, language, changed_files?}. Pass changed_files to audit only those paths; the response's scope block then declares the narrowing, and score/blocked describe only the audited slice. Returns findings + surface + score + blocked + scope. `blocked` is true when a critical security finding no acceptance covers is present."+
			acceptedDescNote+" Here an accepted finding also carries `baselined: true`, and every acceptance is listed. If .codefit-baseline exists but cannot be read, `baseline_error` says so and no acceptance is applied (a missing file is not an error)."+
			recognizedAuthzHelpersDescNote+parseStatusDescNote,
		HandleScanSecurity)
	addTool(s, string(ToolScanAll),
		"The actionable summary per endpoint. Every endpoint is NAMED, not inlined: `actionable` gives file, line, method, how many concerns and of which categories, which kinds of gap, the highest certainty reached and whether an affirmation is present — enough to rank and choose. The per-concern signals and reason_to_review text is NOT here; fetch any endpoint's full concerns with codefit-scan-endpoint, which re-runs the same analysis. Deterministic findings are the exception: they are facts codefit already concluded, so they come back IN FULL in actionable.endpoints[].deterministic_concerns and never need a second call. resolved_clean and frontier_pending are named the same way. Every response declares a byte `budget`; if the endpoint list did not fit, budget.withheld says how many endpoints are missing and budget.ordering says what ranking the ones you have are a prefix of — never a silent cut. A withheld endpoint is not recorded in the baseline: its new, changed and reopened items come back on the next scan. Manages the committed .codefit-baseline: returns a `baseline` delta (new/changed/known/acknowledged/reopened/gone) and shows only what is not yet tracked — act on baseline.new, baseline.changed and baseline.reopened. `reopened` (always present) counts known or acknowledged surface shown AGAIN because its gate opened under an unchanged fingerprint — a registered helper unregistered, a guard removed or its result discarded, a select removed: each is named on its endpoint in `reopened[]` with `cause` \"weakened\" (no gap when last recorded, a gap now; an acknowledgement on it is dropped once a response names it) or \"unrecorded\" (an entry with no gap record that has a gap now — recorded before codefit stored one, re-saved by an older codefit, or reset by codefit-baseline-accept, which turns a recorded \"no gap\" into no record so a weakening no response named does not cost the acceptance; codefit does not claim it changed, and an acceptance on it is kept; also counted in `baseline.reopened_unrecorded`), and is known once a response has named its endpoint. Not caught: a helper body that stops checking, one recognized guard swapped for another, app-level middleware or global guards, and the DB schema bucket (no gate notion). Input: {root, language, changed_files?}. "+
			"Pass changed_files (project-relative paths) to audit ONLY the files you touched — codefit never asks git, you already know what you changed; omit it (or pass an empty list) for a full audit. "+
			"A partial run declares itself in the `scope` block (mode/audited/auditable_total/unmatched, and findings, score and `blocked` then describe only those files), never proposes pruning a baseline "+
			"item in a file it did not open, and leaves the db dimension NOT MEASURED (by_dimension.db null) unless a configured schema path is in scope. "+
			"When no security provider resolves for `language`, `by_dimension.security` is also null and the `security` section (Measured/note) explains why — the db dimension may still be measured on its own. "+
			"`blocked` is codefit-scan-security's gate, computed by the same rule over this run's security findings: true when a critical security finding no acceptance covers is present "+
			"(one re-weighted below critical on a test or example path does not count; db findings never block). It covers only what was measured: under changed_files the audited slice "+
			"(read `scope`), and it is `null` — not measured, never read it as false — when `security.measured` is false. "+
			strings.TrimPrefix(acceptedDescNote, " ")+" Here the `accepted` block is NOT cut by the byte budget: it prints at most "+strconv.Itoa(MaxRenderedAccepted)+" acceptances, and `accepted.withheld` and `accepted.withheld_note` declare the rest. "+
			"`summary` is PER DIMENSION and every count declares which dimension it counted: `summary.security` (endpoints, deterministic_findings, surface_items, certain_concerns) and `summary.db` "+
			"(schema_sources, deterministic_findings, surface_items), plus `summary.totals` — the cross-dimension roll-up of only the units that mean the same thing in both (deterministic_findings, "+
			"surface_items; never endpoints, a table has no route). A sub-block is `null` when that dimension was NOT MEASURED — null is not zero: zero means codefit looked and found nothing, null "+
			"means nobody looked. Never read `summary.security` as the state of the project: a schema-heavy project can show `summary.security.surface_items: 0` with dozens of open questions under "+
			"`summary.db`. The counts are the RAW population, taken before the baseline filter, so they can exceed what the buckets and `db.surface` list; `summary.note` says so. "+
			"`db.surface` is a light INDEX (id/category/file/line/fingerprint/structural_facts per item, not the full question text) — every item is named, `db.count` is the complete number and `db.withheld` "+
			"is always 0 (there is no ranking axis across db.surface's disjoint categories to withhold by; `db.withheld_note` says so). To read a NAMED item's full detail (the snippet and the actual "+
			"reason_to_review question), call codefit-scan-db with `{root, language, detail: [ids]}` — scan-all's db bucket carries no detail of its own. "+
			"`security.recognized_authz_helpers` and `security.recognized_authz_helpers_note` (present only when `security.measured` is true) are the same declaration as codefit-scan-security's, scoped under `security`:"+
			recognizedAuthzHelpersDescNote+
			" `security.parse_status_reported`, `security.parse_incomplete`, `security.parse_status_note` and `security.parser_settings_overridden` "+
			"(present only when `security.measured` is true) are the same parse-status declaration as codefit-scan-security's, scoped under `security`; "+
			"when files are listed and the db dimension ran, the note adds that the code×schema cross parsed them separately and reports no status:"+
			parseStatusDescNote+
			" The `baseline` delta also reports what AGENTS have already reasoned, so you do not re-reason it: `baseline.reasoned_by_agent` is the complete number of items carrying a verdict "+
			"(always present — 0 means codefit looked and found none, never that it did not look), `baseline.reasoned_items` names them (fingerprint/file/category/latest verdict/when/conflict) and "+
			"`baseline.in_conflict` + `baseline.in_conflict_count` name the items whose verdicts DISAGREE — one agent said vulnerable, another said not_vulnerable — which only a HUMAN resolves. "+
			"Read this before reasoning: a surface item you already answered goes `known` on the next scan and stops appearing in the endpoint buckets (unless its gate later weakens and it is reopened), so this delta is the only place the response "+
			"tells you it was answered. Both lists are capped at "+strconv.Itoa(MaxRenderedReasoned)+" entries and `baseline.agent_reasoning_note` says whether you are holding a complete list or a "+
			"prefix, plus how many were cut. No reasoning PROSE is carried here (it would not fit the byte budget) — call codefit-baseline-list for the text. Reporting a verdict never accepts it: only "+
			"a human does, via codefit-baseline-accept. "+
			"A persisted `vulnerable` verdict on an item this scan STILL observes now COUNTS toward the score, through the same rules a live confirmation would use — so recording one lowers "+
			"score.global, and that is the point. `not_vulnerable` counts for nothing: it never removes and never cancels a conflicting `vulnerable` on the same item; only a human Ack silences. "+
			"A verdict codefit could not score is DECLARED, never dropped: `baseline.verdicts_not_scored` and its note name the dimension whose sensor did not run on this pass (a category can belong "+
			"to a dimension that did not run — nplus1 maps to db but is enumerated by the security sensor). `blocked` is NOT affected by any verdict: that gate stays reserved for deterministic "+
			"critical security affirmations.",
		HandleScanAll)
	addTool(s, string(ToolScanEndpoint),
		"Re-analyse ONE file on demand and return its endpoints' full concerns (signals, reason_to_review, certainty). Stateless: it re-runs the static analysis, it stores nothing, so what it returns is EXACTLY what codefit-scan-all left out for that endpoint. This is how you read the detail of ANY endpoint scan-all named — actionable, resolved_clean or frontier_pending. "+
			"The response also carries codefit-scan-security's parse-status fields narrowed to this file: `parse_incomplete` holds its entry (reason and first affected line) when the parser did not read it whole — "+
			"then its concerns cover only what the parser read — and is `[]` when it did; `parse_status_reported` is `false`, with `parse_status_note` saying why, when there is no status for it (the provider reports none, or the pass did not analyse the file), "+
			"and `parser_settings_overridden` names parser settings set in the process. It applies no baseline state: an accepted finding appears here like any other, with no mark of its acceptance — read acceptances in codefit-scan-all or codefit-scan-security. Input: {root, language, file}.",
		HandleScanEndpoint)
	addTool(s, string(ToolSurfaceIDOR),
		"Enumerate the IDOR surface (id→resource endpoints) for the agent to reason about ownership checks. "+helperScopeNote+" "+surfaceParseStatusNote+" Input: {files:[{path, content}]}.",
		HandleSurfaceIDOR)
	addTool(s, string(ToolSurfaceAuthz),
		"Enumerate the broken-authorization surface (handlers doing something sensitive), ordered unchecked-first. "+helperScopeNote+" "+surfaceParseStatusNote+" Input: {files:[{path, content}]}.",
		HandleSurfaceAuthz)
	addTool(s, string(ToolSurfaceOverfetch),
		"Enumerate the over-fetching surface (domain-object serializations), ordered by structural certainty. "+surfaceParseStatusNote+" Input: {files:[{path, content}]}.",
		HandleSurfaceOverfetch)
	addTool(s, string(ToolSurfaceNPlus1),
		"Enumerate the N+1 surface (query calls inside a loop), ordered by structural certainty (frontier last, never dropped). Dimension: db. "+surfaceParseStatusNote+" Input: {files:[{path, content}]}.",
		HandleSurfaceNPlus1)
	addTool(s, string(ToolConfirmSurface),
		"Integrate the agent's verdicts on surface items: vulnerable ones become probabilistic findings (confidence < 1.0) anchored to the item. Stateless: codefit recomputes the id to validate.",
		func(in ConfirmSurfaceRequest) (ConfirmSurfaceResponse, error) { return HandleConfirmSurface(in), nil })
	addTool(s, string(ToolBaselineList),
		"List the baseline's tracked items so you can reference them in accept/prune WITHOUT reading the .codefit-baseline file. Returns per item: fingerprint, file, category, state (known|acknowledged), and the reason+date if acknowledged. Filter with {filter:\"known\"} for items still pending (not yet accepted) or {filter:\"acknowledged\"}. Read-only. Input: {root, filter?}.",
		HandleBaselineList)
	addTool(s, string(ToolBaselineAccept),
		"Accept baseline item(s) (false positive or accepted debt). CONSEQUENCE on later scans: an accepted security finding stops blocking and stops lowering the score in codefit-scan-all and codefit-scan-security, and is listed under `accepted` in both answers. Accepted items stop appearing as actionable but stay counted with the reason — until a code edit changes the item, or its gate weakens after a later scan recorded it with no gap (codefit-scan-all then reports it `reopened` and, once a response names it, drops the acknowledgement). Accepting resets a recorded \"no gap\" to unrecorded, so a weakening no response named does not cost the acknowledgement: the item is shown as `unrecorded`, keeping it, until a scan-all response names its endpoint. Only items in the baseline can be accepted — a new item no scan-all response has named yet is not, because its endpoint was withheld. SAFETY: call it ONLY for a finding the developer explicitly asked to accept in the conversation — NEVER on your own — and tell the developer the consequence. codefit cannot verify who called this tool: it records every acceptance as `by: human` in .codefit-baseline. A reason is required. Input: {root, fingerprints, reason}.",
		HandleBaselineAccept)
	addTool(s, string(ToolBaselinePrune),
		"Remove baseline item(s) that no longer exist in the code (resolved by a refactor). Re-scans to confirm they are gone before removing. Input: {root, language, fingerprints?}. Without fingerprints, prunes all confirmed-gone items.",
		HandleBaselinePrune)
	addTool(s, string(ToolBaselineRegisterAuthzHelper),
		"Register a PROJECT-SPECIFIC authorization helper (e.g. requirePermission, getAuthenticatedUserSalonId) so codefit recognizes it on later scans: known_authz_detected becomes true for handlers that call it, clearing the AUTHZ gap WITHOUT the agent re-reasoning. SAFETY: this silences the authz gap on EVERY item calling the helper (far more reach than accepting one) — call ONLY when the HUMAN approved registering it; NEVER on your own. It does NOT clear the IDOR/ownership gap: an IDOR endpoint stays actionable. A reason is required. Input: {root, language, helper_name, reason}.",
		HandleBaselineRegisterAuthzHelper)
	addTool(s, string(ToolBaselineUnregisterAuthzHelper),
		"Remove a previously registered project authz helper (reverses register-authz-helper). The next scan stops recognizing it, and codefit-scan-all reports the known endpoints that relied on it as `reopened`. Input: {root, language, helper_name}.",
		HandleBaselineUnregisterAuthzHelper)
	addTool(s, string(ToolBaselineRecordVerdict),
		"Persist your reasoning about a surface item (from codefit-surface-* or codefit-scan-*) so it accumulates across audits instead of dying in this conversation. Re-validates each verdict against a FRESH re-analysis before persisting — a verdict whose item no longer exists at that file:line:category is REFUSED, named, and reported (reasons: surface_id_mismatch, no_surface_item_at_anchor, unknown_verdict, analysis_failed), never silently dropped; a batch is per-entry, not all-or-nothing. SAFETY: recording a verdict is NOT accepting it — 'vulnerable' may be recorded freely (it only adds alarm), and 'not_vulnerable' is a recommendation on the record, never a dismissal: it creates no acknowledgement and moves the item's visibility in NEITHER direction. Only a HUMAN accepts, via codefit-baseline-accept, same as any other item. Two agents disagreeing on the same item is not an error: both verdicts are kept and the item is flagged in_conflict for a human to resolve. `reasoning` is committed to a shared file — write PROSE about the item, never a quoted source excerpt, a secret, or another project's schema identifier. Input: {root, language, verdicts:[{surface_id, category, file, line, verdict, reasoning, confidence, severity?}]}.",
		HandleBaselineRecordVerdict)
	addTool(s, string(ToolCoverage),
		"Return the coverage INDEX for a language: every entry codefit declares, as an id, a one-line claim, an answer class (deterministic / reasoning / not_covered / delivered_elsewhere) and whether it has more prose to give. The index is always complete — nothing is ever withheld from it, and the response says so and states its own size. Read the delivered_elsewhere entries before concluding a rule id is not covered: they are capabilities the PRD promises under one rule id that codefit ships under another (N+1 is promised as DB-201 and delivered as the nplus1 surface category). To read an entry's full prose, call again with its id: {language, detail: [id, ...]} takes MANY ids in one call, returns each entry's prose byte for byte, and NAMES any id it does not recognize rather than returning an empty success. The response declares the size of what it is actually returning: bytes covers the index PLUS any detail asked for, index_bytes is the index's share, and a detail request large enough to cross the response budget says so and still comes back complete. Input: {language, detail?}.",
		HandleCoverage)
	addTool(s, string(ToolScanDB),
		"Audit the database STRUCTURE from the schema — a Prisma schema.prisma OR a directory of SQL-DDL/Flyway migrations in PostgreSQL, MySQL or SQL Server (T-SQL) dialect, selected by database.type. Affirms tables without a primary key (deterministic, and only where the parser could prove the table's structure complete); everything else is surface to reason about — foreign keys with no covering index, exact duplicate and prefix-redundant indexes, multivalued (array) columns, name-heuristic smells (text FK, missing audit timestamps, sensitive column in the clear, repeating groups), view sensitive-column exposure, and routine-body risks in procedures/functions/triggers. It also classifies the schema's paradigm (OLTP vs OLAP), and on a warehouse adds the star-schema/SCD family plus the columnar-index and partitioning checks. Schema-only: the code x schema index-vs-query cross runs in codefit-scan-all, not here. Reads database.schema_paths from .codefit.yaml; returns measured=false with a note when there is no schema/parser, or when every configured source was found but none could be read (never a false 'clean'). The schema is reconstructed from the UP parts of migrations: a recognized down part (a goose/dbmate/sql-migrate/node-pg-migrate/tern down section, a .down.sql or diesel down.sql file, a Flyway U<n>__ undo file) is not applied, and the note names every one it skipped (\"codefit did NOT apply ...\"). An ALTER TABLE ... DROP CONSTRAINT (or T-SQL's bare DROP <name>) or a standalone DROP INDEX removes an object only when its name resolves to exactly one recorded object; MySQL's ALTER TABLE ... DROP INDEX | KEY | PRIMARY KEY | FOREIGN KEY always marks the table not proven; a name that is unresolved, or that two or more recorded objects (differing only in letter case where the dialect leaves case to a setting) or tables could carry, marks the table or tables it can affect not proven, the rules that read their indexes, keys and foreign keys abstain, and the note names the table and the reason; a DROP INDEX no table could hold is only declared in the note. An ALTER TABLE ... DROP COLUMN takes the indexes, keys and foreign keys holding the column only as the configured dialect documents (PostgreSQL drops them with it, MySQL takes the column out of plain indexes) and otherwise marks the tables involved not proven. "+
			"`surface` is a light INDEX (id/category/file/line/fingerprint/structural_facts, not the full question text) — always complete: `count` is the total classified and `withheld` is always 0 "+
			"(`withheld_note` says why: there is no ranking axis to withhold by). Read a NAMED item's full detail — the snippet and the actual reason_to_review question — by calling again with "+
			"`{root, language, detail: [ids]}`: many ids in one call, each returned byte-identical to the full item; an id that matches nothing is NAMED in `unrecognized` with a note (codefit is stateless "+
			"and cannot tell whether the id never existed or the schema changed between calls) rather than an empty success. The response declares its own size once detail is involved: `bytes` covers the "+
			"index PLUS any detail asked for, `index_bytes` is the index's own share, and a request large enough to cross the response budget says `over_budget: true` and still comes back complete. "+
			"Input: {root, language, detail?}.",
		HandleScanDB)
	addTool(s, string(ToolCheckCVEs),
		"Check the project's dependencies for known vulnerabilities via OSV.dev (free, no API key). Reads EXACT versions from lockfiles (package-lock.json) and go.mod — it does NOT resolve package.json ranges; a manifest present without its lockfile is reported as a note, never guessed. Input: {root}. Returns the vulnerable dependencies with each vulnerability's CVE/GHSA id, severity, fixed version and references.",
		HandleCheckCVEs)
	addTool(s, string(ToolCheckPractices),
		"Check a project against codefit's deterministic best-practice rules. Go and TypeScript have practice rules; "+
			"ids are shared across languages (one fact, one id). Go: "+
			"PRAC-001 (a call's trailing return value discarded with `_`), PRAC-002 (`defer` inside a loop), PRAC-003 (the empty "+
			"interface), PRAC-005 (`panic` outside package main), PRAC-006 (`os.Exit` or `log.Fatal*` outside func main), "+
			"PRAC-007 (`http.Get`/`Head`/`Post`/`PostForm`, or those methods on `http.DefaultClient`: a request through "+
			"the default client, whose Timeout is zero, with no context), PRAC-008 (the package-level "+
			"`http.ListenAndServe`/`ListenAndServeTLS`: a server with no timeouts). TypeScript (.ts, .tsx): PRAC-003 (`any` "+
			"in a type position), PRAC-009 (`useEffect` from \"react\" with no dependency array), PRAC-010 (an async "+
			"callback passed to `.forEach`), PRAC-011 (`fetch` with no `signal` in its options), PRAC-012 (`.catch` with an "+
			"empty handler), PRAC-013 (a JSX `key` that is the `.map` callback's index), PRAC-014 (`process.env.X!`). "+
			"A finding states the fact its check established and, where it cannot see something (a receiver's type, a "+
			"check made elsewhere), says so; judging it is yours. "+
			"`coverage` names the rules, the excluded ones with their reason (Go's PRAC-004), "+
			"each rule's limits, and which source classified test paths. Input: {root, language, changed_files?}. "+
			"`measured: false` — with `note` saying which, a null `score` and null `counts` — is NEVER a clean result: the "+
			"language has no practice rules yet, there is no file with the provider's extensions under "+
			"root or changed_files named none, `sensors.practices.enabled: false` is set in .codefit.yaml, or no file in scope "+
			"was analysed (each was generated, over the 1 MiB per-file bound, or failed to parse). Go: a file that does not "+
			"parse is listed in `parse_incomplete` (reason `parse_error`) and no rule ran on it. TypeScript: a file the parser "+
			"read only in part is listed in `parse_incomplete` with the reason and first affected line, keeps its findings, and "+
			"`parse_status_reported` is true. What the walk skips is counted in `skipped`, per language (Go: `testdata`; "+
			"TypeScript: `.d.ts` files, a `.next` build directory, generated files, and JavaScript-family files in "+
			"`unread_related_extensions`). A finding on a test or example path is info. "+
			"Practices never blocks and needs no consent, and codefit-scan-all does NOT run these rules yet. Findings come in "+
			"the order `budget.ordering` states; a response over its byte `budget` withholds the tail and says how many "+
			"(`budget.withheld`), while `counts` (per rule and per severity) and `score` always cover every finding; growing "+
			"lists are capped at 20 with a `…_withheld` count. Each "+
			"finding is marked `known` or `new` against .codefit-baseline, which this tool reads and never writes.",
		HandleCheckPractices)

	return s
}

// Serve runs the codefit MCP server over the stdio transport until ctx is
// cancelled. (HTTP/SSE is deferred; the SDK abstracts the transport, so it is
// added later without a refactor.)
func Serve(ctx context.Context) error {
	return NewServer().Run(ctx, &mcpsdk.StdioTransport{})
}

// addTool registers a codefit core handler (func(In) (Out, error)) as an MCP
// tool, wrapping it in the SDK's typed handler signature. The adapter only
// forwards. The input schema is derived from In and then normalized for the
// strict subset Google/Gemini enforces (see geminiInputSchema).
//
// addTool is codefit's ONE recovery point (ADR 0097): every tool is registered
// here, so every call runs under recoverTool. No handler carries a recover of
// its own, and the reader does not either.
func addTool[In, Out any](s *mcpsdk.Server, name, desc string, h func(In) (Out, error)) {
	mcpsdk.AddTool(s, &mcpsdk.Tool{Name: name, Description: desc, InputSchema: geminiInputSchema[In](name)},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in In) (_ *mcpsdk.CallToolResult, out Out, err error) {
			defer recoverTool(name, &err)
			if probe := toolEntryProbe; probe != nil {
				probe(name)
			}
			out, err = h(in)
			return nil, out, err
		})
}

// toolEntryProbe is nil in production. A test sets it to run code at the entry
// of every tool call, inside the recovery point, before the handler.
var toolEntryProbe func(tool string)

// recoverTool, deferred by addTool, turns a panic inside a tool call into the
// call's error. Neither codefit nor the MCP SDK recovered one before ADR 0097,
// so a single bad input ended `codefit mcp serve` and the agent's call was never
// answered. The SDK sends a returned error as a tool result with isError: true
// and the error's text as its only content — no structured result, so nothing
// a caller can read as a scan. Returning a partial or degraded result instead
// would be worse than the crash: an unknown failure is not a known limit, and
// an empty finding list after one reads as "clean". The stack goes to the log
// (stderr under `mcp serve`), never into the answer.
//
// It covers a Go panic raised while the handler runs, on the goroutine that
// runs it; no handler starts another. It does not cover a fatal runtime error
// (stack exhaustion, out of memory, concurrent map writes), which no recover
// catches, nor a panic in the SDK's own code after the handler returns (where
// it encodes and validates the output): those still end the server (ADR 0097,
// "Not handled").
func recoverTool(tool string, err *error) {
	v := recover()
	if v == nil {
		return
	}
	slog.Error("codefit tool failed internally; the call audited nothing",
		"tool", tool, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
	*err = toolFailure(tool, v)
}

// toolFailure is the error a recovered tool call answers with. It names the
// tool, says the call audited nothing and so is neither a clean result nor a
// reason to unblock, carries the panic value, and asks for a report.
func toolFailure(tool string, v any) error {
	const what = "%s failed inside codefit, so this call audited NOTHING: it produced no finding, no surface and no " +
		"`blocked` verdict. This is NOT a clean result and NOT a reason to consider the change unblocked; treat " +
		"what it was asked to audit as not audited. Please report it at https://github.com/codefit-cli/codefit/issues " +
		"with the input that triggered it (codefit's log on stderr has the stack trace). Internal failure: "
	if e, ok := v.(error); ok {
		return fmt.Errorf(what+"%w", tool, e)
	}
	return fmt.Errorf(what+"%v", tool, v)
}

// geminiInputSchema derives the JSON schema for In (exactly as the SDK would) and
// normalizes it for Google/Gemini, which enforces a stricter schema subset than
// other models: a node's `type` must be a single string, never a union like
// ["null","array"]. Go slices/pointers infer to a nullable union by default,
// which Gemini rejects ("$type == Type.ARRAY" / "items: missing field" on the
// array). collapseNullable drops the "null" so every array is a plain `type:
// array` with its `items`. Pre-setting Tool.InputSchema makes the SDK use this
// instead of re-inferring.
func geminiInputSchema[In any](tool string) *jsonschema.Schema {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		// Our tool input types are plain structs that always infer cleanly; a
		// failure here is a programming error, surfaced loudly at startup.
		panic(fmt.Errorf("mcp: deriving input schema for tool %q: %w", tool, err))
	}
	collapseNullable(schema)
	return schema
}

// collapseNullable recursively rewrites nullable union types ("null" + one real
// type) into that single type, throughout the schema. Required fields are not
// meaningfully nullable, and codefit's tool inputs are required.
func collapseNullable(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if len(s.Types) > 0 {
		nonNull := make([]string, 0, len(s.Types))
		for _, t := range s.Types {
			if t != "null" {
				nonNull = append(nonNull, t)
			}
		}
		switch len(nonNull) {
		case 1:
			s.Type, s.Types = nonNull[0], nil
		case 0:
			// degenerate (only "null"): leave as-is.
		default:
			s.Types = nonNull
		}
	}
	for _, sub := range []*jsonschema.Schema{
		s.Items, s.AdditionalItems, s.Contains, s.UnevaluatedItems,
		s.AdditionalProperties, s.UnevaluatedProperties, s.Not,
	} {
		collapseNullable(sub)
	}
	for _, list := range [][]*jsonschema.Schema{s.PrefixItems, s.ItemsArray, s.AllOf, s.AnyOf, s.OneOf} {
		for _, sub := range list {
			collapseNullable(sub)
		}
	}
	for _, m := range []map[string]*jsonschema.Schema{s.Properties, s.PatternProperties, s.Defs, s.Definitions} {
		for _, sub := range m {
			collapseNullable(sub)
		}
	}
}
