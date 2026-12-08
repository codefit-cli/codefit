# 0098 — a constraint with no name after CONSTRAINT is read as the same statement without the word

Date: 2026-12-08
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations) and to
[ADR 0094](0094-a-drop-removes-exactly-what-it-names.md) (the recorded names, whose
special case for this form it retires). Corrects one sentence of
[ADR 0097](0097-a-tool-failure-is-answered-as-not-audited.md). Append-only; none of them is
rewritten. Feature `false-all-clears`, spec S6c.

## Context

MySQL and MariaDB let a table constraint omit its name: `CONSTRAINT [symbol]` is optional
in both the `CREATE TABLE` and the `ALTER TABLE … ADD` grammar, so
`ALTER TABLE t ADD CONSTRAINT FOREIGN KEY (c) REFERENCES p (id)` and
`CREATE TABLE t (…, CONSTRAINT UNIQUE KEY (c))` are legal, and the server generates the
name (`t_ibfk_1`, `t_chk_1`, the column for a unique key).

The SQL reducer read the word after `CONSTRAINT` as the name unconditionally. The kind
keyword was swallowed as the name, and the rest no longer started with a constraint head.
Observed through the real DB sensor on `e87aea7` (the RED run of
`internal/sensors/db/nameless_constraint_test.go`, invented inputs):

| shape | before | after |
|---|---|---|
| `ALTER TABLE t ADD CONSTRAINT FOREIGN KEY (c) REFERENCES p (id)` | a plain index on `c`; no foreign key; the missing-index item silent | the foreign key; `db-fk-no-index` fires |
| `ALTER TABLE t ADD CONSTRAINT PRIMARY KEY (id)` on a table with no key | a plain index; DB-050 fires on a table that has a primary key | the key; DB-050 silent |
| `ALTER TABLE t ADD CONSTRAINT UNIQUE KEY (c)` next to an index on `c` | two plain indexes; a false duplicate-index item | a unique and an index |
| `CONSTRAINT UNIQUE (c)` or `CONSTRAINT CHECK (…)` on `ALTER` | the table marked not reduced | reduced, proven |
| the same items in a `CREATE TABLE` body | cut at the kind keyword, kept without a name, the table marked | reduced, proven |
| an earlier recorded name dropped after such an `ALTER` | the drop marked the table (ADR 0094 remembered "a nameless constraint is here") | the drop resolves |

ADR 0094 had declared the form as not handled and protected the drops around it: the
table carried a `nameless` flag, and any unresolved drop on it, `IF EXISTS` included,
marked it. That kept the drops honest but left the reduction itself wrong.

## Decision

**A constraint written as `CONSTRAINT` followed by an unquoted kind keyword is read exactly
as its bare twin — the same statement without the word `CONSTRAINT`.** The twin is the
oracle: everything already proven about the twin (its model, its proven or marked state,
its note, findings, surface, statement census and recorded names) is what the nameless
spelling must produce. No new reading, mark, reason, note or dialect field is added.

1. **Nameless only on an unquoted kind keyword.** At table level the keyword is `PRIMARY`,
   `UNIQUE`, `FOREIGN` or `CHECK`; at column level also `REFERENCES`, `NOT`, `NULL` or
   `DEFAULT`. All are reserved in PostgreSQL, MySQL and T-SQL, so none of them can be an
   unquoted name. A quoted token (`` `UNIQUE` ``, `"FOREIGN"`, `[CHECK]`) and a name that
   only starts with a keyword (`uniqueness`, `foreign_x`, `checker`) stay names.
   `GENERATED` is not in the column set: it is unreserved in PostgreSQL, so
   `CONSTRAINT generated CHECK (…)` names its constraint `generated`.
2. **`ALTER TABLE … ADD`** reduces the text after `CONSTRAINT` as the twin's `ADD` item.
3. **`CREATE TABLE` body.** The item is reduced as a table constraint with no name. The
   missing-comma recovery now also accepts a bare `CONSTRAINT` as the preamble of a head,
   so `c INT CONSTRAINT UNIQUE KEY (c)` is cut where `c INT UNIQUE KEY (c)` is cut, and
   every other behaviour of the recovery is kept.
4. **Column level** records no name, as the twin records none.
5. **Recorded names are kept as the twin keeps them.** The `nameless` flag of ADR 0094 is
   removed with both of its uses (the unresolved-drop mark and the unnamed-index guess). A
   drop after the form resolves, or marks, as it does after the twin.
6. **Every configured dialect reads the form this way.** In PostgreSQL and T-SQL the form
   is a syntax error (their `CONSTRAINT` requires a name), so no applied migration of
   theirs holds it, and since the keyword cannot be an unquoted name there is no second
   reading to protect. A configured dialect can also be wrong for one file, and reading
   the form as the twin costs nothing there. Not checking the form against the dialect is
   deliberate.
7. **One exception, kept as before.** `CONSTRAINT PRIMARY` or `CONSTRAINT FOREIGN` with no
   `KEY` is malformed in every dialect. Its twin would read a column named `primary` or
   `foreign`; the nameless spelling still marks the table with the
   statement-could-not-be-reduced reason, as it did before this decision, because
   inventing a column from a malformed constraint is the worse lie.
8. **Any whitespace separates the two words, a line break of any convention included.**
   The reader's leading-keyword scans (`leadingKeyword`, `firstToken`) break on a space, a
   tab, a line feed or `(`, not on a carriage return, so in a file with CRLF or CR line
   endings `CONSTRAINT` followed by a line break read as the word `CONSTRAINT\r`: the first
   version of this decision read that body item, and the `ALTER TABLE … ADD` item (as
   `e87aea7` already did), as a column named `CONSTRAINT`, the key lost and the table
   proven. The nameless form is now recognized through one check that accepts any
   whitespace after the word (`afterConstraintWord`), called before the dispatch of a body
   item, of an `ADD` item and of an `ADD`-list continuation, and by the split of a column's
   type from its modifiers. Those two scans are not changed: they serve every statement,
   and a named constraint after a carriage return keeps the reading it had (declared
   below).

