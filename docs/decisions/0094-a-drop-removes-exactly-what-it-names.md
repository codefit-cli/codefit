# 0094 — a DROP removes exactly what it names, or marks the table

Date: 2026-12-06
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations), to
[ADR 0034](0034-db-model-completeness-contract.md) (the completeness contract, which gains
one closed reason) and to
[ADR 0068](0068-a-negative-claim-needs-positive-evidence-the-statement-census-and-the-measured-budget.md)
(the statement census, which gains one outcome); append-only, none of them rewritten.
Feature `false-all-clears`, spec S5.

## Context

The SQL-DDL reader replays the up parts of a project's migrations in order (ADR 0018,
ADR 0093) and dropped nothing but columns. A standalone `DROP INDEX` fell to the reducer's
residual branch and vanished. Every `ALTER TABLE … DROP <word>` was routed to the column
drop with `<word>` as the column name, so `DROP CONSTRAINT x` looked for a column called
`CONSTRAINT`, and `DROP PRIMARY KEY`, `DROP FOREIGN KEY`, `DROP INDEX`, `DROP KEY` did
nothing — or removed a column that happened to carry the keyword's name.

The reconstructed table kept an index, a uniqueness, a primary key or a foreign key the
database no longer had, and every rule reasoned over it with no warning. Through the
real sensor, on self-written inputs of the measured shapes:

| shape | before | after |
|---|---|---|
| a foreign key's covering index is dropped | no missing-index item (the index is still in the model) | one `db-fk-no-index` item |
| a primary key and a unique are dropped by name | both still in the model | both gone; DB-050 affirms the table |
| an index is dropped and re-created in one file | two indexes, one false duplicate | one index, no duplicate |
| a drop names something no migration created | table proven, every rule opines | table marked, no rule reading its structure opines, note names it |
| `IF EXISTS` of a name nothing could carry | table proven | table proven, model unchanged |

**Census.** The up parts of four real PostgreSQL migration sets (111 tables) hold
`DROP INDEX <name>` 21 times — 19 resolve to an earlier `CREATE INDEX`, 2 name the index
of an explicitly named unique constraint dropped just before in the same file — and
`ALTER TABLE … DROP CONSTRAINT IF EXISTS <name>` 15 times: 4 name an explicitly declared
constraint, 2 name an earlier `CREATE UNIQUE INDEX` (each followed by `DROP INDEX IF
EXISTS` of the same name), 9 name something no migration creates, on tables with unnamed
inline foreign keys, each re-added as a foreign key right after. Seven dropped indexes are
re-created in the same file on the same leading column. There are no MySQL `ALTER TABLE`
drop forms, no multi-action `ALTER` with a drop, and no index or table renames. Marking
the table on every such `DROP` (the first wording of S5) would leave 20 of 111 tables not
audited; resolving by name leaves 7, all in the one project that drops names no migration
creates. Measured afterwards with the DB sensor at this change (PostgreSQL dialect) on the
same four sets: 112 tables in the model, 7 end not proven for the drop reason, all in one
project, and 1 for another reason — identical with and without the case rule.

## Decision

The property every choice answers to: **for every table that ends the replay with its
structure proven, its indexes, primary key, uniques and foreign keys are the ones the
database would have after running the up parts. When that cannot be guaranteed for a
table, the table is marked not proven and the scan says so.** Wrongly removing an object
is as bad as wrongly keeping one.

