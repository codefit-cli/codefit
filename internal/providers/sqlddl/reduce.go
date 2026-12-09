package sqlddl

import (
	"regexp"
	"strings"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// builder accumulates the mutable schema state as statements are applied in
// order. It is dialect-free CODE (design §1): the dialect only supplies
// type/modifier VOCABULARY (dialect.TypeMap / dialect.Modifiers) — quoting was
// already canonicalized by split() before apply() ever sees a statement.
type builder struct {
	order     []string
	tables    map[string]*db.Table
	views     []db.View
	procs     []db.Procedure
	trigs     []db.Trigger
	seenIndex map[string]bool
	dialect   *Dialect

	// unreduced accumulates statements recognized as table-affecting (an
	// "alter table" head) whose table name could not be resolved — design §2,
	// drop site 2. It gates nothing per-table; it surfaces only in the
	// per-scan completeness inventory (sensors/db.Result.Note).
	unreduced []db.Unreduced

	// withheld accumulates declarations the reducer RECOGNIZED and
	// deliberately did not model — today, temporary tables (ADR 0043). It is
	// deliberately separate from unreduced: that one means "could not read
	// this", this one means "read it and it does not belong in the persistent
	// schema". Like unreduced it gates nothing per-table (nothing entered the
	// model to gate) and surfaces only in the per-scan note.
	withheld []db.Withheld

	// nonTableRelations holds the names of relations this parse READ and that
	// are NOT tables — today sequences (reCreateSequence) and views/materialized
	// views (reView). It is reducer-internal ONLY, exactly like partSchemeFunc /
	// partFuncStrategy below: no model surface is added for it, because knowing
	// that a name is a sequence declares no column, key or index of any table.
	//
	// Its sole purpose is to stop applyAlterTable from MATERIALIZING A TABLE out
	// of a statement that names one of them (ADR 0045). PostgreSQL's ALTER TABLE
	// accepts every relation kind for its ownership actions, and pg_dump uses
	// that: it writes "ALTER TABLE public.<name>_id_seq OWNER TO <role>" for
	// every sequence and "ALTER TABLE public.<view> OWNER TO <role>" for every
	// view it dumps. Without this the first such statement was the first time the
	// name was ever seen as a table, so getTable created a phantom entry with
	// zero columns, marked ReasonTableNeverDeclared.
	//
	// PostgreSQL keeps tables, sequences and views in ONE relation namespace per
	// schema, so a name that this parse read as a sequence or a view CANNOT also
	// be a table — the exclusion is sound, not a heuristic. It is keyed by the
	// same normalizeName form b.tables uses, so the two sets are comparable.
	nonTableRelations map[string]bool

	// partSchemeFunc and partFuncStrategy hold T-SQL's two-hop partitioning
	// vocabulary (partition-capture), keyed by LOWERCASED identifier because
	// T-SQL identifiers are case-insensitive: scheme -> partition function,
	// and partition function -> the strategy word its own statement spells
	// ("AS RANGE RIGHT" -> "range"). They are reducer-internal ONLY — no
	// model surface is added for them, because a CREATE PARTITION
	// FUNCTION/SCHEME statement affects no table's columns, keys or indexes.
	// Their sole purpose is to let a table's "ON <scheme>(<col>)" clause
	// report a strategy that is genuinely IN THE SOURCE instead of leaving
	// T-SQL's Strategy permanently empty. A scheme this map cannot resolve
	// leaves Strategy empty — never a default.
	partSchemeFunc   map[string]string
	partFuncStrategy map[string]string

	// sources is the per-source STATEMENT CENSUS this reducer hands to
	// db.Schema.Sources — how many statements each file contained and how many
	// of those the reducer can POSITIVELY explain away (db.StatementOutcome).
	//
	// It records facts this reducer has always KNOWN and always DISCARDED. Two
	// branches below return silently having understood a statement completely:
	// the idempotent ADD COLUMN and the repeated CREATE TABLE IF NOT EXISTS.
	// Both are correct to return, and the information they threw away — "this
	// statement was read, and adding nothing was the RIGHT answer" — is the only
	// thing that can tell a benign file apart from one codefit was blind over.
	// The consumer (sensors/db's unread-schema floor) could not derive it: a
	// no-op leaves no position BY DEFINITION, so absence of a position there is
	// evidence of nothing.
	sources map[string]db.SourceStatements

	// downParts records, in source order, every migration down part ParseSchema
	// recognized and did not apply (ADR 0093, downpart.go).
	downParts []db.DownPart

	// names is the reducer-internal NAME bookkeeping of every table's indexes
	// and constraints (ADR 0094, drop.go), keyed by the table OBJECT rather
	// than its name, so a table rename the model does not follow can never
	// attach one table's names to another. No model surface is added for it:
	// the neutral model stays name-free and every existing output unchanged.
	names map[*db.Table]*tableNames

	// renamed maps a table name a rename introduced (keyed like b.tables) to
	// the tables the model still holds under their older name (ADR 0094,
	// drop.go). It is consulted only by a DROP of an index or a constraint, so
	// a project that drops nothing is reduced exactly as before.
	renamed map[string][]*db.Table

	// body is the table whose CREATE TABLE body is being read, and
	// bodyPending the column lists of its constraints, resolved once the whole
	// body is read: a constraint may name a column declared after it (ADR
	// 0095, attachColumns).
	body        *db.Table
	bodyPending []func()
}

func newBuilder(dialect *Dialect) *builder {
	return &builder{
		tables:            map[string]*db.Table{},
		seenIndex:         map[string]bool{},
		dialect:           dialect,
		nonTableRelations: map[string]bool{},
		partSchemeFunc:    map[string]string{},
		partFuncStrategy:  map[string]string{},
		sources:           map[string]db.SourceStatements{},
		names:             map[*db.Table]*tableNames{},
		renamed:           map[string][]*db.Table{},
	}
}

// countStatement records that one more statement of file reached the dispatch.
// Called ONCE per statement, at the single funnel apply() is, so that Total and
// Accounted are always commensurate quantities.
func (b *builder) countStatement(file string) {
	c := b.sources[file]
	c.Total++
	b.sources[file] = c
}

// account records that ONE statement of file was fully explained by outcome.
//
// Callers must invoke it once per STATEMENT, never once per item: an ALTER TABLE
// with several comma-separated parts is one statement, and accounting a part of
// it would report a file that really changed the schema as one that did nothing
// (applyAlterTable ANDs its parts for exactly this reason).
//
// It may only be called from a branch that RECOGNIZED the statement. A residual
// "everything else" branch is not a recognition — see apply()'s default: — and
// accounting from one would turn genuine blindness into a reassuring sentence.
func (b *builder) account(file string, outcome db.StatementOutcome) {
	c := b.sources[file]
	if c.Accounted == nil {
		c.Accounted = map[db.StatementOutcome]int{}
	}
	c.Accounted[outcome]++
	b.sources[file] = c
}

func (b *builder) schema() *db.Schema {
	// The references that can point forward — a foreign key to a table
	// created later — are attached once the replay is over, and then the
	// tables the model would show under one name are marked (ADR 0095).
	b.attachReferences()
	b.markSharedNames()
	s := &db.Schema{Views: b.views, Procedures: b.procs, Triggers: b.trigs, Unreduced: b.unreduced, Withheld: b.withheld}
	for _, name := range b.order {
		if t := b.tables[name]; t != nil {
			s.Tables = append(s.Tables, *t)
		}
	}
	if len(b.sources) > 0 {
		s.Sources = b.sources
	}
	s.DownParts = b.downParts
	return s
}

var (
	// reCreateTable recognizes the ordinary CREATE TABLE declaration.
	//
	// The UNLOGGED prefix (ADR 0043) is admitted here rather than caught by
	// the table-shaped-head floor because an UNLOGGED table is genuinely
	// PERSISTENT storage — PostgreSQL only skips the write-ahead log for it,
	// the table and its keys are as real as any other's — so it belongs in
	// the model, not on the abstention floor. It is deliberately NON-capturing:
	// reduceCreateTable reads loc[2] for IF NOT EXISTS and loc[4]:loc[5] for
	// the name, so a capturing group here would shift both spans and name every
	// table out of the wrong bytes.
	//
	// The TEMP/TEMPORARY family is NOT admitted here — a session-scoped table
	// is not part of the persistent schema and is withheld with its own trace
	// (reSessionScopedTable).
	reCreateTable = regexp.MustCompile(`(?is)^create\s+(?:unlogged\s+)?table\s+(if\s+not\s+exists\s+)?("?[\w".]+"?)\s*\(`)
	reAlterTable  = regexp.MustCompile(`(?is)^alter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?("?[\w".]+"?)\s+(.*)$`)
	// reCreateIndex recognizes the "ordinary" CREATE INDEX shape — one with an
	// explicit column list — across all three dialects, and captures the
	// index's declared access method wherever the dialect places it:
	//
	//   group 1: UNIQUE
	//   group 2: T-SQL's CLUSTERED|NONCLUSTERED kind (no column-list impact —
	//            same statement shape as an ordinary index, just an extra
	//            keyword before INDEX; index-method-capture)
	//   group 3: IF NOT EXISTS
	//   group 4: the index NAME — now OPTIONAL, to admit PostgreSQL's
	//            anonymous form ("CREATE INDEX ON t ..."), where PostgreSQL
	//            itself generates the name (index-method-capture). Making
	//            this optional does NOT introduce ambiguity with an ordinary
	//            named index whose name happens to start with "on" (e.g.
	//            "on_hand_idx") or a TABLE named "on": Go's regexp (RE2) finds
	//            the correct overall match via Pike's algorithm, which
	//            reproduces Perl-like leftmost-first submatch semantics
	//            without true backtracking — both directions are locked by
	//            TestSQLDDL_PG_AnonymousIndex_NamedIndexStartingWithOn_
	//            StillAttributes and ..._OnTableNamedOn.
	//   group 5: the table name
	//   group 6: PostgreSQL's USING <method> position, BEFORE the column list
	//   group 7: the column list
	//   group 8: MySQL's USING BTREE|HASH position, AFTER the column list —
	//            a DIFFERENT grammar position from PostgreSQL's (
	//            index-method-capture)
	reCreateIndex = regexp.MustCompile(`(?is)^create\s+(unique\s+)?(clustered\s+|nonclustered\s+)?index\s+` +
		`(?:concurrently\s+)?(if\s+not\s+exists\s+)?(?:("?[\w"]+"?)\s+)?on\s+("?[\w".]+"?)\s*` +
		`(?:using\s+(\w+)\s*)?\(([^)]*)\)(?:\s*using\s+(\w+))?`)

	// reCreateColumnstoreIndex recognizes T-SQL's CREATE [CLUSTERED] COLUMNSTORE
	// INDEX — a genuinely DIFFERENT statement shape from reCreateIndex, not a
	// widened case of it: a clustered columnstore index (CLUSTERED is also
	// this statement's own default when omitted) carries NO column list at
	// all — it always covers every column of the table implicitly. This is
	// deliberately its own branch (index-method-capture task instruction),
	// not folded into reCreateIndex's `\(([^)]*)\)` grammar, which requires a
	// column list to match at all. A NONCLUSTERED COLUMNSTORE INDEX, which
	// DOES take an explicit column list, is a distinct shape this regex does
	// NOT cover — it stays a genuinely unrecognized CREATE INDEX-shaped head
	// (reIndexShapedHead), out of scope for this slice.
	//
	//   group 1: CLUSTERED (optional; also this statement's own default)
	//   group 2: IF NOT EXISTS
	//   group 3: the index name (T-SQL always requires one here, unlike PG's
	//            anonymous form)
	//   group 4: the table name
	reCreateColumnstoreIndex = regexp.MustCompile(`(?is)^create\s+(clustered\s+)?columnstore\s+index\s+` +
		`(if\s+not\s+exists\s+)?("?[\w"]+"?)\s+on\s+("?[\w".]+"?)\b`)
	// reCreateSequence recognizes a SEQUENCE declaration (ADR 0045). A sequence
	// is a relation, but it is not a table: it has no columns, no primary key
	// and no indexes, and no rule of the DB dimension has anything to say about
	// one. So this branch adds NO model surface — it only records the NAME, so a
	// later "ALTER TABLE <sequence> OWNER TO <role>" (which pg_dump writes for
	// every sequence it dumps) is recognized as being about a sequence instead
	// of materializing a phantom table.
	//
	// TEMP/TEMPORARY and UNLOGGED are admitted because PostgreSQL spells all
	// three, and because the name is worth knowing either way: the point is
	// never to model the sequence, only to stop mistaking its name for a
	// table's. IF NOT EXISTS is skipped rather than captured for the same reason
	// — nothing downstream distinguishes a first declaration from a repeated one.
	reCreateSequence = regexp.MustCompile(`(?is)^create\s+(?:temp\s+|temporary\s+|unlogged\s+)?sequence\s+(?:if\s+not\s+exists\s+)?("?[\w".]+"?)`)

	reView       = regexp.MustCompile(`(?is)^create\s+(?:or\s+replace\s+)?(?:materialized\s+)?view\s+(?:if\s+not\s+exists\s+)?("?[\w".]+"?)`)
	reRoutine    = regexp.MustCompile(`(?is)^create\s+(?:or\s+replace\s+)?(?:function|procedure)\s+("?[\w".]+"?)`)
	reTrigger    = regexp.MustCompile(`(?is)^create\s+(?:or\s+replace\s+)?(?:constraint\s+)?trigger\s+("?[\w".]+"?)\b.*?\son\s+("?[\w".]+"?)`)
	reDropTable  = regexp.MustCompile(`(?is)^drop\s+table\s+(?:if\s+exists\s+)?("?[\w".]+"?)`)
	reReferences = regexp.MustCompile(`(?is)references\s+("?[\w".]+"?)\s*(?:\(([^)]*)\))?`)

	// reDataOrPermissionHead recognizes the statement family that declares NO
	// SCHEMA AT ALL — data (INSERT/UPDATE/DELETE/MERGE/TRUNCATE) and permissions
	// (GRANT/REVOKE). These statements were, and remain, skipped by the reducer:
	// nothing about them reaches the model. What this regex adds is that the skip
	// is now RECORDED as a positive recognition (db.OutcomeDeclaresNoSchema)
	// instead of falling into apply()'s residual default: branch.
	//
	// It is deliberately an ENUMERATION, and that is safe here in a way it is not
	// elsewhere in this file. Everywhere else an enumeration risks SILENCE — the
	// form nobody listed evaporates — which is why reTableShapedHead and
	// reIndexShapedHead are written against a shape instead. Here the direction is
	// inverted: a form nobody listed stays UNACCOUNTED, and an unaccounted
	// statement is what makes its file report as blindness. So this list can only
	// ever reduce noise; it can never create a false all-clear. A CTE-prefixed DML
	// ("WITH x AS (…) INSERT INTO …") is a deliberate example: it is not matched,
	// so it keeps its file under the blindness reason.
	//
	// ^-anchored like every other head regex here: an INSERT inside a routine body
	// is body CONTENT, and split() keeps it inside its enclosing statement, so
	// this never sees it.
	reDataOrPermissionHead = regexp.MustCompile(`(?is)^\s*(?:insert|update|delete|merge|truncate|grant|revoke)\b`)

	// reIndexShapedHead recognizes a CREATE INDEX-family statement head
	// BROADER than reCreateIndex/reCreateColumnstoreIndex COMBINED — the
	// LAST-RESORT net in apply()'s switch, checked AFTER both of those (so it
	// only ever sees a statement neither of them could dispatch). Its own
	// regex text is UNCHANGED and still broadly matches CLUSTERED/
	// NONCLUSTERED/COLUMNSTORE/anonymous-shaped heads too — the dispatch
	// ORDER, not this regex, is what determines which forms actually reach
	// this case. As of index-method-capture, what STILL lands here (an
	// anonymous PostgreSQL index and T-SQL's ordinary CLUSTERED/NONCLUSTERED
	// index no longer do — reCreateIndex now reads both; T-SQL's CLUSTERED
	// COLUMNSTORE INDEX no longer does either — reCreateColumnstoreIndex now
	// reads it): PostgreSQL's "ON ONLY" partitioned-table index; the
	// standalone FULLTEXT/SPATIAL/XML/PRIMARY XML CREATE INDEX statement
	// forms — this package already treats FULLTEXT/SPATIAL as recognized
	// index vocabulary for the INLINE and ALTER...ADD shorthand forms
	// (isInlineKeyIndexForm/isAddKeyIndexForm), so leaving the standalone
	// CREATE form out here would be an internal inconsistency, not a new
	// dialect gap, REL-001); and T-SQL's CREATE NONCLUSTERED COLUMNSTORE
	// INDEX, which — unlike its CLUSTERED counterpart — carries an explicit
	// column list, a materially different shape reCreateColumnstoreIndex
	// deliberately does not cover (out of scope this slice). apply()'s
	// default: branch can then tell "this dispatch genuinely has no branch
	// for this INDEX form" apart from a statement that is out of the
	// declared subset entirely (INSERT, GRANT, COMMENT, CREATE TYPE, ...),
	// which must stay silent (ADR 0034 SS2.4;
	// TestSQLDDL_OutOfSubsetStatement_RecordsNothing locks that boundary).
	reIndexShapedHead = regexp.MustCompile(`(?is)^create\s+(?:unique\s+)?(?:clustered\s+|nonclustered\s+)?` +
		`(?:columnstore\s+|fulltext\s+|spatial\s+|primary\s+xml\s+|xml\s+)?index\b`)

	// reIndexShapedTarget extracts the target table from a CREATE
	// INDEX-shaped statement the dispatch could not fully reduce (via
	// markUnrecognizedIndexShape) — the identifier following its ON (or ON
	// ONLY, PostgreSQL's partitioned-table syntax) clause. Same
	// table-identifier character class as reCreateIndex's own capture group
	// 5 (the TABLE name, `[\w".]` — schema-qualifier-tolerant), NOT group 4
	// (the INDEX name, `[\w"]`, no dot) — a "restore consistency" edit that
	// picked group 4 instead would silently drop schema qualifiers from the
	// attribution target and misattribute drops. Narrow on purpose: used
	// ONLY to ATTRIBUTE an already-confirmed unrecognized index drop to a
	// table (design: "a wrong attribution is worse than none"), never to
	// reduce the statement itself.
	reIndexShapedTarget = regexp.MustCompile(`(?is)\bon\s+(?:only\s+)?("?[\w".]+"?)`)

	// reTriggerExecutes matches the PostgreSQL "EXECUTE FUNCTION|PROCEDURE
	// fn(...)" clause of a CREATE TRIGGER statement — the trigger→function
	// LINK (Phase 2.2, Unit A2, architecture/pg-trigger-body-link). PG has no
	// inline trigger body, but the executed function's NAME is always present
	// in the statement text, letting a consumer follow the link to where the
	// logic really lives (Schema.ExecutedProcedure). MySQL/T-SQL triggers
	// embed their logic directly and have no EXECUTE FUNCTION/PROCEDURE
	// clause in their grammar, so this never matches there —
	// Trigger.ExecutesFunction correctly stays empty on those dialects.
	reTriggerExecutes = regexp.MustCompile(`(?is)\bexecute\s+(?:function|procedure)\s+("?[\w".]+"?)\s*\(`)

	// --- table partitioning (partition-capture) -------------------------
	//
	// reCreateTablePartitionOf recognizes PostgreSQL's partition CHILD form,
	// "CREATE TABLE <child> PARTITION OF <parent> FOR VALUES ... | DEFAULT".
	// It is a genuinely DIFFERENT statement shape from reCreateTable, not a
	// widened case of it: reCreateTable requires a '(' immediately after the
	// table name, which this form does not have, so the two can never
	// compete for the same statement (verified against the real parser
	// before this slice: this form matched NOTHING and the whole child table
	// vanished). "PARTITION OF" is matched as a two-word unit so it can
	// never be confused with the parent's "PARTITION BY".
	//
	// It carries reCreateTable's prefix and therefore takes the same UNLOGGED
	// widening (ADR 0043): PostgreSQL admits "CREATE UNLOGGED TABLE c
	// PARTITION OF p". Without it that statement would fall past this branch
	// into the table-shaped-head floor and the child would stop being modeled
	// at all — a regression from the partition-capture slice, not a new gap.
	reCreateTablePartitionOf = regexp.MustCompile(`(?is)^create\s+(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?("?[\w".]+"?)\s+partition\s+of\s+("?[\w".]+"?)`)

	// rePartitionBy matches the parent's "PARTITION BY" keyword pair
	// (PostgreSQL and MySQL spell it identically). It is deliberately only
	// the KEYWORD: the strategy word and the key list are read by walking
	// forward from the match, because MySQL's strategies are multi-word
	// ("LINEAR HASH", "RANGE COLUMNS") and its keys can be arbitrary
	// EXPRESSIONS whose parentheses a regex character class cannot balance.
	// Callers must locate it with firstTopLevelMatch, never with a bare
	// FindStringIndex: "PARTITION BY" is ALSO window-function syntax (OVER
	// (PARTITION BY ...)) and can appear inside a quoted table COMMENT.
	rePartitionBy = regexp.MustCompile(`(?is)\bpartition\s+by\b`)

	// rePartitionOf locates the "PARTITION OF" keyword pair inside an
	// already-dispatched partition-child statement, so the Declaration can
	// start at the clause rather than at "CREATE TABLE".
	rePartitionOf = regexp.MustCompile(`(?is)\bpartition\s+of\b`)

	// rePartitionSchemeOn matches T-SQL's "ON <partition scheme> (<column>)"
	// table-tail clause. The PARENTHESIZED COLUMN is the whole
	// discriminator: T-SQL's grammar admits "ON <filegroup>" (the vendored
	// AdventureWorksDW corpus ends every CREATE TABLE with ") ON
	// [PRIMARY];") and "ON <scheme>(<column>)", and only the latter is
	// partitioning. Requiring the '(' is what keeps a filegroup from being
	// reported as a partition scheme. \b before "on" stops the match from
	// starting inside TEXTIMAGE_ON / FILESTREAM_ON, whose '_' is a word
	// character.
	rePartitionSchemeOn = regexp.MustCompile(`(?is)\bon\s+("?[\w]+"?)\s*\(`)

	// rePartitionFunction / rePartitionScheme read T-SQL's two standalone
	// partitioning statements. Neither affects any table's columns, keys or
	// indexes, so neither reaches the neutral model directly (they populate
	// builder-internal maps): they exist only so a table's ON-clause can
	// report the strategy word its partition function actually spells.
	rePartitionFunction = regexp.MustCompile(`(?is)^create\s+partition\s+function\s+("?[\w".]+"?)\s*\([^)]*\)\s*as\s+(\w+)\b`)
	rePartitionScheme   = regexp.MustCompile(`(?is)^create\s+partition\s+scheme\s+("?[\w".]+"?)\s+as\s+partition\s+("?[\w".]+"?)`)

	// reRunOnStatementHead matches the keyword that begins a NEW statement
	// inside a CREATE TABLE's tail — the run-on signature (ADR 0041). The set
	// is deliberately THREE words, not a general statement vocabulary: CREATE,
	// ALTER and DROP are the only statement kinds that can affect table
	// structure, and none of the three is legal at the TOP LEVEL of a CREATE
	// TABLE tail in PostgreSQL, MySQL or T-SQL — every tail clause those
	// dialects admit there (ENGINE=/DEFAULT CHARSET=/COMMENT=/AUTO_INCREMENT=,
	// ON <filegroup>/TEXTIMAGE_ON, WITH (...), TABLESPACE, INHERITS (...),
	// WITHOUT OIDS, PARTITION BY ...) starts with something else. Widening it
	// (SELECT/INSERT/SET/WITH/IF) was rejected: WITH and SET ARE legal tail
	// syntax, so admitting them would cut a table's own options off and could
	// demote a table that is read in full today.
	//
	// \b on both sides is load-bearing: it is what keeps CREATEDFILEGROUP,
	// DROP_EXISTING and AUTO_CREATE from reading as statement heads ('_' is a
	// word character, so DROP_EXISTING never matches \bdrop\b).
	reRunOnStatementHead = regexp.MustCompile(`(?is)\b(?:create|alter|drop)\b`)

	// reTableShapedHead recognizes a CREATE ... TABLE statement head BROADER
	// than every table branch combined — the LAST-RESORT net in apply()'s
	// switch for the TABLE family, the exact structural analogue of
	// reIndexShapedHead for the INDEX family (ADR 0043). It is checked AFTER
	// every real table branch, so it only ever sees a statement none of them
	// could dispatch, and apply()'s default: can then tell "this dispatch
	// genuinely has no branch for this TABLE form" apart from a statement kind
	// outside the declared subset entirely (INSERT, GRANT, CREATE TYPE, ...),
	// which must stay silent (ADR 0034 §2.4).
	//
	// Its whole value is that it is written against a SHAPE rather than an
	// enumeration: the six forms measured as silently lost (UNLOGGED, TEMP,
	// TEMPORARY, GLOBAL/LOCAL TEMPORARY, and T-SQL's #-prefixed names) are the
	// ones that were known, and the next dialect keyword nobody has read yet
	// lands here too instead of evaporating.
	//
	// The modifier window is at most TWO words, and that bound is load-bearing
	// rather than arbitrary: it admits every real one- and two-word form
	// (UNLOGGED, FOREIGN, EXTERNAL, TRANSIENT, GLOBAL TEMPORARY, LOCAL TEMP,
	// OR REPLACE, SET/MULTISET) while excluding the three-word shapes that are
	// NOT table declarations and must keep falling to default:. Each exclusion
	// is a statement a supported dialect actually writes:
	//
	//	CREATE TYPE IdList AS TABLE (...)      T-SQL table TYPE (type x as)
	//	CREATE STATISTICS s ON table_x (...)   T-SQL/PG statistics (stat x on)
	//	CREATE SCHEMA s CREATE TABLE a (...)   the SQL-standard element list,
	//	                                       a separate open gap ADR 0041
	//	                                       already records (schema s create)
	//
	// TABLESPACE is excluded by the word boundary alone ("table" followed by
	// 's' is not \btable\b), the same guard that does most of the work in
	// reRunOnStatementHead.
	reTableShapedHead = regexp.MustCompile(`(?is)^create\s+(?:\w+\s+){0,2}?table\b`)

	// reSessionScopedTable recognizes a TEMPORARY table declared by KEYWORD —
	// PostgreSQL's and MySQL's TEMP/TEMPORARY, with PostgreSQL's optional
	// GLOBAL/LOCAL qualifier (ADR 0043). The name is captured because this
	// branch matches a grammar whose name POSITION it knows: right after
	// TABLE, past an optional IF NOT EXISTS. It is optional so a form that
	// puts the name somewhere else yields an empty Name rather than a guess.
	//
	// ^-anchored, like every other head regex in this file: a nested CREATE
	// TEMPORARY TABLE inside a routine body is legitimate body CONTENT (real
	// Pagila and Sakila procedures contain one), and split() keeps it inside
	// its enclosing statement, so this never sees it.
	reSessionScopedTable = regexp.MustCompile(`(?is)^create\s+(?:global\s+|local\s+)?(?:temp|temporary)\s+table\s+(?:if\s+not\s+exists\s+)?("?[\w".]+"?)?`)

	// reHashPrefixedTable recognizes T-SQL's NAME-prefixed temporary table,
	// "CREATE TABLE #Local (...)" / "##Global (...)". Consulted ONLY when the
	// dialect datum HashPrefixedTempTables says this dialect spells temporary
	// tables that way — '#' opens a line comment in MySQL and is a perfectly
	// legal quoted identifier character in PostgreSQL.
	//
	// It is a separate regex rather than a widening of reCreateTable's name
	// class: widening that class would make '#'-named tables ORDINARY tables in
	// every dialect, which is the opposite of what T-SQL means by one.
	reHashPrefixedTable = regexp.MustCompile(`(?is)^create\s+table\s+(?:if\s+not\s+exists\s+)?("?#{1,2}[\w".]*"?)`)
)

// isRoutineHead reports whether accumulated statement text is a CREATE
// FUNCTION/PROCEDURE/TRIGGER head. Shared with split() ON PURPOSE (intentional
// seam): split() consults it — only for a dialect with
// RoutineBodyEndsAtBatchSeparator — to decide whether an internal ';' is a body
// separator (suppress) or the statement terminator (flush). Head-recognition,
// NOT block counting: it never inspects BEGIN/END. Do NOT "clean up" this seam
// by moving these regexes out of reach — the T-SQL de-truncation depends on it
// (ADR 0027).
func isRoutineHead(text string) bool {
	return reRoutine.MatchString(text) || reTrigger.MatchString(text)
}

// apply classifies one statement and mutates the schema. Anything outside the
// declared subset (INSERT/UPDATE/DO/GRANT/COMMENT/CREATE TYPE/…) is skipped.
//
// Unit I rework: this used to guard T-SQL GO-batched routine/trigger bodies
// with an inRoutineBody flag that matched BEGIN/END as raw text. That guard
// was insound (matched BEGIN/END inside string literals, was not
// depth-counted so nested BEGIN...END closed it early, and was never reset
// between files — a stuck-open guard from one file's unterminated body could
// swallow a LATER file's real tables). It has been removed. The documented
// consequence: a T-SQL GO-batched procedure/trigger body containing a
// CREATE TABLE-shaped fragment may now surface as a spurious top-level
// table — a disclosed, rare limit (see docs/decisions and the sqlddl package
// doc), not silent corruption. MySQL routine bodies wrapped by "DELIMITER
// //" ... "DELIMITER ;" remain correctly handled: split()'s DELIMITER
// tracking keeps the whole body as ONE statement, captured by the
// reRoutine/reTrigger head regex directly, so no body fragment is ever
// reduced as its own statement in that case.
// It returns whether the dispatch RECOGNIZED the statement. Every delimited
// caller ignores that (an unrecognized statement kind is a declared skip, ADR
// 0034 §2.4); the run-on residual path (applyCreateTable) does not: a statement
// the reducer had to FIND rather than receive from a delimiter is recorded on
// Schema.Unreduced when nothing recognizes it, so a recovered run-on can never
// leave a silent residue behind (ADR 0041).
func (b *builder) apply(file string, st stmt) bool {
	pos := db.Pos{File: file, Line: st.line}
	head := strings.ToLower(strings.TrimSpace(st.text))
	// The single funnel every statement passes through, so the census's Total
	// and its Accounted counts are always the same kind of quantity. The run-on
	// residual path re-enters here, which is exactly right: a statement the
	// reducer had to FIND is still a statement, and it gets its own count.
	b.countStatement(file)
	switch {
	case reCreateTable.MatchString(st.text):
		b.applyCreateTable(file, st)
	case reCreateTablePartitionOf.MatchString(st.text):
		// PostgreSQL's partition CHILD. Before partition-capture this
		// statement matched NO branch at all and fell through to default:,
		// so the entire table disappeared from the model without a trace —
		// the one failure mode ADR 0034 exists to prevent.
		b.applyCreateTablePartitionOf(file, st)
	case b.dialect.PartitionSchemeOnClause && rePartitionScheme.MatchString(st.text):
		m := rePartitionScheme.FindStringSubmatch(st.text)
		b.partSchemeFunc[strings.ToLower(normalizeName(m[1]))] = strings.ToLower(normalizeName(m[2]))
	case b.dialect.PartitionSchemeOnClause && rePartitionFunction.MatchString(st.text):
		m := rePartitionFunction.FindStringSubmatch(st.text)
		b.partFuncStrategy[strings.ToLower(normalizeName(m[1]))] = strings.ToLower(m[2])
	case reCreateSequence.MatchString(st.text):
		// A DECLARED, RECOGNIZED skip (ADR 0034 §2.4) that happens to be worth
		// REMEMBERING: a sequence declares no column, key or index of any
		// table, so recording it as incompleteness would be a false demotion
		// and recording it as withheld would report a scoping decision codefit
		// never had to make. Only its NAME is kept, reducer-internally, so the
		// ALTER TABLE pg_dump writes for it is not mistaken for a table
		// (ADR 0045).
		b.nonTableRelations[b.tableKey(parseIdent(reCreateSequence.FindStringSubmatch(st.text)[1]))] = true
	case strings.HasPrefix(head, "alter table"):
		b.applyAlterTable(file, st)
	case reDataOrPermissionHead.MatchString(st.text):
		// A statement that DECLARES NO SCHEMA — data (INSERT/UPDATE/DELETE/
		// MERGE/TRUNCATE) or permissions (GRANT/REVOKE). It was already skipped
		// before this branch existed, by falling through to default:, and it is
		// still skipped now; the ONLY thing that changed is that the skip is
		// recorded as a POSITIVE recognition instead of vanishing.
		//
		// This branch exists for one reason, and inverting it would defeat the
		// change entirely: state "declares no schema" MUST come from an
		// enumerated head shape, NEVER from default:. default: is the residual
		// bucket — it also swallows CREATE DOMAIN, COMMENT ON, PRAGMA, a
		// truncated file and a dialect nobody has read yet — so reading it as
		// "declares no schema" would relabel real blindness as a benign fact,
		// which is worse than the silence it replaced. Because the recognition
		// is positive, this enumeration can only ever REDUCE noise: a DML form
		// nobody listed here stays unaccounted and keeps reporting as blindness.
		b.account(file, db.OutcomeDeclaresNoSchema)
		return false
	case reCreateIndex.MatchString(st.text):
		b.applyCreateIndex(file, st)
	case reCreateColumnstoreIndex.MatchString(st.text):
		b.applyCreateColumnstoreIndex(file, st)
	case reView.MatchString(st.text):
		viewName := parseIdent(reView.FindStringSubmatch(st.text)[1])
		name := viewName.shown
		// Same registration as reCreateSequence above, and for the same
		// statement: pg_dump writes "ALTER TABLE public.<view> OWNER TO <role>"
		// for every view it dumps. Measured on the vendored Pagila corpus,
		// where 8 of the 21 phantom tables were views (actor_info,
		// customer_list, film_list, …) — the same mechanism as the sequences,
		// at the same call site (ADR 0045).
		b.nonTableRelations[b.tableKey(viewName)] = true
		b.views = append(b.views, db.View{Name: name, Pos: pos, Body: viewBody(st)})
	case reRoutine.MatchString(st.text):
		b.procs = append(b.procs, db.Procedure{Name: routineName(reRoutine.FindStringSubmatch(st.text)[1]), Pos: pos, Body: routineBody(st)})
	case reTrigger.MatchString(st.text):
		m := reTrigger.FindStringSubmatch(st.text)
		trig := db.Trigger{Name: normalizeName(m[1]), Pos: pos, Table: normalizeName(m[2]), Body: b.triggerBody(st)}
		if fm := reTriggerExecutes.FindStringSubmatch(st.text); fm != nil {
			trig.ExecutesFunction = normalizeName(fm[1])
		}
		b.trigs = append(b.trigs, trig)
	case reDropTable.MatchString(st.text):
		b.applyDropTable(parseIdent(reDropTable.FindStringSubmatch(st.text)[1]), st.text, pos)
	case reDropIndex.MatchString(st.text):
		// A standalone DROP INDEX. It used to reach default: and vanish, so
		// the model kept an index the database no longer had (ADR 0094).
		b.applyDropIndex(file, st)
	case reAlterIndexRename.MatchString(st.text):
		b.applyAlterIndexRename(st)
	case reAlterIndexRenameHead.MatchString(st.text):
		// An ALTER INDEX … RENAME whose names the precise form cannot read
		// (a quoted name with a space, say): no recorded name can be trusted
		// to still be the right one, so every one is forgotten (ADR 0094).
		b.forgetAllNames()
	case reRenameTable.MatchString(st.text):
		b.applyRenameTable(st)
	case reSpRename.MatchString(st.text):
		b.applySpRename(st)
	case reIndexShapedHead.MatchString(st.text):
		// A genuinely UNRECOGNIZED CREATE INDEX form: it announces itself as
		// a CREATE INDEX statement but neither reCreateIndex nor
		// reCreateColumnstoreIndex's grammar has a branch for it (PostgreSQL's
		// ON ONLY, a standalone FULLTEXT/SPATIAL/XML/PRIMARY XML form, or
		// T-SQL's CREATE NONCLUSTERED COLUMNSTORE INDEX, which carries an
		// explicit column list unlike its CLUSTERED counterpart). Per ADR
		// 0034 SS2.4, this is NOT a declared skip: the dispatch genuinely
		// does not know whether it declares an index, so it must mark the
		// table unproven instead of vanishing silently.
		b.markUnrecognizedIndexShape(file, st)
	case b.sessionScopedTableName(st.text) != nil:
		// A TEMPORARY table: READ correctly and deliberately NOT modeled (ADR
		// 0043). It sits before the table-shaped-head floor because it is the
		// more specific recognition of the two — the floor would otherwise
		// report a statement codefit understood perfectly as one it could not
		// reduce.
		b.withholdSessionScopedTable(file, st)
	case reTableShapedHead.MatchString(st.text):
		// A genuinely UNRECOGNIZED CREATE ... TABLE form: it announces itself
		// as a table declaration but no table branch above has a grammar for
		// it (PostgreSQL's FOREIGN TABLE, a CREATE TABLE ... AS SELECT, a name
		// outside the reducer's identifier class, a dialect keyword nobody has
		// read yet). Per ADR 0034 §2.4 this is NOT a declared skip: the
		// dispatch does not know whether it declares columns, a key or an
		// index, so it must be recorded rather than vanish.
		//
		// LAST among the table branches on purpose (ADR 0043): it matches a
		// superset of every one of them, so any earlier placement would swallow
		// the ordinary form, IF NOT EXISTS, PARTITION OF and UNLOGGED alike.
		b.declareUnrecognizedTableShape(file, st)
	default:
		// out of the declared subset (INSERT/UPDATE/DO/GRANT/COMMENT/CREATE
		// TYPE/…) — skipped on purpose. These statement KINDS are never
		// table-structure-affecting at all, so recording them would be
		// noise, not honesty (ADR 0034 SS2.4;
		// TestSQLDDL_OutOfSubsetStatement_RecordsNothing locks this).
		return false
	}
	return true
}

// viewBody builds a View's Body. A CREATE VIEW definition is a single SELECT
// statement and cannot legally contain a top-level ';' in any of the three
// supported dialects — there is nothing to truncate, so it is unconditionally
// Complete (spec RF-03.6 §4: "view bodies are unaffected by the T-SQL
// partial-capture limit").
func viewBody(st stmt) db.Body {
	return db.Body{Text: st.text, Complete: true}
}

// routineBody builds a Procedure/Trigger's Body and derives Complete from
// TOKENIZER STATE ONLY (architecture/tsql-body-truncation-limit, binding
// condition 1) — the terminator kind that flushed the statement and whether a
// dollar-quoted block was consumed while scanning it (both exposed by
// split.go's stmt, computed there for free, never re-derived here).
//
// It is DELIBERATELY FORBIDDEN to derive completeness by re-scanning the body
// text for BEGIN/END. That is exactly the guard ADR 0022 REMOVED from this
// package (design §67-77 / apply()'s own doc comment above): it matched
// BEGIN/END inside string literals, was not depth-counted, and was never
// reset between files — an unsound guard one level below this one would
// reintroduce precisely that failure mode here, on the very flag this
// package's own history proved cannot be gotten right that way.
//
// The rule, conservative by design (a false "partial" only downgrades a rule
// to surface — safe; a false "complete" would fabricate a wrong affirmation
// — unsafe):
//
//	Complete := (st.term != termSemicolon) || st.quotedBlockSeen
//
// A dollar-quoted block (PostgreSQL) swallows every internal ';' inside it,
// so a body that contains one is trustworthy even though the OUTER statement
// still ends on an ordinary ';' (the real one, after the $$ block closed). A
// MySQL DELIMITER-wrapped body never sees termSemicolon at all (its
// terminator is the active custom delimiter). T-SQL has neither mechanism: a
// multi-statement BEGIN...END body is cut at the FIRST internal ';', which is
// termSemicolon with no quoted block seen — Complete=false, Note explains why.
// A single-statement body with NO internal ';' at all flushes at GO/EOF
// (termGoBreak/termEOF) — Complete=true, nothing was cut.
func routineBody(st stmt) db.Body {
	complete := st.term != termSemicolon || st.quotedBlockSeen
	b := db.Body{Text: st.text, Complete: complete}
	if !complete {
		b.Note = "body may be truncated: this dialect has no statement-separator " +
			"escape in effect here (no dollar-quoting, no active DELIMITER), so " +
			"the tokenizer stopped at the body's first internal ';' — only the " +
			"text up to and including that ';' was captured; any statements " +
			"after it are not represented"
	}
	return b
}

// triggerBody builds a Trigger's Body, consulting the per-dialect DATUM
// dialect.TriggerHasInlineBody (Phase 2.2, Unit A2,
// architecture/pg-trigger-body-link) instead of branching on dialect.Name —
// the same DATA-not-code architecture ADR 0022 already established for every
// other per-dialect fact in this package.
//
// PostgreSQL triggers carry NO inline body at all: "CREATE TRIGGER x ... FOR
// EACH ROW EXECUTE FUNCTION fn();" is a WIRE from an event to a function, not
// a body — the logic lives in fn(), captured separately as a Procedure with
// its own (independently derived) Body. Applying routineBody's "Complete :=
// term != termSemicolon || quotedBlockSeen" formula to a PG trigger produces
// a FALSE incomplete: the statement was never truncated, it simply had
// nothing to truncate. This was discovered against the real Pagila fixture
// during Unit A (see apply-progress) and is what Unit A2 repairs: Condition 1
// of architecture/pg-trigger-body-link — "the Complete flag must TELL THE
// TRUTH" — is non-negotiable and binds here.
//
// TriggerHasInlineBody=false short-circuits straight to Complete=true with an
// explanatory Note pointing at Trigger.ExecutesFunction. TriggerHasInlineBody
// =true (MySQL, T-SQL) falls through to the UNCHANGED routineBody derivation
// — this is the regression lock: MySQL-no-DELIMITER and T-SQL multi-statement
// triggers keep their existing Complete=false behavior exactly as before this
// unit.
func (b *builder) triggerBody(st stmt) db.Body {
	if !b.dialect.TriggerHasInlineBody {
		return db.Body{
			Text:     st.text,
			Complete: true,
			Note: "this dialect's triggers carry no inline body — the statement " +
				"only wires an event to a function/procedure; see " +
				"Trigger.ExecutesFunction for the executed routine, whose own " +
				"Body carries the logic",
		}
	}
	return routineBody(st)
}

// getTable returns the named table, creating it if this is the first
// statement to reference it, and reports whether it was JUST created (true)
// or already existed (false) — callers that can reference a table BEFORE any
// CREATE TABLE for it (applyAlterTable, applyCreateIndex) use this to detect
// a PHANTOM creation (F4, 4R ledger obs #1282) and record it; applyCreateTable
// itself ignores the bool, since a table it creates is by definition
// genuinely declared. pos anchors a NEWLY created table only — an
// already-registered table keeps whatever position its FIRST reference gave
// it (F1, 4R risk/reliability/resilience lens, corroborated + verified: this
// reducer used to never set Table.Pos at all, so every unproven table's
// routed surface item anchored on file:line "":0 — identical for every
// unproven table in a project, collapsing their baseline fingerprints into
// one. Matches the Prisma provider's own construction site
// (prismaschema.go:145), which has always set Pos).
//
// The table is registered under its declared spelling (Table.Name) and keyed by
// the dialect's case rule (ADR 0095), so a later reference in another case
// finds it and two tables the database keeps apart stay apart. text is the
// statement that put the table in the model, kept for a mark on the table as a
// whole.
func (b *builder) getTable(name ident, text string, pos db.Pos) (*db.Table, bool) {
	key := b.tableKey(name)
	t := b.tables[key]
	created := t == nil
	if created {
		// Complete starts true (N1, design §1-D1b): db.Table.Complete's zero
		// value is false (fail-closed), so every construction site must set
		// it explicitly or the whole DB dimension mutes itself on this
		// provider. A table is demoted to Complete=false only when a later
		// statement affecting it cannot be reduced (MarkUnproven). This
		// default is UNCHANGED by F4 — F4's fix is applied selectively, at
		// the two call sites that can create a table this way, never by
		// flipping this default (that IS the N1 trap and would mute the
		// whole dimension).
		t = &db.Table{Name: name.shown, Pos: pos, Complete: true}
		b.tables[key] = t
		b.order = append(b.order, key)
		b.namesOf(t).decl = text
	}
	return t, created
}

// referencedTable resolves the table a statement that REFERENCES a table
// (ALTER TABLE, CREATE INDEX … ON) acts on, and reports whether the statement
// goes on. It is the one place such a statement can materialize a table:
//
//   - a relation this parse read as a sequence or a view (ADR 0045): nothing,
//     the statement is not about a table;
//   - a spelling that may name several tables (ADR 0095): every one of them is
//     marked and the statement is applied to none;
//   - the table it names, or — when it names none — a table created here and
//     marked ReasonTableNeverDeclared (F4, 4R ledger obs #1282): no CREATE
//     TABLE declared it, and an absence-based rule must not affirm over it.
//
// The guard against materializing a non-table is driven by POSITIVE EVIDENCE
// (codefit read the CREATE SEQUENCE / CREATE VIEW itself), never by the action
// being harmless, and it only ever declines to CREATE an entry: a name already
// known as a TABLE takes the ordinary path untouched, which is what makes it
// safe under normalizeName's schema-qualifier stripping.
func (b *builder) referencedTable(name ident, text string, pos db.Pos) (*db.Table, bool) {
	l := b.lookupTable(name)
	switch {
	case l.nonTable:
		return nil, false
	case len(l.ambiguous) > 0:
		markAmbiguous(l.ambiguous, text, pos)
		return nil, false
	case l.t != nil:
		return l.t, true
	}
	t, _ := b.getTable(name, text, pos)
	t.MarkUnproven(db.ReasonTableNeverDeclared, text, pos)
	return t, true
}

// applyDropTable removes the table a DROP TABLE names. One it may name among
// several is not removed: every candidate is marked (ADR 0095).
func (b *builder) applyDropTable(name ident, text string, pos db.Pos) {
	l := b.lookupTable(name)
	switch {
	case len(l.ambiguous) > 0:
		markAmbiguous(l.ambiguous, text, pos)
	case l.t != nil:
		b.dropTable(b.keyOf(l.t))
	}
}

func (b *builder) dropTable(key string) {
	t, ok := b.tables[key]
	if !ok {
		return
	}
	delete(b.names, t)
	delete(b.tables, key)
	kept := b.order[:0]
	for _, n := range b.order {
		if n != key {
			kept = append(kept, n)
		}
	}
	b.order = kept
}

// applyCreateTable reduces a CREATE TABLE statement, first separating any
// RUN-ON statement glued to its tail (ADR 0041).
//
// Two CREATE TABLE statements written with no ';' and no batch separator
// between them are valid T-SQL (and accepted by every client that just forwards
// the batch). split() cannot see the boundary — it is not lexical — so the
// whole run is one stmt, and before this the reducer read the FIRST table and
// discarded the rest with no trace at all: no Unreduced entry, no Note, the
// host still StructureProven. That is the exact blindness-without-trace ADR
// 0034 exists to prevent, and it is measurable: a public warehouse script
// declaring 7 tables reduced to 1.
//
// The boundary is DERIVED, not guessed: balancedParen already computes where
// the table's body ends, and firstTopLevelStatementHead then looks for a
// keyword that cannot legally appear after it. When one is found the statement
// is CUT there — the host keeps everything before the cut (its own tail
// options), and the remainder is dispatched as a statement in its own right,
// recursively, so a run of N tables recovers all N.
func (b *builder) applyCreateTable(file string, st stmt) {
	host, residual, isRunOn := cutRunOn(st)
	b.reduceCreateTable(file, host)
	if !isRunOn {
		return
	}
	if !b.apply(file, residual) {
		// The residual IS a statement (it starts with CREATE/ALTER/DROP) but
		// no dispatch branch reduces it. Unlike a delimited statement of an
		// out-of-subset KIND, this one was found by a boundary rule, so
		// silence is not available: it goes to the schema-level abstention
		// floor verbatim, reaching the agent through the per-scan inventory
		// (sensors/db.Result.Note). Recording it on the HOST table instead
		// was rejected — the host's own body was read in full from a balanced
		// paren, and demoting it would be the false demotion ADR 0034 §2.4
		// warns about.
		b.unreduced = append(b.unreduced, db.Unreduced{
			Text: residual.text,
			Pos:  db.Pos{File: file, Line: residual.line},
		})
	}
}

// cutRunOn separates a CREATE TABLE statement from a statement run onto its
// tail. It returns the host statement (truncated at the boundary), the residual
// statement, and whether a boundary was found at all. When no boundary is
// found, host is st unchanged — the overwhelmingly common case, and the one
// every existing fixture and golden exercises.
//
// Termination: the boundary always lies strictly after the host's body, so
// residual is strictly shorter than st.text and the recursion through
// applyCreateTable cannot loop.
func cutRunOn(st stmt) (host, residual stmt, ok bool) {
	loc := reCreateTable.FindStringSubmatchIndex(st.text)
	if loc == nil {
		return st, stmt{}, false
	}
	inner, innerStart, balanced := balancedParen(st.text, loc[1]-1)
	if !balanced {
		// The body itself could not be read, so there is no trustworthy
		// place to cut. reduceCreateTable records the whole statement under
		// ReasonMalformedTableBody, which already declares the loss.
		return st, stmt{}, false
	}
	tailStart := innerStart + len(inner) + 1
	if tailStart >= len(st.text) {
		return st, stmt{}, false
	}
	off := firstTopLevelStatementHead(st.text[tailStart:])
	if off < 0 {
		return st, stmt{}, false
	}
	cut := tailStart + off
	host = st
	host.text = strings.TrimRight(st.text[:cut], " \t\r\n")
	residual = stmt{
		text: strings.TrimSpace(st.text[cut:]),
		// The residual reports ITS OWN line. Newlines are counted over the
		// TOKENIZED text, exactly as the column-item loop below already does:
		// a block comment's interior newlines are absent from it, so a
		// statement preceded by a multi-line block comment INSIDE the same
		// run can under-report its line. That is the pre-existing convention
		// of this reducer, not something this cut introduces.
		line:            st.line + strings.Count(st.text[:cut], "\n"),
		term:            st.term,
		quotedBlockSeen: st.quotedBlockSeen,
	}
	return host, residual, true
}

// firstTopLevelStatementHead returns the byte offset of the first
// reRunOnStatementHead match in tail that sits at paren depth 0, outside a
// single-quoted string literal AND outside a canonical "..."-quoted identifier
// — or -1 when there is none.
//
// The three exclusions are the FABRICATION guard, and each one is a real shape:
// MySQL writes table options as COMMENT='...' (a keyword inside a string),
// T-SQL writes filegroups as ON [name] which split() re-emits as ON "name" (a
// keyword inside an identifier), and both PostgreSQL and T-SQL write storage
// options as WITH (...) (a keyword at depth > 0). Cutting at any of those would
// invent a table the DDL never declares — strictly worse than the silent loss
// this rule replaces.
//
// It is a separate walk from firstTopLevelMatch, not a widening of it:
// firstTopLevelMatch is consulted by partitioning over text it must read
// byte-identically to before, and it does not track identifier quoting.
func firstTopLevelStatementHead(tail string) int {
	topLevel := topLevelBytes(tail)
	for _, m := range reRunOnStatementHead.FindAllStringIndex(tail, -1) {
		if m[0] < len(topLevel) && topLevel[m[0]] {
			return m[0]
		}
	}
	return -1
}

// topLevelBytes marks every byte of s that sits at paren depth 0, outside a
// single-quoted string literal AND outside a canonical "..."-quoted identifier.
// The delimiters themselves ('"()) are marked false, which costs nothing: no
// keyword match ever starts on one.
//
// It is the shared FABRICATION guard of this file's text walks (ADR 0041 §2.3),
// and each of the three exclusions is a shape a dialect actually writes: MySQL
// puts keywords inside COMMENT='...' strings, T-SQL writes filegroups as ON
// [name] which split() re-emits as ON "name", and both PostgreSQL and T-SQL
// write storage options as WITH (...). Reading a keyword out of any of those
// would invent structure the DDL never declares.
//
// It stays a SEPARATE walk from firstTopLevelMatch, which partitioning consults
// over text it must keep reading byte-identically and which does not track
// identifier quoting.
func topLevelBytes(s string) []bool {
	depth := 0
	inStr, inIdent := false, false
	topLevel := make([]bool, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\'' {
				inStr = false
			}
		case inIdent:
			if c == '"' {
				inIdent = false
			}
		case c == '\'':
			inStr = true
		case c == '"':
			inIdent = true
		case c == '(':
			depth++
		case c == ')':
			depth--
		default:
			topLevel[i] = depth == 0
		}
	}
	return topLevel
}

