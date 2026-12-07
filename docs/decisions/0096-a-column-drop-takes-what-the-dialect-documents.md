# 0096 — a column drop takes what the dialect documents, or marks the tables involved

Date: 2026-12-07
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations), to
[ADR 0034](0034-neutral-model-completeness-contract-for-structure.md) (the completeness contract, which gains
one closed reason), to [ADR 0068](0068-a-negative-claim-needs-positive-evidence-the-statement-census-and-the-measured-budget.md) (the statement census,
which gains one outcome), to [ADR 0094](0094-a-drop-removes-exactly-what-it-names.md) (the
recorded names, the removal path and the abstention predicate, which now covers the new
reason) and to [ADR 0095](0095-a-name-resolves-as-the-dialect-resolves-it.md) (whose
identifier rules the column name resolves under). Append-only; none of them is rewritten.
Feature `false-all-clears`, spec S6b.

## Context

`ALTER TABLE … DROP COLUMN` reached `dropColumn` in `internal/providers/sqlddl/reduce.go`,
which removed the column and nothing else. Every index, unique, primary key and foreign
key whose column list held the column stayed in the model, other tables' foreign keys
that referenced it stayed, the names ADR 0094 records stayed, and the table stayed proven.

Observed through the real DB sensor on `109be2c` (the RED run of
`internal/sensors/db/drop_column_test.go`, invented inputs):

| shape | before | after |
|---|---|---|
| PostgreSQL drop of a column held by an index, a unique and the primary key | all three kept; DB-050 silent; the missing index on a foreign key silent | all three gone; DB-050 fires; `db-fk-no-index` fires |
| PostgreSQL drop of a foreign key's column | the foreign key kept, `db-fk-no-index` on a column that no longer exists | the foreign key gone |
| PostgreSQL drop of a parent column a child's foreign key references, with and without `CASCADE` | the child foreign key kept, both tables proven | `CASCADE` removes it; without it both tables are marked |
| a multi-column index holding the column | kept whole | PostgreSQL drops it whole; MySQL takes the column out of it |
| MySQL drop of a column in a unique, a primary key or a foreign key | kept, proven | marked |
| SQL Server drop of a held column | kept, proven | marked; an unheld column is only removed |
| drop, then add again | the old index re-attached to the new column | the new column carries nothing |

## Decision

The property: for every table that ends the replay with its structure proven, the
indexes, primary key, uniques and foreign keys in the model are the ones the database
would have after the up parts, including after a column was dropped. Wrongly removing an
object is as bad as wrongly keeping one. Each dialect carries its rule as
`Dialect.ColumnDrop` (`internal/providers/sqlddl/dialect.go`); the zero value is the
cautious one.

**1. PostgreSQL — `ColumnDropTakesDependents`.** The documentation says "Indexes and table
constraints involving the column will be automatically dropped as well" and "You will
need to say CASCADE if anything outside the table depends on the column". Every index,
unique, primary key and foreign key of the table whose column list holds the column
leaves the model whole; a multi-column one is dropped, not shortened. Another table's
foreign key that references the column — by its column list, or with no column list when
the column is in the primary key — leaves the model exactly when the statement says
`CASCADE`. Without `CASCADE` the database refuses the statement, so the table and every
table holding such a foreign key are marked.

**2. MySQL (used for MariaDB too) — `ColumnDropShortensPlainIndexes`.** The documentation
says "the columns are also removed from any index of which they are a part. If all
columns that make up an index are dropped, the index is dropped as well". The column
leaves each plain, non-unique index (one created by `CREATE INDEX` or a body `KEY`), and an
index left with no column leaves the model. A primary key, a unique index or constraint,
a foreign key on the column and another table's foreign key that references it mark the
tables involved: MySQL does not document the composite unique case, MariaDB refuses it,
and a foreign key makes the statement fail (errors 1828 and 1829).

**3. SQL Server — `ColumnDropRefusedWhileUsed`.** SQL Server refuses to drop a column an
index or a constraint uses. A column the model holds in no index, key, foreign key (local
or referencing) or partitioning is removed, as before. A held column means the model and
the database disagree: the table and every table whose foreign key references the column
are marked. The list form `DROP COLUMN a, b` keeps its treatment on main: the table is
marked with the statement-could-not-be-reduced reason.

