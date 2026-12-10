# 0099 — a SQL file with CRLF or CR line endings is read as the same file with LF endings

Date: 2026-12-09
Status: accepted
Adds to [ADR 0018](0018-sql-ddl-parser-declared-subset-incremental-reducer-input-selection.md)
(the incremental reducer over ordered migrations) and to
[ADR 0044](0044-source-bytes-become-text-and-an-unread-source-is-declared.md) (bytes to text, and the
floor under it). Corrects parts of
[ADR 0098](0098-a-constraint-with-no-name-is-read-as-its-bare-twin.md). Append-only; none of
them is rewritten. Feature `false-all-clears`, spec S14.

## Context

The SQL reader separates words with hand-written scans that stop at a space, a tab, a line
feed or `(`, but not at a carriage return. In a migration saved with Windows (CRLF) or
classic Mac (CR) line endings, a keyword written right before the line break was read with
the carriage return glued to it. Observed through the real DB sensor on `f854d55` (the RED
run of `internal/sensors/db/line_endings_test.go`, invented inputs):

| shape | CRLF / CR on `f854d55` | LF (and now CRLF and CR) |
|---|---|---|
| `CREATE TABLE t (id INT, CONSTRAINT⏎  uq_email UNIQUE (email))` | a column named `CONSTRAINT` holding the unique, the table proven, nothing reported | the unique on `email` |
| the same with the name unindented, CR only | a column named `CONSTRAINT⏎uq_email`, the unique lost | the unique on `email` |
| `CONSTRAINT⏎  t_pk PRIMARY KEY (id)` | the column `CONSTRAINT` made the primary key | the key on `id` |
| `ALTER TABLE t ADD⏎COLUMN e INT UNIQUE` | the column lost, the table marked not reduced | the column and its unique |
| `c INT⏎UNIQUE`, CR only | `UNIQUE` read into the type, the uniqueness lost | the unique on `c` |
| any `--` comment, CR only | the comment ran to the end of the file | the comment ends at its line |
| every position, CR only | line 1 | the item's own line |

ADR 0098 had closed one instance of this (a nameless `CONSTRAINT` before a line break) with
a check of its own and declared the rest. This decision closes the class.

## Census of the places that separate words or lines

Every place in `internal/providers/sqlddl` that separates words or lines, on `f854d55`:

**On the file's bytes** (the tokenizer `split.go` and `downpart.go`, the only code that sees
the text before quote knowledge is applied):

1. the end of a line comment — a line feed only;
2. line counting in a block comment, a string literal, a quoted identifier and a
   dollar-quoted body — a line feed only;
3. the whitespace branch — a line feed counted a line and was kept; a carriage return was
   kept as a space-like byte;
4. the `DELIMITER` and `GO` directive lines (`reDelimiterDirective`, `reGoBatchSeparator`) —
   ended by `\r?\n` or the end of input, so not by a lone CR;
5. the start of a line those directives must sit on (`isAtLineStart`) — after a line feed only;
6. the start of the line a migration tool's down marker sits on (`lineCommentPosition`) —
   after a line feed only;
7. already accepting a carriage return: the comment-opener boundary (`isCommentBoundary`),
   the marker matcher's trailing trim and node-pg-migrate's marker patterns.

**On the statement text** (`reduce.go`, `drop.go`, `dropcolumn.go`, `identcase.go`,
`types.go`, after the tokenizer):

8. not accepting a carriage return: `leadingKeyword` (21 call sites), `firstToken` (6),
   `afterLeadingKeyword` (12), `stripConstraintName`, the type/modifier split
   `splitTypeAndMods`, and `splitIdentList` (which splits on a space only);
9. accepting one: `afterConstraintWord` (ADR 0098), `identTokens`, `isTableItemTokenBreak`,
   the missing-comma recovery scans, the `DROP INDEX` name split, and every
   `strings.TrimSpace`/`strings.Fields`;
10. regular expressions: `\s` matches a carriage return and `\b` treats it as a non-word
    byte, so the regexes were right;
