package db_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S6b, ADR 0096).
//
// `ALTER TABLE … DROP COLUMN` removed the column and nothing else. The indexes,
// the primary key, the uniques and the foreign keys that named the column stayed
// in the model, other tables' foreign keys that referenced it stayed, and the
// table was never marked: an index on a dropped column kept a foreign key
// "covered", a primary key on a dropped column kept DB-050 silent.
//
// The property these tests pin: for every table that ends the replay with its
// structure proven, the indexes, primary key, uniques and foreign keys in the
// model are the ones the database would have after the up parts, including after
// a column was dropped. PostgreSQL is reproduced exactly; MySQL exactly only for
// plain indexes; SQL Server refuses the drop while an index or a constraint uses
// the column. Every case codefit cannot reproduce marks the tables involved, the
// scan says so, and no rule that reads their structure opines.
//
// Every test drives the REAL sensor over the REAL SQL parser. The identifiers are
// invented.

// columnDropReason is the words the note and the table carry for a table marked
// by this delivery. Spelled here, not read from the core constant, so a change
// to the user-facing sentence is a visible test change.
const columnDropReason = "a DROP COLUMN on this table, or on a table its foreign key references, removes a column"

// colShape is a table's structure as one comparable line: columns, primary key,
// indexes (u: for unique), foreign keys and state — proven, colmark (marked by
// this delivery), stale (marked for another reason that makes the rules that
// read structure abstain) or unproven.
func colShape(tb coredb.Table) string {
	var cols []string
	for _, c := range tb.Columns {
		cols = append(cols, c.Name)
	}
	var idx []string
	for _, ix := range tb.Indexes {
		s := strings.Join(ix.Columns, ",")
		if ix.Unique {
			s = "u:" + s
		}
		idx = append(idx, s)
	}
	sort.Strings(idx)
	var fks []string
	for _, fk := range tb.ForeignKeys {
		fks = append(fks, strings.Join(fk.Columns, ",")+">"+fk.RefTable+"."+strings.Join(fk.RefColumns, ","))
	}
	sort.Strings(fks)
	state := "proven"
	switch {
	case strings.Contains(tb.Note, columnDropReason):
		state = "colmark"
	case tb.MayHoldDroppedStructure():
		state = "stale"
	case !tb.StructureProven():
		state = "unproven"
	}
	return fmt.Sprintf("cols=%s pk=%s idx=%s fk=%s %s",
		strings.Join(cols, ","), strings.Join(tb.PrimaryKey, ","), strings.Join(idx, "|"), strings.Join(fks, "|"), state)
}

func wantShapes(t *testing.T, r sdb.Result, want map[string]string) {
	t.Helper()
	for name, w := range want {
		if got := colShape(modelTable(t, r, name)); got != w {
			t.Errorf("table %s:\n got  %s\n want %s", name, got, w)
		}
	}
}

// pgLedger holds every kind of object on the column `code`: a composite primary
// key, a composite unique, a two-column index whose leading column is a foreign
// key, and one index that does not name it.
const pgLedger = `CREATE TABLE acct (id INT PRIMARY KEY);
CREATE TABLE line (
  id INT,
  acct_id INT REFERENCES acct(id),
  code TEXT,
  note TEXT,
  ref TEXT,
  CONSTRAINT line_pk PRIMARY KEY (id, code),
  CONSTRAINT line_ref_uq UNIQUE (ref, code)
);
CREATE INDEX line_acct_code_ix ON line (acct_id, code);
CREATE INDEX line_note_ix ON line (note);
`

