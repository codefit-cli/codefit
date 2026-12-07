package sqlddl

import "github.com/codefit-cli/codefit/internal/core/db"

// Dialect is a per-SQL-dialect DATA descriptor consumed by the shared,
// dialect-free tokenizer (split.go) and reducer (reduce.go). Adding a new SQL
// dialect means adding a new Dialect value — never a branch in the tokenizer
// or the reducer (see docs/decisions for the SQL-dialect-descriptor ADR).
//
// Lexical fields (LineComments, IdentQuotes, DoubleQuoteIsString,
// DollarQuoting) are consumed ONLY by split.go: the tokenizer canonicalizes
// every identifier-quoting style to ANSI double-quotes ("...") as it emits
// statement text, so reduce.go's regexes and normalizeName never need to
// know the source dialect's quoting style.
//
// Vocabulary fields (TypeMap, Modifiers) are consumed ONLY by
// reduce.go/types.go: TypeMap maps a lowercased base type keyword to the
// neutral db.Type; Modifiers is the parse-and-ignore set of column-tail
// keywords that END the type expression (e.g. UNSIGNED, IDENTITY,
// AUTO_INCREMENT) without corrupting the mapped type into TypeUnknown.
type Dialect struct {
	// Name identifies the dialect (e.g. "postgresql", "mysql", "sqlserver").
	Name string

	// LineComments lists the line-comment prefixes this dialect recognizes
	// (e.g. {{"--", false}} for PostgreSQL/T-SQL, {{"--", true}, {"#", false}}
	// for MySQL). Block comments (/* ... */) are universal across dialects and
	// not a field.
	LineComments []LineComment

	// IdentQuotes lists the quoted-identifier delimiter pairs this dialect
	// recognizes (e.g. {{'"','"',true}} for PostgreSQL, {{'`','`',true}} for
	// MySQL, {{'[',']',true},{'"','"',true}} for T-SQL). Every quoted
	// identifier is re-emitted as a canonical ANSI "..." identifier
	// regardless of the source delimiter — the seam that keeps the reducer
	// dialect-free.
	IdentQuotes []QuotePair

	// DoubleQuoteIsString is true when this dialect treats a bare " as a
	// STRING literal delimiter rather than an identifier quote (MySQL's
	// default ANSI_QUOTES-off behavior). PostgreSQL and T-SQL: false.
	DoubleQuoteIsString bool

	// DollarQuoting enables PostgreSQL-style $tag$...$tag$ body delimiters
	// (PL/pgSQL DO/function bodies). MySQL and T-SQL: false.
	DollarQuoting bool

	// TypeMap maps a lowercased base type keyword (already stripped of
	// length/precision and array markers by typeBase) to the neutral
	// db.Type. An unmapped keyword falls back to db.TypeUnknown — the
	// honest fallback, never a crash or a silent drop.
	TypeMap map[string]db.Type

	// Modifiers is the set of UPPERCASE column-tail keywords that end the
	// type expression at splitTypeAndMods time — parsed and deliberately
	// ignored (e.g. UNSIGNED, AUTO_INCREMENT, IDENTITY), never corrupting
	// the mapped type.
	Modifiers map[string]bool

	// TriggerHasInlineBody is a per-dialect DATUM (Phase 2.2, Unit A2,
	// architecture/pg-trigger-body-link): does a CREATE TRIGGER statement in
	// this dialect carry its own logic inline, or is it only a WIRE to a
	// separately-defined function/procedure? PostgreSQL triggers are wires —
	// "CREATE TRIGGER x ... EXECUTE FUNCTION fn();" — false: there is no body
	// to capture, so the statement is always Complete and the logic is found
	// via Trigger.ExecutesFunction instead. MySQL and T-SQL triggers embed
	// their logic directly in the statement ("FOR EACH ROW SET ..." / "AS
	// BEGIN ... END") — true: reduce.go's routineBody derivation (the same
	// tokenizer-state formula routines use) still applies.
	//
	// reduce.go's triggerBody consults this DATUM instead of branching on
	// dialect.Name, keeping the one-shared-reducer/per-dialect-data
	// architecture ADR 0022 established — a new dialect only ever adds a
	// Dialect value, never a branch in split.go or reduce.go.
	TriggerHasInlineBody bool

	// RoutineBodyEndsAtBatchSeparator is a per-dialect DATUM (ADR 0027,
	// architecture/tsql-body-truncation-limit CLOSED): when true, a CREATE
	// FUNCTION/PROCEDURE/TRIGGER body is delimited by the GO batch separator
	// (or EOF), not by an internal ';'. split() consults this DATUM (via
	// isRoutineHead in reduce.go) to suspend ';'-flushing once it recognizes a
	// routine head, so the whole body is captured whole up to GO/EOF instead
	// of being cut at the body's first internal ';'.
	//
	// true ONLY for SQLServer: T-SQL has neither PostgreSQL's dollar-quoting
	// nor MySQL's DELIMITER directive to protect internal ';'s inside a
	// routine body, so without this DATUM every multi-statement T-SQL body
	// would truncate. PostgreSQL and MySQL set this explicitly false — their
	// existing dollar-quoting/DELIMITER mechanisms already capture the whole
	// body, and GO is not a batch separator in either dialect.
	RoutineBodyEndsAtBatchSeparator bool

	// PartitionSchemeOnClause is a per-dialect DATUM (partition-capture):
	// does this dialect declare TABLE PARTITIONING by naming a partition
	// SCHEME in a trailing "ON <scheme> (<column>)" clause, with the
	// strategy living in a separately declared CREATE PARTITION FUNCTION?
	//
	// true ONLY for SQLServer. PostgreSQL and MySQL both spell partitioning
	// inline as "PARTITION BY <strategy> (<key>)", which reduce.go reads on
	// every dialect without consulting this datum (the grammar is the same
	// word in both, and a dialect that does not have it simply never emits
	// it). T-SQL's form needs the datum because "ON <name>" is ALSO how
	// T-SQL names a FILEGROUP — the vendored AdventureWorksDW corpus ends
	// every CREATE TABLE with ") ON [PRIMARY];" — and only the parenthesized
	// column distinguishes the two. Gating on this datum keeps that read
	// from ever being attempted against a PostgreSQL/MySQL tail, where "ON"
	// belongs to a different grammar entirely (e.g. "ON COMMIT DROP").
	//
	// It also gates whether CREATE PARTITION FUNCTION / CREATE PARTITION
	// SCHEME statements are read at all: they exist only in this dialect.
	PartitionSchemeOnClause bool

	// HashPrefixedTempTables is a per-dialect DATUM (ADR 0043): does this
	// dialect mark a TEMPORARY table by a '#' NAME PREFIX instead of a
	// keyword?
	//
	// true ONLY for SQLServer. T-SQL has no TEMPORARY keyword at all: it
	// writes "CREATE TABLE #Scratch (...)" for a session-local temporary table
	// and "##Scratch" for a global one, so the TEMP/TEMPORARY keyword
	// recognition that covers PostgreSQL and MySQL does nothing for it and a
	// separate recognition is needed.
	//
	// It is a DATUM rather than an unconditional rule because '#' means
	// nothing of the sort in the other two dialects: MySQL treats a bare '#'
	// as a LINE COMMENT (see LineComments above), and a PostgreSQL table can
	// legitimately be named "#weird" with quoting. Withholding either as
	// "session-scoped" would be codefit deciding, on a lexical accident, that
	// a persistent table is not part of the schema — a silent deletion, the
	// exact failure this slice exists to end.
	HashPrefixedTempTables bool

	// The three datums below are the grammar facts a DROP of an index or a
	// constraint depends on (ADR 0094). Each is a fact about the dialect's
	// object model, not about spelling, and each is consulted only by the
	// drop and rename code in drop.go — a project that drops nothing is
	// reduced identically whatever they say.

	// BareAlterDropIsConstraint: `ALTER TABLE t DROP <name>` without the
	// COLUMN keyword drops a CONSTRAINT. true ONLY for SQLServer, whose
	// grammar is `DROP { [CONSTRAINT] [IF EXISTS] name | COLUMN … }`;
	// PostgreSQL and MySQL read the same words as a column drop
	// (`DROP [COLUMN] name`).
	BareAlterDropIsConstraint bool

	// UniqueIndexIsConstraint: a unique index and a UNIQUE constraint are ONE
	// object — a CREATE UNIQUE INDEX can be dropped by DROP CONSTRAINT, and the
	// index behind a UNIQUE constraint by DROP INDEX. true ONLY for MySQL,
	// where a UNIQUE constraint is a unique index. PostgreSQL and T-SQL keep
	// them apart: DROP CONSTRAINT cannot name an index made by CREATE INDEX,
	// and DROP INDEX refuses an index a constraint requires.
	UniqueIndexIsConstraint bool

	// IndexNamesArePerTable: an index name is unique only within its table,
	// so a DROP INDEX names the table (`ON t`, or T-SQL's backward-compatible
	// `t.ix`) and is resolved within it. true for MySQL and SQLServer.
	// PostgreSQL index names are schema-scoped relations: `DROP INDEX s.ix`
	// is SCHEMA-qualified and names no table.
	IndexNamesArePerTable bool

	// IdentifierCase is how two spellings of one kind of name are compared
	// (ADR 0095): which object a reference written in another letter case is
	// attached to, per kind of name. It is a fact about the dialect, consulted
	// by every site of the reader that compares a name (identcase.go); a
	// project that spells every name one way is reduced identically whatever
	// it says.
	IdentifierCase IdentifierCase

	// ColumnDrop is what this dialect documents an ALTER TABLE … DROP COLUMN
	// does to the indexes, keys and foreign keys that hold the column (ADR
	// 0096). The reducer reproduces exactly what the rule says and marks the
	// tables involved for everything else (dropcolumn.go).
	ColumnDrop ColumnDropRule
}

