package db_test

import (
	"strings"
	"testing"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// THE DEFECT THIS FILE CLOSES (S6a, ADR 0095).
//
// The SQL reader compared every identifier as an exact string. A name written
// once as Users and once as users was two names, so ALTER TABLE users after
// CREATE TABLE Users built a second, phantom table and the real one never got
// the column; REFERENCES Parent(ID) was never attached to parent(id); an index
// on (PID) did not cover a foreign key on pid. Each of those is a finding that
// disappears or one that is invented.
//
// The property these tests pin: for every table that ends the replay with its
// structure proven, each reference in the migrations is attached to the object
// the database would attach it to under the configured dialect. A case-only
// spelling never creates a second table; two objects the database keeps apart
// are never merged; when codefit cannot tell, every table that could be
// involved is marked not proven and the scan says so.
//
// Every test drives the REAL sensor over the REAL SQL parser. The names are
// invented.

// ambiguousNameReason is the words the note and the table carry for a table
// marked by this task. Spelled here, not read from the core constant, so a
// change to the user-facing sentence is a visible test change.
const ambiguousNameReason = "codefit could not tell which table, column, index or constraint a name on this table refers to"

type caseDialect struct {
	name    string
	dialect sqlddl.Dialect
}

func caseDialects() []caseDialect {
	return []caseDialect{
		{"postgresql", sqlddl.Postgres()},
		{"mysql", sqlddl.MySQL()},
		{"sqlserver", sqlddl.SQLServer()},
	}
}

// columnNames lists a table's columns in model order.
func columnNames(tb coredb.Table) string {
	var out []string
	for _, c := range tb.Columns {
		out = append(out, c.Name)
	}
	return strings.Join(out, ",")
}

// A reference spelled in another case reaches the table it names: no phantom
// table, and the column and the index land on the declared table.
func TestIdentifierCase_ACaseDifferentReferenceReachesTheDeclaredTable(t *testing.T) {
	cases := []struct {
		name    string
		dialect sqlddl.Dialect
		sql     string
		table   string
	}{
		{"postgresql unquoted", sqlddl.Postgres(),
			"CREATE TABLE Users (id INT PRIMARY KEY);\nALTER TABLE users ADD COLUMN email TEXT;\nCREATE INDEX ix_users_email ON USERS (EMAIL);\n", "Users"},
		{"postgresql quoted lower-case declaration", sqlddl.Postgres(),
			"CREATE TABLE \"users\" (id INT PRIMARY KEY);\nALTER TABLE Users ADD COLUMN email TEXT;\nCREATE INDEX ix_users_email ON USERS (Email);\n", "users"},
		{"mysql backticks", sqlddl.MySQL(),
			"CREATE TABLE `Users` (id INT PRIMARY KEY);\nALTER TABLE users ADD COLUMN email VARCHAR(40);\nCREATE INDEX ix_users_email ON `USERS` (EMAIL);\n", "Users"},
		{"sqlserver brackets", sqlddl.SQLServer(),
			"CREATE TABLE [Users] (id INT PRIMARY KEY);\nALTER TABLE users ADD email NVARCHAR(40);\nCREATE INDEX ix_users_email ON [USERS] (EMAIL);\n", "Users"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := dropAudit(t, c.dialect, map[string]string{"V1__init.sql": c.sql})
			if got := strings.Join(tableNames(r), ","); got != c.table {
				t.Fatalf("tables = %s, want only %s: a case-only spelling created a second table", got, c.table)
			}
			tb := modelTable(t, r, c.table)
			if got := columnNames(tb); got != "id,email" {
				t.Fatalf("%s columns = %s, want id,email", c.table, got)
			}
			if got := strings.Join(indexColumnSets(tb), "|"); got != "email" {
				t.Fatalf("%s indexes = %s, want one index on the declared column email", c.table, got)
			}
			if !tb.StructureProven() {
				t.Fatalf("%s not proven: note=%q", c.table, tb.Note)
			}
			if got := surfaceOfCategory(r, surface.CategoryDBTableStructureUnproven); len(got) != 0 {
				t.Fatalf("db-table-structure-unproven items = %d, want 0 (no phantom table)", len(got))
			}
		})
	}
}