// maskNonTopLevel returns s with every byte topLevelBytes rejects replaced by a
// space. Offsets and length are preserved, so a match found in the masked text
// indexes the original.
//
// It exists so a keyword SCAN cannot read syntax out of data: without it,
// `b INT DEFAULT 0 COMMENT 'PRIMARY KEY (a, b)'` declares a primary key on b,
// and `b INT COMMENT 'NOT NULL'` reports b as non-nullable — fabrications of
// the ADR 0034 §2.6 class, invisible to the completeness contract because
// nothing was dropped.
func maskNonTopLevel(s string) string {
	top := topLevelBytes(s)
	out := []byte(s)
	for i := range out {
		if !top[i] {
			out[i] = ' '
		}
	}
	return string(out)
}

// reduceCreateTable reduces ONE CREATE TABLE statement — the statement
// applyCreateTable hands it after any run-on residual has been cut away.
func (b *builder) reduceCreateTable(file string, st stmt) {
	loc := reCreateTable.FindStringSubmatchIndex(st.text)
	name := parseIdent(st.text[loc[4]:loc[5]])
	ifNotExists := loc[2] != -1
	// A declaration matches an existing table only under the same key: under
	// a setting-dependent rule two declarations differing in case are two
	// tables (ADR 0095).
	if existing, exists := b.tables[b.tableKey(name)]; exists {
		// AJUSTE 1: an existing table + explicit IF NOT EXISTS → skip the
		// WHOLE statement silently. The first CREATE wins; no Frankenstein
		// merge. This IS a declared, recognized skip (ADR 0018): the SQL
		// itself says "only create if absent", so discarding the second
		// declaration is genuinely safe.
		//
		// F3 (4R ledger, obs #1282): WITHOUT "IF NOT EXISTS", a second
		// CREATE TABLE for the same normalized name is NOT a declared skip —
		// it is a genuine anomaly (most commonly normalizeName stripping a
		// schema qualifier so two DIFFERENT tables, e.g. public.users and
		// audit.users, collapse into one name) whose real columns/
		// constraints are silently discarded. That is unproven structure,
		// recorded on the SURVIVING table so an absence-based rule does not
		// affirm over data it never actually saw completely.
		if !ifNotExists {
			existing.MarkUnproven(db.ReasonUnreducedTableStatement, st.text, db.Pos{File: file, Line: st.line})
			return
		}
		// The skip above is CORRECT, and it is also the second of the two
		// branches in this reducer that understood a statement completely and
		// then returned leaving no trace. The table this statement declares IS
		// in the model — the earlier CREATE put it there — so the right answer
		// was to add nothing, and the census is where that positive fact is
		// recorded (db.OutcomeAlreadySatisfied). Without it, a migration whose
		// every statement is a guarded re-declaration is indistinguishable from
		// one codefit could not read at all.
		b.account(file, db.OutcomeAlreadySatisfied)
		return
	}
	openIdx := loc[1] - 1 // the '(' the regex ended on
	inner, innerStart, ok := balancedParen(st.text, openIdx)
	if !ok {
		// malformed body: still register the table, no columns, and record
		// the drop (D2 site 3, design §2) — the parser could not read this
		// table's constraint set at all.
		t, _ := b.getTable(name, st.text, db.Pos{File: file, Line: st.line})
		t.MarkUnproven(db.ReasonMalformedTableBody, st.text, db.Pos{File: file, Line: st.line})
		return
	}
	t, _ := b.getTable(name, st.text, db.Pos{File: file, Line: st.line})
	b.body, b.bodyPending = t, nil
	for _, p := range splitTopLevelParts(inner) {
		// p.textOff(), never p.off: the comma boundary sits before the newline
		// that precedes the item's own text (ADR 0045).
		line := st.line + strings.Count(st.text[:innerStart+p.textOff()], "\n")
		b.applyTableItem(t, p.text, db.Pos{File: file, Line: line})
	}
	pending := b.bodyPending
	b.body, b.bodyPending = nil, nil
	for _, resolve := range pending {
		resolve()
	}
	// Partitioning is declared in the TAIL — the text after the body's
	// matching ')' — in all three dialects, never inside the body. Reading
	// it can only ADD to the model: it never calls MarkUnproven, so a table
	// that is proven complete today stays proven after this slice (locked by
	// TestSQLDDL_PG_PartitionedParent_StaysComplete and, over every vendored
	// corpus, by TestSQLDDL_NoVendoredCorpusDeclaresPartitioning).
	closeIdx := innerStart + len(inner) // index of the body's matching ')'
	if closeIdx+1 <= len(st.text) {
		t.Partitioning = b.readPartitioning(st.text[closeIdx+1:])
	}
}