// ColumnDropRule is how a dialect treats the objects that hold a dropped
// column. Its zero value is the cautious one: a dialect that states nothing
// reproduces nothing and marks.
type ColumnDropRule int

const (
	// ColumnDropRefusedWhileUsed: the server refuses to drop a column while an
	// index or a constraint uses it (SQL Server). A column the model holds in no index, key or foreign key is removed; one it holds in
	// any means the model and the database disagree, and the tables involved
	// are marked.
	ColumnDropRefusedWhileUsed ColumnDropRule = iota
	// ColumnDropTakesDependents: PostgreSQL — "Indexes and table constraints
	// involving the column will be automatically dropped as well", and "You
	// will need to say CASCADE if anything outside the table depends on the
	// column". Every index, unique, primary key and foreign key of the table
	// whose column list holds the column leaves the model whole; another
	// table's foreign key that references it leaves only with CASCADE, and
	// without CASCADE the statement is refused, so the tables are marked.
	ColumnDropTakesDependents
	// ColumnDropShortensPlainIndexes: MySQL — "If columns are dropped from a
	// table, the columns are also removed from any index of which they are a
	// part. If all columns that make up an index are dropped, the index is
	// dropped as well." Reproduced only for plain, non-unique indexes: what
	// happens to a primary key or a unique is not documented for the
	// composite case (MariaDB refuses it), and a foreign key on the column, or
	// one referencing it, is refused (errors 1828, 1829), so those mark.
	ColumnDropShortensPlainIndexes
)