// A foreign key whose REFERENCES spells the parent and its column in another
// case is attached to them, so DB-051 compares the real types — whether the
// parent is declared before or after the child.
func TestIdentifierCase_ACaseDifferentReferencesIsAttached(t *testing.T) {
	const parent = "CREATE TABLE parent (id INT PRIMARY KEY);\n"
	child := func(ref string) string {
		return "CREATE TABLE child (id INT PRIMARY KEY, pid VARCHAR(20), CONSTRAINT fk_child_parent FOREIGN KEY (pid) REFERENCES " + ref + ");\n"
	}
	for _, d := range caseDialects() {
		for _, order := range []string{"parent first", "child first"} {
			for _, ref := range []string{"parent(id)", "Parent(ID)"} {
				t.Run(d.name+"/"+order+"/"+ref, func(t *testing.T) {
					sql := parent + child(ref)
					if order == "child first" {
						sql = child(ref) + parent
					}
					r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": sql})
					fk := modelTable(t, r, "child").ForeignKeys
					if len(fk) != 1 || fk[0].RefTable != "parent" || strings.Join(fk[0].RefColumns, ",") != "id" {
						t.Fatalf("child foreign keys = %+v, want one referencing parent(id) as declared", fk)
					}
					if got := surfaceOfCategory(r, surface.CategoryDBFKTextType); len(got) != 1 {
						t.Fatalf("db-fk-text-type items = %d, want 1: a text column referencing an integer key", len(got))
					}
					if strings.Join(tableNames(r), ",") != "child,parent" {
						t.Fatalf("tables = %v", tableNames(r))
					}
				})
			}
		}
	}
}

// An index whose column list spells the foreign-key column in another case
// covers that foreign key: DB-001 has nothing to say. The control without the
// index proves DB-001 does speak on this fixture.
func TestIdentifierCase_ACaseDifferentIndexCoversItsForeignKey(t *testing.T) {
	const base = "CREATE TABLE parent (id INT PRIMARY KEY);\n" +
		"CREATE TABLE child (id INT PRIMARY KEY, pid INT, CONSTRAINT fk_child_parent FOREIGN KEY (pid) REFERENCES parent(id));\n"
	for _, d := range caseDialects() {
		t.Run(d.name, func(t *testing.T) {
			control := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": base})
			if got := surfaceOfCategory(control, surface.CategoryDBFKNoIndex); len(got) != 1 {
				t.Fatalf("control: db-fk-no-index items = %d, want 1", len(got))
			}
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": base + "CREATE INDEX ix_child_pid ON child (PID);\n"})
			if got := surfaceOfCategory(r, surface.CategoryDBFKNoIndex); len(got) != 0 {
				t.Fatalf("db-fk-no-index items = %d, want 0: the index on PID covers the foreign key on pid", len(got))
			}
			if got := strings.Join(indexColumnSets(modelTable(t, r, "child")), "|"); got != "pid" {
				t.Fatalf("child indexes = %s, want pid (the declared spelling)", got)
			}
		})
	}
}

// Two indexes over one column spelled in two cases are duplicates, and DB-011
// says so. The control spelled the same way proves the rule fires here.
func TestIdentifierCase_CaseDifferentDuplicateIndexesAreReported(t *testing.T) {
	for _, d := range caseDialects() {
		t.Run(d.name, func(t *testing.T) {
			sql := "CREATE TABLE account (id INT PRIMARY KEY, Code INT);\nCREATE INDEX ix_account_code ON account (code);\nCREATE INDEX ix_account_code2 ON account (CODE);\n"
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": sql})
			if got := surfaceOfCategory(r, surface.CategoryDBDupIndex); len(got) != 1 {
				t.Fatalf("db-duplicate-index items = %d, want 1 (indexes %v)", len(got), indexColumnSets(modelTable(t, r, "account")))
			}
		})
	}
}

// A DROP COLUMN spelled in another case removes the declared column.
func TestIdentifierCase_ACaseDifferentDropColumnRemovesTheColumn(t *testing.T) {
	for _, d := range caseDialects() {
		t.Run(d.name, func(t *testing.T) {
			sql := "CREATE TABLE account (id INT PRIMARY KEY, Email VARCHAR(40), b INT);\nALTER TABLE account DROP COLUMN EMAIL;\n"
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": sql})
			tb := modelTable(t, r, "account")
			if got := columnNames(tb); got != "id,b" {
				t.Fatalf("account columns = %s, want id,b", got)
			}
			if !tb.StructureProven() {
				t.Fatalf("account not proven: %q", tb.Note)
			}
		})
	}
}