11. line counting inside a statement (four `strings.Count(…, "\n")` sites in `reduce.go`,
    and DB-020's in `internal/core/dbrules`) — line feeds only.

**Outside the reader**, in the DB sensor, on the file's bytes: the whitespace-and-comments
test of the unread floor (`declaresSomething`) ends a `--` comment at a line feed only, and
the source line a fingerprint and a snippet are read from (`lineAt`) is cut at line feeds
only.

## Decision

**One normalization, in the tokenizer.** `split()` is already the sole owner of quote and
comment knowledge, so it is the one place that can tell a carriage return that is content
from one that is a line break.

1. **The line break is decided once per file** (`lineBreakOf`). A file that holds at least
   one line feed breaks its lines at the line feed; a carriage return directly before one
   belongs to that break (CRLF). A file that holds no line feed and at least one carriage
   return (CR-only) breaks its lines at the carriage return. That one byte counts lines
   everywhere (inside quoted content and comments included), ends a line comment, ends a
   directive line (`GO`, `DELIMITER`: main's patterns for a file with line feeds, a CR twin
   of each for a CR-only file) and starts a line, for the directives and for a down marker.
2. **A lone carriage return in a file that holds a line feed is not a line break.** It counts
   no line, does not end a `--` comment and starts no line. Outside quoted content it is
   whitespace: it separates words exactly as a space does, and is written as one.
3. Outside quoted content, the line break reaches the statement text as a line feed: the
   carriage return of a CRLF pair is dropped, and in a CR-only file the carriage return is
   written as a line feed. Every scan of census items 8 to 11 therefore receives the LF
   twin's bytes and is left unchanged.
4. A carriage return inside a string literal, a quoted identifier or a PostgreSQL
   dollar-quoted body is content: its bytes are kept exactly as before (a dollar-quoted body
   is PostgreSQL's string constant, and the server keeps those bytes). In a CR-only file it
   still counts a line, so a statement after a multi-line function body starts on its own
   line.
5. A file with no carriage return takes no changed branch. In a file that holds a line feed,
   every line number, snippet and fingerprint is the one `f854d55` reports, because the sensor
   cuts its source lines at line feeds too (census, *outside the reader*); the reading itself
   differs only where `f854d55` glued a carriage return to a word.

The rule is per file because the reader is not the only one counting lines: the sensor
reads every snippet and fingerprint from the source line cut at line feeds. A lone carriage
return counted as a line break in a file with line feeds moves every later item away from
the line the sensor reads (see *A regression in the first version*).

The other mechanism — every word scan accepting a carriage return — was not taken: it would
touch the 39 call sites of census item 8 one by one and still need items 1 to 6, because a
CR-only file's comments, directives and lines are broken before any word is read.

What ADR 0098 added only for the carriage return goes with it: `startsNamelessColumnConstraint`
(the column-level check in `splitTypeAndMods`) is removed, since no carriage return reaches
it, and `afterConstraintWord` no longer lists one.

## A regression in the first version, corrected before merge

The first version of this change counted a lone carriage return as a line break in every
file. An independent verification found it moved items in files that also hold line feeds:
under PostgreSQL, MySQL and SQL Server alike, with LF or with CRLF endings, a first table
whose string default holds a lone carriage return (`'line1<CR>line2'`), followed by tables
`p`, `a` and `b` each on its own line, put `p`, `a` and `b` on lines 4, 5 and 6 instead of
2, 3 and 4. The sensor still read lines cut at line feeds, so DB-050 on `a` carried the
fingerprint `f854d55` gave to `b`, and DB-050 on `b` the fingerprint of an empty line. The
same held for a lone carriage return inside a quoted identifier or a block comment, for one
between two words outside quotes, and for `\r\r\n`; and in an LF file a lone carriage return
inside a `--` comment ended the comment, so the rest of the line was read as SQL. Decision
points 1 and 2 are the correction; `TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak`
pins it.

## What still differs from the LF twin, declared

A CRLF file: a carriage return inside quoted content keeps its bytes (decision 4), so over
the 42 constructed shapes and 31 fixture sets of the line-ending tests, under three
dialects, 7 of the 219 CRLF cases differ from their LF twin, all only in the text of a view,
routine or trigger body. Nothing else was measured. A CR-only file, three things, each
pinned by a test:

1. A position **inside** a statement that comes after a line break written inside a string
   literal, a quoted identifier or a dollar-quoted body is counted short by those breaks:
   positions inside a statement are counted from the line feeds of its text, and that
   content keeps its carriage returns. The statement's own line, and every later
   statement's, are right. Counting the carriage return too means changing every counting
   site of census item 11, one of them in the rules package.
2. The sensor reads a surface item's snippet, and hashes a finding's or a surface item's
   fingerprint, from the source line cut at line feeds only. In a CR-only file an item on
   line 1 gets the whole file as its snippet and is hashed from it; an item on line 2 or
   later has an empty snippet and the fingerprint of an empty line, so the items of one rule
   on line 2 or later of one file share one fingerprint, and accepting one of them in the
   baseline acknowledges them all (measured: two DB-050 items on lines 2 and 3, one
   accepted, neither reported by the next `codefit-scan-all`). Before this change every item
   of a CR-only file sat on line 1 and hashed the whole file, so an accepted baseline entry
   for such an item stops matching once.
3. The unread floor's whitespace-and-comments test ends a `--` comment at a line feed only,
   so a CR-only file that declares no schema and opens with a `--` comment is reported under
   the benign comment-only reason instead of its own: whether it holds only data or
   permissions, or nothing codefit recognizes (measured on both). The same files without
   the opening comment keep their own reason. It is still reported, never silent.

Items 2 and 3 live in the DB sensor, outside the SQL reader; changing them is a separate
decision.

## Correction to ADR 0098

ADR 0098 decision point 8 says the leading-keyword scans "are not changed" and that "a named
constraint after a carriage return keeps the reading it had". Both no longer hold: the scans
are unchanged, but no carriage return reaches them outside quoted content, so a named
constraint after a CRLF or CR line break is read as its LF twin (its name recorded, a later
drop by that name resolving). Its declared differences "In a file with CR line endings only,
… the type reads both words" and the paragraph on a **named** constraint after a CRLF or CR
line break no longer hold either; the malformed `CONSTRAINT PRIMARY|FOREIGN` item away from
`KEY` now reads the same across LF, CRLF and CR breaks. The check `afterConstraintWord` it
added stays, for the nameless form across any whitespace; its column-level use is removed.

## Evidence

- **Census of forms** (`TestLineEndings_ConstructedShapesAreReadAsTheLFTwin`): 42 shapes —
  a named or nameless constraint after the break, `ADD`/`CREATE`/`ALTER`/`DROP` + break +
  the next word, `PRIMARY`/`FOREIGN`/`UNIQUE` + break + `KEY`, `NOT` + break + `NULL`,
  `REFERENCES` + break, a column type + break + each modifier, line and block comments, a
  multi-line view, `GO`, `DELIMITER` and three down-marker forms — × 3 dialects × {CRLF,
  CR}, the whole file converted, against the LF twin's model, positions, census, findings,
  surface and note: 159 of 252 rows failed on `f854d55`; all pass.
- **Fixtures** (`TestLineEndings_FixturesAreReadAsTheLFTwin`): every SQL fixture of the
  repository (30 files, and the migration directory as a set; the UTF-16LE twins converted
  one code unit at a time) × 3 dialects × {CRLF, CR}: 83 of 186 failed on `f854d55`; all
  pass, comparing bodies with their line breaks as line feeds (decision 3) and allowing only
  the declared unread reason (difference 3).
- **Measured consequences** (`TestLineEndings_MeasuredConsequences`): the five shapes above
  pinned to the LF twin's reading, under LF, CRLF and CR: 27 of 45 failed on `f854d55`.
- **Negative fixtures** (`TestLineEndings_NegativeFixturesKeepTheirReading`): a CR inside a
  quoted identifier stays in the name, inside a string literal stays in an `ENUM`'s raw
  type, inside a default expression's literal stays in the item's text, inside a
  dollar-quoted body stays in the body; an LF file reads as pinned and holds no carriage
  return. The default-expression and dollar-body rows failed on `f854d55` only for the line
  break outside the literal and for the routine's position.
- **A lone carriage return in a file with line feeds**
  (`TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak`): six rows — inside a string
  literal, a quoted identifier (three quote styles), a block comment, between two words
  outside quotes, before a CRLF as `\r\r\n`, inside a `--` comment — × 3 dialects × {LF,
  CRLF}, every finding's and surface item's line, snippet and fingerprint and every table's
  line against `f854d55`'s own, written as literals measured through its binary: 33 of 36
  failed on the first version; all pass. Run on `f854d55`'s code the test passes 30 of 36;
  the six it fails are the row between two words, where `f854d55` read `INT<CR>PRIMARY` as
  one word and reported DB-050 on line 1.
- **Mutations** (on the corrected code): 22, each run as break, fail, restore (checked by
  sha256), pass, over every line-ending test. The mechanism's eight (a CR-only line break
  written as CR, a CRLF's CR kept, comments, line starts, `GO`, `DELIMITER`, down-marker
  lines, no file taken as CR-only) failed between 9 and 376 subtests; the four on quoted
  content failed 3 to 22; the three pins failed 3 to 36 when the declared difference was
  fixed; the seven on the per-file rule (any carriage return making a CR-only file; a lone
  CR counted as a line in a string, a quoted identifier, a block comment or outside quotes;
  a lone CR kept as a CR byte; a line comment ended at a lone CR) failed 6 to 175.
- **Differential**: `codefit mcp serve` built from `f854d55` and from this change,
  `codefit-scan-db` on every fixture singly and on each fixture directory and
  `codefit-scan-all` on each directory (a project copy per binary), plus five probes, as LF,
  CRLF and CR copies, under the three dialects and the default: 600 cases. LF: 200 of 200
  identical. CRLF: 11 differ, each now byte-identical to its LF twin's output. CR: 152
  differ; 25 are byte-identical to the LF twin's output, 101 differ from it only in
  fingerprints, snippets and the ids derived from them (difference 2), 6 also in the
  baseline counts those fingerprints feed, and 20 also in a note that names a file under the
  benign unread reason and is otherwise the twin's (difference 3). Mixed endings, same
  binaries: the six rows of the lone-carriage-return test as LF and as CRLF probes, and four
  rewrites of every fixture and probe that keep its line feeds (a lone CR after every `, `,
  `\r\r\n` for every line feed, CRLF on every other line, a lone CR after every `-- `):
  952 cases. Lines, snippets and fingerprints equal `f854d55`'s in 893; the other 59 are
  places `f854d55` glued a carriage return to a word — 40 the row between two words, 19 a
  CRLF misreading the CRLF copies above already show — and each equals the LF twin's
  reading.
- **Stop condition** (a finding main reports on a CRLF file changing its fingerprint): none.
  Of the items `f854d55` reports on CRLF files, none at the same rule, file and line changes
  its fingerprint; the 12 it reports and this change does not are all items it does not
  report on the LF twin.

## Consequences

- A project whose SQL files hold no carriage return gets a byte-identical model, findings,
  surface and note. A file with line feeds and a stray carriage return keeps every line
  number, snippet and fingerprint `f854d55` reports; its reading changes only where
  `f854d55` glued that carriage return to a word.
- A project with CRLF files gets its LF twin's audit. A project with CR-only files gets it
  too, but for the three declared differences.
- `db.schema-file-encoding` declares the reading and the differences;
  `db.sqlddl-drop-index-and-constraint` drops the two sentences that declared carriage-return
  misreadings. `COVERAGE.md` mirrors both.