1. **Names are recorded while replaying**, inside the reducer: for every index and
   constraint the name it was declared with (`CREATE [UNIQUE] INDEX <name>`, inline or
   table-level `CONSTRAINT <name>`, `ADD CONSTRAINT <name>`, MySQL's `KEY`/`UNIQUE KEY
   <name>` body items), parallel to the model's own slices and tied to the table object.
   An object written without a name has none. The neutral model gains no field, so the
   JSON every existing project produces is unchanged. Names are compared as the reader
   compares identifiers today (quotes and schema stripped, case kept — folding case is a
   later task). Until then a name that matches a recorded one **only when case is
   ignored** may be that very object — PostgreSQL folds an unquoted `FK_T_P` to `fk_t_p`,
   and MySQL and SQL Server usually compare names without case — so it is never resolved
   and never counted as naming nothing: it marks (points 3, 4 and 6). Never removed on a
   case-insensitive match.
2. **`ALTER TABLE … DROP` is routed by keyword**: `COLUMN` (and a bare column name where
   the dialect allows one) stays the column drop; `CONSTRAINT <name>`; MySQL's
   `PRIMARY KEY`, `FOREIGN KEY <name>`, `INDEX <name>`, `KEY <name>`, `CHECK <name>`;
   T-SQL's bare `DROP <name>`, which its grammar makes a constraint
   (`[ CONSTRAINT ] [ IF EXISTS ] constraint_name`). A keyword is a keyword only when the
   grammar's next token is there: PostgreSQL accepts a column named `key`, so
   `DROP key` stays a column drop. `ALTER COLUMN … DROP DEFAULT | NOT NULL | IDENTITY |
   EXPRESSION` is untouched. T-SQL's third `DROP` alternative, `PERIOD FOR SYSTEM_TIME`,
   removes a system-time period, no index and no constraint: alone it is read exactly as
   before this decision, and as an item of a `DROP` list it is read the same way while the
   constraint names around it are resolved. The bare `DROP <word>` position was checked
   against each grammar: T-SQL's disk-based table (`[CONSTRAINT] [IF EXISTS] name`,
   `COLUMN …`, `PERIOD FOR SYSTEM_TIME`), memory-optimized table (adds `INDEX`) and Azure
   Synapse/Fabric (`COLUMN`, `[CONSTRAINT] name`); PostgreSQL (`[COLUMN]`, `CONSTRAINT`, and
   the `ALTER COLUMN` sub-actions above); MySQL (`CHECK`, `CONSTRAINT`, `INDEX`/`KEY`,
   `PRIMARY KEY`, `FOREIGN KEY`, `[COLUMN]`, and `DROP PARTITION`, which stays on the column
   path as before).
3. **`DROP CONSTRAINT <name>`** resolving to exactly one recorded constraint of the table
   in the state just before removes exactly it. Otherwise the table is marked under the
   new closed reason `ReasonUnresolvedDrop`. The one non-mark: `IF EXISTS`, no recorded
   constraint has the name — not even in another case — and nothing the table holds
   without a name could carry it.
   One inference narrows "could carry it", valid in all three dialects: when an index of
   the table already holds the name, no index-backed constraint of it can (its own index
   would need the same name on the same table). `CASCADE` on a key marks every table
   whose foreign key references it — marking, not removing, because the reducer does not
   decide which key each foreign key depends on.
4. **Standalone `DROP INDEX`** resolving to exactly one recorded index removes it. In
   PostgreSQL and T-SQL the index behind a `UNIQUE`/`PRIMARY KEY` constraint is not one
   `DROP INDEX` can remove (the servers refuse it: PostgreSQL with a "constraint requires
   it" dependency error, SQL Server with error 3723; the PostgreSQL page states it for
   `CONCURRENTLY`), so such entries are not candidates. Unresolved with a table named:
   that table is marked. Unresolved without one: every table holding an index whose
   recorded name matches only in another case, and every table holding an index without a
   recorded name, is marked; with none, the model cannot be wrong about it, and the
   statement is declared among the statements affecting an unidentified table. A name two
   tables hold (schema qualifiers collapse in the model) removes neither index and marks
   both tables.
5. **MySQL's `ALTER TABLE` drop forms** (`DROP PRIMARY KEY`, `DROP FOREIGN KEY`, `DROP
   INDEX`, `DROP KEY`) mark the table: no project in the census uses them.
6. **Renames**: `ALTER INDEX … RENAME TO`, `RENAME CONSTRAINT` and MySQL's `RENAME
   INDEX|KEY` carry the name; an unreadable or ambiguous one forgets it, and a candidate
   whose name matches only in another case makes it ambiguous. T-SQL's
   `sp_rename` forgets every recorded name. A table rename is remembered (the model still
   keeps the table under its old name, as before), and a drop on the new name marks the
   table it affects. A forgotten name can only make a later drop mark, never remove the
   wrong object.
7. **Never silent.** A resolved or provably empty drop is counted in the statement census
   as `drop-resolved`; a mark carries the statement text and position; an unattributable
   statement is declared. A file made only of resolved drops is named in the note for
   what it did, not as data or permissions.
8. **Rules abstain on a drop-marked table.** Every other unproven reason means the model
   may be *missing* structure; this one means it may still *hold* structure the database
   no longer has. So it gets its own predicate, `db.Table.MayHoldDroppedStructure`, and
   the rules that read indexes, keys or foreign keys as present consult it. Consulting
   `StructureProven` instead would also silence them on every table marked for the other
   reasons and change the audit of projects that never drop anything. The code×schema
   cross runs in `scan-all` over whatever schema the paths resolve to, SQL included, so
   it can meet a drop-marked table and abstains too; its declared exception for the other
   unproven reasons stands, and the note no longer says it of drop-marked tables.

**A constraint written with no name.** MySQL and MariaDB let the symbol after `CONSTRAINT`
be omitted (`ADD CONSTRAINT UNIQUE KEY (c)`, `CONSTRAINT CHECK (…)`). The reader took the
kind keyword as the name and, on `ALTER TABLE … ADD`, reduced the rest as something else
(`UNIQUE KEY (c)` became a plain index), a mis-reduction older than this decision. A review
of the first commit of this change raised what that did to point 3, and verification with the
real sensor confirmed it: on that path the table held no object the "could carry the name"
test counted, so a later `DROP CONSTRAINT IF EXISTS` of the generated name was judged to name
nothing, and the table stayed proven with an index the database no longer had. So: when the
token after `CONSTRAINT` is an unquoted `PRIMARY`, `UNIQUE`, `FOREIGN` or `CHECK`, nothing is
recorded as its name (not the keyword, not an index name its body writes) and the reducer
remembers, with the table object, that the table holds a constraint whose name it never
established. On such a table no `DROP` of an index or a constraint is "provably nothing" —
neither the `IF EXISTS` exit of `DROP CONSTRAINT` nor the no-table exit of `DROP INDEX` — so
an unresolved one marks it; a name that resolves exactly still removes exactly. The
mis-reduction itself is not fixed here, and input with no such `DROP` reads as before.

### Table of rules

Locked by `internal/sensors/db/drop_rule_table_test.go`, which fails when a rule is added
to any of the three packages without a row.

| rule | reads | on a drop-marked table |
|---|---|---|
| DB-050 | primary key | routes to `db-table-structure-unproven` (as for any unproven table) |
| DB-001 | foreign keys, indexes, uniques, primary key | abstains (as for any unproven table) |
| DB-011a | indexes | **abstains (new)** |
| DB-011b | indexes, primary key | **abstains (new)** |
| DB-051 | foreign keys, column types | **abstains (new)** |
| DB-052 | column names | abstains (as for any unproven table) |
| DB-002, DB-003, DB-053 | columns | unaffected: no index or constraint DROP changes a column |
| DB-020 | view bodies | unaffected |
| DB-030, DB-031, DB-040, DB-041 | routine and trigger bodies | unaffected |
| DW-001, DW-002, DW-010, DW-021 | fact/dimension keys, foreign keys, indexes | abstain (as for any unproven table) |
| DW-005, DW-011, DW-020 | census of fact/dimension tables | the whole rule abstains (as for any unproven member) |
| DB-010, DB-013 | indexes, uniques, primary key crossed with code filters | **abstain (new)** |

**Known limit, unchanged by this decision.** Paradigm detection, the schema gate and the
3NF suppression (`internal/core/paradigm`) still read a drop-marked table's foreign keys,
so a foreign key the database no longer has can still give a role to another, proven
table. The same happens before this decision, where the dropped foreign key was never
removed at all.

### Verdict per form

Every form is a row of `internal/providers/sqlddl/drop_forms_test.go`, held to the real
parser's model and census:

- **removes exactly** — PostgreSQL `DROP INDEX` with `IF EXISTS`, `CONCURRENTLY`, a schema
  qualifier, a quoted name, a list, `CASCADE`/`RESTRICT`; `DROP CONSTRAINT` of a named
  primary key, unique or foreign key (inline or table-level, added by `ALTER … ADD`,
  `ALTER TABLE ONLY`); MySQL `DROP INDEX … ON t` (with `ALGORITHM`/`LOCK`), `DROP
  CONSTRAINT` of a unique index or foreign key; T-SQL `DROP INDEX … ON [schema.]t`,
  `t.name`, `schema.t.name`, `[t].[name]`, `DROP CONSTRAINT [IF EXISTS]`, bare `DROP
  <constraint>`, a list of constraint names around a `PERIOD FOR SYSTEM_TIME` item; a drop
  after a rename that carried the name;
- **provably no effect** — a named `CHECK`, a named inline `DEFAULT` (T-SQL), MySQL `DROP
  CHECK`, `IF EXISTS` of a name nothing could carry;
- **marks** — an unresolved `DROP CONSTRAINT` (auto-generated names included); `IF
  EXISTS` on a table with an unnamed primary key or foreign key; an unresolved `DROP
  INDEX` naming its table, or naming none when a table holds an unnamed index; the four
  MySQL `ALTER` forms; a `CASCADE` drop's referencing tables; a drop on a renamed table's
  new name; a drop by a name `sp_rename` may have changed; a name that matches a recorded
  one only in another case (`DROP CONSTRAINT [IF EXISTS]`, `DROP INDEX`, after a rename);
  a `DROP INDEX` of a name two tables hold; an unresolved drop, `IF EXISTS` included, on a
  table holding a constraint written with no name after `CONSTRAINT`;
- **declared, nothing marked** — a `DROP INDEX` on a table the model does not hold, or
  naming no table when none could hold it (including the name of a dropped constraint's
  index, the census's 2 cases);
- **unchanged near-misses** — `DROP COLUMN "constraint"`, `DROP "index"`, `DROP key`
  (PostgreSQL column), MySQL `DROP x`, T-SQL `DROP COLUMN x`, T-SQL `DROP PERIOD FOR
  SYSTEM_TIME`, `ALTER COLUMN … DROP
  DEFAULT | NOT NULL | IDENTITY | EXPRESSION`, a `DROP` inside a string, a comment or a
  function body, a drop in a migration's down part.

## Not handled

What `DROP COLUMN` does to the indexes, keys and foreign keys containing the column, and
folding identifier case (a later task, T5; until then a case-only match marks); deriving auto-generated names; resolving the MySQL
`ALTER` forms by name; treating `IF EXISTS` on an unknown name as harmless when the table
holds an unnamed constraint; a named `NOT NULL` dropped by name leaves `Nullable` as it
was (no rule reads it); T-SQL `ADD CONSTRAINT <name> DEFAULT … FOR <col>` is still not
reduced, so its later drop marks; `CASCADE` marks referencing tables instead of removing
their foreign keys; `DROP TABLE … CASCADE` does not remove foreign keys that referenced
the table; in a T-SQL drop list a `COLUMN x` item after a constraint name is not read (as
before, the table is marked unreduced), and neither is a later item that itself starts with
the keyword `CONSTRAINT` — `DROP CONSTRAINT a, CONSTRAINT b`, `DROP PERIOD FOR SYSTEM_TIME,
CONSTRAINT a, b` — which also marks the table with the statement-could-not-be-reduced
reason, not the drop reason (as before this decision) — a list of constraint names,
`DROP CONSTRAINT a, [IF EXISTS] b`, is resolved name by name. A MySQL or MariaDB constraint
written with no name after `CONSTRAINT` is still reduced as before: on `ALTER TABLE … ADD`
its uniqueness, primary key or foreign key is lost (a plain index is recorded instead).

## Consequences

- A project with no `DROP` of an index or a constraint gets a byte-identical model,
  findings, surface and note — checked by a differential over every repository `.sql`
  fixture, under each dialect, as a file and as a migrations directory.
- `codefit-coverage` gains `db.sqlddl-drop-index-and-constraint` (`not_covered`, appended
  after the existing entries); `COVERAGE.md`, the `codefit-scan-db` description, the
  skill and the user guide name the behaviour.

## Sources

- PostgreSQL `DROP INDEX`: https://www.postgresql.org/docs/current/sql-dropindex.html
- PostgreSQL `ALTER TABLE`: https://www.postgresql.org/docs/current/sql-altertable.html
- PostgreSQL `ALTER INDEX`: https://www.postgresql.org/docs/current/sql-alterindex.html
- MySQL `ALTER TABLE` (`DROP {CHECK | CONSTRAINT}`, `DROP {INDEX | KEY}`, `DROP PRIMARY
  KEY`, `DROP FOREIGN KEY`, `RENAME {INDEX | KEY}`; `DROP CONSTRAINT` of any type as of
  8.0.19): https://dev.mysql.com/doc/refman/8.0/en/alter-table.html
- MySQL `DROP INDEX … ON`: https://dev.mysql.com/doc/refman/8.0/en/drop-index.html
- T-SQL `ALTER TABLE` (`DROP [ CONSTRAINT ] [ IF EXISTS ] constraint_name`, "The keyword
  CONSTRAINT is optional", `PERIOD FOR SYSTEM_TIME`, the memory-optimized and Azure
  Synapse/Fabric syntax blocks):
  https://learn.microsoft.com/en-us/sql/t-sql/statements/alter-table-transact-sql
- T-SQL `DROP INDEX`: https://learn.microsoft.com/en-us/sql/t-sql/statements/drop-index-transact-sql
- T-SQL `sp_rename`:
  https://learn.microsoft.com/en-us/sql/relational-databases/system-stored-procedures/sp-rename-transact-sql
