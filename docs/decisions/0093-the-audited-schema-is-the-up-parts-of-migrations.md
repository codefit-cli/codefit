# 0093 — the audited schema is the up parts of migrations

Date: 2026-12-06
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations; append-only, not rewritten) and to
[ADR 0068](0068-a-negative-claim-needs-positive-evidence-the-statement-census-and-the-measured-budget.md)
(the statement census, which gains one outcome). Feature `false-all-clears`, spec S12.

## Context

ADR 0018 reconstructs the schema by applying every statement of the configured `.sql`
files in order. It never said what a migration's **down** part is, and the reader had no
notion of one: a section marker is a plain comment, an undo file an ordinary file.

Every mainstream migration tool keeps a down part beside the up part, and the down part
reverses it — it drops what the up part created. Replaying it with everything else
removes that schema from the audit. Observed with the real sensor, one temp project per
layout:

| layout | before | after |
|---|---|---|
| goose / dbmate / sql-migrate single file | 0 tables, not measured, note: "codefit read NOTHING … recognized nothing in it at all" | tables, findings and surface of the up part; note declares the down section |
| Flyway `V1__` + `U1__` | same as above, both files named as read-nothing | up part audited; note declares the `U1__` file |
| golang-migrate `.up.sql` + `.down.sql` | correct only because `N.down.sql` sorts before `N.up.sql`; note named the down file as read-nothing | same findings, now by design; note declares the down file |
| up-only control | correct, empty note | byte-identical |

The "recognized nothing" sentence was false: every statement had been parsed, and the
tables were then dropped. A down part is not a file codefit could not read, and it must
not read like one.

## Decision

1. **The reconstructed schema is the result of the up parts only.** A recognized down
   part is read, split and counted, and not applied.