// CaseRule is how a dialect compares two spellings of one kind of name.
type CaseRule int

const (
	// CaseFoldsUnquoted is PostgreSQL's fixed rule: an unquoted name is folded
	// to lower case and a quoted one is kept exactly, so Users, users, USERS
	// and "users" are one name and "Users" is another. Only ASCII letters are
	// folded (PostgreSQL's own behaviour in a multi-byte encoding); any other
	// letter is compared exactly.
	CaseFoldsUnquoted CaseRule = iota
	// CaseInsensitive: letter case never matters and the quote characters only
	// delimit (MySQL column and index names, on every platform). ASCII letters
	// only, as above.
	CaseInsensitive
	// CaseBySetting: whether case matters depends on a server setting or a
	// collation codefit does not read (MySQL table and constraint names, every
	// T-SQL name). An exact spelling wins; with none, a spelling that differs
	// only in case resolves when it points to exactly one object, and marks
	// every object it could mean when it points to more.
	CaseBySetting
)

// IdentifierCase is the CaseRule of each kind of name a reference can carry.
type IdentifierCase struct {
	Tables      CaseRule
	Columns     CaseRule
	Indexes     CaseRule
	Constraints CaseRule
}

// LineComment is one line-comment prefix a dialect recognizes.
//
// RequireBoundaryAfter encodes a real lexical divergence between dialects:
// PostgreSQL's "--" opens a line comment unconditionally, but MySQL's "--"
// opens one ONLY when immediately followed by a boundary — whitespace, a
// control char, or end-of-line/EOF (https://dev.mysql.com/doc/refman/8.0/en/comments.html).
// Without this distinction, "SELECT 1--1 FROM t;" under MySQL would be
// misread as "SELECT 1" with the rest silently swallowed as a comment. MySQL
// sets this true for "--" and false for "#" (which is unconditional in both
// dialects); PostgreSQL sets it false for "--".
type LineComment struct {
	// Prefix is the literal comment-opening text (e.g. "--", "#").
	Prefix string

	// RequireBoundaryAfter, when true, means Prefix opens a comment only if
	// the character immediately following it is a boundary (whitespace or a
	// control char) or there is no following character (end-of-line/EOF).
	// When false, Prefix is unconditional — matching as soon as it is found.
	RequireBoundaryAfter bool
}

