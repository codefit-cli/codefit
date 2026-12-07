package db

import "strings"

// Schema is the parsed structure of a database. It models the whole OLTP surface
// Phase 2 audits; a given parser fills the subset its format expresses (a Prisma
// parse leaves Views/Procedures/Triggers empty — slice 3's SQL-DDL parser fills
// them).
type Schema struct {
	Tables     []Table
	Views      []View      // OLTP surface; not filled by the Prisma parser
	Procedures []Procedure // idem
	Triggers   []Trigger   // idem

	// Unreduced carries statements the parser recognized as table-affecting
	// (e.g. "alter table ...") but could not attribute to any specific table
	// (a regex miss on the table name itself) — design §2, drop site 2. It
	// gates NOTHING per-table (there is no table to gate); it surfaces only in
	// the per-scan completeness inventory (sensors/db.Result.Note).
	Unreduced []Unreduced

	// Withheld carries declarations the parser READ correctly and
	// DELIBERATELY did not model (ADR 0043). It is a different fact from
	// Unreduced and deliberately a different channel: Unreduced means the
	// parser could not read a statement, Withheld means it could and chose,
	// for a stated reason, that the thing it read does not belong in the
	// schema codefit audits. Reporting a scoping decision as a parser failure
	// would misdescribe it in the opposite direction — it would tell an agent
	// codefit is blind where it is in fact seeing clearly.
	//
	// Withholding is never silent (CLAUDE.md, developer autonomy): it reaches
	// the agent through its own bounded trace in the per-scan note
	// (sensors/db.Result.Note), aggregated by reason, never one line per table.
	// It gates nothing per-table — there is no table to gate, because the
	// withheld declaration never entered the model.
	Withheld []Withheld

	// Sources is the per-source STATEMENT CENSUS: for each source path, how
	// many statements the parser met in it and how many of those it accounted
	// for with a positive outcome (see SourceStatements).
	//
	// It exists because every other carrier in this model records a POSITION,
	// and a position is exactly what the two innocent causes of "this file left
	// no trace" cannot produce. A file whose every statement is `ALTER TABLE …
	// ADD COLUMN IF NOT EXISTS <a column another file already declares>` is read
	// correctly, reduced correctly, and contributes no Pos — by definition, not
	// by failure. Same for a file of pure INSERT/GRANT. Without this census a
	// consumer can only observe the ABSENCE of a position and must infer
	// blindness from it, which is the layering law violated: a negative claim
	// asserted from a proxy that also has innocent causes.
	//
	// FAIL-CLOSED DEGRADATION, and it is the whole reason this is a struct field
	// rather than a SchemaParser method (ADR 0015 / ADR 0044 §2.3): a parser that
	// never fills Sources — the Prisma parser today — leaves it nil, and a nil or
	// absent entry means EXACTLY what codefit reported before this carrier
	// existed. The degradation direction is noisy-but-honest (a benign file keeps
	// being reported as blindness), never a false all-clear. A consumer MUST
	// therefore treat a missing entry as "nothing accounted for", never as
	// "nothing to account for".
	//
	// It is deliberately NOT Withheld with a new reason. Withheld means "codefit
	// read this declaration and it does not belong in the schema"; a statement
	// counted here either already IS in the schema (another source declares it)
	// or declares no schema anywhere. It is also not Unreduced, which means the
	// opposite of what this records: Unreduced is a failure, every outcome here
	// is a success.
	//
	// Keyed by the same source path the parser stamps into every Pos.File, so the
	// two are directly comparable.
	Sources map[string]SourceStatements

	// DownParts records every DOWN part of a migration the parser recognized and
	// deliberately did NOT apply (ADR 0093): a whole file that is a down part by
	// name, or the down section of a file, from its marker on. The schema this
	// model carries is the result of the UP parts only — a down part reverses
	// its up part, and applying it would drop from the audit the very schema the
	// up part creates.
	//
	// It is a declaration channel, not a contribution: a DownPart's position is
	// deliberately NOT a trace of the file in the model, so a configured path
	// whose only files are down parts still contributes nothing and the scan is
	// still not a measurement. The skipped statements are ALSO counted in
	// Sources under OutcomeNotAppliedDownPart, so they are accounted for rather
	// than lost; this field is what lets the consumer NAME them.
	//
	// The omitempty tag keeps the serialized model of a project with no down
	// part byte-identical to what it was before this field existed.
	DownParts []DownPart `json:",omitempty"`
}

// DownPart is one migration down part the parser recognized and did not apply.
type DownPart struct {
	// Pos.File is the source path. For a section, Pos.Line is the 1-based line
	// of its down marker; for a whole file it is 0, because the whole file is
	// the down part and no line in it is "where the down part starts".
	Pos Pos
	// WholeFile is true when the file is a down part by NAME and none of it was
	// applied; false when only a section of the file, from its marker on, was.
	WholeFile bool
	// Form is the recognized convention, from this package's closed DownForm
	// vocabulary.
	Form DownForm
	// Statements is how many statements the parser met in the part and did not
	// apply. Zero is possible for a whole file (a comment-only down file); a
	// section with no statement is not recorded, because nothing was skipped.
	Statements int
}