// Under PostgreSQL a quoted mixed-case name is exact, so "Users" and an
// unquoted users are two tables: the ALTER reaches the never-declared users,
// and "Users" is left exactly as declared.
func TestIdentifierCase_PostgresQuotedMixedCaseStaysDistinct(t *testing.T) {
	r := pgDropAudit(t, map[string]string{"V1__init.sql": "CREATE TABLE \"Users\" (id INT PRIMARY KEY);\nALTER TABLE users ADD COLUMN email TEXT;\n"})
	if got := strings.Join(tableNames(r), ","); got != "Users,users" {
		t.Fatalf("tables = %s, want Users,users: the quoted name was folded", got)
	}
	declared := modelTable(t, r, "Users")
	if got := columnNames(declared); got != "id" || !declared.StructureProven() {
		t.Fatalf("\"Users\" columns=%s proven=%v, want id and proven", got, declared.StructureProven())
	}
	phantom := modelTable(t, r, "users")
	if phantom.StructureProven() || !strings.Contains(phantom.Note, "no CREATE TABLE statement was ever seen") {
		t.Fatalf("users proven=%v note=%q, want the never-declared mark", phantom.StructureProven(), phantom.Note)
	}
}

// Where the dialect makes table names depend on a server setting, a spelling
// that matches two declared tables only in case cannot be told apart: every
// candidate is marked, the note names them, and no rule opines on them.
func TestIdentifierCase_AnAmbiguousSettingDependentReferenceMarksEveryCandidate(t *testing.T) {
	for _, d := range []caseDialect{{"mysql", sqlddl.MySQL()}, {"sqlserver", sqlddl.SQLServer()}} {
		t.Run(d.name, func(t *testing.T) {
			sql := "CREATE TABLE Ledger (id INT PRIMARY KEY, amount INT);\n" +
				"CREATE TABLE LEDGER (id INT PRIMARY KEY, amount INT);\n" +
				"CREATE INDEX ix_ledger_amount ON ledger (amount);\n" +
				"CREATE INDEX ix_ledger_amount2 ON ledger (amount);\n"
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": sql})
			if got := strings.Join(tableNames(r), ","); got != "LEDGER,Ledger" {
				t.Fatalf("tables = %s, want LEDGER,Ledger and no phantom ledger", got)
			}
			for _, name := range []string{"Ledger", "LEDGER"} {
				tb := modelTable(t, r, name)
				if !tb.MayHoldDroppedStructure() || tb.StructureProven() {
					t.Fatalf("%s proven=%v note=%q: want marked by the ambiguous name", name, tb.StructureProven(), tb.Note)
				}
				if !strings.Contains(tb.Note, ambiguousNameReason) {
					t.Fatalf("%s note=%q does not carry the ambiguous-name reason", name, tb.Note)
				}
				if len(tb.Indexes) != 0 {
					t.Fatalf("%s indexes = %v: an ambiguous statement was applied to one candidate", name, indexColumnSets(tb))
				}
				if len(tb.Unreduced) == 0 || !strings.Contains(tb.Unreduced[0].Text, "ON ledger") || tb.Unreduced[0].Pos.Line != 3 {
					t.Fatalf("%s unreduced = %+v, want the statement text and its line", name, tb.Unreduced)
				}
			}
			if len(r.Res.Findings) != 0 || len(r.Res.Surface) != 0 {
				t.Fatalf("findings=%d surface=%d over marked tables, want none", len(r.Res.Findings), len(r.Res.Surface))
			}
			if !strings.Contains(r.Note, ambiguousNameReason) || !strings.Contains(r.Note, "Ledger, LEDGER") {
				t.Fatalf("the note does not name the marked tables and the reason: %q", r.Note)
			}
			if !strings.Contains(r.Note, "and so did every rule that reads an index, a key or a foreign key as present") {
				t.Fatalf("the note understates what abstained: %q", r.Note)
			}
		})
	}
}

// The control for the test above: the exact spelling reaches its own table and
// nothing is marked.
func TestIdentifierCase_AnExactSettingDependentReferenceReachesItsTable(t *testing.T) {
	for _, d := range []caseDialect{{"mysql", sqlddl.MySQL()}, {"sqlserver", sqlddl.SQLServer()}} {
		t.Run(d.name, func(t *testing.T) {
			sql := "CREATE TABLE Ledger (id INT PRIMARY KEY, amount INT);\n" +
				"CREATE TABLE LEDGER (id INT PRIMARY KEY, amount INT);\n" +
				"CREATE INDEX ix_ledger_amount ON LEDGER (amount);\n"
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": sql})
			for name, want := range map[string]string{"Ledger": "", "LEDGER": "amount"} {
				tb := modelTable(t, r, name)
				if !tb.StructureProven() {
					t.Fatalf("%s not proven: %q", name, tb.Note)
				}
				if got := strings.Join(indexColumnSets(tb), "|"); got != want {
					t.Fatalf("%s indexes = %q, want %q", name, got, want)
				}
			}
		})
	}
}