// readPartitioning reduces a CREATE TABLE's TAIL into db.Partitioning. tail is
// everything after the column-list body's matching ')'.
//
// It reads two grammars:
//
//	PARTITION BY <strategy> (<key>) [ (<partition definitions>) ]   PG + MySQL
//	ON <partition scheme> (<column>)                                T-SQL only
//
// Both are located with firstTopLevelMatch, NOT a bare regex search. That is
// load-bearing twice over: "PARTITION BY" is also WINDOW-FUNCTION syntax
// (OVER (PARTITION BY ...)), and either keyword can appear as ordinary text
// inside a quoted MySQL table COMMENT — firstTopLevelMatch ignores anything
// at paren depth > 0 or inside a single-quoted string, so neither can reach
// this reduction.
//
// It NEVER calls MarkUnproven. A partitioning clause declares no column, no
// primary key and no index, so failing to decompose one is not the kind of
// blindness db.Table.Complete measures; treating it as such would demote
// tables that are fully readable today and mute every absence-based DB rule
// across ordinary partitioned DDL. Partial reads are reported INSIDE
// db.Partitioning instead: Declaration always carries the source clause, and
// Strategy/Key stay empty rather than guessing.
func (b *builder) readPartitioning(tail string) db.Partitioning {
	if m := firstTopLevelMatch(tail, rePartitionBy); m != nil {
		return partitionByClause(tail, m[0], m[1])
	}
	if b.dialect.PartitionSchemeOnClause {
		if m := firstTopLevelMatch(tail, rePartitionSchemeOn); m != nil {
			return b.partitionSchemeClause(tail, m)
		}
	}
	return db.Partitioning{}
}