// DownForm is the CLOSED vocabulary of the down-part conventions the parser
// recognizes (ADR 0093). Each value names the migration tool and the exact form,
// so the reader of a note can check the decision against their own files.
// Anything that does not match one of these exactly is applied as before.
type DownForm string

const (
	// DownFormDotDownSQL: a file whose name ends in `.down.sql` (golang-migrate,
	// sqlx).
	DownFormDotDownSQL DownForm = "golang-migrate/sqlx `.down.sql` file"
	// DownFormDieselDownSQL: a file named exactly `down.sql` (diesel's
	// per-migration directory).
	DownFormDieselDownSQL DownForm = "diesel `down.sql` file"
	// DownFormFlywayUndo: a Flyway undo file, `U<version>__<description>.sql`,
	// with the same integer version grammar the reader orders `V` files by.
	DownFormFlywayUndo DownForm = "Flyway undo `U<version>__` file"
	// DownFormGoose: a goose `-- +goose Down` section.
	DownFormGoose DownForm = "goose `-- +goose Down` section"
	// DownFormDbmate: a dbmate `-- migrate:down` section.
	DownFormDbmate DownForm = "dbmate `-- migrate:down` section"
	// DownFormSQLMigrate: a sql-migrate `-- +migrate Down` section.
	DownFormSQLMigrate DownForm = "sql-migrate `-- +migrate Down` section"
	// DownFormNodePgMigrate: a node-pg-migrate `-- Down Migration` section.
	DownFormNodePgMigrate DownForm = "node-pg-migrate `-- Down Migration` section"
	// DownFormTern: a tern `---- create above / drop below ----` section.
	DownFormTern DownForm = "tern `---- create above / drop below ----` section"
)

// StatementOutcome is the CLOSED vocabulary of the POSITIVE reasons a statement
// the parser fully understood added nothing to the schema (ADR 0034 §2.8's
// measurement/diagnostics boundary: terse core-owned tokens, never prose, never
// a parser internal).
//
// It is closed, and a value must only ever be recorded from a branch that
// RECOGNIZED the statement. A residual "everything else" dispatch branch is not
// a recognition — it also swallows the forms nobody has written a branch for —
// and recording an outcome from one would convert real blindness into a
// reassuring sentence, which is worse than the silence it replaced. Being a
// closed vocabulary rather than a bool is what lets a later change ACCOUNT for
// one more recognized form without re-deriving what the existing ones meant.
type StatementOutcome string

const (
	// OutcomeAlreadySatisfied: the statement declares schema that the model
	// ALREADY carries, so reducing it correctly produced no new element —
	// an idempotent re-declaration (`ADD COLUMN IF NOT EXISTS` on a column
	// another source declares, a second `CREATE TABLE IF NOT EXISTS`). The
	// schema it names IS audited; it is simply anchored to the source that
	// first declared it.
	OutcomeAlreadySatisfied StatementOutcome = "already-satisfied"
	// OutcomeDeclaresNoSchema: the statement was recognized as declaring no
	// schema at all — data or permissions (INSERT/UPDATE/DELETE/MERGE/
	// TRUNCATE/GRANT/REVOKE). There was no structure in it to read.
	OutcomeDeclaresNoSchema StatementOutcome = "declares-no-schema"
	// OutcomeNotAppliedDownPart: the statement belongs to a migration's DOWN
	// part — a down file or the down section of a file (ADR 0093) — and was
	// deliberately not applied, because the audited schema is the result of the
	// up parts only. It was read and recognized as a down part; it is accounted
	// for, not lost, and Schema.DownParts names where it was.
	OutcomeNotAppliedDownPart StatementOutcome = "not-applied-down-part"
	// OutcomeDropResolved: the statement is a DROP of an index or a
	// constraint the reducer resolved (ADR 0094) — it named exactly one object
	// the model held, and exactly that object left the model, or it provably
	// referred to nothing (an IF EXISTS drop of a name the table never held,
	// with nothing unnamed it could be naming). A removal leaves no position
	// behind BY DEFINITION, exactly like an idempotent re-declaration, so a
	// migration made only of such drops would otherwise read as a file codefit
	// could not read. A drop the reducer could NOT resolve is never counted
	// here: it marks its table not proven, and that mark is its trace.
	OutcomeDropResolved StatementOutcome = "drop-resolved"
	// OutcomeColumnDropApplied: the statement is an ALTER TABLE … DROP COLUMN
	// whose effect on the indexes, keys and foreign keys holding the column the
	// reducer reproduced exactly under the configured dialect's documented rule
	// (ADR 0096) — the column and those objects left the model (or a plain
	// MySQL index was shortened), so the statement leaves no position behind,
	// exactly like a resolved drop. Every other part of the statement must be
	// explained too. A DROP COLUMN of a column nothing holds is NOT counted
	// here: it is traced exactly as before ADR 0096, so no project that drops
	// only such columns is audited differently. One the reducer could not
	// reproduce marks its tables, and that mark is its trace.
	OutcomeColumnDropApplied StatementOutcome = "column-drop-applied"
)

