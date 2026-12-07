package sqlddl_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// THE CENSUS OF IDENTIFIER-CASE FORMS (S6a point 8, ADR 0095).
//
// Every site where the reader compares a table, column, index or constraint
// name, spelled in another letter case or quoting than the declaration, with
// its verdict per dialect, held to the REAL parser's output. The verdicts:
//
//   - resolves: the reference reaches the declared object, and the model
//     stores the declared spelling for it.
//   - distinct: the database keeps the two spellings apart, and so does the
//     model (never merged, never folded).
//   - marks: codefit cannot tell which object is meant; every table that could
//     be involved is marked and nothing is applied to any of them.
//   - not handled: the site does not apply the case rule, for the reason the
//     row writes. What the row pins is today's behaviour, so a change to it is
//     a decision, not an accident.
//
// The schema fingerprint lists every table in the model, so a phantom table a
// case-only spelling created, or a table that went missing, shows up. A
// table's state is the set of reasons it is marked under: ambiguous
// (db.ReasonAmbiguousName), drop (db.ReasonUnresolvedDrop), never-declared
// (db.ReasonTableNeverDeclared), unproven (any other reason) — or proven.

const (
	caseResolves   = "resolves"
	caseDistinct   = "distinct"
	caseMarks      = "marks"
	caseNotHandled = "not handled"
)

func caseState(t db.Table) string {
	var states []string
	if strings.Contains(t.Note, string(db.ReasonAmbiguousName)) {
		states = append(states, "ambiguous")
	}
	if strings.Contains(t.Note, string(db.ReasonUnresolvedDrop)) {
		states = append(states, "drop")
	}
	if strings.Contains(t.Note, string(db.ReasonTableNeverDeclared)) {
		states = append(states, "never-declared")
	}
	if len(states) == 0 && !t.StructureProven() {
		states = append(states, "unproven")
	}
	if len(states) == 0 {
		return "proven"
	}
	return strings.Join(states, "+")
}