// QuotePair is one quoted-identifier delimiter pair. Doubling is true when an
// occurrence of Close inside the identifier is escaped by writing it twice:
// two double-quotes mean one literal double-quote, two closing brackets mean
// one literal bracket, two backticks mean one literal backtick — true for
// every dialect this package supports.
type QuotePair struct {
	Open, Close byte
	Doubling    bool
}

// Postgres returns the PostgreSQL dialect descriptor. Its values reproduce
// TODAY's hardcoded parser behavior EXACTLY: this is the identity/no-op
// transform that keeps every existing caller and golden fixture
// byte-identical after the descriptor layer lands. It is also the default
// dialect for New() when no Option is given.
func Postgres() Dialect {
	return Dialect{
		Name:                 "postgresql",
		LineComments:         []LineComment{{Prefix: "--", RequireBoundaryAfter: false}},
		IdentQuotes:          []QuotePair{{Open: '"', Close: '"', Doubling: true}},
		DoubleQuoteIsString:  false,
		DollarQuoting:        true,
		TypeMap:              postgresTypeMap(),
		Modifiers:            postgresModifiers(),
		TriggerHasInlineBody: false,

		RoutineBodyEndsAtBatchSeparator: false,
		PartitionSchemeOnClause:         false,
		HashPrefixedTempTables:          false,

		BareAlterDropIsConstraint: false,
		UniqueIndexIsConstraint:   false,
		IndexNamesArePerTable:     false,

		// One fixed rule for every kind of name (PostgreSQL "Identifiers and
		// Key Words": unquoted names are folded to lower case, quoted names
		// are case-sensitive).
		IdentifierCase: IdentifierCase{
			Tables: CaseFoldsUnquoted, Columns: CaseFoldsUnquoted,
			Indexes: CaseFoldsUnquoted, Constraints: CaseFoldsUnquoted,
		},

		ColumnDrop: ColumnDropTakesDependents,
	}
}