// SourceStatements is one source file's statement census.
//
// The two numbers answer two different questions and the DIFFERENCE between
// them is the load-bearing quantity: Total is how many statements the parser
// met, Accounted is how many it can positively explain away. `Total - ΣAccounted
// > 0` means at least one statement in this file is neither in the schema nor
// explained — the only evidence that justifies calling a traceless file BLIND.
//
// Accounting is PER STATEMENT, never per item. A single `ALTER TABLE t ADD
// COLUMN IF NOT EXISTS a, DROP COLUMN c` is one statement, and it is accounted
// only if EVERY one of its parts was: counting the idempotent add alone would
// report a real column drop as "already satisfied".
type SourceStatements struct {
	// Total is how many statements the parser met in this source.
	Total int
	// Accounted maps each outcome to how many of those Total statements it
	// explains. Nil or missing keys mean zero — never "unknown".
	Accounted map[StatementOutcome]int
}

// AccountedTotal is the number of statements in this source the parser
// positively explained, summed over every outcome.
func (s SourceStatements) AccountedTotal() int {
	n := 0
	for _, c := range s.Accounted {
		n += c
	}
	return n
}

// Unaccounted is how many statements in this source the parser met and can
// NEITHER point to in the schema NOR explain away. It is the blindness
// quantity: > 0 over a source that left no position in the model is the direct
// measurement that source was not read, as opposed to the absence of a position,
// which has innocent causes.
//
// It never returns a negative number even if a caller over-accounts, so a
// counting bug degrades toward reporting blindness rather than toward silence.
func (s SourceStatements) Unaccounted() int {
	if n := s.Total - s.AccountedTotal(); n > 0 {
		return n
	}
	return 0
}

// Withheld is one declaration the parser read and deliberately left out of the
// model, kept verbatim with its source position so the agent can read the DDL
// itself (ADR 0043).
type Withheld struct {
	// Name is the declared name, as the source spells it, when the recognized
	// form puts it somewhere the parser knows. EMPTY means the form carries
	// none the parser can read faithfully — never a guess, and never
	// back-filled from the statement text.
	Name string
	// Text is the VERBATIM source statement — the user's own DDL, never
	// codefit's internals (the same measurement/diagnostics boundary
	// Unreduced.Text observes, ADR 0034 §2.8).
	Text string
	Pos  Pos
	// Reason is drawn from this package's closed WithheldReason vocabulary.
	Reason WithheldReason
}

// WithheldReason is why a declaration the parser RECOGNIZED was deliberately
// left out of the model. A CLOSED set, and a DISTINCT type from Reason rather
// than a new constant added to it: Reason answers "why could this table's
// structure not be proven complete", and an answer to that question is grounds
// for an absence-based rule to abstain. A withheld declaration raises no such
// question — nothing about it is unproven, it is simply not part of the
// persistent schema — so the two vocabularies must not be assignable to each
// other, or a future reader will route one into the other's carrier and turn a
// scoping decision into a reported parser failure.
type WithheldReason string

// Reasons a recognized declaration is deliberately not modeled. A CLOSED set,
// defined in this package (never provider-authored prose).
const (
	// ReasonSessionScopedTable: the declaration is a TEMPORARY table —
	// PostgreSQL's and MySQL's TEMP/TEMPORARY (with or without GLOBAL/LOCAL)
	// and T-SQL's '#'/'##' name prefix. Such a table lives only for the
	// duration of a session and is dropped with it, so it is not part of the
	// persistent schema the DB dimension audits. Admitting it would put
	// scratch space in front of every absence-based rule — DB-050 would
	// affirm "table without a primary key" over a temporary work table, at
	// confidence 1.0.
	ReasonSessionScopedTable WithheldReason = "declared as a temporary, session-scoped table: it is dropped with the session that created it, so it is not part of the persistent schema"
)

// Pos is the origin of a schema element: the file it was parsed from and its
// 1-based line. Every element carries one so a finding and the baseline can anchor
// by file+line/content (the access-layer missing-line gap, relevamiento §E, not
// repeated here).
type Pos struct {
	File string
	Line int
}

