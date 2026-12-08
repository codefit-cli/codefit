# 0097 — a tool failure is answered as "not audited", from one recovery point

Date: 2026-12-07
Status: accepted
Adds to [ADR 0007](0007-mcp-go-sdk-dependency-audit.md) (the official MCP Go SDK, whose
tool-error result this decision uses), to [ADR 0095](0095-a-name-resolves-as-the-dialect-resolves-it.md)
(the end-of-replay resolution of a foreign key's reference, which the inline form now
reaches) and to [ADR 0096](0096-a-column-drop-takes-what-the-dialect-documents.md) (whose
column-drop bookkeeping reads a reference with no column list as the primary key).
Append-only; none of them is rewritten. Feature `false-all-clears`, spec S13.

## Context

A column constraint written with no referenced column list —
`pid INT REFERENCES p`, the reference to `p`'s primary key under PostgreSQL ("If the
refcolumn list is omitted, the primary key of the reftable is used") and SQL Server — made
the SQL reader panic. `reReferences` matches the column list as an OPTIONAL group, and
`applyColumn` sliced the group's bounds without checking it matched: with no list the
bounds are `-1`, "slice bounds out of range [:-1]". It happened in `CREATE TABLE` and in
`ALTER TABLE … ADD COLUMN`, under the three dialects, whatever the referenced table was.
The table-level `FOREIGN KEY (pid) REFERENCES p` and an inline reference with a column
list never panicked.

Nothing recovered the panic. codefit's handlers carry no `recover`, and the MCP Go SDK does
not recover a panic in a tool handler. `codefit mcp serve` exited with code 2 and the
agent's call was never answered; the session was gone. The commit that made the slice
reachable is `b83e0c9`, so the tags that contain it — `v0.2.5` to `v0.2.10`,
`v0.3.0-alpha.1` and `v0.3.0-alpha.2` — all have it. No `.sql` fixture or test in the
repository wrote a `REFERENCES` with no column list, so the suite never saw the form.

Two things were wrong, and they are fixed separately: the reader misread one form, and a
single misread anywhere in codefit ended the server.

## Decision

**1. The reading.** The inline form is read through the functions the table-level form
uses: `referenceAt` reads the `REFERENCES` match — the column list only when its group
matched — and `foreignKeyTo` builds the model's foreign key. Both forms end in the one
representation of "no column list" (a reference with no columns), which `attachReferences`
maps onto the declared table at the end of the replay (ADR 0095) and which the column-drop
bookkeeping reads as the primary key (ADR 0096). No second shape was added. The census of
every place in the reader that takes positions from a regular-expression match lives in
`internal/providers/sqlddl/regex_group_census_test.go`, derived from the source with
`go/ast`: `applyColumn` was the one unguarded site.

**2. One recovery point, at the tool boundary.** Every tool is registered through
`addTool` (`internal/mcp/server.go`); `addTool` defers `recoverTool` around the handler.
A recovered call returns an error, which the SDK sends as a tool result with
`isError: true` and the error's text as its only content. The text names the tool, says
the call audited NOTHING — no finding, no surface, no `blocked` — and is neither a clean
result nor a reason to unblock, carries the panic value, and asks for a report. The stack
goes to `slog` (stderr under `mcp serve`), never into the answer. The server keeps
running. A test lists the tools the real `NewServer` advertises and fails when one does
not reach the recovery point.

**3. No recovery anywhere else.** The reducer is not wrapped in its own `recover` and a
panic is not turned into a "structure not proven" mark. A mark says "codefit knows what
it could not read here"; a panic says "codefit does not know what went wrong". Treating
the second as the first would let an unknown failure pass as a declared limit, with the
rest of the audit presented as sound. The handlers are not given a `recover` each either:
one point that every registration goes through cannot be forgotten by the next tool.

## Why an error and not a degraded result

A partial result after a panic — the findings gathered before it, or an empty list — is
exactly the false all-clear this project exists to prevent: an agent reads an empty
finding list as "clean", and `blocked: false` as "go ahead". The MCP contract already has
the answer that cannot be mistaken for a result: a tool error. It carries no structured
content, so nothing in it decodes as a scan. The text tells the agent what to do with it —
treat the target as not audited — and the generated skill and `docs/guide/tools.md` say
the same.

## Not handled

- A panic in a goroutine a handler starts is not recovered by the handler's `defer`. No
  handler starts one today; one that does must recover in that goroutine and hand the
  failure back.
- A failure that is not a panic — a handler that returns a wrong result without failing —
  is not caught by any recovery point; that is what the tests are for.
- The fixed reading has limits of its own, declared in `db.sqlddl-dialect-limits` item 17:
  the model names no referenced column for either spelling, so the foreign-key type
  comparison has nothing to compare against; MySQL parses and ignores an inline
  `REFERENCES`, but the reader models it as a foreign key; SQL Server's
  `<column> <type> FOREIGN KEY REFERENCES <table>` reads `FOREIGN KEY` into the type.
- Publishing a corrected release is a separate decision.

## Consequences

- The inline form no longer ends the server, and any later panic inside a tool is
  answered, not fatal.
- An agent can tell "codefit failed on this call" from "codefit found nothing", in the
  protocol itself (`isError`) and in the text.
- The test seam `toolEntryProbe` exists in production code, nil there; it is the only way
  the tests can make every real tool fail on purpose.

## Sources

- PostgreSQL `CREATE TABLE`, `REFERENCES`:
  <https://www.postgresql.org/docs/current/sql-createtable.html>
- SQL Server `CREATE TABLE`, `column_constraint`:
  <https://learn.microsoft.com/en-us/sql/t-sql/statements/create-table-transact-sql>
- MySQL 8.4, foreign key differences ("MySQL parses but ignores inline REFERENCES
  specifications"): <https://dev.mysql.com/doc/refman/8.4/en/ansi-diff-foreign-keys.html>
- Model Context Protocol, tool results and `isError`:
  <https://modelcontextprotocol.io/specification>