// PostgreSQL's hard edge: an unquoted Users is really users, and a quoted
// "Users" is another table the model would show under the same name. They are
// kept apart and both are marked, so no rule that looks a table up by name can
// read one as the other.
func TestIdentifierCase_PostgresTwoTablesShownUnderOneNameAreKeptApartAndMarked(t *testing.T) {
	r := pgDropAudit(t, map[string]string{"V1__init.sql": "CREATE TABLE Users (id INT PRIMARY KEY);\n" +
		"CREATE TABLE \"Users\" (id INT PRIMARY KEY, email TEXT);\n" +
		"CREATE TABLE login (id INT PRIMARY KEY, user_id TEXT REFERENCES \"Users\"(id));\n"})
	var users []coredb.Table
	for _, tb := range r.Schema.Tables {
		if tb.Name == "Users" {
			users = append(users, tb)
		}
	}
	if len(users) != 2 {
		t.Fatalf("tables named Users = %d, want 2 kept apart (tables %v)", len(users), tableNames(r))
	}
	if columnNames(users[0]) != "id" || columnNames(users[1]) != "id,email" {
		t.Fatalf("columns = %s / %s: the two tables were merged", columnNames(users[0]), columnNames(users[1]))
	}
	for _, tb := range append(users, modelTable(t, r, "login")) {
		if !tb.MayHoldDroppedStructure() || !strings.Contains(tb.Note, ambiguousNameReason) {
			t.Fatalf("%s note=%q: want marked by the ambiguous name", tb.Name, tb.Note)
		}
	}
	if got := surfaceOfCategory(r, surface.CategoryDBFKTextType); len(got) != 0 {
		t.Fatalf("db-fk-text-type items = %d over a reference to one of two tables shown as Users, want 0", len(got))
	}
}

// A table marked by an ambiguous name is held to the same table of rules as a
// table an unresolved DROP marked (ADR 0094's table, extended by ADR 0095):
// the rules that read indexes, keys or foreign keys as present abstain, the
// absence-based ones abstain, and the ones reading nothing such a statement can
// misattach keep opining. MySQL, where table names depend on a setting.
func TestIdentifierCase_AnAmbiguityMarkIsHeldToTheTableOfRules(t *testing.T) {
	audit := func(v2 string) coredb.Schema {
		r := dropAudit(t, sqlddl.MySQL(), map[string]string{
			"V1__init.sql":   dropRuleFixtureV1,
			"V2__change.sql": v2,
		})
		return *r.Schema
	}
	// Each candidate pair is one fixture table and a twin declared in upper
	// case; the third spelling cannot be told apart, so it marks both.
	const twins = "CREATE TABLE LEDGER (id INT PRIMARY KEY, created_at TIMESTAMP);\n" +
		"CREATE TABLE LEDGER_LINE (id INT PRIMARY KEY, created_at TIMESTAMP);\n"
	marked := audit(twins + "ALTER TABLE Ledger ADD COLUMN note TEXT;\nALTER TABLE Ledger_Line ADD COLUMN note TEXT;\n")
	control := audit(twins + "ALTER TABLE ledger ADD COLUMN note TEXT;\nALTER TABLE ledger_line ADD COLUMN note TEXT;\n")
	for _, tb := range marked.Tables {
		want := strings.EqualFold(tb.Name, "ledger") || strings.EqualFold(tb.Name, "ledger_line")
		if tb.MayHoldDroppedStructure() != want {
			t.Fatalf("marked variant: %s MayHoldDroppedStructure=%v, want %v (note=%q)", tb.Name, tb.MayHoldDroppedStructure(), want, tb.Note)
		}
	}
	for _, tb := range control.Tables {
		if !tb.StructureProven() {
			t.Fatalf("control variant: %s not proven (note=%q)", tb.Name, tb.Note)
		}
	}
	mc, cc := ruleCounts(marked), ruleCounts(control)
	exercised := 0
	for _, row := range dropRuleTable {
		c, ran := cc[row.id]
		if !ran || c == 0 {
			continue
		}
		exercised++
		m := mc[row.id]
		switch row.verdict {
		case verdictAbstainsOnUnproven, verdictAbstainsOnDropMark, verdictRoutesUnproven:
			// The twins are proven in the control and marked here, so any item
			// the rule emits on the marked schema is over a marked table.
			if m != 0 {
				t.Errorf("%s (%s): %d item(s) on the ambiguity-marked schema, want 0 (control: %d)", row.id, row.verdict, m, c)
			}
		case verdictUnaffected:
			if m != c {
				t.Errorf("%s (%s): %d item(s) marked, %d control — a rule reading nothing a name can misattach must keep opining", row.id, row.verdict, m, c)
			}
		}
	}
	for _, id := range []string{"DB-001", "DB-011a", "DB-011b", "DB-051", "DB-052", "DB-053", "DB-010", "DB-013"} {
		if cc[id] == 0 {
			t.Errorf("fixture does not exercise %s under MySQL", id)
		}
	}
	if exercised < 8 {
		t.Errorf("rows exercised = %d, want at least 8", exercised)
	}
}