2. **Recognized forms — each exactly as its tool defines it**, read from the tool's own
   source or documentation:

   | tool | form | primary source |
   |---|---|---|
   | golang-migrate | file `{version}_{title}.down.{extension}` — codefit reads only `.sql`, so `^[0-9]+_.*\.down\.sql$`, extension case-insensitive | `source/parse.go` (`^([0-9]+)_(.*)\.(down\|up)\.(.*)$`), `MIGRATIONS.md` in github.com/golang-migrate/migrate |
   | sqlx | file `<version>_<description>.down.sql` | `sqlx-core/src/migrate/migration_type.rs` in github.com/launchbadge/sqlx |
   | diesel | file named exactly `down.sql` | diesel.rs/guides/getting-started |
   | Flyway | file `U<version>__…`, the same integer version grammar the reader orders `V` files by | documentation.red-gate.com, "Flyway Undo SQL Migration Prefix Setting" (default `U`) |
   | goose | section `-- +goose Down`: a line starting with `--` and containing `+goose`, no leading whitespace, the rest after removing every `--` and the first `+goose` compared with `EqualFold` | `internal/sqlparser/parser.go` in github.com/pressly/goose |
   | dbmate | section `^--\s*migrate:down(\s*$\|\s+\S+)`, case-sensitive | `pkg/dbmate/migration.go` in github.com/amacneil/dbmate |
   | sql-migrate | section: prefix `-- +migrate ` and first field exactly `Down` | `sqlparse/sqlparse.go` in github.com/rubenv/sql-migrate |
   | node-pg-migrate | section, **narrowed** (see below): the whole line `--`, optional spaces or dashes, `down`, whitespace, `migration`, optional trailing whitespace, case-insensitive; only after the same tool's up marker earlier in the file. The tool's own expression is the prefix match `(?im)^\s*--(?:[^\S\r\n]\|-)*down[^\S\r\n]+migration` | `src/sqlMigration.ts` in github.com/salsita/node-pg-migrate |
   | tern | section after `---- create above / drop below ----` | `migrate/migrate.go` in github.com/jackc/tern |

   A section runs from its down marker to the **same tool's** next up marker, or to the
   end of the file. A **down** marker is honoured **only as a line comment at a statement
   boundary** — never inside a string, a block comment, a dollar-quoted body or the middle
   of a statement, so it can never cut an up statement in half. An **up** marker that
   ends a down section is honoured even in the middle of a statement (still only as a
   real line comment): a down part whose last statement has no terminator — dbmate
   documents several up/down pairs in one file — would otherwise swallow the next up part
   into the down section, and with it every table that up part creates. The pending text
   is flushed there as one down statement, counted and not applied. Anything that does
   not match one of these forms exactly is applied as before.

   **node-pg-migrate is narrowed on purpose.** Its own expression is a prefix match with
   no end anchor, and node-pg-migrate's marker is plain words. Applied to every `.sql`
   file of every project, it matched ordinary prose — `-- Down migration is not
   supported: this migration is irreversible.` in a Flyway `V1__` file, `-- Down
   migration: see 1_a.down.sql` in a golang-migrate up file — and silently skipped the
   rest of an up file: a false "nothing here" over real schema. Closing that blindness
   outranks covering every spelling the tool accepts, so codefit honours only the whole
   line its template writes, and a down marker only after this tool's up marker earlier
   in the same file. Every other tool's marker carries a token prose does not use
   (`+goose`, `migrate:`, `+migrate`, tern's separator) and needs no such condition.

3. **Where the recognition lives: the SQL parser** (`internal/providers/sqlddl`). The
   sensor selects and orders source files; the parser owns every lexical fact about SQL,
   and the statement splitter is the sole owner of quote and comment knowledge. A section
   marker cannot be honoured correctly anywhere else, because only the splitter knows
   where strings, block comments and dollar-quoted bodies are. A down file is recognized
   there too, so that its statements are still split and counted: a file the sensor
   dropped before parsing would be accounted for nowhere. One place also means
   `codefit init`, which resolves and parses a directory through the same reader and
   parser, cannot disagree with a scan about it. The sensor's file selection and order are
   unchanged.

4. **A skip is never silent and never wider than the down part.**
   - The neutral model gains `Schema.DownParts` (file, marker line, whole-file or section,
     form, statement count) and the census gains `OutcomeNotAppliedDownPart`: the skipped
     statements are accounted for, not lost (ADR 0068).
   - The sensor declares them in the scan note, right after the unread-file floor:
     *"codefit did NOT apply N migration file(s) that are down parts by name: …"* and
     *"codefit did NOT apply the down section of N migration file(s) — M statement(s),
     from the down marker on: file:line (form)"*, followed by why. The note reaches
     `codefit-scan-db`'s `note` and `codefit-scan-all`'s `db.note`; no response key was
     added.
   - A down file is never listed as unread. A file whose only statements outside its down
     section add nothing gets its own benign reason instead of "data or permissions".
   - A `DownPart` position is not a contribution: a path whose only files are down parts
     contributed nothing, so the scan is not measured, and its note still carries the
     declaration.

5. **Up parts are read exactly as before.** A project with no down part produces a
   byte-identical model, findings, surface and note. `DownParts` is omitted from the
   serialized model when empty, so the committed golden models are unchanged.

## Not covered (declared)

Applied as before, so a down part there still drops the up part's schema:

- a Flyway undo file with a dotted version (`U1.1__`) — the same limit the reader already
  declares for `V1.1__`; a configured undo prefix or separator other than `U` and `__`;
- a tern separator anywhere other than the start of its own line (tern splits on it
  anywhere in the body);
- a node-pg-migrate marker line with anything after `migration`, and a node-pg-migrate
  down marker with no up marker before it in the same file;
- under the MySQL dialect, a marker written with `--` directly followed by a non-space
  (`--+goose Down`, `---- Down Migration`, tern's separator): MySQL opens a `--` comment
  only when whitespace follows, so that line is statement text there, not a comment;
- a down marker in any other spelling or position than the ones above, and any other
  tool's convention.

Liquibase formatted SQL needs nothing: its `--rollback` lines are comments the splitter
already discards. diesel's `down.sql` is recognized wherever it is read, but the reader
reads one directory level, so a diesel migrations root resolves to no file unless each
migration directory is configured. `OrderingIsProven` (used by `codefit init`) still
counts a `U<n>__` file as an unversioned name.

Not changed: the order files are read in, and how a `DROP` in an up migration is reduced.
A file whose every object a **later** up migration drops is still reported as having
contributed nothing (observed; out of scope here).

## Consequences

- goose, dbmate, sql-migrate, node-pg-migrate and tern single-file migrations, Flyway
  undo files and diesel directories are audited instead of reconstructing to nothing.
- golang-migrate pairs no longer depend on the alphabet for their result.
- The `codefit-coverage` index gains one `not_covered` entry, `db.migration-down-parts`,
  appended after the existing DB entries.
- A node-pg-migrate file whose marker lines carry extra text, or whose down marker has no
  up marker before it, is applied whole, as before this ADR — its down part still drops
  the up part's schema. That is the accepted cost of not letting prose skip real schema
  anywhere else, and it is declared in `COVERAGE.md` (`db.migration-down-parts`).