// schemaFingerprint is every table of the schema, sorted, each as
// name[fingerprint] with the state replaced by caseState.
func schemaFingerprint(s *db.Schema) string {
	var out []string
	for _, tb := range s.Tables {
		fp := fingerprint(tb)
		fp = fp[:strings.LastIndexByte(fp, ' ')] + " " + caseState(tb)
		out = append(out, tb.Name+"["+fp+"]")
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

type caseForm struct {
	name    string
	dialect sqlddl.Dialect
	sql     string
	verdict string
	want    string
}

func caseForms() []caseForm {
	pg, my, ts := sqlddl.Postgres(), sqlddl.MySQL(), sqlddl.SQLServer()
	return []caseForm{
		// ---------------- ALTER TABLE target ----------------
		{"pg ALTER TABLE target, unquoted other case", pg,
			"CREATE TABLE Users (id INT PRIMARY KEY);\nALTER TABLE USERS ADD COLUMN email TEXT;\n", caseResolves,
			"Users[cols=id,email pk=id idx= fk= proven]"},
		{"pg ALTER TABLE target, quoted lower-case declaration", pg,
			"CREATE TABLE \"users\" (id INT PRIMARY KEY);\nALTER TABLE Users ADD COLUMN email TEXT;\n", caseResolves,
			"users[cols=id,email pk=id idx= fk= proven]"},
		{"mysql ALTER TABLE target, backticks and other case", my,
			"CREATE TABLE `Users` (id INT PRIMARY KEY);\nALTER TABLE users ADD COLUMN email TEXT;\n", caseResolves,
			"Users[cols=id,email pk=id idx= fk= proven]"},
		{"tsql ALTER TABLE target, brackets and other case", ts,
			"CREATE TABLE [Users] (id INT PRIMARY KEY);\nALTER TABLE users ADD email NVARCHAR(50);\n", caseResolves,
			"Users[cols=id,email pk=id idx= fk= proven]"},
		{"pg ALTER TABLE target, schema-qualified other case", pg,
			"CREATE TABLE public.Users (id INT);\nALTER TABLE PUBLIC.USERS ADD COLUMN e INT;\n", caseResolves,
			"Users[cols=id,e pk= idx= fk= proven]"},

		// ---------------- CREATE INDEX … ON, index columns ----------------
		{"pg CREATE INDEX ON, table and columns in other case", pg,
			"CREATE TABLE Users (id INT PRIMARY KEY, Email TEXT);\nCREATE INDEX users_email ON USERS (EMAIL);\n", caseResolves,
			"Users[cols=id,Email pk=id idx=Email fk= proven]"},
		{"mysql CREATE INDEX ON, table and columns in other case", my,
			"CREATE TABLE Users (id INT PRIMARY KEY, Email TEXT);\nCREATE INDEX users_email ON users (EMAIL);\n", caseResolves,
			"Users[cols=id,Email pk=id idx=Email fk= proven]"},
		{"tsql CREATE INDEX ON, table and columns in other case", ts,
			"CREATE TABLE Users (id INT PRIMARY KEY, Email NVARCHAR(50));\nCREATE INDEX users_email ON [users] ([EMAIL]);\n", caseResolves,
			"Users[cols=id,Email pk=id idx=Email fk= proven]"},
		{"tsql CREATE INDEX ON one of two tables differing only in case", ts,
			"CREATE TABLE Ledger (id INT);\nCREATE TABLE LEDGER (id INT);\nCREATE INDEX ledger_id ON ledger (id);\n", caseMarks,
			"LEDGER[cols=id pk= idx= fk= ambiguous] Ledger[cols=id pk= idx= fk= ambiguous]"},

		// ---------------- primary key, unique, foreign-key local columns ----------------
		{"tsql PRIMARY KEY and UNIQUE column lists in other case", ts,
			"CREATE TABLE t (Id INT, Code INT, PRIMARY KEY (ID), UNIQUE (code));\n", caseResolves,
			"t[cols=Id,Code pk=Id idx=u:Code fk= proven]"},
		{"pg PRIMARY KEY column list written before the column it names", pg,
			"CREATE TABLE t (PRIMARY KEY (ID), Id INT, Code INT);\n", caseResolves,
			// The body is read before its column lists are resolved, so a
			// constraint may name a column declared after it.
			"t[cols=Id,Code pk=Id idx= fk= proven]"},
		{"mysql FOREIGN KEY local columns in other case, referenced table declared later", my,
			"CREATE TABLE child (id INT PRIMARY KEY, pid INT, FOREIGN KEY (PID) REFERENCES Parent (ID));\nCREATE TABLE parent (id INT PRIMARY KEY);\n", caseResolves,
			"child[cols=id,pid pk=id idx= fk=pid>parent.id proven] parent[cols=id pk=id idx= fk= proven]"},

		// ---------------- REFERENCES table and columns ----------------
		{"pg REFERENCES table and columns in other case", pg,
			"CREATE TABLE parent (id INT PRIMARY KEY);\nCREATE TABLE child (id INT PRIMARY KEY, pid INT REFERENCES PARENT (ID));\n", caseResolves,
			"child[cols=id,pid pk=id idx= fk=pid>parent.id proven] parent[cols=id pk=id idx= fk= proven]"},
		{"pg REFERENCES a quoted mixed-case name next to an unquoted declaration", pg,
			"CREATE TABLE parent (id INT PRIMARY KEY);\nCREATE TABLE child (id INT PRIMARY KEY, pid INT REFERENCES \"Parent\" (id));\n", caseDistinct,
			// "Parent" is not parent: the reference reaches no declared table and
			// is kept as written, as any reference to a table the migrations never
			// create always was.
			"child[cols=id,pid pk=id idx= fk=pid>Parent.id proven] parent[cols=id pk=id idx= fk= proven]"},
		{"mysql REFERENCES one of two tables differing only in case", my,
			"CREATE TABLE Ledger (id INT PRIMARY KEY);\nCREATE TABLE LEDGER (id INT PRIMARY KEY);\nCREATE TABLE line (id INT PRIMARY KEY, lid INT, FOREIGN KEY (lid) REFERENCES ledger (id));\n", caseMarks,
			"LEDGER[cols=id pk=id idx= fk= ambiguous] Ledger[cols=id pk=id idx= fk= ambiguous] line[cols=id,lid pk=id idx= fk=lid>ledger.id ambiguous]"},

		// ---------------- ADD / DROP / ALTER / RENAME COLUMN ----------------
		{"pg ADD COLUMN IF NOT EXISTS of a column held in other case", pg,
			"CREATE TABLE t (id INT, email TEXT);\nALTER TABLE t ADD COLUMN IF NOT EXISTS EMAIL TEXT;\n", caseResolves,
			"t[cols=id,email pk= idx= fk= proven]"},
		{"tsql ADD of a column that may be one of two differing only in case", ts,
			"CREATE TABLE t (id INT, Code INT, CODE INT);\nALTER TABLE t ADD code INT;\n", caseMarks,
			"t[cols=id,Code,CODE pk= idx= fk= ambiguous]"},
		{"mysql two columns differing only in case, which the database refuses", my,
			"CREATE TABLE t (id INT, Code INT, CODE INT);\n", caseMarks,
			"t[cols=id,Code,CODE pk= idx= fk= ambiguous]"},
		{"pg DROP COLUMN in other case", pg,
			"CREATE TABLE t (id INT, Email TEXT);\nALTER TABLE t DROP COLUMN EMAIL;\n", caseResolves,
			"t[cols=id pk= idx= fk= proven]"},
		{"pg a column declared twice exactly, then DROP COLUMN", pg,
			"CREATE TABLE t (id INT, a INT, a INT);\nALTER TABLE t DROP COLUMN a;\n", caseResolves,
			// An exact repeat is one name, reduced as before ADR 0095: the drop
			// takes both declarations, and nothing is marked.
			"t[cols=id pk= idx= fk= proven]"},
		{"tsql DROP COLUMN that may be one of two differing only in case", ts,
			"CREATE TABLE t (id INT, Code INT, CODE INT);\nALTER TABLE t DROP COLUMN code;\n", caseMarks,
			"t[cols=id,Code,CODE pk= idx= fk= ambiguous]"},
		{"pg ALTER COLUMN in other case", pg,
			"CREATE TABLE t (id INT, Email TEXT);\nALTER TABLE t ALTER COLUMN EMAIL TYPE VARCHAR(10);\n", caseNotHandled,
			// ALTER COLUMN is a recognized skip in every case (a column's type
			// change is not modeled), so the spelling decides nothing.
			"t[cols=id,Email pk= idx= fk= proven]"},
		{"pg RENAME COLUMN in other case", pg,
			"CREATE TABLE t (id INT, Email TEXT);\nALTER TABLE t RENAME COLUMN EMAIL TO mail;\n", caseNotHandled,
			// Column renames are not modeled in any case: the model keeps the
			// declared name, exactly as it does for an exact spelling.
			"t[cols=id,Email pk= idx= fk= proven]"},

		// ---------------- DROP TABLE ----------------
		{"pg DROP TABLE in other case", pg,
			"CREATE TABLE Users (id INT);\nCREATE TABLE keep (id INT);\nDROP TABLE USERS;\n", caseResolves,
			"keep[cols=id pk= idx= fk= proven]"},
		{"mysql DROP TABLE in other case, one candidate", my,
			"CREATE TABLE Users (id INT);\nCREATE TABLE keep (id INT);\nDROP TABLE users;\n", caseResolves,
			"keep[cols=id pk= idx= fk= proven]"},
		{"tsql DROP TABLE in other case, one candidate", ts,
			"CREATE TABLE Users (id INT);\nCREATE TABLE keep (id INT);\nDROP TABLE [USERS];\n", caseResolves,
			"keep[cols=id pk= idx= fk= proven]"},
		{"mysql DROP TABLE of one of two tables differing only in case", my,
			"CREATE TABLE Ledger (id INT);\nCREATE TABLE LEDGER (id INT);\nDROP TABLE ledger;\n", caseMarks,
			"LEDGER[cols=id pk= idx= fk= ambiguous] Ledger[cols=id pk= idx= fk= ambiguous]"},

		// ---------------- table, index and constraint renames ----------------
		{"mysql RENAME TABLE of a name in other case, then DROP INDEX on the new name", my,
			"CREATE TABLE Users (id INT);\nCREATE INDEX users_ix ON Users (id);\nRENAME TABLE USERS TO members;\nDROP INDEX users_ix ON MEMBERS;\n", caseMarks,
			// The renamed table is found under either spelling, and the drop that
			// names it under its new name marks it (ADR 0094: objects are not moved
			// between table names).
			"Users[cols=id pk= idx=id fk= drop]"},
		{"tsql sp_rename of a table in other case, then DROP INDEX on the new name", ts,
			"CREATE TABLE Users (id INT);\nCREATE INDEX users_ix ON Users (id);\nEXEC sp_rename 'USERS', 'members';\nDROP INDEX users_ix ON MEMBERS;\n", caseMarks,
			"Users[cols=id pk= idx=id fk= drop]"},
		{"pg ALTER INDEX RENAME and DROP INDEX in other case", pg,
			"CREATE TABLE a (id INT, x INT);\nCREATE INDEX IX_A ON a (x);\nALTER INDEX ix_a RENAME TO IX_B;\nDROP INDEX ix_b;\n", caseResolves,
			"a[cols=id,x pk= idx= fk= proven]"},
		{"mysql RENAME INDEX and DROP INDEX in other case", my,
			"CREATE TABLE a (id INT, x INT, KEY IX_A (x));\nALTER TABLE a RENAME INDEX ix_a TO IX_B;\nDROP INDEX ix_b ON A;\n", caseResolves,
			"a[cols=id,x pk= idx= fk= proven]"},

		// ---------------- DROP INDEX and DROP CONSTRAINT names ----------------
		{"mysql DROP INDEX name in other case", my,
			"CREATE TABLE a (id INT, x INT);\nCREATE INDEX A_X ON a (x);\nDROP INDEX a_x ON a;\n", caseResolves,
			"a[cols=id,x pk= idx= fk= proven]"},
		{"tsql DROP CONSTRAINT of a name two constraints spell differently", ts,
			"CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE a (id INT, pid INT, CONSTRAINT FK_A FOREIGN KEY (pid) REFERENCES p (id), CONSTRAINT Fk_A FOREIGN KEY (pid) REFERENCES p (id));\nALTER TABLE a DROP CONSTRAINT fk_a;\n", caseMarks,
			"a[cols=id,pid pk= idx= fk=pid>p.id|pid>p.id drop] p[cols=id pk=id idx= fk= proven]"},
		{"tsql DROP CONSTRAINT exact spelling among two", ts,
			"CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE a (id INT, pid INT, CONSTRAINT FK_A FOREIGN KEY (pid) REFERENCES p (id), CONSTRAINT Fk_A FOREIGN KEY (pid) REFERENCES p (id));\nALTER TABLE a DROP CONSTRAINT Fk_A;\n", caseResolves,
			"a[cols=id,pid pk= idx= fk=pid>p.id proven] p[cols=id pk=id idx= fk= proven]"},

		// ---------------- the known-non-table check ----------------
		{"pg ALTER TABLE of a view in other case", pg,
			"CREATE VIEW Active_Users AS SELECT 1;\nALTER TABLE ACTIVE_USERS OWNER TO admin;\n", caseResolves,
			// The name reaches the view, so no table is materialized for it.
			""},
		{"pg ALTER TABLE of a sequence in other case", pg,
			"CREATE SEQUENCE Order_Seq;\nALTER TABLE order_seq OWNER TO admin;\n", caseResolves,
			""},

		// ---------------- schema qualifiers ----------------
		{"pg two schemas, one name in two cases", pg,
			"CREATE TABLE a.users (id INT);\nCREATE TABLE b.USERS (id INT, c INT);\n", caseNotHandled,
			// Schema qualifiers collapse in the model (a limit older than ADR
			// 0095): the second declaration is read as a re-declaration of the
			// first and marks it, as a.users next to b.users always did.
			"users[cols=id pk= idx= fk= unproven]"},

		// ---------------- negative fixtures: never merged, never folded ----------------
		{"pg quoted mixed case next to unquoted", pg,
			"CREATE TABLE \"Users\" (id INT);\nCREATE TABLE users (id INT, b INT);\nALTER TABLE USERS ADD COLUMN c INT;\n", caseDistinct,
			"Users[cols=id pk= idx= fk= proven] users[cols=id,b,c pk= idx= fk= proven]"},
		{"pg unquoted Users next to quoted \"Users\": one displayed name", pg,
			"CREATE TABLE Users (id INT);\nCREATE TABLE \"Users\" (id INT, b INT);\n", caseDistinct,
			// Two objects the model shows under one name: kept apart, both marked
			// (ADR 0095, the hard edge of point 4).
			"Users[cols=id pk= idx= fk= ambiguous] Users[cols=id,b pk= idx= fk= ambiguous]"},
		{"mysql two tables differing only in case, exact reference", my,
			"CREATE TABLE Ledger (id INT);\nCREATE TABLE LEDGER (id INT);\nALTER TABLE LEDGER ADD COLUMN c INT;\n", caseDistinct,
			"LEDGER[cols=id,c pk= idx= fk= proven] Ledger[cols=id pk= idx= fk= proven]"},
		{"mysql two tables differing only in case, third spelling", my,
			"CREATE TABLE Ledger (id INT);\nCREATE TABLE LEDGER (id INT);\nALTER TABLE ledger ADD COLUMN c INT;\n", caseMarks,
			"LEDGER[cols=id pk= idx= fk= ambiguous] Ledger[cols=id pk= idx= fk= ambiguous]"},
		{"tsql two tables differing only in case, exact reference", ts,
			"CREATE TABLE [Ledger] (id INT);\nCREATE TABLE [LEDGER] (id INT);\nALTER TABLE [Ledger] ADD c INT;\n", caseDistinct,
			"LEDGER[cols=id pk= idx= fk= proven] Ledger[cols=id,c pk= idx= fk= proven]"},
		{"tsql two tables differing only in case, third spelling", ts,
			"CREATE TABLE [Ledger] (id INT);\nCREATE TABLE [LEDGER] (id INT);\nALTER TABLE [ledger] ADD c INT;\n", caseMarks,
			"LEDGER[cols=id pk= idx= fk= ambiguous] Ledger[cols=id pk= idx= fk= ambiguous]"},
		{"pg quoted name containing a dot, referenced in other case", pg,
			"CREATE TABLE \"Acme.Users\" (id INT);\nALTER TABLE \"acme.users\" ADD COLUMN c INT;\n", caseDistinct,
			// Quoted, so the case is exact: "acme.users" is another table, which
			// no CREATE TABLE declared.
			"Users[cols=id pk= idx= fk= proven] users[cols=c pk= idx= fk= never-declared]"},
		{"pg quoted name containing a dot next to a table it would show as", pg,
			"CREATE TABLE \"Acme.Users\" (id INT);\nCREATE TABLE \"Users\" (id INT, b INT);\nALTER TABLE \"Acme.Users\" ADD COLUMN c INT;\n", caseDistinct,
			// The dot belongs to the name, so the two are distinct and the
			// column reaches the first; both show as Users, so both are marked.
			"Users[cols=id,b pk= idx= fk= ambiguous] Users[cols=id,c pk= idx= fk= ambiguous]"},
		{"pg quoted name with an escaped quote, exact reference", pg,
			"CREATE TABLE \"a\"\"b\" (id INT);\nALTER TABLE \"a\"\"b\" ADD COLUMN c INT;\n", caseResolves,
			"a\"\"b[cols=id,c pk= idx= fk= proven]"},
		{"pg quoted name with an escaped quote, other case", pg,
			"CREATE TABLE \"a\"\"b\" (id INT);\nALTER TABLE \"A\"\"B\" ADD COLUMN c INT;\n", caseDistinct,
			"A\"\"B[cols=c pk= idx= fk= never-declared] a\"\"b[cols=id pk= idx= fk= proven]"},
		{"pg non-ASCII column differing only in the case of a non-ASCII letter", pg,
			"CREATE TABLE t (id INT, Ñandu INT);\nCREATE INDEX t_ix ON t (ñandu);\n", caseDistinct,
			// Folding is ASCII-only: Ñ and ñ are compared exactly, so the index
			// column is kept as written and attached to nothing.
			"t[cols=id,Ñandu pk= idx=ñandu fk= proven]"},
		{"mysql non-ASCII column differing only in the case of a non-ASCII letter", my,
			"CREATE TABLE t (id INT, Ñandu INT);\nCREATE INDEX t_ix ON t (ñandu);\n", caseDistinct,
			"t[cols=id,Ñandu pk= idx=ñandu fk= proven]"},
		{"pg a string literal and a comment spelling the table in other case", pg,
			"CREATE TABLE users (id INT);\nCOMMENT ON TABLE users IS 'ALTER TABLE USERS ADD COLUMN x INT';\n-- ALTER TABLE USERS ADD COLUMN y INT\nINSERT INTO users (id) VALUES (1);\n", caseDistinct,
			"users[cols=id pk= idx= fk= proven]"},
	}
}

// TestIdentifierCase_Census holds every listed form to its verdict and its
// whole-schema fingerprint.
func TestIdentifierCase_Census(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range caseForms() {
		if seen[f.name] {
			t.Fatalf("duplicate census row %q", f.name)
		}
		seen[f.name] = true
		t.Run(f.name, func(t *testing.T) {
			s := parseOne(t, f.dialect, f.sql)
			if got := schemaFingerprint(s); got != f.want {
				t.Errorf("schema:\n got  %s\n want %s", got, f.want)
			}
			ambiguous := false
			for _, tb := range s.Tables {
				ambiguous = ambiguous || strings.Contains(tb.Note, string(db.ReasonAmbiguousName))
			}
			switch f.verdict {
			case caseResolves, caseNotHandled:
				if ambiguous {
					t.Errorf("verdict %q but a table is marked by an ambiguous name", f.verdict)
				}
			case caseMarks:
				marked := false
				for _, tb := range s.Tables {
					marked = marked || tb.MayHoldDroppedStructure()
				}
				if !marked {
					t.Errorf("verdict %q but no table is marked so its rules abstain", f.verdict)
				}
			case caseDistinct:
			default:
				t.Fatalf("unknown verdict %q", f.verdict)
			}
		})
	}
}

// TestIdentifierCase_NotHandledSitesKeepTheirSpelling pins the name sites that
// do not apply the case rule (ADR 0095 declares each): they store the name as
// written, as before.
func TestIdentifierCase_NotHandledSitesKeepTheirSpelling(t *testing.T) {
	t.Run("a trigger's table", func(t *testing.T) {
		// A trigger is not structure a table rule reads as present; its table
		// is kept as the statement spells it.
		s := parseOne(t, sqlddl.Postgres(), "CREATE TABLE users (id INT);\n"+
			"CREATE FUNCTION touch() RETURNS trigger AS $$ BEGIN RETURN NEW; END $$ LANGUAGE plpgsql;\n"+
			"CREATE TRIGGER users_touch BEFORE UPDATE ON USERS FOR EACH ROW EXECUTE FUNCTION touch();\n")
		if len(s.Triggers) != 1 || s.Triggers[0].Table != "USERS" {
			t.Fatalf("triggers = %+v, want one on USERS as written", s.Triggers)
		}
	})
	t.Run("a partition child's parent", func(t *testing.T) {
		// The child is marked partition-child whatever its parent's spelling;
		// Partitioning.Of is the parent as written.
		s := parseOne(t, sqlddl.Postgres(), "CREATE TABLE Events (id INT, at DATE) PARTITION BY RANGE (at);\n"+
			"CREATE TABLE ev_2024 PARTITION OF EVENTS FOR VALUES FROM ('2024-01-01') TO ('2025-01-01');\n")
		var of string
		for _, tb := range s.Tables {
			if tb.Name == "ev_2024" {
				of = tb.Partitioning.Of
			}
		}
		if of != "EVENTS" {
			t.Fatalf("ev_2024 Partitioning.Of = %q, want EVENTS as written", of)
		}
	})
}