// MySQL returns the MySQL dialect descriptor: backtick-quoted identifiers,
// "--" and "#" line comments, and " as a STRING delimiter (MySQL's default
// ANSI_QUOTES-off behavior) rather than an identifier quote. No dollar
// quoting. Unlike PostgreSQL's unconditional "--", MySQL's "--" opens a
// comment ONLY when immediately followed by a boundary (whitespace, a
// control char, or end-of-line/EOF); "#" stays unconditional in both
// dialects. TypeMap and Modifiers hold the MySQL type/modifier vocabulary
// (Unit C, design §3): UNSIGNED/ZEROFILL/AUTO_INCREMENT/CHARACTER
// SET/COLLATE are parse-and-ignore Modifiers, never corrupting the mapped
// type.
func MySQL() Dialect {
	return Dialect{
		Name: "mysql",
		LineComments: []LineComment{
			{Prefix: "--", RequireBoundaryAfter: true},
			{Prefix: "#", RequireBoundaryAfter: false},
		},
		IdentQuotes:          []QuotePair{{Open: '`', Close: '`', Doubling: true}},
		DoubleQuoteIsString:  true,
		DollarQuoting:        false,
		TypeMap:              mysqlTypeMap(),
		Modifiers:            mysqlModifiers(),
		TriggerHasInlineBody: true,

		RoutineBodyEndsAtBatchSeparator: false,
		PartitionSchemeOnClause:         false,
		HashPrefixedTempTables:          false,

		BareAlterDropIsConstraint: false,
		UniqueIndexIsConstraint:   true,
		IndexNamesArePerTable:     true,

		// MySQL "Identifier Case Sensitivity": column and index names are not
		// case-sensitive on any platform; table names depend on
		// lower_case_table_names and the file system, and constraint names are
		// not clearly documented — both are treated as setting-dependent.
		IdentifierCase: IdentifierCase{
			Tables: CaseBySetting, Columns: CaseInsensitive,
			Indexes: CaseInsensitive, Constraints: CaseBySetting,
		},

		ColumnDrop: ColumnDropShortensPlainIndexes,
	}
}

// SQLServer returns the T-SQL (SQL Server) dialect descriptor: this is the
// first dialect with TWO simultaneously-active IdentQuotes pairs — bracket
// identifiers ([Users], schema-qualified as [dbo].[Users]) AND ANSI
// double-quote identifiers (the QUOTED_IDENTIFIER ON default). Unlike PG's
// symmetric '"'/'"' pair and MySQL's symmetric '`'/'`' pair, the bracket pair
// is ASYMMETRIC (Open='[' != Close=']'); scanIdentQuoted already scans by
// Close alone so this required no tokenizer change (locked by
// TestSplit_SQLServerBracketIdentifierCanonicalized /
// ...BracketDoublingEscape). ']]' doubles to one literal ']', matching the
// universal Doubling convention. "--" is unconditional here (unlike MySQL's
// boundary-gated "--"). No dollar quoting. TypeMap and Modifiers hold the
// T-SQL type/modifier vocabulary (Unit F, design §3): IDENTITY/ROWGUIDCOL are
// parse-and-ignore Modifiers, never corrupting the mapped type.
func SQLServer() Dialect {
	return Dialect{
		Name:                 "sqlserver",
		LineComments:         []LineComment{{Prefix: "--", RequireBoundaryAfter: false}},
		IdentQuotes:          []QuotePair{{Open: '[', Close: ']', Doubling: true}, {Open: '"', Close: '"', Doubling: true}},
		DoubleQuoteIsString:  false,
		DollarQuoting:        false,
		TypeMap:              sqlserverTypeMap(),
		Modifiers:            sqlserverModifiers(),
		TriggerHasInlineBody: true,

		RoutineBodyEndsAtBatchSeparator: true,
		PartitionSchemeOnClause:         true,
		HashPrefixedTempTables:          true,

		BareAlterDropIsConstraint: true,
		UniqueIndexIsConstraint:   false,
		IndexNamesArePerTable:     true,

		// SQL Server compares every identifier under the database's collation,
		// which codefit does not read: brackets and quotes only delimit.
		IdentifierCase: IdentifierCase{
			Tables: CaseBySetting, Columns: CaseBySetting,
			Indexes: CaseBySetting, Constraints: CaseBySetting,
		},

		ColumnDrop: ColumnDropRefusedWhileUsed,
	}
}