// No case-different spelling, no change: a scan that spells every name one way
// is reduced exactly as before — the positive control that the tests above do
// not pass because every reference now marks. The names are mixed case on
// purpose: what the model stores is the declared spelling, never a folded key.
func TestIdentifierCase_OneSpellingIsReducedAsBefore(t *testing.T) {
	for _, d := range caseDialects() {
		t.Run(d.name, func(t *testing.T) {
			r := dropAudit(t, d.dialect, map[string]string{"V1__init.sql": "CREATE TABLE Parent (Id INT PRIMARY KEY);\n" +
				"CREATE TABLE Child (Id INT PRIMARY KEY, ParentId INT, CONSTRAINT fk_child_parent FOREIGN KEY (ParentId) REFERENCES Parent(Id));\n" +
				"CREATE INDEX ix_child_parent ON Child (ParentId);\nALTER TABLE Child ADD COLUMN Note INT;\n"})
			if got := strings.Join(tableNames(r), ","); got != "Child,Parent" {
				t.Fatalf("tables = %s, want Child,Parent", got)
			}
			for _, tb := range r.Schema.Tables {
				if !tb.StructureProven() {
					t.Fatalf("%s not proven: %q", tb.Name, tb.Note)
				}
			}
			child := modelTable(t, r, "Child")
			if got := columnNames(child); got != "Id,ParentId,Note" {
				t.Fatalf("Child columns = %s, want Id,ParentId,Note", got)
			}
			if len(child.ForeignKeys) != 1 || strings.Join(child.ForeignKeys[0].Columns, ",") != "ParentId" ||
				child.ForeignKeys[0].RefTable != "Parent" || strings.Join(child.ForeignKeys[0].RefColumns, ",") != "Id" {
				t.Fatalf("Child foreign keys = %+v, want ParentId > Parent(Id) as declared", child.ForeignKeys)
			}
			if got := strings.Join(indexColumnSets(child), ";"); got != "ParentId" {
				t.Fatalf("Child indexes = %s, want ParentId", got)
			}
			if r.Note != "" && strings.Contains(r.Note, ambiguousNameReason) {
				t.Fatalf("note mentions an ambiguous name: %q", r.Note)
			}
		})
	}
}

// The note's closing sentence about the code×schema cross names the tables it
// abstains on: once a table is marked by an ambiguous name, saying only "an
// unresolved DROP" would understate it. The exception for the other unproven
// table stays word for word.
func TestIdentifierCase_NoteSaysTheCrossAbstainsOnAnAmbiguousTable(t *testing.T) {
	const exception = "does not consult this completeness signal and may still emit surface items over these tables."
	const closing = "It abstains on the tables an unresolved DROP or an ambiguous name marked."
	r := dropAudit(t, sqlddl.MySQL(), map[string]string{
		"V1__init.sql": "CREATE TABLE Ledger (id INT PRIMARY KEY);\nCREATE TABLE LEDGER (id INT PRIMARY KEY);\n" +
			"ALTER TABLE ledger ADD COLUMN memo TEXT;\nALTER TABLE ghost_tab ADD COLUMN memo TEXT;\n",
	})
	if !strings.Contains(r.Note, exception) || !strings.Contains(r.Note, closing) {
		t.Fatalf("the note must keep the exception for ghost_tab and qualify it for the ambiguous tables: %q", r.Note)
	}
	if strings.Contains(r.Note, "It abstains on the tables an unresolved DROP marked.") {
		t.Fatalf("the note names only a DROP for tables an ambiguous name marked: %q", r.Note)
	}
}