**Everywhere**, a column in the partitioning key marks the table: every dialect refuses
that drop.

**4. Forms.** `DROP COLUMN <name>`, the bare `DROP <name>` (PostgreSQL, MySQL; under T-SQL a
bare `DROP <name>` is a constraint drop, ADR 0094, unchanged), `IF EXISTS`, `CASCADE` or
`RESTRICT`, and several drop actions in one `ALTER TABLE`, each applied against the state
the previous one left. The column name resolves through `findColumn` (ADR 0095); a name
that may be two columns differing only in case removes none and marks the table with
ADR 0095's reason. There is no second comparison.

The words are now read as tokens (`leadingKeyword`), where the old code stripped the
letters `COLUMN` as a text prefix. This is a deliberate change of behavior outside the
held-column case: before, a bare `DROP columnx` was read as a drop of a column `x`: it
removed `x` when the table had one, leaving every index and key on `x` in the model as
every column drop then did, removed nothing when the table had no `x`, and in both cases
left `columnx` and its index on a proven table. Now `columnx` is that column. The
differential (see Consequences) found no fixture of this shape.

**5. Every holder of a column name.** Read in `internal/providers/sqlddl/dropcolumn.go`:
`db.Index.Columns` (indexes and uniques, with `indexRecord.unkept`),
`db.Table.PrimaryKey` (with `tableNames.pkUnkept`), `db.ForeignKey.Columns`, the reference
of every foreign key of every table (`fkRecord.ref`, resolved as at the end of the replay;
`db.ForeignKey.RefColumns` is only its spelling), `db.Partitioning` (the key and its
verbatim declaration), and `tableNames.cols` (the column itself). Each is updated by the
dialect's rule or marks. An entry of a column list that is no column of the table and
mentions the name (a spelling the reader could not resolve, a MySQL prefix part `c(10)`, a
functional key part) is a doubt and marks.

**6. Parts the reader does not keep — the chosen treatment.** The text is kept and tested,
rather than remembering only that an unkept part existed. At record time each index and
the primary key carry the part the model drops: the tail of a `CREATE INDEX` after its
column list (`WHERE`, `INCLUDE`, options), the text after a table-level key's column list,
and the `INCLUDE (…)` lists of an inline `PRIMARY KEY` or `UNIQUE` (only those lists: the
rest of an inline column's tail is its type, default or `REFERENCES`, and the words
`PRIMARY KEY` would otherwise read as a mention of a column called `key`). An expression
`CREATE INDEX` was already unproven before this change. At drop time that text is searched
for an identifier that names the column under the dialect's column rule (`mentionsName`):
string literals are skipped, a quoted identifier is read whole, a qualified name segment by
segment. A mention marks the table; it never removes anything by itself (PostgreSQL still
drops whole an object whose column list holds the column). It is the smallest treatment
that cannot keep an index the database dropped while not marking every table that ever
declared a partial index. Tested in both directions: a predicate that names the column
marks (`TestDropColumn_AnUnkeptIndexPartThatMentionsTheColumnMarks`), and a predicate that
names `ab` when `a` is dropped, a string literal `'c'`, and a quoted `"C"` under
PostgreSQL when `c` is dropped do not (`TestDropColumnForms_NegativeFixtures`). Known limit:
a PostgreSQL whole-row reference (the table's name) is not detected.

**7. Removal path.** An object a column drop removes goes through `removeIndexAt` and
`removeConstraint` in `drop.go`, the functions a `DROP INDEX` or `DROP CONSTRAINT` uses, so
its recorded name goes with it: a later `DROP CONSTRAINT IF EXISTS` of that name names
nothing the model holds, and it is resolved as provably naming nothing only when the table
holds no constraint written without a name (an inline `id INT PRIMARY KEY`, for example);
otherwise it marks the table, the ADR 0094 rule. A later `CREATE INDEX IF NOT EXISTS` of
it creates the index again.

**8. Drop and re-add.** The column and every object it held leave together, so a column
added again carries none of them.

**9. Abstention — the chosen reason.** A new closed reason,
`db.ReasonColumnDropNotReproduced`, rather than reusing `ReasonUnresolvedDrop`, whose text
says "a DROP of an index or a constraint … names an object codefit could not resolve" and
would be false for a column drop. The existing predicate `MayHoldDroppedStructure` /
`NoteMayHoldStaleStructure` is extended to it, not paralleled, so the note's sentence and
every rule that abstains on a drop-marked table abstain on it with no rule's logic
changed; `internal/sensors/db/drop_rule_table_test.go`'s table is asserted for it
(`TestDropColumn_AColumnDropMarkIsHeldToTheTableOfRules`). A marked drop still removes the
column; whatever the rule did decide is applied, and every object it could not decide
about stays.

**10. Census.** A statement whose column drops changed an object and marked nothing is
accounted as `db.OutcomeColumnDropApplied`, and a file made only of such statements is
named in the note as dropping a column with the objects that held it. A marking drop
leaves a position through the table's unreduced entry, as every mark does. A drop of a
column nothing holds — no index, key or foreign key lists it, and no index text the reader
does not keep names it under the dialect's case rule — is accounted exactly as before this change (point 12 requires a
byte-identical result for it), which keeps an existing over-report: a file made only of
such drops is still reported as one codefit read nothing from. That is noisy, never a
false all-clear. The name in kept text is compared under the case rule alone, so under
SQL Server a predicate naming `"A"` marks a drop of another column `a` of the same table:
an over-mark, never a false all-clear.