## What still differs from the twin, declared

- The malformed item above, in a `CREATE TABLE` body, in a wider shape than "no `KEY`":
  `CONSTRAINT PRIMARY` or `CONSTRAINT FOREIGN` separated from `KEY` by a tab, two or more
  spaces or a line break also marks, while the twin (`PRIMARY<tab>KEY (id)`) reads a column
  named `PRIMARY` or `FOREIGN` and stays proven — a defect of the bare reading, not changed.
- In a file with CR line endings only, where nothing but the line break separates a
  column's type from `CONSTRAINT` and its keyword, the type reads both words, as the twin's
  type reads its keyword; both are typed unknown, with different raw text.
- At column level, `c INT CONSTRAINT FOREIGN KEY REFERENCES p (id)` keeps the type `INT`
  while its twin, SQL Server's inline `FOREIGN KEY REFERENCES` form, reads `FOREIGN KEY`
  into the type, unmapped. Both keep the foreign key. The twin's reading is the older
  limit already declared in `db.sqlddl-dialect-limits`.
- The same type difference on the column before a `CREATE TABLE` body item glued by a
  missing comma whose `FOREIGN KEY` carries a **quoted** index name. There the twin itself
  is misread — the recovery admits only an unquoted index name, so the foreign key or the
  uniqueness lands on the preceding column — and the nameless spelling shares that
  misreading. This limit is older than this decision; it is now declared.
- The name MySQL generates is not derived, so a drop of `t_ibfk_1` is the drop of an
  unknown name, as it is after the twin.

Not a difference from the twin but an older defect of the same scans, declared with them: a
**named** constraint whose name follows `CONSTRAINT` after a CRLF or CR line break is read
as before this decision — in a body or an `ALTER TABLE … ADD` as a column named
`CONSTRAINT` (a `UNIQUE` lands on it), the table proven; at column level the word and the
name are read into the column's type.

These are listed in `db.sqlddl-drop-index-and-constraint` and `db.sqlddl-dialect-limits`
and mirrored in `COVERAGE.md`. No entry ID is added.

## Evidence

- **Census of forms** (`TestNamelessConstraint_CensusOfFormsIsReadAsTheBareTwin`): 9
  constraint bodies × 3 contexts (`ALTER TABLE … ADD`, `CREATE TABLE` body, body with a
  missing comma) × the index-name variants × 12 later drops, under the three dialects,
  each compared with its twin, and each twin also checked against what its body declares.
  171 rows; 126 failed on `e87aea7`, the 45 that passed were the missing-comma context.
  The column level has its own census of 9 forms (28 of 54 failed on `e87aea7`).
- **Negative fixtures** (`TestNamelessConstraint_NegativeFixturesAreNotRead`): quoted
  keywords, keyword-prefixed names, string literals, comments, a column named
  `constraint`, an unterminated `ADD CONSTRAINT`, a named constraint before a missing
  comma, PostgreSQL's `CONSTRAINT generated`, a function body and a migration's down part.
  All read as on `e87aea7`.
- **Mutations.** Ten mutations of the new code — the keyword read as a name again, a quoted
  keyword taken as the keyword, a prefixed name taken as nameless, the recorded names
  erased, the body item cut again, the column keyword recorded as a name, a column-level
  prefixed name taken as nameless, `GENERATED` added, the body routed through the whole-item dispatch, a quoted `"constraint"` taken
  as the preamble — each made the tests fail and passed again once restored.
- **Differential.** `codefit-scan-db` through the built binary, `e87aea7` against this
  change, over every repository `.sql` fixture singly and by directory, plus the negative
  fixtures, under the three dialects: identical. Two positive controls of the form
  differed under every dialect, as they must.
- **Line endings.** A census of every body × {`ALTER TABLE … ADD`, `ADD`-list
  continuation, `CREATE TABLE` body, missing comma} × index name {absent, unquoted} ×
  dialect × {LF, CRLF, CR}, with a line break after `CONSTRAINT` and the whole file
  converted (504 rows), and a column-level census across the same line endings (162 rows):
  every CR and CRLF row failed on the first version of this decision, and all pass. The
  differential was repeated with every fixture, control and negative converted to LF,
  CRLF and CR: no fixture or negative differs from `e87aea7` under any of them.

## Correction to ADR 0097

ADR 0097 says a truncated quoted referenced name has its `CREATE TABLE` reported as a
statement that could not be reduced; that holds only when that `CREATE TABLE` is among the
scanned files — a migration that only references such a table gets the foreign key to the
shortened name and nothing is reported.

## Consequences

- A project with no constraint written this way gets a byte-identical model, findings,
  surface and note.
- `db.sqlddl-drop-index-and-constraint` no longer declares the form as not reduced; it
  declares the reading and the differences above. `CHANGELOG.md` drops the ADR 0094
  entry's clause about drops on a table holding such a constraint.

## Sources

- MySQL Reference Manual, `CREATE TABLE` and `ALTER TABLE` statements
  (`[CONSTRAINT [symbol]]`), and "FOREIGN KEY Constraints" (generated names).
- MariaDB Knowledge Base, `CREATE TABLE` and `ALTER TABLE` (`[CONSTRAINT [symbol]]`).
- PostgreSQL documentation, `CREATE TABLE` (`[ CONSTRAINT constraint_name ]`) and
  Appendix C, SQL Key Words.
- Microsoft Learn, `ALTER TABLE table_constraint (Transact-SQL)` and Reserved Keywords
  (Transact-SQL).