// Table is a relation: its columns, primary key, foreign keys and indexes. PK and
// FK live at the table level (not as Column flags) because they can be composite
// and the membership is derivable by column name — see ADR 0014.
type Table struct {
	Name string
	// DBName is the real table name in the database when remapped via @@map (or the
	// SQL identifier when it differs from the model name). EMPTY means "no remap" —
	// a consumer falls back to Name; it is deliberately NOT defaulted to Name, so a
	// rule can tell an explicit remap from none. FKs/indexes reference by model
	// name, not DBName (ADR 0014).
	DBName      string
	Pos         Pos
	Columns     []Column
	PrimaryKey  []string // column names; empty = no PK (DB-050); len>1 = composite
	ForeignKeys []ForeignKey
	Indexes     []Index

	// Partitioning is what this table's DDL declares about TABLE
	// partitioning. Its zero value means "the source codefit read declares
	// none" — see the type's own doc for what a consumer may and may not
	// conclude from that.
	Partitioning Partitioning

	// Complete=false means the parser met at least one statement affecting
	// this table that it could NOT reduce, and could not rule out that the
	// statement declared a key, index or column. A rule that concludes from
	// ABSENCE MUST treat Complete==false as grounds to abstain or downgrade to
	// a surface item, never to emit a deterministic finding — ADR 0004 made
	// mechanical for the STRUCTURAL model exactly as ADR 0025 made it
	// mechanical for routine bodies (Body.Complete).
	//
	// BOUNDARY, so the contract does not over-promise: Complete covers DROPS,
	// not FABRICATIONS. A reducer that believes it succeeded while inventing
	// data reports Complete=true; that class needs its own control (design
	// §8e). The boundary still holds, but the class is SMALLER than when it was
	// written and is known to be reachable on ordinary real DDL, not only on
	// constructed input: ADR 0042 closed the missing-comma-before-a-table-level-
	// key fabrication (measured on three public warehouse corpora) with a
	// grammar-decided boundary rule in the reducer, plus a second instance where
	// an inline-constraint keyword was read out of a string literal. Each such
	// instance needs its own control at its own site — none of them can be caught
	// HERE.
	//
	// A DECLARED skip is NOT incompleteness: a form the parser recognizes and
	// deliberately does not model (CHECK, EXCLUDE, ALTER COLUMN, RENAME,
	// OWNER, ...) is known not to be a key/index/column and leaves
	// Complete=true (ADR 0018's declared subset, made machine-visible).
	//
	// A table's PARTITIONING clause is neither: it is now READ, into
	// Partitioning below. Reading it likewise leaves Complete=true, and for
	// the same reason — a partition key is not a primary key, an index or a
	// column, so even a partitioning form the reducer cannot decompose
	// cannot have hidden one. Partitioning reports its own partial reads
	// internally (Partitioning.Declaration) instead of demoting the table.
	//
	// Zero value is false (fail-closed, design §1-D1b): a table nobody
	// explicitly proved complete is unproven by default, never trustworthy by
	// accident. Every construction site MUST set this explicitly.
	Complete bool

	// Note is WHY, drawn from this package's closed Reason* vocabulary —
	// never provider prose. A provider can only SELECT a reason and QUOTE the
	// user's own source (Unreduced[].Text); it has no channel through which
	// parser-internal diagnostics (a function name, a dispatch branch, a
	// regex) can reach scan output (ADR 0034's measurement/diagnostics
	// boundary). Deduplicated by reason: two drops for the same reason add one
	// Note entry, not two.
	Note string

	// Unreduced is the raw statement text the parser could not reduce, kept
	// VERBATIM with its origin so the agent can read the SOURCE itself — the
	// structural analogue of Body.Text. This is the USER's DDL, never
	// codefit's internals.
	Unreduced []Unreduced
}

// Unreduced is one statement the parser recognized as affecting a table (or,
// on Schema.Unreduced, the schema as a whole) but could not reduce into the
// model, kept verbatim with its source position.
type Unreduced struct {
	Text string
	Pos  Pos
}

// Reason is why a table's structure could not be proven complete. A distinct
// named type (F7, 4R ledger obs #1282, verified — one lens declared the
// closed-vocabulary claim clean and was WRONG): MarkUnproven previously took
// a plain string, and the Reason* values were untyped constants, so the
// "type-level control" ADR 0034 and two doc comments claimed did not exist —
// the ONLY barrier was a doc comment. A provider computing a diagnostic
// string at runtime (a reducer function name, a dispatch branch) could pass
// it straight through with zero compiler friction. Making Reason its own
// type does not make it impossible to violate — an untyped string constant
// (a literal, visible in code review) still converts implicitly — but it
// DOES make it impossible to pass a computed `string` VARIABLE (the actual
// runtime-diagnostic-leak shape ADR 0034 §2.8 forbids) without an explicit,
// reviewable `db.Reason(...)` conversion at the call site.
type Reason string