### The table of marks

| holder of the dropped column | PostgreSQL | MySQL | SQL Server |
|---|---|---|---|
| plain index (single or multi-column) | dropped whole | column taken out; empty index dropped | marks |
| unique index or constraint | dropped whole | marks | marks |
| primary key (single or composite) | dropped | marks | marks |
| the table's own foreign key | dropped | marks | marks |
| another table's foreign key referencing it | dropped with `CASCADE`, else marks both | marks both | marks both |
| partitioning key | marks | marks | marks |
| unkept part that mentions the name | marks, unless dropped whole | marks | marks |
| nothing | column removed | column removed | column removed |

## Not handled

- What a column drop does to a `CHECK`, `EXCLUDE` or `DEFAULT` constraint, a view, a trigger,
  a generated column or statistics. The model holds none of them; their recorded names stay.
- A PostgreSQL partition attached with `ATTACH PARTITION`, or a child table by inheritance:
  they do not lose the column with the parent here.
- A PostgreSQL whole-row reference in an index expression or predicate.
- T-SQL's list form `DROP COLUMN a, b` (stays marked).
- Making MySQL's single-column unique or primary-key case exact (it marks).
- T-SQL default constraints are not modeled, so a drop SQL Server would refuse because of
  one is applied.
- A clustered columnstore index has no column list, so a drop on its table only removes the
  column.
- `RENAME COLUMN` and `ALTER COLUMN`, renamed tables, and MySQL constraints written with no
  name (S6c).
- How often real projects drop a held column was not measured in this change.

## Consequences

- `codefit-coverage` states the rules, the marks and the limits in
  `db.sqlddl-drop-index-and-constraint`, the entry for removals; no entry id was added.
- Three rows of `internal/providers/sqlddl/drop_forms_test.go` change verdict, each with its
  reason: PostgreSQL's drop of a column named like a keyword now takes the index that held
  it; MySQL's bare drop of a column in a unique and T-SQL's `DROP COLUMN` of a held column
  now mark.
- Every combination of holder, form and dialect is listed with its verdict in
  `internal/providers/sqlddl/drop_column_forms_test.go`, with the negative fixtures and
  their reasons.
- A differential against `109be2c` over the repository's `.sql` fixtures under the three
  dialects, plus a fixture of a drop of a column nothing holds, is byte-identical after
  zeroing timing fields; the positive control (a drop of a held column) differs.

## Sources

- PostgreSQL, ALTER TABLE: https://www.postgresql.org/docs/current/sql-altertable.html
- MySQL 8.4, ALTER TABLE: https://dev.mysql.com/doc/refman/8.4/en/alter-table.html
- MariaDB, ALTER TABLE: https://mariadb.com/kb/en/alter-table/
- SQL Server, ALTER TABLE: https://learn.microsoft.com/en-us/sql/t-sql/statements/alter-table-transact-sql