// partitionByClause reduces "PARTITION BY <strategy> (<key>) ..." starting at
// tail[start:], with kwEnd the offset just past the "BY".
//
// The Declaration runs from the PARTITION keyword to the END of the
// statement, deliberately: MySQL's partition-definition list and MySQL's
// SUBPARTITION BY clause both belong to the partitioning declaration and
// neither can be delimited by the key's closing paren. The cost is that a
// clause a dialect allows AFTER partitioning (PostgreSQL's TABLESPACE) is
// included too. That is the right trade for a field whose purpose is to let
// an agent READ THE SOURCE when the structured fields abstain: a Declaration
// with one extra clause is still the truth, while one cut short would hide
// the subpartitioning that explains the table.
func partitionByClause(tail string, start, kwEnd int) db.Partitioning {
	p := db.Partitioning{Declaration: strings.TrimSpace(tail[start:])}
	open := strings.IndexByte(tail[kwEnd:], '(')
	if open < 0 {
		// No key list at all (malformed, or a form this reducer does not
		// know). The declaration stands; nothing is invented from it.
		return p
	}
	p.Strategy = partitionStrategyWord(tail[kwEnd : kwEnd+open])
	if inner, _, ok := balancedParen(tail, kwEnd+open); ok {
		p.Key = partitionKeyColumns(inner)
	}
	return p
}

// partitionSchemeClause reduces T-SQL's "ON <scheme> (<column>)" table-tail
// clause. m is rePartitionSchemeOn's submatch index slice: m[2:4] is the
// scheme name and m[1] is just past the '(' that opened the column list.
//
// The strategy is resolved through the scheme's own CREATE PARTITION
// FUNCTION when the parsed DDL contained one, and left EMPTY otherwise — it
// is never defaulted to "range" merely because that is T-SQL's only
// partition-function strategy word. An unresolvable scheme is a scheme
// declared in a file this scan did not read, and codefit reports what it
// read.
func (b *builder) partitionSchemeClause(tail string, m []int) db.Partitioning {
	scheme := normalizeName(tail[m[2]:m[3]])
	p := db.Partitioning{Scheme: scheme}
	inner, _, ok := balancedParen(tail, m[1]-1)
	if !ok {
		return db.Partitioning{}
	}
	p.Declaration = strings.TrimSpace(tail[m[0] : m[1]+len(inner)])
	p.Key = partitionKeyColumns(inner)
	if fn, found := b.partSchemeFunc[strings.ToLower(scheme)]; found {
		p.Strategy = b.partFuncStrategy[fn]
	}
	return p
}

// applyCreateTablePartitionOf reduces PostgreSQL's partition CHILD statement,
// "CREATE TABLE <child> PARTITION OF <parent> FOR VALUES ... | DEFAULT".
//
// The child is registered as ITS OWN TABLE — it is one, with its own storage
// and its own indexes — carrying a back-reference to its parent, and is then
// marked UNPROVEN. That statement declares the child's partition bounds and
// nothing else: its columns, primary key and constraints are all inherited
// from the parent and appear nowhere in it. Registering it as a complete
// table with zero columns would hand DB-050 a table that "declares no primary
// key" — a false affirmation over a key the parent declares. Leaving it out
// of the model, which is what happened before this slice, silently deleted a
// real table instead.
func (b *builder) applyCreateTablePartitionOf(file string, st stmt) {
	m := reCreateTablePartitionOf.FindStringSubmatch(st.text)
	pos := db.Pos{File: file, Line: st.line}
	t, _ := b.getTable(parseIdent(m[1]), st.text, pos)
	t.Partitioning = db.Partitioning{
		Declaration: partitionOfDeclaration(st.text),
		Of:          normalizeName(m[2]),
	}
	t.MarkUnproven(db.ReasonPartitionChildInheritsStructure, st.text, pos)
}

// partitionOfDeclaration returns the "PARTITION OF ..." clause of a partition
// child statement, verbatim from the source, or the whole statement if the
// keyword cannot be located (never an empty declaration).
func partitionOfDeclaration(text string) string {
	if m := firstTopLevelMatch(text, rePartitionOf); m != nil {
		return strings.TrimSpace(text[m[0]:])
	}
	return strings.TrimSpace(text)
}