// Reasons a table's structure could not be proven complete. A CLOSED set,
// defined in this package (never provider-authored prose) — the type-level
// half of the measurement/diagnostics boundary (ADR 0034).
const (
	// ReasonUnreducedTableStatement: a statement affecting this table could
	// not be reduced by the parser.
	ReasonUnreducedTableStatement Reason = "a statement affecting this table could not be reduced"
	// ReasonMalformedTableBody: the table's declaration body could not be
	// parsed at all (e.g. an unbalanced CREATE TABLE(...) body).
	ReasonMalformedTableBody Reason = "the table's declaration body could not be parsed"
	// ReasonTableNeverDeclared: this table entry was materialized by a
	// statement that REFERENCES a table (e.g. ALTER TABLE, CREATE INDEX ...
	// ON) before any CREATE TABLE for that name was ever seen. It has zero
	// genuine structure — no columns were ever read — and an absence-based
	// rule that affirms over it (F4, 4R ledger obs #1282) would be affirming
	// over a table the parser never actually read at all, not merely one it
	// read incompletely.
	ReasonTableNeverDeclared Reason = "no CREATE TABLE statement was ever seen for this table"
	// ReasonPartitionChildInheritsStructure: this table is declared as a
	// PARTITION OF a parent table (PostgreSQL's "CREATE TABLE c PARTITION OF
	// p FOR VALUES ..."). That statement declares the child's PARTITION
	// BOUNDS and nothing else: its columns, primary key, foreign keys and
	// constraints all come from the parent and appear NOWHERE in it. The
	// child is therefore genuinely read (its name and its parent are in
	// Partitioning.Of) but structurally unproven — distinct from
	// ReasonUnreducedTableStatement, where the parser met a statement it
	// could not decompose at all, and from ReasonTableNeverDeclared, where
	// no CREATE TABLE was ever seen. An absence-based rule that affirmed
	// over this table would report "no primary key" about a table whose
	// primary key is declared on its parent.
	ReasonPartitionChildInheritsStructure Reason = "this table is declared as a partition of another table: its columns and keys are inherited from the parent, not declared here"
	// ReasonUnresolvedDrop: a DROP of an index or a constraint affecting this
	// table (ALTER TABLE … DROP CONSTRAINT, a standalone DROP INDEX, a MySQL
	// ALTER TABLE … DROP PRIMARY KEY / FOREIGN KEY / INDEX / KEY) could not be
	// resolved to exactly the object it removes (ADR 0094). It is the one
	// reason whose risk points the OTHER way from the rest: every other reason
	// says the model may be MISSING structure a statement declared, this one
	// says the model may still HOLD an index, a key or a foreign key the
	// database no longer has. That is why a rule that reads those objects as
	// PRESENT (a duplicate index, a foreign key's type) must abstain on it too,
	// not only the absence-based ones — see MayHoldDroppedStructure.
	ReasonUnresolvedDrop Reason = "a DROP of an index or a constraint on this table names an object codefit could not resolve, so the model may still hold an index, key or foreign key the database no longer has"
	// ReasonAmbiguousName: a statement or a reference on this table names a
	// table, column, index or constraint that codefit could not attach to
	// exactly one object under the configured dialect's letter-case rules
	// (ADR 0095) — a spelling that matches two or more objects differing only
	// in case where the dialect leaves case to a server setting, two objects
	// the database would have refused as one name, or two distinct objects the
	// model shows under one name (PostgreSQL's unquoted Users next to a quoted
	// "Users"). Like ReasonUnresolvedDrop its risk points both ways: the model
	// may hold an index, a key or a foreign key that belongs to another table,
	// or miss one of its own, so the rules that read those objects as present
	// abstain too — see MayHoldDroppedStructure.
	ReasonAmbiguousName Reason = "codefit could not tell which table, column, index or constraint a name on this table refers to: it matches two or more objects that differ only in letter case, or two objects share one displayed name, so the model may hold an index, key or foreign key that belongs elsewhere or miss one of its own"
	// ReasonColumnDropNotReproduced: an ALTER TABLE … DROP COLUMN removed a
	// column that an index, a key, a foreign key — of this table or of another
	// table referencing it — or the table's partitioning holds, and codefit
	// cannot reproduce what the database does to that object under the
	// configured dialect (ADR 0096): MySQL documents only what happens to a
	// plain index, SQL Server refuses the drop while an index or a constraint
	// uses the column, PostgreSQL refuses it without CASCADE when another
	// table's foreign key references the column, and an index part the reader
	// does not keep (a predicate, an INCLUDE list) may name it. The column
	// leaves the model as the statement asks; the objects codefit could not
	// decide about stay. Its risk is the drop reason's: the model may hold an
	// index, a key or a foreign key the database no longer has, so the rules
	// that read those objects as present abstain too — see
	// MayHoldDroppedStructure. It marks the referencing tables as well, which
	// is why its words name them.
	ReasonColumnDropNotReproduced Reason = "a DROP COLUMN on this table, or on a table its foreign key references, removes a column that an index, a key, a foreign key or the partitioning holds, in a way codefit does not reproduce for this dialect or that the database refuses, so the model may hold an index, key or foreign key the database no longer has, or lack a column the database kept"
)