// Check 1 (PostgreSQL): every index and key whose column list holds the dropped
// column leaves the model whole, so the findings that depended on them fire —
// DB-050 on the table that lost its primary key, and the missing-index item on
// the foreign key the dropped two-column index used to cover.
func TestDropColumn_Postgres_TakesEveryIndexAndKeyThatHoldsIt(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql":      pgLedger,
		"V2__drop_code.sql": "ALTER TABLE line DROP COLUMN code;\n",
	})
	wantShapes(t, r, map[string]string{"line": "cols=id,acct_id,note,ref pk= idx=note fk=acct_id>acct.id proven"})
	var db050 int
	for _, f := range findingsWithID(r, "DB-050") {
		if f.Description == "Table line has no primary key." {
			db050++
		}
	}
	if db050 != 1 {
		t.Errorf("DB-050 findings on line = %d, want 1 (its primary key held the dropped column); findings=%+v", db050, r.Res.Findings)
	}
	if got := surfaceOfCategory(r, surface.CategoryDBFKNoIndex); len(got) != 1 {
		t.Errorf("db-fk-no-index items = %d, want 1 (the index covering line.acct_id held the dropped column); surface=%+v", len(got), r.Res.Surface)
	}
}

// Check 2 (PostgreSQL): a foreign key whose own column is dropped leaves with
// it, so no missing-index item is reported on a column that no longer exists.
func TestDropColumn_Postgres_ForeignKeyOnTheDroppedColumnLeavesWithIt(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE acct (id INT PRIMARY KEY);
CREATE TABLE line (id INT PRIMARY KEY, acct_id INT REFERENCES acct(id), note TEXT);
`,
		"V2__drop_acct.sql": "ALTER TABLE line DROP COLUMN acct_id;\n",
	})
	wantShapes(t, r, map[string]string{"line": "cols=id,note pk=id idx= fk= proven"})
	if got := surfaceOfCategory(r, surface.CategoryDBFKNoIndex); len(got) != 0 {
		t.Errorf("db-fk-no-index items = %d, want 0 (the foreign key left with its column); surface=%+v", len(got), r.Res.Surface)
	}
}

// pgParentChild: a child's foreign key references the parent's unique column.
const pgParentChild = `CREATE TABLE acct (id INT PRIMARY KEY, code TEXT, CONSTRAINT acct_code_uq UNIQUE (code));
CREATE TABLE line (id INT PRIMARY KEY, acct_code TEXT, CONSTRAINT line_acct_fk FOREIGN KEY (acct_code) REFERENCES acct (code));
CREATE INDEX line_acct_code_ix ON line (acct_code);
`

// Check 3 (PostgreSQL): CASCADE removes the other table's foreign key that
// references the dropped column; without CASCADE the database refuses the
// statement, so the model and the database disagree and both tables are marked.
func TestDropColumn_Postgres_CascadeTakesTheChildForeignKeyAndItsAbsenceMarksBoth(t *testing.T) {
	cascade := pgDropAudit(t, map[string]string{
		"V1__init.sql":      pgParentChild,
		"V2__drop_code.sql": "ALTER TABLE acct DROP COLUMN code CASCADE;\n",
	})
	wantShapes(t, cascade, map[string]string{
		"acct": "cols=id pk=id idx= fk= proven",
		"line": "cols=id,acct_code pk=id idx=acct_code fk= proven",
	})

	for _, form := range []string{"ALTER TABLE acct DROP COLUMN code;\n", "ALTER TABLE acct DROP COLUMN code RESTRICT;\n"} {
		r := pgDropAudit(t, map[string]string{"V1__init.sql": pgParentChild, "V2__drop_code.sql": form})
		wantShapes(t, r, map[string]string{
			"acct": "cols=id pk=id idx= fk= colmark",
			"line": "cols=id,acct_code pk=id idx=acct_code fk=acct_code>acct.code colmark",
		})
		if !strings.Contains(r.Note, columnDropReason) {
			t.Errorf("%q: the scan note does not name the column-drop reason: %q", form, r.Note)
		}
		for _, name := range []string{"acct", "line"} {
			tb := modelTable(t, r, name)
			if len(tb.Unreduced) == 0 || !strings.Contains(tb.Unreduced[len(tb.Unreduced)-1].Text, "DROP COLUMN code") ||
				tb.Unreduced[len(tb.Unreduced)-1].Pos.File != "migrations/V2__drop_code.sql" {
				t.Errorf("%q: %s mark does not carry the statement and its position: %+v", form, name, tb.Unreduced)
			}
		}
	}
}

// Check 4: a multi-column index is dropped whole under PostgreSQL and shortened
// under MySQL; a plain index left with no column leaves the model.
func TestDropColumn_MultiColumnIndexIsDroppedWholeInPostgresAndShortenedInMySQL(t *testing.T) {
	files := map[string]string{
		"V1__init.sql": `CREATE TABLE line (id INT PRIMARY KEY, a INT, b INT, c INT);
CREATE INDEX line_ab_ix ON line (a, b);
CREATE INDEX line_b_ix ON line (b);
CREATE INDEX line_c_ix ON line (c);
`,
		"V2__drop_b.sql": "ALTER TABLE line DROP COLUMN b;\n",
	}
	wantShapes(t, dropAudit(t, sqlddl.Postgres(), files), map[string]string{"line": "cols=id,a,c pk=id idx=c fk= proven"})
	wantShapes(t, dropAudit(t, sqlddl.MySQL(), files), map[string]string{"line": "cols=id,a,c pk=id idx=a|c fk= proven"})
}

// Check 5 (MySQL): a column in a primary key, a unique, a foreign key of its own
// table, or referenced by another table's foreign key marks the tables involved;
// only plain indexes are reproduced.
func TestDropColumn_MySQL_KeysAndForeignKeysMark(t *testing.T) {
	base := "CREATE TABLE acct (id INT PRIMARY KEY, code VARCHAR(9), UNIQUE KEY acct_code_uq (code));\n" +
		"CREATE TABLE line (id INT, acct_id INT, tag VARCHAR(9), note VARCHAR(9), PRIMARY KEY (id, tag), KEY line_note_ix (note, tag),\n" +
		"  CONSTRAINT line_acct_fk FOREIGN KEY (acct_id) REFERENCES acct (id));\n" +
		"CREATE TABLE memo (id INT PRIMARY KEY, acct_code VARCHAR(9), CONSTRAINT memo_acct_fk FOREIGN KEY (acct_code) REFERENCES acct (code));\n"
	for _, tc := range []struct {
		name, drop string
		want       map[string]string
	}{
		{"unique", "ALTER TABLE acct DROP COLUMN code;\n", map[string]string{
			"acct": "cols=id pk=id idx=u:code fk= colmark",
			"memo": "cols=id,acct_code pk=id idx= fk=acct_code>acct.code colmark",
		}},
		{"primary key, with the plain index shortened", "ALTER TABLE line DROP tag;\n", map[string]string{
			"line": "cols=id,acct_id,note pk=id,tag idx=note fk=acct_id>acct.id colmark",
		}},
		{"foreign key of its own table", "ALTER TABLE line DROP COLUMN acct_id;\n", map[string]string{
			"line": "cols=id,tag,note pk=id,tag idx=note,tag fk=acct_id>acct.id colmark",
			"acct": "cols=id,code pk=id idx=u:code fk= proven",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := dropAudit(t, sqlddl.MySQL(), map[string]string{"V1__init.sql": base, "V2__drop.sql": tc.drop})
			wantShapes(t, r, tc.want)
		})
	}
}

// Check 6 (SQL Server): a column the model holds in an index, a key or a foreign
// key marks the tables involved; one it holds in none is only removed.
func TestDropColumn_SQLServer_MarksWhenHeldAndRemovesWhenNot(t *testing.T) {
	base := `CREATE TABLE acct (id INT CONSTRAINT acct_pk PRIMARY KEY, code VARCHAR(9), CONSTRAINT acct_code_uq UNIQUE (code));
CREATE TABLE line (id INT CONSTRAINT line_pk PRIMARY KEY, acct_code VARCHAR(9), note VARCHAR(9), spare INT,
  CONSTRAINT line_acct_fk FOREIGN KEY (acct_code) REFERENCES acct (code));
CREATE INDEX line_note_ix ON line (note);
`
	held := dropAudit(t, sqlddl.SQLServer(), map[string]string{"V1__init.sql": base, "V2__drop.sql": "ALTER TABLE acct DROP COLUMN code;\nALTER TABLE line DROP COLUMN note;\n"})
	wantShapes(t, held, map[string]string{
		"acct": "cols=id pk=id idx=u:code fk= colmark",
		"line": "cols=id,acct_code,spare pk=id idx=note fk=acct_code>acct.code colmark",
	})
	free := dropAudit(t, sqlddl.SQLServer(), map[string]string{"V1__init.sql": base, "V2__drop.sql": "ALTER TABLE line DROP COLUMN spare;\n"})
	wantShapes(t, free, map[string]string{
		"acct": "cols=id,code pk=id idx=u:code fk= proven",
		"line": "cols=id,acct_code,note pk=id idx=note fk=acct_code>acct.code proven",
	})
}

// Check 7: several drop actions in one ALTER TABLE are applied in order, each
// against the state the previous one left, in the bare form too.
func TestDropColumn_SeveralDropsInOneAlterAreAppliedInOrder(t *testing.T) {
	files := map[string]string{
		"V1__init.sql": `CREATE TABLE line (id INT PRIMARY KEY, a INT, b INT, c INT);
CREATE INDEX line_ab_ix ON line (a, b);
CREATE INDEX line_c_ix ON line (c);
`,
		"V2__drop.sql": "ALTER TABLE line DROP COLUMN a, DROP b;\n",
	}
	wantShapes(t, dropAudit(t, sqlddl.Postgres(), files), map[string]string{"line": "cols=id,c pk=id idx=c fk= proven"})
	wantShapes(t, dropAudit(t, sqlddl.MySQL(), files), map[string]string{"line": "cols=id,c pk=id idx=c fk= proven"})
}

// Check 8: a column dropped and added again is a new column; it carries no index
// of the old one.
func TestDropColumn_DropAndReAddDoesNotReattachTheOldIndex(t *testing.T) {
	files := map[string]string{
		"V1__init.sql":  "CREATE TABLE line (id INT PRIMARY KEY, a INT, b INT);\nCREATE INDEX line_ab_ix ON line (a, b);\n",
		"V2__drop.sql":  "ALTER TABLE line DROP COLUMN b;\n",
		"V3__readd.sql": "ALTER TABLE line ADD COLUMN b INT;\n",
	}
	wantShapes(t, dropAudit(t, sqlddl.Postgres(), files), map[string]string{"line": "cols=id,a,b pk=id idx= fk= proven"})
	wantShapes(t, dropAudit(t, sqlddl.MySQL(), files), map[string]string{"line": "cols=id,a,b pk=id idx=a fk= proven"})
}

// Check 9 (point 6): an index part the reader does not keep — a predicate or an
// INCLUDE list — that mentions the dropped column marks the table; one that does
// not leaves the index and the table proven.
func TestDropColumn_AnUnkeptIndexPartThatMentionsTheColumnMarks(t *testing.T) {
	base := "CREATE TABLE line (id INT PRIMARY KEY, a INT, b INT, gone_at INT, note INT);\n" +
		"CREATE INDEX line_a_live_ix ON line (a) WHERE gone_at IS NULL;\n" +
		"CREATE INDEX line_b_cover_ix ON line (b) INCLUDE (note);\n"
	for _, tc := range []struct{ drop, want string }{
		{"ALTER TABLE line DROP COLUMN gone_at;\n", "cols=id,a,b,note pk=id idx=a|b fk= colmark"},
		{"ALTER TABLE line DROP COLUMN note;\n", "cols=id,a,b,gone_at pk=id idx=a|b fk= colmark"},
		{"ALTER TABLE line DROP COLUMN id;\n", "cols=a,b,gone_at,note pk= idx=a|b fk= proven"},
	} {
		r := pgDropAudit(t, map[string]string{"V1__init.sql": base, "V2__drop.sql": tc.drop})
		wantShapes(t, r, map[string]string{"line": tc.want})
	}
}

// Point 6 for the keys: the INCLUDE list of a primary key (table-level and
// inline) and of an inline UNIQUE is text the model does not keep. A drop of a
// column it names marks the table; a drop of a column it does not name only
// removes the column.
func TestDropColumn_AKeysIncludeListThatNamesTheColumnMarks(t *testing.T) {
	for _, tc := range []struct{ name, init, drop, want string }{
		{"table-level primary key, named column",
			"CREATE TABLE line (id INT, note INT, memo INT, CONSTRAINT line_pk PRIMARY KEY (id) INCLUDE (note));\n",
			"ALTER TABLE line DROP COLUMN note;\n", "cols=id,memo pk=id idx= fk= colmark"},
		{"table-level primary key, other column",
			"CREATE TABLE line (id INT, note INT, memo INT, CONSTRAINT line_pk PRIMARY KEY (id) INCLUDE (note));\n",
			"ALTER TABLE line DROP COLUMN memo;\n", "cols=id,note pk=id idx= fk= proven"},
		{"inline primary key, named column",
			"CREATE TABLE line (id INT PRIMARY KEY INCLUDE (note), note INT, memo INT);\n",
			"ALTER TABLE line DROP COLUMN note;\n", "cols=id,memo pk=id idx= fk= colmark"},
		{"inline primary key, other column",
			"CREATE TABLE line (id INT PRIMARY KEY INCLUDE (note), note INT, memo INT);\n",
			"ALTER TABLE line DROP COLUMN memo;\n", "cols=id,note pk=id idx= fk= proven"},
		{"inline unique, named column",
			"CREATE TABLE line (id INT PRIMARY KEY, code INT UNIQUE INCLUDE (note), note INT, memo INT);\n",
			"ALTER TABLE line DROP COLUMN note;\n", "cols=id,code,memo pk=id idx=u:code fk= colmark"},
		{"inline unique, other column",
			"CREATE TABLE line (id INT PRIMARY KEY, code INT UNIQUE INCLUDE (note), note INT, memo INT);\n",
			"ALTER TABLE line DROP COLUMN memo;\n", "cols=id,code,note pk=id idx=u:code fk= proven"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := pgDropAudit(t, map[string]string{"V1__init.sql": tc.init, "V2__drop.sql": tc.drop})
			wantShapes(t, r, map[string]string{"line": tc.want})
		})
	}
}

// Check 10: a dropped column no index, key or foreign key holds changes nothing
// but the column, in every dialect — the scan is the one main produced.
func TestDropColumn_AColumnNothingHoldsOnlyLeavesTheColumns(t *testing.T) {
	files := map[string]string{
		"V1__init.sql": "CREATE TABLE acct (id INT PRIMARY KEY);\n" +
			"CREATE TABLE line (id INT PRIMARY KEY, acct_id INT, a INT, ab INT, note INT, CONSTRAINT line_acct_fk FOREIGN KEY (acct_id) REFERENCES acct (id));\n" +
			"CREATE INDEX line_ab_ix ON line (ab);\nCREATE INDEX line_acct_ix ON line (acct_id);\n" +
			"CREATE TABLE memo (id INT PRIMARY KEY, a INT);\nCREATE INDEX memo_a_ix ON memo (a);\n",
		"V2__drop.sql": "ALTER TABLE line DROP COLUMN a;\nALTER TABLE line DROP COLUMN note;\n",
	}
	for _, d := range []sqlddl.Dialect{sqlddl.Postgres(), sqlddl.MySQL(), sqlddl.SQLServer()} {
		wantShapes(t, dropAudit(t, d, files), map[string]string{
			"line": "cols=id,acct_id,ab pk=id idx=ab|acct_id fk=acct_id>acct.id proven",
			"memo": "cols=id,a pk=id idx=a fk= proven",
		})
	}
}

// columnDropMarkedV2 marks the two tables of dropRuleFixtureV1 under the
// column-drop reason without changing a column the control keeps: each gains a
// uniquely indexed column and drops it, which MySQL does not reproduce.
const (
	columnDropMarkedV2 = "ALTER TABLE ledger ADD COLUMN spare INT UNIQUE;\nALTER TABLE ledger DROP COLUMN spare;\n" +
		"ALTER TABLE ledger_line ADD COLUMN spare INT UNIQUE;\nALTER TABLE ledger_line DROP COLUMN spare;\n"
	columnDropControlV2 = "ALTER TABLE ledger ADD COLUMN spare INT;\nALTER TABLE ledger DROP COLUMN spare;\n" +
		"ALTER TABLE ledger_line ADD COLUMN spare INT;\nALTER TABLE ledger_line DROP COLUMN spare;\n"
)

// Check 11 (point 9): a table this delivery marks is held to ADR 0094's table of
// rules: no rule that reads its structure opines, and the rules that read only
// columns keep opining.
func TestDropColumn_AColumnDropMarkIsHeldToTheTableOfRules(t *testing.T) {
	audit := func(v2 string) coredb.Schema {
		r := dropAudit(t, sqlddl.MySQL(), map[string]string{"V1__init.sql": dropRuleFixtureV1, "V2__change.sql": v2})
		return *r.Schema
	}
	marked, control := audit(columnDropMarkedV2), audit(columnDropControlV2)
	for _, tb := range marked.Tables {
		want := tb.Name == "ledger" || tb.Name == "ledger_line"
		if got := strings.Contains(tb.Note, columnDropReason) && tb.MayHoldDroppedStructure(); got != want {
			t.Fatalf("marked variant: %s column-drop mark=%v, want %v (note=%q)", tb.Name, got, want, tb.Note)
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
			if m != 0 {
				t.Errorf("%s (%s): %d item(s) on the column-drop-marked schema, want 0 (control: %d)", row.id, row.verdict, m, c)
			}
		case verdictUnaffected:
			if m != c {
				t.Errorf("%s (%s): %d item(s) marked, %d control — a rule reading only columns must keep opining", row.id, row.verdict, m, c)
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

// Check 12: the scan note declares a column-drop-marked table in the same place
// and words as the other "structure not proven" groups, saying that the rules
// reading structure abstained.
func TestDropColumn_NoteDeclaresTheMarkedTables(t *testing.T) {
	r := pgDropAudit(t, map[string]string{"V1__init.sql": pgParentChild, "V2__drop_code.sql": "ALTER TABLE acct DROP COLUMN code;\n"})
	for _, want := range []string{
		"codefit could not prove the structure of 2 table(s) complete — " + columnDropReason,
		"acct, line",
		"and so did every rule that reads an index, a key or a foreign key as present",
	} {
		if !strings.Contains(r.Note, want) {
			t.Errorf("note lacks %q:\n%s", want, r.Note)
		}
	}
}

// Check 13 (point 10): a file made only of DROP COLUMN statements whose effect on
// the indexes and keys codefit reproduced is accounted for what it did, not
// declared unread; one made only of drops of columns nothing holds is traced
// exactly as before this delivery (point 12).
func TestDropColumn_AFileOfReproducedColumnDropsIsNamedForWhatItDid(t *testing.T) {
	applied := pgDropAudit(t, map[string]string{
		"V1__init.sql":      pgLedger,
		"V2__drop_code.sql": "ALTER TABLE line DROP COLUMN code;\n",
	})
	if strings.Contains(applied.Note, "codefit read NOTHING") {
		t.Errorf("a file whose column drop was applied is declared unread:\n%s", applied.Note)
	}
	if !strings.Contains(applied.Note, "they drop a column together with the indexes, keys or foreign keys that held it") ||
		!strings.Contains(applied.Note, "migrations/V2__drop_code.sql") {
		t.Errorf("the note does not name the file for the column drop it applied:\n%s", applied.Note)
	}

	// The drop of a column nothing holds: the note main gave, word for word in
	// the part that names the file.
	unheld := pgDropAudit(t, map[string]string{
		"V1__init.sql":      "CREATE TABLE memo (id INT PRIMARY KEY, body TEXT);\n",
		"V2__drop_body.sql": "ALTER TABLE memo DROP COLUMN body;\n",
	})
	if !strings.Contains(unheld.Note, "codefit read NOTHING from 1 of the 2 configured schema file(s)") ||
		!strings.Contains(unheld.Note, "migrations/V2__drop_body.sql") {
		t.Errorf("the drop of a column nothing holds is no longer traced as before:\n%s", unheld.Note)
	}
}