// partitionStrategyWord normalizes the text between "PARTITION BY" and the
// key's '(' into the strategy word the SOURCE spells, lowercased and
// whitespace-collapsed: "RANGE" -> "range", "LINEAR HASH" -> "linear hash",
// "RANGE  COLUMNS" -> "range columns". codefit maintains no closed strategy
// vocabulary — whatever word the source used is what is reported.
//
// It returns EMPTY for anything that is not a run of plain words, e.g.
// MySQL's "KEY ALGORITHM=2": that is a form this reducer does not decompose,
// and reporting "key algorithm=2" as a strategy would be inventing a
// vocabulary word no dialect has. The Declaration still carries the clause,
// so the abstention is visible rather than silent.
func partitionStrategyWord(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isWord := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		isSpace := c == ' ' || c == '\t' || c == '\n' || c == '\r'
		if !isWord && !isSpace {
			return ""
		}
	}
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// partitionKeyColumns returns the partition key's plain COLUMN identifiers,
// or nil when the key is not a plain column list.
//
// FABRICATION GUARD. It deliberately does NOT reuse splitIdents, the
// reducer's ordinary column-list splitter: splitIdents cuts each part at its
// first space and strips a schema qualifier, so "YEAR(`sold_on`)" — a
// perfectly ordinary MySQL partition key — comes back as the single "column"
// `YEAR("sold_on")`, a name that exists in no table in the schema. A rule
// reading it would compare a partition key against column names and match
// nothing, or worse, report it to an agent as a real column. Table.Complete
// cannot catch that class at all: it measures DROPS, not FABRICATIONS (see
// its own doc, "BOUNDARY"). So an expression key yields nil here, and the
// caller reports the clause through Declaration instead.
func partitionKeyColumns(inner string) []string {
	parts := splitTopLevelParts(inner)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.TrimSpace(p.text)
		if !isPlainIdentifier(tok) {
			return nil
		}
		out = append(out, normalizeName(tok))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isPlainIdentifier reports whether s is a single bare or double-quoted SQL
// identifier — no function call, no operator, no qualifier, no whitespace.
// Quoting was already canonicalized to ANSI double quotes by split() before
// the reducer ever sees a statement, so one quote style is enough here.
func isPlainIdentifier(s string) bool {
	if s == "" {
		return false
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		inner := s[1 : len(s)-1]
		return inner != "" && !strings.ContainsAny(inner, `"`)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// firstTopLevelMatch returns re's first submatch-index slice whose match
// BEGINS at paren depth 0 and outside a single-quoted string, or nil.
//
// This is the guard that keeps query syntax out of the schema model. "OVER
// (PARTITION BY customer_id)" puts its PARTITION BY at paren depth 1, and a
// MySQL table COMMENT='partition by range' puts it inside a string literal;
// a bare regex search would reduce either one into a table's declared
// partitioning. Depth and string tracking follow the same convention as
// balancedParen and splitTopLevelParts elsewhere in this file.
func firstTopLevelMatch(s string, re *regexp.Regexp) []int {
	depth, inStr := 0, false
	topLevel := make([]bool, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\'' {
				inStr = false
			}
		case c == '\'':
			inStr = true
		case c == '(':
			depth++
		case c == ')':
			depth--
		default:
			topLevel[i] = depth == 0
		}
	}
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		if m[0] < len(topLevel) && topLevel[m[0]] {
			return m
		}
	}
	return nil
}

// applyTableItem parses one comma-separated item of a CREATE TABLE body: a table
// constraint or a column definition — first separating any TABLE-LEVEL key
// constraint that a MISSING COMMA glued to the end of a column definition
// (ADR 0042).
//
// splitTopLevelParts splits on commas, so a body written
//
//	Profit INT
//	PRIMARY KEY (Car_sid, Date_from)
//
// arrives here as ONE item. It starts with a column name, so the constraint used
// to read as that column's INLINE key: the declared composite key was replaced
// by a single-column one named after whichever column happened to precede it,
// and the table still reported StructureProven()==true. That is a FABRICATION of
// the ADR 0034 §2.6 class — the completeness contract cannot see it, because
// nothing is dropped.
//
// The cut is recursive (a body item may be missing more than one comma) and
// terminates: the residual starts AT the head, so on re-entry the head sits at
// offset 0 and cutMissingComma declines. Order is preserved — the host column is
// applied before its residual — matching applyCreateTable's run-on recursion.
func (b *builder) applyTableItem(t *db.Table, item string, pos db.Pos) {
	if host, residual, cut, ok := cutMissingComma(item); ok {
		b.applyTableItem(t, host, pos)
		// The residual reports ITS OWN line, counted from the item's TEXT — the
		// first non-whitespace byte — not from its raw start. pos already points
		// at that byte's line (part.textOff, ADR 0045); counting the leading
		// newlines again here would advance the residual one line per blank
		// line before the host, which is exactly what
		// TestSQLDDL_MissingCommaCut_ReportsTheConstraintsOwnLine caught.
		lead := len(item) - len(strings.TrimLeft(item, " \t\r\n"))
		b.applyTableItem(t, residual, db.Pos{File: pos.File, Line: pos.Line + strings.Count(item[lead:cut], "\n")})
		return
	}
	item = strings.TrimSpace(item)
	if bare, ok := leadingNamelessConstraint(item); ok {
		// `CONSTRAINT <kind> …` with no name (MySQL, MariaDB): read as the
		// same item without the word CONSTRAINT, its bare twin (ADR 0098),
		// whatever whitespace — a carriage return included — separates the
		// two words. The twin's own dispatch, the case below, sends PRIMARY
		// KEY, UNIQUE, FOREIGN KEY and CHECK here unnamed. A PRIMARY or
		// FOREIGN with no KEY after it is the one shape where it does not: it
		// reads a column named after the reserved word. The nameless spelling
		// is not read as that column — it falls to applyTableConstraint's
		// MarkUnproven floor, as it did before ADR 0098.
		b.applyTableConstraint(t, bare, ident{}, pos)
		return
	}
	up := strings.ToUpper(item)
	kw := leadingKeyword(item)
	switch {
	case kw == "CONSTRAINT":
		b.applyConstraintItem(t, item, pos)
	case strings.HasPrefix(up, "PRIMARY KEY"), strings.HasPrefix(up, "UNIQUE"),
		strings.HasPrefix(up, "FOREIGN KEY"), strings.HasPrefix(up, "CHECK"),
		strings.HasPrefix(up, "EXCLUDE"), strings.HasPrefix(up, "PARTITION"):
		b.applyTableConstraint(t, item, ident{}, pos)
	case (kw == "KEY" || kw == "INDEX" || kw == "FULLTEXT" || kw == "SPATIAL") && b.isInlineKeyIndexForm(item):
		// MySQL inline secondary-index shorthand: KEY name (cols), INDEX name
		// (cols), FULLTEXT KEY/INDEX (cols), SPATIAL KEY/INDEX (cols) — a
		// table CONSTRAINT/index line, never a column (Unit I, task I4b: this
		// previously mis-parsed as a phantom column literally named
		// "KEY"/"INDEX" and silently dropped the index). Unit I rework re-judge
		// fix: routing on a bare '(' anywhere in the item (hasParenColumnList)
		// was ALSO wrong — a column legitimately named key/index/fulltext/spatial
		// whose TYPE itself carries parens (`key varchar(255)`, `index int(11)`,
		// `key numeric(10,2)`, `key enum('a','b')`) has a '(' from the TYPE, not
		// from an index column list, and was misclassified as the index FORM —
		// dropping the column and fabricating a garbage index. The correct
		// discriminator (isInlineKeyIndexForm) looks at the TOKEN right after the
		// leading keyword: if its type-base is a known type in the dialect's
		// TypeMap, this is a column of that type, not an index. A real column
		// named `key`/`index` (backtick- or bracket-quoted, MySQL/T-SQL reserved
		// words) is unambiguous: quoting is canonicalized to a leading '"' by
		// split() before reduce.go ever sees it, so it never matches this bare,
		// unquoted leadingKeyword check either way.
		b.applyTableConstraint(t, item, ident{}, pos)
	default:
		b.applyColumn(t, item, pos)
	}
}

// cutMissingComma separates a CREATE TABLE body item at the head of a
// TABLE-LEVEL key constraint that a missing separating comma glued to the end of
// a column definition. It returns the host (everything before the head), the
// residual (the constraint), the cut offset within item, and whether a boundary
// was found at all. When none is found host is item unchanged — the
// overwhelmingly common case, and the one every existing fixture and golden
// exercises.
//
// The boundary is DECIDED by the grammar, not guessed. In PostgreSQL, MySQL and
// T-SQL alike a COLUMN constraint `PRIMARY KEY`/`UNIQUE` takes no bare
// parenthesized column list — every parenthesized continuation those dialects
// admit is keyword-introduced (`WITH (…)`, `INCLUDE (…)`, `USING INDEX
// TABLESPACE …`, T-SQL's `ON scheme (…)`) — and `FOREIGN KEY (…)` is not a
// column-constraint form at all (T-SQL's inline `FOREIGN KEY REFERENCES t (c)`
// always puts REFERENCES and a table name between the keyword and the paren).
// So `<column definition> <head> (` has exactly one legal reading: a missing
// comma. That is why this recovers rather than routing to the abstention floor —
// abstaining would demote a table whose structure is fully readable, and would
// mute every DW rule on the fact table of a star schema, the precise trade ADR
// 0041 rejected for the run-on case.
//
// Nothing is recovered on a guess: the residual is dispatched back through
// applyTableItem, so a constraint whose column list cannot actually be read
// falls to applyTableConstraint's existing MarkUnproven floor.
func cutMissingComma(item string) (host, residual string, cut int, ok bool) {
	lead := len(item) - len(strings.TrimLeft(item, " \t\r\n"))
	for _, off := range tableConstraintHeads(item) {
		// A named constraint's `CONSTRAINT <name>` preamble belongs to the
		// residual, not to the host column: without this walk the item
		// `b INT CONSTRAINT pk PRIMARY KEY (a, b)` would cut at PRIMARY,
		// leaving the name dangling on the column — and, worse, the PROPERLY
		// comma-separated item `CONSTRAINT pk PRIMARY KEY (a, b)` would be cut
		// at all, since its own head does not sit at offset 0.
		off = constraintPreambleStart(item, off)
		if off <= lead {
			// The item's OWN head. Not a boundary — and skipping past it
			// rather than giving up is what lets a run of several missing
			// commas recover every constraint in it.
			continue
		}
		return item[:off], item[off:], off, true
	}
	return item, "", 0, false
}

// constraintPreambleStart returns the offset of the `CONSTRAINT <name>` preamble
// immediately preceding off, or off when the two tokens before off are not one.
//
// The name may be absent (MySQL, MariaDB: `CONSTRAINT UNIQUE KEY (c)`): an
// unquoted CONSTRAINT directly before the head is the preamble too, so the
// nameless item `CONSTRAINT FOREIGN KEY (c) REFERENCES …` is not cut at its
// own kind keyword — which left a bare CONSTRAINT behind that marked the table
// — and `b INT CONSTRAINT PRIMARY KEY (a, b)` is cut before CONSTRAINT, exactly
// where its bare twin `b INT PRIMARY KEY (a, b)` is cut (ADR 0098). A head is
// always an unquoted keyword, and a quoted "CONSTRAINT" keeps its quote here,
// so this never reads a quoted name.
func constraintPreambleStart(item string, off int) int {
	head := strings.TrimRight(item[:off], " \t\r\n")
	nameStart := strings.LastIndexAny(head, " \t\r\n") + 1
	if nameStart == len(head) {
		return off
	}
	if strings.EqualFold(head[nameStart:], "CONSTRAINT") {
		return nameStart
	}
	if nameStart == 0 {
		return off
	}
	rest := strings.TrimRight(head[:nameStart-1], " \t\r\n")
	kwStart := strings.LastIndexAny(rest, " \t\r\n") + 1
	if !strings.EqualFold(rest[kwStart:], "CONSTRAINT") {
		return off
	}
	return kwStart
}

// tableItemToken is one TOP-LEVEL token of a CREATE TABLE body item: an
// uppercased bare word, or the literal "(" of a top-level parenthesized list.
// Single-quoted strings, "..."-quoted identifiers and whole parenthesized groups
// are opaque — they are emitted as a non-word placeholder so a head cannot be
// read out of data, and so a token sequence cannot silently span them.
type tableItemToken struct {
	text string
	off  int
	word bool
}

// topLevelTokens tokenizes s at paren depth 0. Tokenizing stops at an unbalanced
// '(' : past it the depth is unknown, so no further token can be trusted to be
// top level.
func topLevelTokens(s string) []tableItemToken {
	var out []tableItemToken
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case ' ', '\t', '\n', '\r', ',':
			i++
		case '\'', '"':
			j := i + 1
			for j < len(s) && s[j] != c {
				j++
			}
			out = append(out, tableItemToken{off: i})
			i = j + 1
		case '(':
			out = append(out, tableItemToken{text: "(", off: i})
			inner, innerStart, balanced := balancedParen(s, i)
			if !balanced {
				return out
			}
			i = innerStart + len(inner) + 1
		case ')':
			i++
		default:
			j := i
			for j < len(s) && !isTableItemTokenBreak(s[j]) {
				j++
			}
			out = append(out, tableItemToken{text: strings.ToUpper(s[i:j]), off: i, word: true})
			i = j
		}
	}
	return out
}

func isTableItemTokenBreak(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || c == '(' || c == ')' || c == '\'' || c == '"'
}

// tableConstraintHeads returns, in source order, the byte offset of every
// TABLE-LEVEL key constraint head in item. The caller decides which of them is a
// MISPLACED head (one strictly after the item's first token) and which is the
// item's own legitimate start.
func tableConstraintHeads(item string) []int {
	toks := topLevelTokens(item)
	var out []int
	for i, tk := range toks {
		if tk.word && isTableConstraintHead(toks[i:]) {
			out = append(out, tk.off)
		}
	}
	return out
}

// isTableConstraintHead reports whether toks BEGINS with a key-constraint head
// that can only be table-level, ending in the '(' that opens its column list.
//
// The parenthesis is required, and it is what makes each form decidable — an
// inline `PRIMARY KEY`, `UNIQUE`, `UNIQUE KEY` or (T-SQL) `FOREIGN KEY` is legal
// column syntax on its own, but none of them may be followed directly by a bare
// column list. The optional tokens are a CLOSED set for the same reason:
//
//   - CLUSTERED/NONCLUSTERED (T-SQL) can precede the list of a table-level key,
//     and cannot precede a bare '(' inline (there, WITH or ON always intervenes).
//   - a single index NAME is admitted only after KEY/INDEX/FOREIGN KEY, never
//     after a bare UNIQUE: PostgreSQL's inline `UNIQUE WITH (fillfactor = 70)`
//     is exactly the shape a one-identifier wildcard would mis-cut.
//
// Deliberately NOT covered, because each has a legal inline reading this rule
// cannot tell apart, or needs a discriminator it does not have: CHECK, EXCLUDE,
// MySQL's bare KEY/INDEX/FULLTEXT/SPATIAL shorthand (bare KEY is ALSO a legal
// inline column modifier meaning PRIMARY KEY), `PRIMARY KEY USING BTREE (…)`,
// `UNIQUE NULLS NOT DISTINCT (…)`, and a missing comma between two plain column
// definitions, which no keyword marks at all. They are declared as known limit
// (12) of dbcoverage.go and locked as characterization tests.
func isTableConstraintHead(toks []tableItemToken) bool {
	switch {
	case tokensAre(toks, "PRIMARY", "KEY"):
		return headEndsAtColumnList(toks[2:], true, false)
	case tokensAre(toks, "UNIQUE", "KEY"), tokensAre(toks, "UNIQUE", "INDEX"):
		return headEndsAtColumnList(toks[2:], false, true)
	case tokensAre(toks, "FOREIGN", "KEY"):
		return headEndsAtColumnList(toks[2:], false, true)
	case tokensAre(toks, "UNIQUE"):
		return headEndsAtColumnList(toks[1:], true, false)
	}
	return false
}

func tokensAre(toks []tableItemToken, words ...string) bool {
	if len(toks) < len(words) {
		return false
	}
	for i, w := range words {
		if !toks[i].word || toks[i].text != w {
			return false
		}
	}
	return true
}

// headEndsAtColumnList reports whether rest begins with the optional tokens the
// head admits, followed by the '(' of a column list.
func headEndsAtColumnList(rest []tableItemToken, allowClustered, allowName bool) bool {
	if allowClustered && len(rest) > 0 && rest[0].word &&
		(rest[0].text == "CLUSTERED" || rest[0].text == "NONCLUSTERED") {
		rest = rest[1:]
	}
	if allowName && len(rest) > 0 && rest[0].word && !reservedHeadContinuation[rest[0].text] {
		rest = rest[1:]
	}
	return len(rest) > 0 && rest[0].text == "("
}

// reservedHeadContinuation are the words that may follow a key-constraint
// keyword in a LEGAL inline reading, and can therefore never be the index name
// of a misplaced table-level constraint. It is consulted only where an index
// name is admitted at all (UNIQUE KEY/UNIQUE INDEX/FOREIGN KEY).
//
// CHECK and DEFAULT are the two entries a test can prove load-bearing, because
// they are the only legal inline continuations that are ONE word followed
// directly by a parenthesis: without them `id INT UNIQUE KEY CHECK (other > 0)`
// and `id INT UNIQUE KEY DEFAULT (0)` are cut, fabricating a unique index over
// whatever the parentheses contain (locked by
// TestSQLDDL_LegalInlineKeyConstraint_IsNeverCut, mutation-proven). The rest —
// REFERENCES included, since T-SQL's inline `FOREIGN KEY REFERENCES t (c)`
// always puts a TABLE NAME between REFERENCES and the paren and so is already
// refused by the single-name limit — are defensive depth, not load-bearing on
// any shape found so far.
var reservedHeadContinuation = map[string]bool{
	"REFERENCES": true, "WITH": true, "ON": true, "USING": true, "NOT": true,
	"NULL": true, "NULLS": true, "ASC": true, "DESC": true, "CHECK": true,
	"CONSTRAINT": true, "DEFAULT": true, "COLLATE": true, "COMMENT": true,
	"PRIMARY": true, "UNIQUE": true, "FOREIGN": true, "KEY": true, "INDEX": true,
	"CLUSTERED": true, "NONCLUSTERED": true,
}