// MarkUnproven records that a statement affecting t could not be reduced. It
// sets Complete=false (fail-closed), appends the verbatim statement to
// Unreduced, and adds reason to Note exactly once (deduplicated by reason —
// architect resolved decision #3). reason is TYPE-CONSTRAINED to this
// package's Reason* constants (F7) — not merely documented as such; text is
// the VERBATIM source statement, never a diagnostic. This is a CORE method
// (ADR 0014), not a reducer-local function, because more than one provider
// needs it (the sqlddl reducer and the Prisma parser) and both must dedupe
// identically.
func (t *Table) MarkUnproven(reason Reason, text string, pos Pos) {
	t.Complete = false
	t.Unreduced = append(t.Unreduced, Unreduced{Text: text, Pos: pos})
	reasonStr := string(reason)
	if !strings.Contains(t.Note, reasonStr) {
		if t.Note != "" {
			t.Note += "; "
		}
		t.Note += reasonStr
	}
}

// StructureProven reports whether every statement affecting t was reduced
// into the model. An absence-based rule (one that concludes "I did not see X,
// therefore X is missing") MUST consult this before concluding — reading
// Complete==false as grounds to abstain (or, for DB-050, to route to a
// surface item instead of affirming), never to emit a deterministic finding.
func (t Table) StructureProven() bool { return t.Complete }

// MayHoldDroppedStructure reports whether t was marked under
// ReasonUnresolvedDrop: a DROP of one of its indexes or constraints named an
// object the parser could not resolve, so an index, the primary key, a unique
// or a foreign key the model still carries may be gone from the database
// (ADR 0094).
//
// It is a NARROWER question than StructureProven, and the narrowness is the
// point. Every other unproven reason means "something may be missing", which
// only an absence-based rule must care about; this one means "something
// present may be stale", which a rule that reads indexes, keys or foreign keys
// as present (a duplicate or prefix-redundant index, a foreign key's type, an
// index that covers a filtered column) must care about as well. A rule that
// consulted StructureProven for that purpose would also abstain on every
// table marked for a reason that cannot produce a stale object, and change
// the audit of projects that never drop anything.
//
// It reads Note, the deduplicated list of closed reasons MarkUnproven keeps,
// so it survives any copy or serialization of the table; no other Reason
// contains this one's text (locked by TestReasons_NoneContainsAnother).
//
// ADR 0095 extends it, rather than adding a parallel predicate, to the one
// other reason whose risk is the same: ReasonAmbiguousName, where a name could
// not be attached to exactly one object, so the model may hold an index, a key
// or a foreign key that belongs to another table. ADR 0096 extends it the same
// way to ReasonColumnDropNotReproduced, where a DROP COLUMN's effect on the
// objects holding the column could not be reproduced. Every rule that consults
// it abstains on all three, and no rule's logic changes.
func (t Table) MayHoldDroppedStructure() bool {
	return NoteMayHoldStaleStructure(t.Note)
}

// NoteMayHoldStaleStructure reports whether a table Note carries one of the
// three reasons MayHoldDroppedStructure answers for. It is the same question
// asked of the Note alone, for a consumer that groups tables by their Note
// (the sensor's per-scan inventory) and must word what abstained on them.
func NoteMayHoldStaleStructure(note string) bool {
	return strings.Contains(note, string(ReasonUnresolvedDrop)) || strings.Contains(note, string(ReasonAmbiguousName)) ||
		strings.Contains(note, string(ReasonColumnDropNotReproduced))
}

// Column is one field of a table. Type is the neutral classification; RawType is
// the origin type verbatim ("String", "String @db.Text", "Role") so a rule can
// still see what the source actually wrote (e.g. TEXT used as a FK, DB-051). The
// "is this sensitive / encrypted" judgment is the rule's, never a flag here.
type Column struct {
	Name string
	// DBName is the real column name in the database when remapped via @map. EMPTY
	// means "no remap" (fall back to Name) — not defaulted to Name, same rationale
	// as Table.DBName.
	DBName   string
	Pos      Pos
	Type     Type
	RawType  string
	Nullable bool
	List     bool // multivalued / array, e.g. Prisma String[] (DB-002)
}

// Type is the neutral column type. TypeText is distinct from TypeString so a rule
// can tell a TEXT column used as a FK (DB-051) from a normal string. TypeUnknown
// is the honest fallback for a type the parser does not classify.
type Type string

