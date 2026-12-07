# 0095 — a name resolves as the dialect resolves it, or every table it could mean is marked

Date: 2026-12-07
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations), to
[ADR 0034](0034-db-model-completeness-contract.md) (the completeness contract, which gains
one closed reason) and to [ADR 0094](0094-a-drop-removes-exactly-what-it-names.md) (the
recorded index and constraint names, which now follow the same rule, and the abstention
predicate, which now covers the new reason); append-only, none of them rewritten.
Feature `false-all-clears`, spec S6a.

## Context

The SQL-DDL reader compared every identifier as an exact string. `normalizeName` strips
the schema qualifier and the quotes and keeps the case, and the splitter has already
rewritten backticks and brackets as double quotes, so by the time a name was compared the
reader no longer knew whether it had been quoted. Table lookup, column lookup, the column
lists of indexes and keys, a foreign key's referenced table and columns, and the index and
constraint names ADR 0094 records were all exact.

Observed through the real DB sensor on main `9843ce3`, on invented inputs of each shape:

| shape | before | after |
|---|---|---|
| `CREATE TABLE Users`, then `ALTER TABLE users ADD …` or `CREATE INDEX … ON users` (quotes, backticks, brackets) | a phantom `users` marked never-declared; the real table lacks the column or the index | one table, with the column and the index, proven |
| `REFERENCES Parent(ID)` to `parent(id)`, parent declared before or after | not attached; the foreign-key type finding disappears | attached as `parent(id)`; the finding fires |
| an index on `(PID)` and a foreign key on `pid` | a false `db-fk-no-index` | covered |
| indexes on `(code)` and `(CODE)` | not duplicates | one `db-duplicate-index` |
| `DROP COLUMN EMAIL` of `Email` | column kept | column removed |
| PostgreSQL `DROP INDEX ix_a` of an unquoted `IX_A` | table marked (ADR 0094's safe direction) | index removed |

## Decision

**1. PostgreSQL is fixed by the dialect.** An unquoted identifier is folded to lower case
and a quoted one is exact, for every kind of name: `Users`, `users`, `USERS` and `"users"`
are one name, `"Users"` is another. The reader now carries, up to the comparison, whether
a name was quoted (`ident`, in `internal/providers/sqlddl/identcase.go`). Folding is
ASCII-only, which is what PostgreSQL does for a multi-byte encoding; a non-ASCII letter is
compared exactly.

**2. MySQL.** Column and index names are case-insensitive on every platform, so they match
case-insensitively. Backticks only delimit. Table names, and constraint and foreign-key
names, depend on `lower_case_table_names` and the platform, which codefit does not read:
they follow rule 3.

**3. Setting-dependent names** — MySQL table and constraint names, and every SQL Server
name (collation-dependent; brackets and quotes only delimit). An exact spelling wins.
When none matches exactly, a spelling that matches exactly one object ignoring case
resolves to it. One that matches two or more is applied to none of them, and every table
that could be meant is marked under a **new closed reason**, `db.ReasonAmbiguousName`
(*"codefit could not tell which table, column, index or constraint a name on this table
refers to: …"*), with the statement's text and position, like every other mark. The same
reason marks a table that declares two columns a fixed case-insensitive rule makes one
name (MySQL's `Code` next to `CODE`, which the database refuses) or that the model would
show identically.

*Choice for point 3:* a new reason rather than reusing `ReasonUnresolvedDrop`. The drop
reason says the model may hold an object the database dropped; this one says an object may
be attached to the wrong table. The note and the agent read the reason, so they must not
be told the wrong story. A DROP of an index or a constraint whose name two or more objects
match keeps ADR 0094's drop reason, because that is still the story.

The rules live as data on the dialect (`Dialect.IdentifierCase`: one `CaseRule` for
tables, columns, indexes and constraints), next to the source that states them, and every
comparison goes through one place: `CaseRule.key` for the maps the reader keys by name,
`CaseRule.match` for a comparison, and `picks`, the one helper that decides between an
exact match and the case-only candidates. The several case-only predicates ADR 0094 wrote
in `drop.go` are gone into it.

**4. The declared spelling is the displayed name.** The model keeps each table, column,
index and constraint under the spelling of its declaration. A reference is resolved inside
the reducer, and what the model stores for it — a foreign key's referenced table and
columns, the column lists of indexes, primary keys, unique constraints and foreign keys —
is the declared spelling of the object it resolved to. The rules compare exact strings and
did not change. A foreign key's reference is resolved at the end of the replay, so a
foreign key to a table created later is attached too; the column lists inside a
`CREATE TABLE` body are resolved once the whole body is read.

*Choice for point 4, the hard edge:* two distinct objects whose declared spellings are
equal as strings — PostgreSQL's `CREATE TABLE Users` (really `users`) next to
`CREATE TABLE "Users"`, or a quoted name containing a dot next to the table its last
segment names, since the model shows a name by its last dotted segment. They are kept as
two tables (the reader keys tables by the dialect's key, not by the displayed name) and
both are marked under the new reason, together with every table whose foreign key names
that shared name. The rules find tables by name, so none of them can be trusted to find
the right one; renaming one of them for display would invent a name the developer never
wrote. Smallest treatment that keeps them apart, and no new model field.

**5. ADR 0094's recorded names follow the same rules.** Under PostgreSQL an unquoted
`IX_A` and `ix_a` are one name and the drop removes that index instead of marking; MySQL
index names match case-insensitively; a setting-dependent name with one case-insensitive
candidate resolves, with several marks. The six census rows that locked the old case-only
marking (`drop_forms_test.go`, `drop_correction_test.go`) now hold the new verdict, each
with its reason written in the row.

**6. Rules abstain where their input is not proven.** A table marked by this decision may
hold an index, a key or a foreign key that belongs to another table, or miss one of its
own. *Choice for point 6:* the existing predicate is extended rather than paralleled —
`db.Table.MayHoldDroppedStructure()` is true for the new reason too, through
`db.NoteMayHoldStaleStructure`, which the sensor's note uses as well, so the note and the
rules cannot disagree about what abstained. ADR 0094's table of rules holds unchanged; a
test holds the new reason to it (`TestIdentifierCase_AnAmbiguityMarkIsHeldToTheTableOfRules`).

**7. Never silent.** A resolved reference is applied. Every mark is in the scan note in
the same place and words as the existing "structure not proven" notes; the closing
sentence about the code×schema cross names "an unresolved DROP or an ambiguous name" once
a table carries the new reason.

**8. Census of forms.** Every site where the reader compares a name is a row of
`TestIdentifierCase_Census` with its verdict per dialect — resolves, stays distinct,
marks, or not handled with the reason written — and the negative fixtures that must not be
merged or folded: `"Users"` next to `users`, MySQL and SQL Server twins with an exact
reference reaching the right one and a third spelling marking both, a quoted name with a
dot and one with an escaped quote, a non-ASCII column differing only in a non-ASCII
letter, a string literal and a comment spelling the table in another case.

**9. No project is audited differently unless it spells a name two ways.** Measured: the
sensor's model, findings with their fingerprints, surface and note are byte-identical to
main over every repository `.sql` fixture, alone and per directory, under all three
dialects; an input spelling one name two ways differs, as it must.

## Not handled

- PostgreSQL's 63-byte identifier truncation.
- Case folding of non-ASCII letters. MySQL and SQL Server may fold them under their
  collation; codefit compares them exactly.
- Schema qualifiers still collapse in the model (older than this decision). PostgreSQL's
  `a.users` and `b.USERS` are now one name, so the second declaration marks the first, as
  `a.users` next to `b.users` always did.
- A table name with a non-ASCII letter is not recognized by the statement patterns at all,
  as before.
- `RENAME COLUMN` and `ALTER COLUMN` are not modeled whatever the spelling.
- A trigger's table and a partition child's parent (`Partitioning.Of`) are kept as written.
- Paradigm detection, the schema gate and the 3NF suppression still read a marked table's
  foreign keys, as they do for a drop-marked one.
- What `DROP COLUMN` does to the indexes, keys and foreign keys that contain the column
  (S6b), and MySQL constraints written with no name (S6c).
- How often a real project spells one name two ways was not measured in this change.

## Consequences

- `codefit-coverage` states the three rules, what marks and the limits as item 16 of
  `db.sqlddl-dialect-limits`. A separate entry id would also change the entry-id golden
  `internal/mcp/testdata/coverage_entry_ids.json`, which was outside this change.
- An exact repeat of one column declaration is reduced as before (a `DROP COLUMN` takes
  every repeat); only a spelling that differs marks.
- Under MySQL and SQL Server two `CREATE TABLE` statements whose names differ only in case
  create two tables, exactly as a case-sensitive server would; any later reference that
  is not one of the two exact spellings marks both.

## Sources

- PostgreSQL, lexical structure, identifiers and key words:
  https://www.postgresql.org/docs/current/sql-syntax-lexical.html
- MySQL 8.4, identifier case sensitivity:
  https://dev.mysql.com/doc/refman/8.4/en/identifier-case-sensitivity.html
- SQL Server, database identifiers:
  https://learn.microsoft.com/en-us/sql/relational-databases/databases/database-identifiers
- SQL Server, collation and Unicode support:
  https://learn.microsoft.com/en-us/sql/relational-databases/collations/collation-and-unicode-support