// isInlineKeyIndexForm reports whether item — already known to start with the
// bare, unquoted leading keyword KEY/INDEX/FULLTEXT/SPATIAL — is MySQL's
// inline secondary-index FORM (KEY name (cols), INDEX (cols), ...) rather than
// a plain column definition whose name happens to be that reserved word (e.g.
// "key varchar(255)", legal unquoted in PostgreSQL/MySQL). The discriminator
// is dialect-data-driven, NOT paren-presence: a column's TYPE may itself
// carry parens (length/precision/enum literals), so "does item contain a '('"
// is insufficient (re-judge fix). Instead, inspect the token immediately
// after the leading keyword: if its type-base (paren-stripped via typeBase)
// is a known type in the dialect's own TypeMap, this is a column of that
// type. Consults TypeMap DATA only — no dialect-name branch.
//
// D2 (sql-ddl-phantom-index): an UNMAPPED type-like token is NOT, by itself,
// proof of the index form — a real column whose type is simply outside the
// dialect's vocabulary (Pagila's own "fulltext tsvector NOT NULL": tsvector
// is absent from every TypeMap this package declares) used to be misread as
// the index shorthand and its column silently dropped. The positive test is
// "does the remainder, past the type expression's trailing modifiers, read
// as a BARE type-only token with no further column-list marker": split off
// the modifier tail (splitTypeAndMods, the same split a column definition
// itself uses) and ask whether exactly one token remains with no '(' in it.
//
// Two rules were tried and rejected here, both wrong in a different
// direction (see design sql-ddl-phantom-index §2, D2):
//   - no '(' anywhere in item implies column regresses T-SQL's paren-less
//     inline index (`INDEX ix CLUSTERED COLUMNSTORE`) from honest abstention
//     into a fabricated column literally named "index".
//   - a plain re-check of typeBase's OWN first token (ignoring modifiers)
//     misreads a column whose DEFAULT/GENERATED tail carries parens
//     (`fulltext tsvector NOT NULL DEFAULT to_tsvector(EMPTY_STRING)`) as
//     the index form, because typeBase alone cannot see past the modifier
//     boundary splitTypeAndMods exists to find.
//
// The '('-in-token clause is still load-bearing after splitting off
// modifiers: without it, MySQL's legal UNSPACED `KEY idx(a)` collapses to
// one token (`idx(a)`) with no further tail, and would be misread as a
// column. Residual, deliberately NOT closed: `<kw> <unmapped-type>(args)`
// (`fulltext tsvector(10)`, `spatial geometry(Point,4326)`) is structurally
// identical to `KEY idx(a)` and stays the index form — undecidable without
// reserved-word knowledge, which the "grammar shape, not vocabulary" design
// choice (D1) deliberately does not add.
func (b *builder) isInlineKeyIndexForm(item string) bool {
	kw := leadingKeyword(item)
	rest := strings.TrimSpace(item[len(kw):])
	tok, _ := firstToken(rest)
	base := typeBase(tok)
	if base == "" {
		return true // e.g. "KEY (cols)" — no type-like token at all
	}
	if _, isType := b.dialect.TypeMap[strings.ToLower(base)]; isType {
		return false // a known type — a column of that type, not an index
	}
	typeExpr, _ := splitTypeAndMods(rest, b.dialect.Modifiers)
	tok2, tail := firstToken(typeExpr)
	if tail == "" && !strings.ContainsRune(tok2, '(') {
		return false // "<kw> <bare-unmapped-type> [modifiers]" — a COLUMN
	}
	return true // everything else stays the index form (and its abstention floor)
}

// stripConstraintName removes the "CONSTRAINT <name>" preamble from a named
// table constraint, returning the constraint BODY ("PRIMARY KEY (a)",
// "FOREIGN KEY (a) REFERENCES t (b)", …). item must already be known to lead
// with the CONSTRAINT keyword. The separator is ANY whitespace or '(' — not a
// literal single space — because T-SQL's own generated scripts wrap a long
// constraint over several lines ("CONSTRAINT [pk] PRIMARY KEY CLUSTERED\n(\n
// [a]\n)").
//
// An item that is nothing BUT "CONSTRAINT <name>" (no body at all) is
// returned UNCHANGED rather than blanked: the text is what
// applyTableConstraint's honest-abstention floor records for the agent to
// read, and blanking it would hand the agent an empty claim.
func stripConstraintName(item string) string {
	rest := strings.TrimSpace(item[len(leadingKeyword(item)):])
	sp := strings.IndexAny(rest, " \t\n(")
	if sp < 0 {
		return item
	}
	return strings.TrimSpace(rest[sp:])
}

// leadingKeyword extracts the first table-item keyword: the run of
// non-whitespace, non-'(' bytes at the start of s, uppercased. It is used to
// distinguish MySQL's inline KEY/INDEX secondary-index shorthand — always
// unquoted — from a real (quoted) column whose name happens to start with the
// same letters (e.g. a column literally named "keyword" is NOT "KEY").
func leadingKeyword(s string) string {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '(' {
			break
		}
		i++
	}
	return strings.ToUpper(s[:i])
}

// applyTableConstraint reduces ONE table-constraint body (the text AFTER any
// "CONSTRAINT <name>" preamble) into the neutral model. It is shared by every
// path that can carry a constraint — a CREATE TABLE body item
// (applyTableItem) and an ALTER TABLE ... ADD item (applyAlterAdd) — and by
// every dialect; it must therefore stay dialect-free CODE.
//
// FABRICATION GUARD (tsql-alter-add-constraint): the key-declaring forms all
// read their columns from a BALANCED parenthesized list (parenIdents). When
// that list cannot be read at all — absent, unbalanced, or empty — the
// constraint is NOT reduced to a silently empty key/index: it falls to the
// honest-abstention floor (MarkUnproven, ADR 0034), the same floor a
// constraint form the dispatch does not recognize already uses. A silently
// empty PrimaryKey is not a neutral no-op — it is the exact input DB-050
// reads as "this table declares no primary key", so it would AFFIRM an
// absence over DDL the reducer merely failed to read: the very class of false
// affirmation the completeness contract exists to prevent.
//
// Every column list it reads is attached to t's declared columns under the
// dialect's case rule (ADR 0095, attachColumns).
func (b *builder) applyTableConstraint(t *db.Table, c string, name ident, pos db.Pos) {
	up := strings.ToUpper(strings.TrimSpace(c))
	kw := leadingKeyword(c)
	switch {
	case strings.HasPrefix(up, "PRIMARY KEY"):
		cols := parenIdents(c)
		if len(cols) == 0 {
			t.MarkUnproven(db.ReasonUnreducedTableStatement, c, pos)
			return
		}
		t.PrimaryKey = identsShown(cols)
		b.recordPK(t, name, afterColumnList(c))
		b.attachColumns(t, cols, c, pos, func(resolved []string) { t.PrimaryKey = resolved })
	case strings.HasPrefix(up, "UNIQUE"):
		cols := parenIdents(c)
		if len(cols) == 0 {
			t.MarkUnproven(db.ReasonUnreducedTableStatement, c, pos)
			return
		}
		t.Indexes = append(t.Indexes, db.Index{Pos: pos, Columns: identsShown(cols), Unique: true, Method: indexMethodOutsideParens(c)})
		b.recordIndex(t, b.bodyIndexName(name, c), originConstraint, afterColumnList(c), c, pos)
		b.attachIndexColumns(t, cols, c, pos)
	case strings.HasPrefix(up, "FOREIGN KEY"):
		fk, cols, ref, ok := parseForeignKey(c, pos)
		if !ok {
			t.MarkUnproven(db.ReasonUnreducedTableStatement, c, pos)
			return
		}
		t.ForeignKeys = append(t.ForeignKeys, fk)
		// Only a CONSTRAINT name names the foreign key: MySQL's own
		// `FOREIGN KEY <index_name> (…)` names its INDEX, and whether that
		// name also became the constraint's depends on the server version.
		b.recordFK(t, name, ref)
		i := len(t.ForeignKeys) - 1
		b.attachColumns(t, cols, c, pos, func(resolved []string) { t.ForeignKeys[i].Columns = resolved })
	case kw == "KEY" || kw == "INDEX" || kw == "FULLTEXT" || kw == "SPATIAL":
		// MySQL inline KEY/INDEX/FULLTEXT KEY/SPATIAL KEY shorthand (task
		// I4b) — recorded as a plain (non-unique) index by its base columns.
		// Method (F1, coordinator review of index-method-capture): MySQL's
		// index_type/index_option grammar lets USING BTREE|HASH appear
		// either before the column list (index_type) or after it
		// (index_option) — indexMethodOutsideParens reads either position,
		// same convention as the standalone CREATE INDEX capture site.
		cols := parenIdents(c)
		if len(cols) == 0 {
			t.MarkUnproven(db.ReasonUnreducedTableStatement, c, pos)
			return
		}
		t.Indexes = append(t.Indexes, db.Index{Pos: pos, Columns: identsShown(cols), Unique: false, Method: indexMethodOutsideParens(c)})
		b.recordIndex(t, b.bodyIndexName(name, c), originIndex, afterColumnList(c), c, pos)
		b.attachIndexColumns(t, cols, c, pos)
	case kw == "CHECK" || kw == "EXCLUDE" || kw == "PARTITION":
		// Declared, RECOGNIZED skips (ADR 0018) — known not to be a
		// key/index/column, so this is NOT incompleteness. Recording these
		// would mute DB-050 across virtually every real PostgreSQL schema
		// (N2, design §2/§3c) — CHECK constraints are commonplace.
		//
		// A NAMED CHECK or EXCLUDE is still a constraint a later DROP
		// CONSTRAINT can name, so its name is kept (ADR 0094): without it,
		// dropping a named CHECK would mark its table for nothing. PARTITION
		// is never written with a CONSTRAINT name, so name is unnamed there.
		b.recordOther(t, name)
	default:
		// A genuinely UNRECOGNIZED table constraint form — the dispatch does
		// not know what this declares, so it cannot rule out a key/index (D2
		// site 4, design §2).
		t.MarkUnproven(db.ReasonUnreducedTableStatement, c, pos)
	}
}

func (b *builder) applyColumn(t *db.Table, def string, pos db.Pos) {
	def = strings.TrimSpace(def)
	name, rest := firstToken(def)
	if name == "" {
		return
	}
	rawType, mods := splitTypeAndMods(rest, b.dialect.Modifiers)
	id := parseIdent(name)
	col := db.Column{
		Name:    id.shown,
		DBName:  "",
		Pos:     pos,
		RawType: strings.TrimSpace(rawType),
		Type:    b.dialect.mapType(typeLookupKey(rawType)),
		List:    strings.Contains(rawType, "[]"),
	}
	// The inline-constraint scans read the modifier tail MASKED to top level:
	// a keyword inside a string literal, a quoted identifier or a parenthesized
	// expression is DATA, not syntax. Unmasked, `b INT COMMENT 'PRIMARY KEY'`
	// declares a key on b and `b INT COMMENT 'NOT NULL'` reports b as
	// non-nullable — fabrications the completeness contract structurally cannot
	// see, since nothing is dropped (ADR 0034 §2.6).
	upMods := strings.ToUpper(maskNonTopLevel(mods))
	col.Nullable = !strings.Contains(upMods, "NOT NULL") && !strings.Contains(upMods, "PRIMARY KEY")
	// A column the table already holds under a spelling the dialect makes one
	// name, or a distinct column it would show identically, is a pair the
	// model cannot hold as written (ADR 0095): the table is marked.
	b.markColumnCollision(t, id, def, pos)
	t.Columns = append(t.Columns, col)
	n := b.namesOf(t)
	n.cols[len(n.cols)-1] = id
	// The column's own `CONSTRAINT <name> <kind>` clauses, so a later DROP
	// CONSTRAINT can name the object each one declares (ADR 0094).
	inline := inlineConstraintNames(mods)

	if strings.Contains(upMods, "PRIMARY KEY") {
		t.PrimaryKey = append(t.PrimaryKey, col.Name)
		b.recordPK(t, inline.pk, includeLists(mods))
	}
	if containsWord(upMods, "UNIQUE") {
		t.Indexes = append(t.Indexes, db.Index{Pos: pos, Columns: []string{col.Name}, Unique: true})
		b.recordIndex(t, inline.unique, originConstraint, includeLists(mods), def, pos)
	}
	// REFERENCES needs the ORIGINAL text (its referenced columns live inside
	// the parens the mask blanks), so the mask is used only to require that the
	// keyword itself sits at top level.
	// With no column list (`pid INT REFERENCES p`) it is the reference to p's
	// primary key, read exactly as the table-level `FOREIGN KEY (pid)
	// REFERENCES p` is (ADR 0097): referenceAt and foreignKeyTo are the
	// functions that form uses too.
	if m := reReferences.FindStringSubmatchIndex(mods); m != nil && isTopLevelOffset(mods, m[0]) {
		ref := referenceAt(mods, m, def, pos)
		t.ForeignKeys = append(t.ForeignKeys, foreignKeyTo([]string{col.Name}, ref, pos))
		b.recordFK(t, inline.fk, ref)
	}
	for _, other := range inline.others {
		b.recordOther(t, other)
	}
}

// isTopLevelOffset reports whether the byte at off in s sits at paren depth 0,
// outside a string literal and outside a quoted identifier.
func isTopLevelOffset(s string, off int) bool {
	top := topLevelBytes(s)
	return off >= 0 && off < len(top) && top[off]
}

func (b *builder) applyAlterTable(file string, st stmt) {
	m := reAlterTable.FindStringSubmatch(st.text)
	if m == nil {
		// The statement announced itself as "alter table" (apply's own
		// dispatch matched it) but reAlterTable itself failed to parse the
		// table name — a genuine unknown, unlike a declared out-of-subset
		// statement. It cannot be attributed to any table, so it is recorded
		// on the SCHEMA (D2 site 2, design §2): it gates nothing per-table,
		// it only feeds the scan-level completeness inventory.
		b.unreduced = append(b.unreduced, db.Unreduced{Text: st.text, Pos: db.Pos{File: file, Line: st.line}})
		return
	}
	t, ok := b.referencedTable(parseIdent(m[1]), st.text, db.Pos{File: file, Line: st.line})
	if !ok {
		// A spelling that may name several tables marked every one of them
		// (ADR 0095) and is applied to none. Otherwise:
		//
		// This ALTER TABLE names a relation this parse ALREADY READ and that is
		// not a table — a sequence or a view (ADR 0045). PostgreSQL's ALTER
		// TABLE accepts every relation kind for its ownership actions, and
		// pg_dump uses that for both. Materializing a table here is the one
		// thing that must not happen: it produces an entry with zero columns
		// whose only effect is to ask an absence-based rule whether a SEQUENCE
		// declares a primary key.
		//
		// This is a DECLARED, RECOGNIZED skip, not a silent loss: nothing about
		// a table's structure was dropped, because the statement is not about a
		// table at all. The guard is driven by POSITIVE EVIDENCE (codefit read
		// the CREATE SEQUENCE / CREATE VIEW itself), never by the ACTION being
		// harmless — "OWNER TO never creates a table" was rejected precisely
		// because it would also delete a genuinely-declared table whose CREATE
		// TABLE this scan did not read, which must keep materializing with
		// ReasonTableNeverDeclared (locked by
		// TestSQLDDL_UnknownRelationOwnerTo_StillMaterializesNeverDeclared).
		//
		// It only ever declines to CREATE an entry: a name already known as a
		// TABLE takes the ordinary path untouched.
		return
	}
	// F4 (4R ledger obs #1282, "the false affirmation survives, path 2"): when
	// this ALTER TABLE is the FIRST time this name was ever seen — no CREATE
	// TABLE declared it — referencedTable created the table marked
	// ReasonTableNeverDeclared. Recording it there, not by defaulting Complete
	// to false (the N1 trap), keeps every genuinely-declared table unaffected
	// while stopping DB-050 from affirming over a table it never actually read.
	// offset of the action group within the statement, for per-action line numbers
	actOff := strings.Index(st.text, m[2])
	// inAddList tracks whether the part just applied was an ADD whose item
	// list a following comma-separated part CONTINUES. "ALTER TABLE t ADD a,
	// b" is ONE ADD taking a list — the later items repeat no verb — while
	// "ALTER TABLE t ADD a, DROP b" is two independent actions. Only a part
	// whose own leading keyword names a constraint form is ever read as a
	// continuation (isAddListContinuation); anything else ends the list and is
	// dispatched as its own action exactly as before, so no dialect that
	// repeats the verb per action is affected.
	inAddList := false
	// inDropConstraintList is the same idea for T-SQL's DROP list (ADR 0094):
	// "DROP [CONSTRAINT] [IF EXISTS] a, b" is ONE drop taking a list of
	// constraint names. Only a part that is a bare name (optionally after
	// IF EXISTS) continues it; any other part ends it.
	inDropConstraintList := false
	// allSatisfied / parts implement the census's PER-STATEMENT accounting rule
	// over a per-PART dispatch. applyAlterAdd and applyAlterAction run once per
	// comma-separated part, but "ALTER TABLE t ADD COLUMN IF NOT EXISTS a, DROP
	// COLUMN c" is ONE statement: accounting the idempotent add on its own would
	// declare a file that really dropped a column to be a benign no-op. So the
	// statement is accounted only when EVERY part was satisfied, and only when
	// there was at least one part (an empty action list is not a no-op codefit
	// proved, it is a statement it could not decompose).
	allSatisfied, anyDrop, anyColumnDrop, parts := true, false, false, 0
	for i, p := range splitTopLevelParts(m[2]) {
		// p.textOff(), never p.off — same comma-boundary correction as the
		// CREATE TABLE body loop (ADR 0045). It is invisible on pg_dump output,
		// which writes ONE action per statement (reAlterTable's own `\s+(.*)$`
		// has already consumed the newline before the first action), and it is
		// the SECOND and later actions of a multi-action statement that were
		// anchored a line early.
		line := st.line + strings.Count(st.text[:actOff+p.textOff()], "\n")
		pos := db.Pos{File: file, Line: line}
		act := strings.TrimSpace(p.text)
		if i == 0 {
			act = trimWithCheckPrefix(act)
		}
		parts++
		outcome := partChanges
		switch {
		case leadingKeyword(act) == "ADD":
			inAddList = true
			if b.applyAlterAdd(t, strings.TrimSpace(act[len("ADD"):]), pos) {
				outcome = partAlreadySatisfied
			}
		case inAddList && isAddListContinuation(act):
			if b.applyAlterAdd(t, act, pos) {
				outcome = partAlreadySatisfied
			}
		case inDropConstraintList && isDropConstraintListContinuation(act):
			outcome = b.dropConstraint(t, act, act, pos)
		case inDropConstraintList && isPeriodForSystemTime(act):
			// T-SQL's PERIOD FOR SYSTEM_TIME item of the same DROP list: reduced
			// exactly as a DROP PERIOD FOR SYSTEM_TIME of its own, and the list
			// goes on.
			outcome = b.applyAlterAction(t, "DROP "+act, pos)
		default:
			inAddList = false
			dropped := afterLeadingKeyword(act)
			inDropConstraintList = b.dialect.BareAlterDropIsConstraint && leadingKeyword(act) == "DROP" &&
				leadingKeyword(dropped) != "COLUMN" && (b.isIndexOrConstraintDrop(dropped) || isPeriodForSystemTime(dropped))
			outcome = b.applyAlterAction(t, act, pos)
		}
		allSatisfied = allSatisfied && outcome != partChanges
		anyDrop = anyDrop || outcome == partDropResolved
		anyColumnDrop = anyColumnDrop || outcome == partColumnDropApplied
	}
	switch {
	case parts == 0 || !allSatisfied:
	case anyColumnDrop:
		// Every part is explained and at least one is a DROP COLUMN whose
		// effect on the objects holding the column was reproduced exactly
		// (ADR 0096): those objects left the model with the column, and a
		// removal leaves no position.
		b.account(file, db.OutcomeColumnDropApplied)
	case anyDrop:
		// Every part is explained and at least one is a resolved DROP of an
		// index or a constraint (ADR 0094): it removed exactly what it named,
		// or provably named nothing, and a removal leaves no position.
		b.account(file, db.OutcomeDropResolved)
	default:
		b.account(file, db.OutcomeAlreadySatisfied)
	}
}