const (
	TypeString   Type = "string"
	TypeText     Type = "text"
	TypeInt      Type = "int"
	TypeFloat    Type = "float"
	TypeBool     Type = "bool"
	TypeDateTime Type = "datetime"
	TypeJSON     Type = "json"
	TypeBytes    Type = "bytes"
	TypeEnum     Type = "enum"
	TypeUnknown  Type = "unknown"
)

// ForeignKey is a relationship from local Columns to RefColumns of RefTable.
// Composite keys are supported. Only explicit relations are modeled; implicit
// many-to-many (no local FK columns) is a declared limit this slice (ADR 0014).
type ForeignKey struct {
	Pos        Pos
	Columns    []string
	RefTable   string
	RefColumns []string
}

// Index is an index over one or more columns. Unique distinguishes a unique
// constraint/index from a plain one. PK is NOT represented as an Index — it is
// Table.PrimaryKey; a rule that treats the PK as an implicit index does so itself
// (deferred consideration, ADR 0014).
type Index struct {
	Pos     Pos
	Columns []string // composite supported (DB-013)
	Unique  bool

	// Method is the index's declared access method/type (PostgreSQL's `USING
	// <method>`, MySQL's `USING BTREE|HASH`, T-SQL's CLUSTERED/NONCLUSTERED/
	// COLUMNSTORE kind, Prisma's `@@index(..., type: ...)`), lowercased at
	// every capture site so one convention holds across dialects. EMPTY means
	// "no access method declared in source" — the same empty-means-none
	// convention as Table.DBName and Trigger.ExecutesFunction — and is
	// deliberately NEVER defaulted to a guessed vocabulary word like "btree":
	// a consumer that needs a default applies its own, this field only
	// reports what the source actually said.
	//
	// A dialect that does not (yet) capture Method for a given statement
	// shape leaves it empty exactly like a dialect that never declared one —
	// the two are indistinguishable through this field alone (architecture/
	// two-classes-of-parser-blindness, "ceguera por omisión"); a provider's
	// own coverage manifest (internal/core/dbcoverage) is the place that
	// states which shapes it does and does not read.
	//
	// Prisma's `type:` vocabulary is NOT codefit-maintained: whatever value
	// the schema declares is captured verbatim (lowercased), never validated
	// against an assumed enum — codefit has not verified Prisma's own
	// documented set of accepted index types against every provider, so it
	// makes no claim here beyond "this is what the source said".
	Method string
}

// Partitioning is what a table's DDL declares about TABLE PARTITIONING —
// PostgreSQL's `PARTITION BY <strategy> (<key>)` and `PARTITION OF <parent>`,
// MySQL's `PARTITION BY RANGE|LIST|HASH|KEY (<key>)`, T-SQL's
// `ON <partition scheme> (<column>)`. It is NOT window-function `PARTITION
// BY`, which is query syntax and never reaches this model.
//
// Every field follows the empty-means-not-declared convention db.Index.Method
// and db.Table.DBName already hold to: a value here was READ FROM THE SOURCE
// (lowercased where the source word is a keyword), never guessed, never
// defaulted.
//
// WHAT A CONSUMER MAY CONCLUDE
//
//   - Declaration != "" — the DDL codefit read declares table partitioning
//     for this table. This is the single authoritative "is it partitioned?"
//     predicate: Strategy, Scheme, Key and Of may ALL be empty for a form the
//     reducer recognized as partitioning but could not decompose, and reading
//     any one of them alone would then answer "no" to a table that said yes.
//   - Declaration == "" — the DDL codefit read declares NO partitioning for
//     this table. That is NOT the same as "this table is not partitioned in
//     the database": a table can be partitioned by a form this parser does
//     not read, by a statement in a file the scan never saw, or by a
//     PostgreSQL `ALTER TABLE ... ATTACH PARTITION` naming it (which lands on
//     the parent's honest-abstention floor, not here). This field reports the
//     SOURCE, not the database.
//   - Of != "" — the source declares this table AS A PARTITION of that
//     parent. A partition child is modelled as ITS OWN TABLE (it is one: it
//     has its own storage, its own indexes, and pg_dump emits most of them as
//     ordinary standalone CREATE TABLEs) AND carries this back-reference. It
//     is deliberately not folded into the parent, which would discard the
//     child's own indexes, and not left parentless, which would make a rule
//     count every monthly child of one partitioned fact table as a separate
//     unpartitioned fact table.
//   - Of == "" does NOT mean "not a child": a child attached by `ALTER TABLE
//     ... ATTACH PARTITION`, or dumped as a standalone CREATE TABLE with no
//     partition grammar of its own (what pg_dump actually emits — Pagila's
//     payment_p2022_01 is exactly this), is indistinguishable here from an
//     ordinary table.
type Partitioning struct {
	// Declaration is the partitioning clause VERBATIM from the user's own
	// DDL (modulo the identifier-quote canonicalization every SQL-DDL
	// statement goes through before reduction) — the structural analogue of
	// Unreduced.Text: parser internals never reach it. NON-EMPTY is the
	// authoritative "this table declares partitioning" answer.
	Declaration string

	// Strategy is the partitioning strategy word as the SOURCE spells it,
	// lowercased: "range", "list", "hash", "key", … EMPTY means the strategy
	// is not in the DDL read — either because the dialect does not state one
	// at the table (T-SQL puts it in the partition FUNCTION) or because the
	// clause was not decomposed. codefit does not maintain a closed
	// vocabulary here: whatever word follows PARTITION BY is captured.
	Strategy string

	// Scheme is the T-SQL partition scheme the table is created ON, name
	// only (normalized like any other identifier in the model). EMPTY on
	// dialects that have no partition schemes. codefit does NOT resolve the
	// scheme's range boundaries — only, when the DDL read also contains the
	// scheme's CREATE PARTITION FUNCTION, its Strategy.
	Scheme string

	// Key is the partition key as a list of plain COLUMN identifiers, in
	// source order. EMPTY when the source key is not a plain column list —
	// most commonly an expression (`PARTITION BY RANGE (YEAR(sold_on))`,
	// `PARTITION BY RANGE (extract(year from d))`). A partition key is never
	// GUESSED into columns: an expression decomposed by a column-list
	// splitter yields an invented column name ("YEAR(sold_on") that exists in
	// no table, which is exactly the fabrication class the completeness
	// contract cannot catch (it covers drops, not fabrications). When Key is
	// empty and Declaration is not, read Declaration.
	Key []string

	// Of names the PARENT table of a partition CHILD (PostgreSQL's `CREATE
	// TABLE c PARTITION OF p ...`), normalized like every other table
	// reference. EMPTY means the source did not declare this table as a
	// child — which is not proof that it is not one (see the type doc).
	Of string
}

// View, Procedure and Trigger complete the OLTP surface. They are DEFINED here so
// the model is format-agnostic, but the Prisma parser leaves them empty; the
// SQL-DDL parser populates them, INCLUDING Body (Phase 2.2, RF-03.6).
type View struct {
	Name string
	Pos  Pos
	Body Body
}

type Procedure struct {
	Name string
	Pos  Pos
	Body Body
}

type Trigger struct {
	Name  string
	Pos   Pos
	Table string
	Body  Body

	// ExecutesFunction is the name of the function/procedure this trigger
	// invokes, when the dialect expresses that as a distinct name in the
	// trigger statement (PostgreSQL: "... EXECUTE FUNCTION|PROCEDURE fn()").
	// EMPTY means the dialect embeds the trigger's logic directly in Body
	// instead (MySQL, T-SQL), or the executed routine's name could not be
	// parsed. This is the trigger→function LINK (Phase 2.2, Unit A2,
	// architecture/pg-trigger-body-link): a PostgreSQL trigger carries no
	// inline body of its own — the logic lives in the named function, which a
	// consumer resolves via Schema.ExecutedProcedure(t), never by re-deriving
	// completeness on the trigger's own (bodyless) statement.
	ExecutesFunction string
}

// ExecutedProcedure resolves t.ExecutesFunction to the Procedure with that
// name in s, or (nil, false) when t names no function (this dialect embeds
// the trigger's logic directly in Body) or no Procedure with that name is
// present in the schema — e.g. a PostgreSQL built-in like
// tsvector_update_trigger, which has no CREATE FUNCTION statement of its own
// and therefore never appears as a Procedure.
//
// Resolution lives HERE, in the neutral model, never in a rule and never in
// a provider: both Trigger and Procedure are neutral model elements, and the
// mapping between them is pure name-based schema data — the binding
// placement of architecture/pg-trigger-body-link (Unit A2).
func (s *Schema) ExecutedProcedure(t Trigger) (*Procedure, bool) {
	if t.ExecutesFunction == "" {
		return nil, false
	}
	for i := range s.Procedures {
		if s.Procedures[i].Name == t.ExecutesFunction {
			return &s.Procedures[i], true
		}
	}
	return nil, false
}

// Body is a routine/view definition as the parser RECOVERED it. Complete=false
// means the captured text may be TRUNCATED — the tokenizer could not prove the
// whole body is here — an honest partial, never a silent one; Note says why.
// This is deliberately a struct, not a plain string: a string cannot express
// "partial", so every consumer would have to trust it blindly. A dbrules rule
// reading Body.Text MUST treat Complete==false as grounds to abstain or
// downgrade to a surface item, never to emit a deterministic finding — ADR
// 0004's "a mutilated rule is worse than an absent one" made mechanical
// instead of aspirational (architecture/tsql-body-truncation-limit).
type Body struct {
	Text     string
	Complete bool
	Note     string
}