// trimWithCheckPrefix removes T-SQL's "WITH CHECK" / "WITH NOCHECK" preamble
// from an ALTER TABLE action group ("ALTER TABLE t WITH CHECK ADD CONSTRAINT
// …" — the shape Microsoft's own generated scripts, including
// AdventureWorksDW's, use for every key they declare). The preamble only
// states whether existing rows are validated against the constraint being
// added; it declares nothing itself, so dropping it leaves the ADD action
// underneath to be dispatched normally.
//
// Nothing else is trimmed: an action group starting with WITH but NOT
// followed by CHECK/NOCHECK is returned unchanged and reaches the dispatch
// as-is, where an unrecognized form still falls to the abstention floor.
func trimWithCheckPrefix(act string) string {
	if leadingKeyword(act) != "WITH" {
		return act
	}
	rest := strings.TrimSpace(act[len("WITH"):])
	switch kw := leadingKeyword(rest); kw {
	case "CHECK", "NOCHECK":
		return strings.TrimSpace(rest[len(kw):])
	default:
		return act
	}
}

// isAddListContinuation reports whether a comma-separated ALTER TABLE part is
// a further ITEM of the preceding ADD rather than an action of its own — i.e.
// whether it leads with a constraint keyword instead of an action verb. The
// vocabulary is deliberately narrow (constraint forms only): a bare column
// definition continuing an "ADD a int, b int" list is NOT claimed here, so it
// keeps falling to the abstention floor rather than being guessed at.
func isAddListContinuation(act string) bool {
	if _, ok := leadingNamelessConstraint(act); ok {
		// A nameless constraint continues the list as its bare twin does,
		// across a carriage return too (ADR 0098).
		return true
	}
	switch leadingKeyword(act) {
	case "CONSTRAINT", "PRIMARY", "UNIQUE", "FOREIGN", "CHECK":
		return true
	default:
		return false
	}
}

// applyAlterAdd reduces ONE item of an ALTER TABLE ADD list — the text AFTER
// the ADD verb, or a comma-continuation item of the same list. It dispatches
// on the item's own LEADING KEYWORD rather than on a fixed-spacing prefix
// ("ADD CONSTRAINT" with exactly one space, as this dispatch used to), so any
// whitespace run between the verb and the item — the newline T-SQL scripts
// wrap long constraints with, SSMS's double space, a tab — reads identically.
//
// The fabrication narrowing this replaces (design §8c, spec "R1 — Fabrication
// Hypothesis") is not lost, it is SUBSUMED: every constraint keyword R1
// diverted to the abstention floor because the prefix match had missed it is
// now dispatched to applyTableConstraint, which reduces it when it can read
// the column list and falls to that same floor when it cannot. No path here
// can reach applyColumn with a constraint keyword in hand, which is what
// produced the phantom column literally named "CONSTRAINT".
// It returns whether this item was ALREADY SATISFIED by the model — true only
// for the idempotent add below, where the column being added is one the schema
// already carries. Every other outcome returns false, including the ones that
// succeed: a constraint this call really added is a contribution, not a no-op.
// applyAlterTable ANDs the result across the whole statement's parts, so the
// census can only ever record a statement none of whose parts changed anything.
func (b *builder) applyAlterAdd(t *db.Table, item string, pos db.Pos) bool {
	if bare, ok := leadingNamelessConstraint(item); ok {
		// `ADD CONSTRAINT <kind> …` with no name: its bare twin `ADD <kind> …`
		// (ADR 0098), across a carriage return too (see
		// leadingNamelessConstraint).
		return b.applyAlterAdd(t, bare, pos)
	}
	kw := leadingKeyword(item)
	switch {
	case kw == "CONSTRAINT":
		b.applyConstraintItem(t, item, pos)
	case kw == "PRIMARY" || kw == "UNIQUE" || kw == "FOREIGN" || kw == "CHECK" || kw == "EXCLUDE":
		b.applyTableConstraint(t, item, ident{}, pos)
	case (kw == "KEY" || kw == "INDEX" || kw == "FULLTEXT" || kw == "SPATIAL") && b.isInlineKeyIndexForm(item):
		// ADD KEY idx (cols) / ADD INDEX idx (cols) / ADD FULLTEXT KEY (cols) /
		// ADD SPATIAL KEY (cols) — MySQL's secondary-index shorthand via ALTER
		// TABLE. Same TypeMap-driven discriminator as applyTableItem's inline
		// case: without it, a column legitimately named key/index would be
		// misread as an index (Unit I rework, C2).
		b.applyTableConstraint(t, item, ident{}, pos)
	default:
		rest := trimPrefixFold(item, "COLUMN")
		rest = trimPrefixFold(rest, "IF NOT EXISTS")
		name, _ := firstToken(rest)
		at, ambiguous := b.findColumn(t, parseIdent(name))
		if ambiguous {
			// The column it adds may be one of several the table holds that
			// differ only in case (ADR 0095): nothing is added, and the table
			// is marked.
			t.MarkUnproven(db.ReasonAmbiguousName, item, pos)
			return false
		}
		if at >= 0 {
			// Idempotent add: the column is already in the model, so adding
			// nothing is the CORRECT reduction. This is the branch the whole
			// census exists for — a Flyway migration made only of guarded
			// re-declarations lands here for every one of its statements,
			// leaves no position behind, and used to be indistinguishable from
			// a file codefit could not read.
			return true
		}
		b.applyColumn(t, rest, pos)
	}
	return false
}

// alterActionRecognizedSkips are the ALTER TABLE action heads this reducer
// RECOGNIZES and deliberately does not model (ADR 0018's declared subset,
// made machine-visible, design §2). Recording these as unproven would mute
// DB-050 across virtually every real PostgreSQL dump (N2) — none of them can
// declare a key, index or column. Values are the leading token(s), matched
// case-insensitively against act's own prefix.
var alterActionRecognizedSkips = []string{
	"ALTER COLUMN", "ALTER ", "RENAME", "OWNER", "ENABLE", "DISABLE",
	"CLUSTER", "SET ", "RESET ", "VALIDATE", "NO ",
}

func isAlterActionRecognizedSkip(up string) bool {
	for _, prefix := range alterActionRecognizedSkips {
		if strings.HasPrefix(up, prefix) {
			return true
		}
	}
	return false
}

// applyAlterAction dispatches ONE non-ADD ALTER TABLE action. ADD actions and
// their comma-continuation items are routed by applyAlterTable to
// applyAlterAdd before reaching here.
// It returns what this action did for the census. No non-ADD action ever leaves
// the model ALREADY SATISFIED; the one positive outcome it can report is a DROP
// of an index or a constraint that was resolved (ADR 0094). The return exists
// to make applyAlterTable's per-statement AND total over its parts: a statement
// is accounted only when EVERY part is explained, and a DROP COLUMN sharing a
// statement with an idempotent ADD is exactly the case that must not be.
//
// DROP is routed by KEYWORD, never again by reading a keyword as a column name
// (ADR 0094): `DROP CONSTRAINT x` used to look for a column called CONSTRAINT.
// A DROP whose next word is not an index or constraint keyword is the column
// drop it always was, on exactly the same predicate as before. ALTER COLUMN …
// DROP DEFAULT | NOT NULL | IDENTITY | EXPRESSION starts with ALTER, not DROP,
// and stays the recognized skip it is: it removes no index or constraint.
//
// The RECOGNIZED-SKIP branch deliberately returns partChanges too, and that is the
// declared residual of this whole change: ALTER COLUMN … TYPE, RENAME, OWNER TO
// and ENABLE are understood, model nothing, and still leave their file under the
// blindness reason when they are all it contains. For ALTER COLUMN … TYPE and
// RENAME that is CORRECT — the model genuinely does not carry what they declare,
// so codefit really is blind to it. For OWNER TO / ENABLE it is an over-report,
// accepted here and closable later by giving db.StatementOutcome one more member
// — which is why that vocabulary is a closed enum rather than a bool.
func (b *builder) applyAlterAction(t *db.Table, act string, pos db.Pos) partOutcome {
	up := strings.ToUpper(act)
	switch {
	case leadingKeyword(act) == "DROP" && b.isIndexOrConstraintDrop(afterLeadingKeyword(act)):
		return b.applyAlterDrop(t, afterLeadingKeyword(act), act, pos)
	case strings.HasPrefix(up, "DROP COLUMN"), strings.HasPrefix(up, "DROP "):
		// The column drop, and what it does to the indexes, keys and foreign
		// keys that hold the column (ADR 0096, dropcolumn.go).
		return b.applyDropColumn(t, act, pos)
	case isAlterActionRecognizedSkip(up), isConstraintCheckToggle(act):
		// ALTER COLUMN / RENAME / OWNER / ENABLE / DISABLE / CLUSTER / SET /
		// RESET / VALIDATE / NO … — declared, RECOGNIZED skips (N2): known
		// not to declare a key/index/column, so this is NOT incompleteness.
		//
		// A RENAME still has to keep the drop bookkeeping sound (ADR 0094):
		// it carries a recorded index or constraint name along, or remembers
		// a table's new name. Neither touches the model.
		if leadingKeyword(act) == "RENAME" {
			b.applyAlterRename(t, act)
		}
	default:
		// A genuinely UNRECOGNIZED alter action — the dispatch does not know
		// what this declares, so it cannot rule out a key/index (D2 site 5,
		// design §2).
		t.MarkUnproven(db.ReasonUnreducedTableStatement, act, pos)
	}
	return partChanges
}

// isConstraintCheckToggle reports whether an ALTER TABLE action is T-SQL's
// "CHECK CONSTRAINT <name>|ALL" / "NOCHECK CONSTRAINT <name>|ALL" — a
// declared, RECOGNIZED skip: it only enables or disables constraint CHECKING
// on a constraint that already exists, so it can never declare a key, an
// index or a column. SSMS emits one after every foreign key it generates, so
// without this a T-SQL script would demote each of its tables to unproven for
// a statement that says nothing about structure.
//
// It is matched by leading KEYWORDS, not by the alterActionRecognizedSkips
// prefix list, for two reasons: "NOCHECK" is not covered by that list's "NO "
// entry (no space follows NO), and a bare "CHECK" prefix there would also
// swallow a genuine "CHECK (expr)" form — this requires CONSTRAINT to follow.
func isConstraintCheckToggle(act string) bool {
	kw := leadingKeyword(act)
	if kw != "CHECK" && kw != "NOCHECK" {
		return false
	}
	return leadingKeyword(strings.TrimSpace(act[len(kw):])) == "CONSTRAINT"
}

// markUnrecognizedIndexShape attributes a genuinely unrecognized CREATE
// INDEX-shaped statement to its target table (or Schema.Unreduced when no
// table resolves), marking the table's structure unproven. Shared by TWO call
// sites (index-method-capture, F2/F3 coordinator review): apply()'s
// reIndexShapedHead fallback (a shape reCreateIndex's grammar never matches
// at all) AND applyCreateIndex's own paren-balance guard (a shape
// reCreateIndex's grammar MATCHES syntactically but cannot safely reduce — an
// expression index). Both must fall to the exact SAME floor; sharing this
// helper is what keeps that guaranteed rather than merely convenient.
func (b *builder) markUnrecognizedIndexShape(file string, st stmt) {
	pos := db.Pos{File: file, Line: st.line}
	var target tableLookup
	tm := reIndexShapedTarget.FindStringSubmatch(st.text)
	if tm != nil {
		target = b.lookupTable(parseIdent(tm[1]))
	}
	if len(target.ambiguous) > 0 {
		// The table it names may be any of several differing only in case
		// (ADR 0095): every one of them is marked.
		markAmbiguous(target.ambiguous, st.text, pos)
		return
	}
	if tm != nil && !target.nonTable {
		t, created := b.getTable(parseIdent(tm[1]), st.text, pos)
		if created {
			// F4 pattern (4R ledger obs #1282), same disposition as
			// applyAlterTable/applyCreateIndex above (REL-002, 4R
			// reliability lens): this is the FIRST time this table name
			// was ever seen — no CREATE TABLE declared it. The accurate
			// claim reaching the agent through routeUnprovenTable is "no
			// CREATE TABLE was ever seen for this table", not "a
			// statement affecting this table could not be reduced".
			t.MarkUnproven(db.ReasonTableNeverDeclared, st.text, pos)
		} else {
			t.MarkUnproven(db.ReasonUnreducedTableStatement, st.text, pos)
		}
	} else {
		// No attributable table — either the ON clause resolved to nothing (a
		// wrong attribution is worse than none, design §2) or it resolved to a
		// relation this parse already read that is NOT a table (ADR 0045): an
		// index form the reducer cannot read, declared over a view. Both are
		// recorded at schema level, which gates nothing per-table. Silence was
		// rejected for the second case as well — the statement genuinely was
		// not read, and the inventory says so without inventing a table to
		// hang it on.
		b.unreduced = append(b.unreduced, db.Unreduced{Text: st.text, Pos: pos})
	}
}

// sessionScopedTableName reports whether st is a TEMPORARY table declaration
// in this dialect and, when it is, returns its name submatch — nil when it is
// not one, so the caller can use it directly as a dispatch predicate.
//
// TWO recognitions, because the three supported dialects spell the same concept
// two structurally different ways: PostgreSQL and MySQL use a KEYWORD
// (TEMP/TEMPORARY, optionally qualified GLOBAL/LOCAL), while T-SQL uses a NAME
// PREFIX ('#' session-local, '##' global). The second is gated on the
// HashPrefixedTempTables datum rather than applied everywhere, because '#' is
// a line comment in MySQL and an ordinary quoted-identifier character in
// PostgreSQL: reading it as "temporary" there would silently delete a
// persistent table from the model.
func (b *builder) sessionScopedTableName(text string) []string {
	if m := reSessionScopedTable.FindStringSubmatch(text); m != nil {
		return m
	}
	if b.dialect.HashPrefixedTempTables {
		if m := reHashPrefixedTable.FindStringSubmatch(text); m != nil {
			return m
		}
	}
	return nil
}

// withholdSessionScopedTable records a temporary table the parser read and
// deliberately did not model (ADR 0043).
//
// A temporary table lives only for the session that created it. Admitting it to
// db.Schema would put session scratch space in front of every absence-based
// rule — DB-050 would affirm "table without a primary key" over it at
// confidence 1.0 — and every DW census would count it as part of the
// warehouse. Dropping it silently, which is what happened before this slice,
// hid a whole class of statement from the developer.
//
// So it is WITHHELD: recorded on Schema.Withheld with its reason, its name and
// the verbatim statement, and announced in the per-scan note. Schema.Unreduced
// was rejected as the carrier — it means "codefit could not read this", and
// reporting a scoping decision through it would tell the agent the parser
// failed where it in fact succeeded.
func (b *builder) withholdSessionScopedTable(file string, st stmt) {
	name := ""
	if m := b.sessionScopedTableName(st.text); m != nil && m[1] != "" {
		name = normalizeName(m[1])
	}
	b.withheld = append(b.withheld, db.Withheld{
		Name:   name,
		Text:   st.text,
		Pos:    db.Pos{File: file, Line: st.line},
		Reason: db.ReasonSessionScopedTable,
	})
}

// declareUnrecognizedTableShape records a CREATE ... TABLE statement the
// dispatch recognized as table-shaped but no branch could reduce (ADR 0043).
//
// It DECLARES; it never guesses. Unlike markUnrecognizedIndexShape, which can
// attribute its drop to a table through the ON clause every CREATE INDEX form
// shares, there is no table to attribute this one TO: the missing table IS the
// loss, and the forms that land here are by definition ones whose grammar the
// reducer does not know, so it does not know where their name sits either
// (CREATE TABLE x AS SELECT puts it in one position, CREATE FOREIGN TABLE x
// SERVER s in another, and the next dialect keyword somewhere else again).
// Registering a table from a guessed span would be the FABRICATION class the
// completeness contract structurally cannot catch (ADR 0034 §2.6) — strictly
// worse than the silent loss this replaces.
//
// The VERBATIM statement is what carries the name to the agent: the user's own
// DDL with its file:line, reaching scan output through the per-scan
// completeness inventory (sensors/db.Result.Note, ADR 0034 §2.8). Schema level
// rather than any table's MarkUnproven, for the same reason ADR 0041 §2.6 chose
// it: this is "recognized as table-affecting but not attributable to a specific
// table", and demoting an unrelated table would be a false demotion.
func (b *builder) declareUnrecognizedTableShape(file string, st stmt) {
	b.unreduced = append(b.unreduced, db.Unreduced{Text: st.text, Pos: db.Pos{File: file, Line: st.line}})
}

func (b *builder) applyCreateIndex(file string, st stmt) {
	loc := reCreateIndex.FindStringSubmatchIndex(st.text)
	if loc == nil {
		return
	}
	m := reCreateIndex.FindStringSubmatch(st.text)
	// F2 (coordinator review, index-method-capture — regression, confirmed
	// by execution): reCreateIndex's own column-list grammar, \(([^)]*)\),
	// stops at the FIRST ')'. Making the index name optional (to admit
	// PostgreSQL's anonymous form) also brought PostgreSQL's anonymous
	// EXPRESSION index into reach — CREATE INDEX ON t (lower(email)) — whose
	// nested '(' means the naive capture truncates to "lower(email" instead
	// of the true "lower(email)". Left unchecked, that FABRICATES a column
	// the source never declared and leaves the table wrongly proven complete
	// — a regression from honest abstention (before this slice, this
	// statement fell to the floor) to silent fabrication. Parsing SQL
	// EXPRESSIONS is out of scope; balancedParen (already used by
	// applyCreateTable) proves the TRUE column-list span — when it disagrees
	// with the naive regex capture, the statement is not safely reducible,
	// so it falls to the SAME floor a genuinely unrecognized CREATE
	// INDEX-shaped statement uses, via markUnrecognizedIndexShape, instead
	// of inventing a name.
	openIdx := loc[14] - 1 // the '(' reCreateIndex's own grammar requires just before group 7 (the column list)
	trueInner, _, ok := balancedParen(st.text, openIdx)
	if !ok || trueInner != m[7] {
		b.markUnrecognizedIndexShape(file, st)
		return
	}
	if b.lookupTable(parseIdent(m[5])).nonTable {
		// The index targets a relation this parse already read that is not a
		// table — PostgreSQL indexes materialized views, and real corpora do
		// (pagila's rental_category ON rental_by_category). The index is NOT
		// re-homed: db.View carries no index field, because the DB dimension's
		// rules are about tables, and materializing a table to hold it would
		// hand DB-050 a "table" with zero columns (ADR 0045).
		return
	}
	unique := m[1] != ""
	name := parseIdent(m[4])
	if name.named() && m[3] != "" && b.seenIndex[b.indexKey(name)] { // IF NOT EXISTS + already created
		return
	}
	if name.named() {
		b.seenIndex[b.indexKey(name)] = true
	}
	pos := db.Pos{File: file, Line: st.line}
	// F4 (4R ledger obs #1282): when CREATE INDEX ... ON x is the FIRST time x
	// was ever seen — no CREATE TABLE declared it — referencedTable creates it
	// marked, the same disposition as applyAlterTable's phantom-creation case.
	// A spelling that may name several tables marks every one of them and the
	// index is attached to none (ADR 0095).
	t, ok := b.referencedTable(parseIdent(m[5]), st.text, pos)
	if !ok {
		return
	}
	// method precedence: at most ONE of these three is ever non-empty for a
	// given statement — T-SQL's CLUSTERED/NONCLUSTERED (m[2]), PostgreSQL's
	// USING before the column list (m[6]), MySQL's USING after the column
	// list (m[8]) — since the grammars are mutually exclusive per dialect.
	// Normalized to lowercase here (once), so every capture site in this
	// package shares one convention (index-method-capture).
	method := m[2]
	if method == "" {
		method = m[6]
	}
	if method == "" {
		method = m[8]
	}
	cols := splitIdentList(m[7])
	t.Indexes = append(t.Indexes, db.Index{
		Pos:     pos,
		Columns: identsShown(cols),
		Unique:  unique,
		Method:  strings.ToLower(strings.TrimSpace(method)),
	})
	b.recordIndex(t, name, originIndex, st.text[loc[1]:], st.text, pos)
	b.attachIndexColumns(t, cols, st.text, pos)
}

// attachIndexColumns attaches the column list of the index just appended to
// t.Indexes to t's declared columns (ADR 0095).
func (b *builder) attachIndexColumns(t *db.Table, cols []ident, text string, pos db.Pos) {
	i := len(t.Indexes) - 1
	b.attachColumns(t, cols, text, pos, func(resolved []string) { t.Indexes[i].Columns = resolved })
}

// applyCreateColumnstoreIndex handles T-SQL's CREATE [CLUSTERED] COLUMNSTORE
// INDEX — the one CREATE INDEX-family shape with NO column list at all (see
// reCreateColumnstoreIndex's own doc comment). Columns is deliberately left
// EMPTY rather than synthesized: this statement never names any column in its
// own grammar (it implicitly covers every column of the table), and inventing
// a column list here would misrepresent the statement as declaring something
// it did not — the same "never fabricate what the source did not say"
// discipline ADR 0034 §2.6 already draws for the reducer generally. Method is
// unconditionally "columnstore" (never "clustered columnstore"): the
// CLUSTERED qualifier is this statement's own default when omitted, so it
// carries no distinguishing information a consumer (e.g. a future columnar-
// index rule) would need beyond "this IS a columnstore index".
func (b *builder) applyCreateColumnstoreIndex(file string, st stmt) {
	m := reCreateColumnstoreIndex.FindStringSubmatch(st.text)
	if m == nil {
		return
	}
	if b.lookupTable(parseIdent(m[4])).nonTable {
		return // same disposition as applyCreateIndex (ADR 0045)
	}
	name := parseIdent(m[3])
	if m[2] != "" && b.seenIndex[b.indexKey(name)] { // IF NOT EXISTS + already created
		return
	}
	b.seenIndex[b.indexKey(name)] = true
	pos := db.Pos{File: file, Line: st.line}
	t, ok := b.referencedTable(parseIdent(m[4]), st.text, pos)
	if !ok {
		return
	}
	t.Indexes = append(t.Indexes, db.Index{Pos: pos, Method: "columnstore"})
	b.recordIndex(t, name, originIndex, "", st.text, pos)
}

// --- small parse helpers ---

// parseForeignKey reads a FOREIGN KEY constraint body. Besides the model's
// foreign key, spelled as the source spells it, it returns the local column
// list and the reference as written, for the caller to attach to the declared
// objects (ADR 0095).
func parseForeignKey(c string, pos db.Pos) (db.ForeignKey, []ident, *fkReference, bool) {
	cols := parenIdents(c)
	m := reReferences.FindStringSubmatchIndex(c)
	if m == nil || len(cols) == 0 {
		return db.ForeignKey{}, nil, nil, false
	}
	ref := referenceAt(c, m, c, pos)
	return foreignKeyTo(identsShown(cols), ref, pos), cols, ref, true
}

// referenceAt reads the REFERENCES clause reReferences matched in s, m being
// its FindStringSubmatchIndex result: the referenced table (group 1, mandatory
// in the pattern) and, when the clause has one, the referenced column list
// (group 2). The column list is OPTIONAL in the grammar — "If the refcolumn
// list is omitted, the primary key of the reftable is used" (PostgreSQL; SQL
// Server alike) — so with no list group 2 is unmatched, its bounds are -1, and
// the reference holds no columns: the one representation of "no column list"
// that attachReferences resolves at the end of the replay and the column-drop
// bookkeeping reads as the primary key (ADR 0095, ADR 0096). Slicing the
// unmatched bounds is what panicked before ADR 0097. text and pos are what a
// mark on this reference carries.
func referenceAt(s string, m []int, text string, pos db.Pos) *fkReference {
	var cols []ident
	if m[4] >= 0 {
		cols = splitIdentList(s[m[4]:m[5]])
	}
	return &fkReference{table: parseIdent(s[m[2]:m[3]]), cols: cols, text: text, pos: pos}
}

// foreignKeyTo is the model's foreign key from the local columns, as spelled,
// to ref, spelled as the source spells it until attachReferences maps it onto
// the declared objects.
func foreignKeyTo(local []string, ref *fkReference, pos db.Pos) db.ForeignKey {
	return db.ForeignKey{Pos: pos, Columns: local, RefTable: ref.table.shown, RefColumns: identsShown(ref.cols)}
}

// reUsingMethod matches a "USING <method>" clause — used ONLY outside a
// balanced column-list paren span (see indexMethodOutsideParens), so it can
// never mistake a column literally named "using" for this clause.
var reUsingMethod = regexp.MustCompile(`(?i)\busing\s+(\w+)`)

// indexMethodOutsideParens extracts a "USING <method>" clause from a
// table/inline index constraint's text OUTSIDE its balanced column-list
// parentheses (F1, coordinator review of index-method-capture) — MySQL's
// grammar allows it either BEFORE the column list (index_type: "KEY idx
// USING BTREE (col)") or AFTER it (index_option: "KEY idx (col) USING
// BTREE"), the same two-position ambiguity CREATE INDEX's own leading/
// trailing USING already has, at a different call site (applyCreateIndex).
// Searching only OUTSIDE the parens is deliberate: it is what stops a column
// literally named "using" inside the list from ever being mistaken for this
// clause. Empty when s has no column-list parens at all (PRIMARY KEY/FOREIGN
// KEY constraints never carry a method) or no USING clause is present.
func indexMethodOutsideParens(s string) string {
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return ""
	}
	inner, innerStart, ok := balancedParen(s, i)
	if !ok {
		return ""
	}
	closeIdx := innerStart + len(inner) // index of the matching ')'
	before, after := s[:i], ""
	if closeIdx+1 <= len(s) {
		after = s[closeIdx+1:]
	}
	if m := reUsingMethod.FindStringSubmatch(after); m != nil {
		return strings.ToLower(m[1])
	}
	if m := reUsingMethod.FindStringSubmatch(before); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// parenIdents returns the identifiers inside the first (...) of s, each in its
// source spelling.
func parenIdents(s string) []ident {
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return nil
	}
	inner, _, ok := balancedParen(s, i)
	if !ok {
		return nil
	}
	return splitIdentList(inner)
}

// splitIdentList reads a comma-separated column list: each item is cut at its
// first space (a trailing ASC/DESC) and kept in its source spelling; an item
// that names nothing is skipped.
func splitIdentList(s string) []ident {
	var out []ident
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		// drop trailing ASC/DESC and quotes
		if sp := strings.IndexByte(p, ' '); sp >= 0 {
			p = p[:sp]
		}
		if id := parseIdent(p); id.named() {
			out = append(out, id)
		}
	}
	return out
}

// firstToken splits s into its first whitespace-delimited token and the rest.
func firstToken(s string) (string, string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t\n")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

// splitTypeAndMods splits a column's tail into its type expression and the
// trailing modifiers, stopping the type at the first modifiers keyword at
// paren-depth 0. modifiers is the dialect's parse-and-ignore vocabulary
// (dialect.Modifiers) — this function itself stays dialect-free CODE.
func splitTypeAndMods(rest string, modifiers map[string]bool) (typeExpr, mods string) {
	depth := 0
	i := 0
	for i < len(rest) {
		if rest[i] == '(' {
			depth++
		} else if rest[i] == ')' {
			depth--
		} else if depth == 0 && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n') {
			word, _ := firstToken(rest[i:])
			kw := word
			if pi := strings.IndexByte(kw, '('); pi >= 0 {
				kw = kw[:pi]
			}
			// A nameless column constraint ends the type wherever its bare
			// twin's keyword would, a carriage return after CONSTRAINT
			// included (ADR 0098). CONSTRAINT is in every dialect's
			// modifiers; the check reads that data, not a dialect name.
			if modifiers[strings.ToUpper(kw)] || (modifiers["CONSTRAINT"] && startsNamelessColumnConstraint(rest[i:])) {
				return strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[i:])
			}
		}
		i++
	}
	return strings.TrimSpace(rest), ""
}

// part is a comma-separated fragment with its byte offset in the source.
type part struct {
	text string
	off  int
}

// textOff is the offset of the part's FIRST NON-WHITESPACE byte — the offset a
// LINE ANCHOR must be counted to (ADR 0045).
//
// off is the COMMA BOUNDARY: splitTopLevelParts starts each part at the byte
// after the separating ',' (or at 0 for the first one), which sits BEFORE the
// newline that separates the items in ordinary multi-line DDL. Counting newlines
// up to off therefore anchors every item one line EARLY, and the anchor is not
// cosmetic: the baseline fingerprint is stamped from the CONTENT of the line at
// the anchor, so a finding's committed identity was bound to the PREVIOUS item's
// text (measured on a real pg_dump: DB-053 reported `password` at the line
// reading `lastname character varying(255),`).
//
// A part that is entirely whitespace returns off unchanged rather than the
// offset past its end: there is no item text to anchor on, and moving the anchor
// forward across a trailing blank fragment would only push it onto an unrelated
// line.
func (p part) textOff() int {
	trimmed := strings.TrimLeft(p.text, " \t\r\n")
	if trimmed == "" {
		return p.off
	}
	return p.off + len(p.text) - len(trimmed)
}

// splitTopLevelParts splits by commas at paren-depth 0, respecting single-quoted
// strings, returning each fragment with its offset.
func splitTopLevelParts(s string) []part {
	var out []part
	depth, start := 0, 0
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\'' {
				inStr = false
			}
		case c == '\'':
			inStr = true
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, part{s[start:i], start})
			start = i + 1
		}
	}
	out = append(out, part{s[start:], start})
	return out
}

// balancedParen returns the content between the '(' at openIdx and its matching
// ')', the index just after '(', and ok. Respects single-quoted strings.
func balancedParen(s string, openIdx int) (inner string, innerStart int, ok bool) {
	if openIdx >= len(s) || s[openIdx] != '(' {
		return "", 0, false
	}
	depth := 0
	inStr := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\'' {
				inStr = false
			}
		case c == '\'':
			inStr = true
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return s[openIdx+1 : i], openIdx + 1, true
			}
		}
	}
	return "", 0, false
}

// normalizeName strips surrounding quotes and a schema qualifier (public.t -> t).
func normalizeName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Trim(s, `"`)
	return strings.TrimSpace(s)
}

// routineName strips a function/procedure argument list: f(int) -> f.
func routineName(s string) string {
	if i := strings.IndexByte(s, '('); i >= 0 {
		s = s[:i]
	}
	return normalizeName(s)
}

func containsWord(s, word string) bool {
	for _, f := range strings.Fields(s) {
		if f == word {
			return true
		}
	}
	return false
}

func trimPrefixFold(s, prefix string) string {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return strings.TrimSpace(s[len(prefix):])
	}
	return s
}
