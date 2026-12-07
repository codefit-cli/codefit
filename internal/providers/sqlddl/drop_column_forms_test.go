package sqlddl_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// THE CENSUS OF DROP COLUMN FORMS (S6b point 11, ADR 0096).
//
// Every form of ALTER TABLE … DROP COLUMN crossed with every place the model can
// hold the dropped column, with its verdict per dialect, held to the REAL
// parser's model and census. The verdicts:
//
//   - removes exactly: the column and every object the dialect documents goes
//     with it leave the model; the table stays proven. The statement is
//     accounted as column-drop-applied.
//   - shortens: MySQL's documented rule for a plain index — the column leaves
//     the index, an index left with no column leaves the model; proven.
//   - marks: the outcome is not reproduced (or the database refuses the
//     statement): the column leaves the model, the objects codefit could not
//     decide about stay, and every table involved is marked under
//     db.ReasonColumnDropNotReproduced, the mark carrying the action's text.
//   - not handled: written with its reason; the row is listed and not run.
//
// The dropped column is always t.c. Table t also has columns d and z; z is held
// by nothing, which is what the several-drops form drops first.

const (
	colRemoves    = "removes exactly"
	colShortens   = "shortens the index"
	colMarks      = "marks"
	colNotHandled = "not handled"
)

// colFingerprint is fingerprint with the state "colmark" for a table marked
// under the column-drop reason, so a row can tell it from the other marks.
func colFingerprint(tb db.Table) string {
	fp := fingerprint(tb)
	if strings.Contains(tb.Note, string(db.ReasonColumnDropNotReproduced)) {
		fp = fp[:strings.LastIndexByte(fp, ' ')] + " colmark"
	}
	return fp
}

// colHolder is one place the dropped column can be held, with the verdict and
// the tables' fingerprints after `ALTER TABLE t DROP COLUMN c` per dialect
// ("pg", "my", "ts"). cascade, when set, is what PostgreSQL's CASCADE form
// leaves instead. A dialect missing from setup is not in its grammar: why is
// in notHandled.
type colHolder struct {
	name       string
	setup      map[string]string
	verdict    map[string]string
	want       map[string]map[string]string
	cascade    map[string]string
	notHandled map[string]string
}

func colDialect(key string) sqlddl.Dialect {
	switch key {
	case "my":
		return sqlddl.MySQL()
	case "ts":
		return sqlddl.SQLServer()
	}
	return sqlddl.Postgres()
}

func all3(sql string) map[string]string { return map[string]string{"pg": sql, "my": sql, "ts": sql} }

const (
	tBase   = "CREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT);\n"
	tProven = "cols=id,d,z pk=id idx= fk= proven"
)

func colHolders() []colHolder {
	return []colHolder{
		{name: "single-column index", setup: all3(tBase + "CREATE INDEX t_c_ix ON t (c);\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colShortens, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven},
				"my": {"t": tProven}, // shortened to no column, so it left the model
				"ts": {"t": "cols=id,d,z pk=id idx=c fk= colmark"},
			}},
		{name: "multi-column index", setup: all3(tBase + "CREATE INDEX t_cd_ix ON t (c, d);\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colShortens, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven}, // dropped whole, never shortened
				"my": {"t": "cols=id,d,z pk=id idx=d fk= proven"},
				"ts": {"t": "cols=id,d,z pk=id idx=c,d fk= colmark"},
			}},
		{name: "unique index", setup: all3(tBase + "CREATE UNIQUE INDEX t_c_uq ON t (c);\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven},
				"my": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark"},
			}},
		{name: "unique constraint", setup: all3(tBase + "ALTER TABLE t ADD CONSTRAINT t_c_uc UNIQUE (c);\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven},
				"my": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark"},
			}},
		{name: "single-column primary key", setup: all3("CREATE TABLE t (c INT PRIMARY KEY, id INT, d INT, z INT);\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk= idx= fk= proven"},
				"my": {"t": "cols=id,d,z pk=c idx= fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=c idx= fk= colmark"},
			}},
		{name: "composite primary key", setup: all3("CREATE TABLE t (id INT, c INT, d INT, z INT, PRIMARY KEY (id, c));\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk= idx= fk= proven"}, // dropped whole, never shortened
				"my": {"t": "cols=id,d,z pk=id,c idx= fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=id,c idx= fk= colmark"},
			}},
		{name: "foreign key, single local column",
			setup:   all3("CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT, CONSTRAINT t_c_fk FOREIGN KEY (c) REFERENCES p (id));\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven, "p": "cols=id pk=id idx= fk= proven"},
				"my": {"t": "cols=id,d,z pk=id idx= fk=c>p.id colmark", "p": "cols=id pk=id idx= fk= proven"},
				"ts": {"t": "cols=id,d,z pk=id idx= fk=c>p.id colmark", "p": "cols=id pk=id idx= fk= proven"},
			}},
		{name: "foreign key, multi-column local",
			setup:   all3("CREATE TABLE p (id INT, k INT, PRIMARY KEY (id, k));\nCREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT, CONSTRAINT t_cd_fk FOREIGN KEY (c, d) REFERENCES p (id, k));\n"),
			verdict: map[string]string{"pg": colRemoves, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": tProven},
				"my": {"t": "cols=id,d,z pk=id idx= fk=c,d>p.id,k colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx= fk=c,d>p.id,k colmark"},
			}},
		{name: "another table's foreign key, with a column list",
			setup: all3("CREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT, CONSTRAINT t_c_uc UNIQUE (c));\n" +
				"CREATE TABLE ch (id INT PRIMARY KEY, tc INT, CONSTRAINT ch_fk FOREIGN KEY (tc) REFERENCES t (c));\n"),
			verdict: map[string]string{"pg": colMarks, "my": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				// Without CASCADE PostgreSQL refuses the statement: both tables
				// are marked; the table's own unique still leaves with it.
				"pg": {"t": "cols=id,d,z pk=id idx= fk= colmark", "ch": "cols=id,tc pk=id idx= fk=tc>t.c colmark"},
				"my": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark", "ch": "cols=id,tc pk=id idx= fk=tc>t.c colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx=u:c fk= colmark", "ch": "cols=id,tc pk=id idx= fk=tc>t.c colmark"},
			},
			cascade: map[string]string{"t": tProven, "ch": "cols=id,tc pk=id idx= fk= proven"}},
		{name: "another table's foreign key, with no column list",
			setup: map[string]string{
				"pg": "CREATE TABLE t (c INT PRIMARY KEY, id INT, d INT, z INT);\nCREATE TABLE ch (id INT PRIMARY KEY, tc INT, CONSTRAINT ch_fk FOREIGN KEY (tc) REFERENCES t);\n",
				"ts": "CREATE TABLE t (c INT PRIMARY KEY, id INT, d INT, z INT);\nCREATE TABLE ch (id INT PRIMARY KEY, tc INT, CONSTRAINT ch_fk FOREIGN KEY (tc) REFERENCES t);\n",
			},
			verdict: map[string]string{"pg": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk= idx= fk= colmark", "ch": "cols=id,tc pk=id idx= fk=tc>t. colmark"},
				"ts": {"t": "cols=id,d,z pk=c idx= fk= colmark", "ch": "cols=id,tc pk=id idx= fk=tc>t. colmark"},
			},
			cascade:    map[string]string{"t": "cols=id,d,z pk= idx= fk= proven", "ch": "cols=id,tc pk=id idx= fk= proven"},
			notHandled: map[string]string{"my": "MySQL's REFERENCES requires a column list"}},
		{name: "partial-index predicate",
			setup:   map[string]string{"pg": tBase + "CREATE INDEX t_d_ix ON t (d) WHERE c > 0;\n", "ts": tBase + "CREATE INDEX t_d_ix ON t (d) WHERE c > 0;\n"},
			verdict: map[string]string{"pg": colMarks, "ts": colMarks},
			// ADR 0096's choice for point 6: the predicate is kept as text and
			// tested for the name; a mention marks, it never removes.
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk=id idx=d fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx=d fk= colmark"},
			},
			notHandled: map[string]string{"my": "MySQL has no partial index"}},
		{name: "INCLUDE list",
			setup:   map[string]string{"pg": tBase + "CREATE INDEX t_d_ix ON t (d) INCLUDE (c);\n", "ts": tBase + "CREATE INDEX t_d_ix ON t (d) INCLUDE (c);\n"},
			verdict: map[string]string{"pg": colMarks, "ts": colMarks},
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk=id idx=d fk= colmark"},
				"ts": {"t": "cols=id,d,z pk=id idx=d fk= colmark"},
			},
			notHandled: map[string]string{"my": "MySQL has no INCLUDE list"}},
		{name: "INCLUDE list of a unique constraint",
			setup:      map[string]string{"pg": tBase + "ALTER TABLE t ADD CONSTRAINT t_d_uc UNIQUE (d) INCLUDE (c);\n"},
			verdict:    map[string]string{"pg": colMarks},
			want:       map[string]map[string]string{"pg": {"t": "cols=id,d,z pk=id idx=u:d fk= colmark"}},
			notHandled: map[string]string{"my": "MySQL has no INCLUDE list", "ts": "a T-SQL constraint takes no INCLUDE list"}},
		{name: "expression index",
			setup: map[string]string{
				"pg": tBase + "CREATE INDEX t_cd_ex ON t ((c + d));\n",
				"my": "CREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT, KEY t_cd_ex ((c + d)));\n",
			},
			verdict: map[string]string{"pg": colNotHandled, "my": colMarks},
			want: map[string]map[string]string{
				// PostgreSQL: the expression index never reached the model —
				// the table is not proven since its CREATE INDEX (ADR 0034), and
				// the drop changes nothing about that.
				"pg": {"t": "cols=id,d,z pk=id idx= fk= unproven"},
				// MySQL body form: the reader keeps the key part verbatim as
				// "(c", a spelling that is no column; it mentions c, so it marks.
				"my": {"t": "cols=id,d,z pk=id idx=(c fk= colmark"},
			},
			notHandled: map[string]string{"ts": "SQL Server indexes no expression (a computed column is indexed instead)"}},
		{name: "MySQL prefix key part",
			setup:   map[string]string{"my": "CREATE TABLE t (id INT PRIMARY KEY, c VARCHAR(20), d INT, z INT, KEY t_c_px (c(4)));\n"},
			verdict: map[string]string{"my": colMarks},
			// The reader keeps the key part as "c(4)"; it mentions c, so it
			// marks rather than guess the shortening.
			want:       map[string]map[string]string{"my": {"t": "cols=id,d,z pk=id idx=c(4) fk= colmark"}},
			notHandled: map[string]string{"pg": "no prefix key part in PostgreSQL", "ts": "no prefix key part in SQL Server"}},
		{name: "partitioning key",
			setup: map[string]string{
				"pg": "CREATE TABLE t (id INT, c INT, d INT, z INT) PARTITION BY RANGE (c);\n",
				"my": "CREATE TABLE t (id INT, c INT, d INT, z INT) PARTITION BY HASH (c);\n",
				"ts": "CREATE TABLE t (id INT, c INT, d INT, z INT) ON ps (c);\n",
			},
			verdict: map[string]string{"pg": colMarks, "my": colMarks, "ts": colMarks},
			// Every server refuses to drop a column of the partitioning key.
			want: map[string]map[string]string{
				"pg": {"t": "cols=id,d,z pk= idx= fk= colmark"},
				"my": {"t": "cols=id,d,z pk= idx= fk= colmark"},
				"ts": {"t": "cols=id,d,z pk= idx= fk= colmark"},
			}},
	}
}

// colForm is one spelling of the drop, with the dialects whose grammar has it
// (a missing one is in notHandled).
type colForm struct {
	name       string
	sql        map[string]string
	notHandled map[string]string
}

func colForms() []colForm {
	return []colForm{
		{name: "DROP COLUMN c", sql: all3("ALTER TABLE t DROP COLUMN c;\n")},
		{name: "bare DROP c", sql: map[string]string{"pg": "ALTER TABLE t DROP c;\n", "my": "ALTER TABLE t DROP c;\n"},
			notHandled: map[string]string{"ts": "a bare DROP <name> is a constraint drop in T-SQL (ADR 0094)"}},
		{name: "DROP COLUMN IF EXISTS c", sql: all3("ALTER TABLE t DROP COLUMN IF EXISTS c;\n")},
		{name: "DROP COLUMN c CASCADE", sql: map[string]string{"pg": "ALTER TABLE t DROP COLUMN c CASCADE;\n"},
			notHandled: map[string]string{"my": "no CASCADE on a MySQL column drop", "ts": "no CASCADE on a T-SQL column drop"}},
		{name: "DROP COLUMN c RESTRICT", sql: map[string]string{"pg": "ALTER TABLE t DROP COLUMN c RESTRICT;\n"},
			notHandled: map[string]string{"my": "no RESTRICT on a MySQL column drop", "ts": "no RESTRICT on a T-SQL column drop"}},
		{name: "several drops in one ALTER", sql: map[string]string{"pg": "ALTER TABLE t DROP COLUMN z, DROP COLUMN c;\n", "my": "ALTER TABLE t DROP COLUMN z, DROP c;\n"},
			notHandled: map[string]string{"ts": "the T-SQL list `DROP COLUMN z, c` stays marked as a statement that could not be reduced (TestDropColumnForms_TSQLListFormStaysMarked)"}},
	}
}

// TestDropColumnForms_Census runs every form against every holder in every
// dialect whose grammar has both, and checks the fingerprints and the trace.
func TestDropColumnForms_Census(t *testing.T) {
	ran := 0
	for _, h := range colHolders() {
		for _, f := range colForms() {
			for _, key := range []string{"pg", "my", "ts"} {
				setup, okH := h.setup[key]
				drop, okF := f.sql[key]
				if !okH || !okF {
					if h.notHandled[key] == "" && f.notHandled[key] == "" {
						t.Errorf("%s × %s × %s: neither run nor declared not handled", h.name, f.name, key)
					}
					continue
				}
				ran++
				t.Run(h.name+"/"+f.name+"/"+key, func(t *testing.T) {
					want := h.want[key]
					if f.name == "DROP COLUMN c CASCADE" && h.cascade != nil {
						want = h.cascade
					}
					s := parseOne(t, colDialect(key), setup+drop)
					for name, w := range want {
						if f.name == "several drops in one ALTER" && name == "t" {
							w = strings.Replace(w, ",z ", " ", 1)
						}
						var got string
						for _, tb := range s.Tables {
							if tb.Name == name {
								got = colFingerprint(tb)
							}
						}
						if got != w {
							t.Errorf("table %s:\n got  %s\n want %s", name, got, w)
						}
					}
					verdict := h.verdict[key]
					if f.name == "DROP COLUMN c CASCADE" && h.cascade != nil {
						verdict = colRemoves
					}
					applied := s.Sources["V1__m.sql"].Accounted[db.OutcomeColumnDropApplied]
					tb := colTable(s, "t")
					switch verdict {
					case colRemoves, colShortens:
						// One statement, accounted for what it did — except the
						// several-drops form, whose z part removes only a column
						// and so keeps the statement traced as before.
						want := 1
						if f.name == "several drops in one ALTER" {
							want = 0
						}
						if applied != want {
							t.Errorf("verdict %q: column-drop-applied = %d, want %d", verdict, applied, want)
						}
					case colMarks:
						if applied != 0 {
							t.Errorf("a marking drop was accounted as applied: %d", applied)
						}
						if len(tb.Unreduced) == 0 || !strings.Contains(tb.Unreduced[len(tb.Unreduced)-1].Text, "DROP") {
							t.Errorf("the mark does not carry the drop's text: %+v", tb.Unreduced)
						}
					}
				})
			}
		}
	}
	if ran < 60 {
		t.Errorf("census ran %d combinations, want at least 60", ran)
	}
}

func colTable(s *db.Schema, name string) db.Table {
	for _, tb := range s.Tables {
		if tb.Name == name {
			return tb
		}
	}
	return db.Table{}
}

// The T-SQL list form `DROP COLUMN z, c` keeps its treatment: the first name is
// dropped, the second part is a statement the reader could not reduce.
func TestDropColumnForms_TSQLListFormStaysMarked(t *testing.T) {
	s := parseOne(t, sqlddl.SQLServer(), tBase+"CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t DROP COLUMN z, c;\n")
	tb := colTable(s, "t")
	if got := fingerprint(tb); got != "cols=id,c,d pk=id idx=c fk= unproven" {
		t.Errorf("got %s", got)
	}
	if !strings.Contains(tb.Note, string(db.ReasonUnreducedTableStatement)) {
		t.Errorf("note = %q", tb.Note)
	}
}

// NEGATIVE FIXTURES (point 11): inputs a column drop must NOT touch beyond the
// column itself. Each with its reason.
func TestDropColumnForms_NegativeFixtures(t *testing.T) {
	type neg struct {
		name, reason string
		sql          map[string]string
		want         map[string]string
	}
	negs := []neg{
		{"a column nothing holds", "no index, key, foreign key or partitioning names z: only the column leaves",
			all3("CREATE TABLE p (id INT PRIMARY KEY);\n" +
				"CREATE TABLE t (id INT PRIMARY KEY, c INT, d INT, z INT, CONSTRAINT t_d_fk FOREIGN KEY (d) REFERENCES p (id), CONSTRAINT t_c_uc UNIQUE (c));\n" +
				"CREATE INDEX t_cd_ix ON t (c, d);\nALTER TABLE t DROP COLUMN z;\n"),
			map[string]string{"t": "cols=id,c,d pk=id idx=c,d|u:c fk=d>p.id proven"}},
		{"a name that is a prefix or a substring of an indexed column", "a, ab, ba and xa are four names; dropping a touches none of their objects, nor a predicate that names ab",
			all3("CREATE TABLE t (id INT PRIMARY KEY, a INT, ab INT, ba INT, xa INT);\n" +
				"CREATE INDEX t_ab_ix ON t (ab) WHERE ab > 0;\nCREATE UNIQUE INDEX t_ba_uq ON t (ba);\nCREATE INDEX t_xa_ab_ix ON t (xa, ab);\n" +
				"ALTER TABLE t DROP COLUMN a;\n"),
			map[string]string{"t": "cols=id,ab,ba,xa pk=id idx=ab|u:ba|xa,ab fk= proven"}},
		{"a column of the same name in another table", "the drop names t; t2's c and its index are another table's",
			all3("CREATE TABLE t (id INT PRIMARY KEY, c INT);\nCREATE TABLE t2 (id INT PRIMARY KEY, c INT);\nCREATE INDEX t2_c_ix ON t2 (c);\n" +
				"ALTER TABLE t DROP COLUMN c;\n"),
			map[string]string{"t": "cols=id pk=id idx= fk= proven", "t2": "cols=id,c pk=id idx=c fk= proven"}},
		{"a column named in a predicate only inside a string literal", "'c' is data, not the column",
			all3(tBase + "CREATE INDEX t_d_ix ON t (d) WHERE z = 'c';\nALTER TABLE t DROP COLUMN c;\n"),
			map[string]string{"t": "cols=id,d,z pk=id idx=d fk= proven"}},
		{"a DROP COLUMN inside a comment", "a comment is not a statement",
			all3(tBase + "CREATE INDEX t_c_ix ON t (c);\n-- ALTER TABLE t DROP COLUMN c;\n/* ALTER TABLE t DROP COLUMN c; */\n"),
			map[string]string{"t": "cols=id,c,d,z pk=id idx=c fk= proven"}},
		{"a DROP COLUMN inside a string", "a string literal is data",
			map[string]string{
				"pg": tBase + "CREATE INDEX t_c_ix ON t (c);\nCOMMENT ON TABLE t IS 'ALTER TABLE t DROP COLUMN c';\n",
				"my": tBase + "CREATE INDEX t_c_ix ON t (c);\nINSERT INTO t (id) VALUES (1); SELECT 'ALTER TABLE t DROP COLUMN c';\n",
				"ts": tBase + "CREATE INDEX t_c_ix ON t (c);\nINSERT INTO t (id) VALUES (1); SELECT 'ALTER TABLE t DROP COLUMN c';\n",
			},
			map[string]string{"t": "cols=id,c,d,z pk=id idx=c fk= proven"}},
		{"a DROP COLUMN inside a function body", "a routine body runs later, not at replay",
			map[string]string{"pg": tBase + "CREATE INDEX t_c_ix ON t (c);\nCREATE FUNCTION f() RETURNS void AS $$ BEGIN ALTER TABLE t DROP COLUMN c; END $$ LANGUAGE plpgsql;\n"},
			map[string]string{"t": "cols=id,c,d,z pk=id idx=c fk= proven"}},
		{"a quoted spelling PostgreSQL keeps distinct", `"C" is not c under PostgreSQL: IF EXISTS of a column the table does not hold`,
			map[string]string{"pg": tBase + "CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t DROP COLUMN IF EXISTS \"C\";\n"},
			map[string]string{"t": "cols=id,c,d,z pk=id idx=c fk= proven"}},
		{"a quoted spelling in a predicate PostgreSQL keeps distinct", `the predicate names "C", another column than c under PostgreSQL: dropping c leaves the index`,
			map[string]string{"pg": "CREATE TABLE t (id INT PRIMARY KEY, c INT, \"C\" INT, d INT);\n" +
				"CREATE INDEX t_d_ix ON t (d) WHERE \"C\" > 0;\nALTER TABLE t DROP COLUMN c;\n"},
			map[string]string{"t": "cols=id,C,d pk=id idx=d fk= proven"}},
	}
	for _, n := range negs {
		for key, sql := range n.sql {
			t.Run(n.name+"/"+key, func(t *testing.T) {
				s := parseOne(t, colDialect(key), sql)
				for name, w := range n.want {
					if got := colFingerprint(colTable(s, name)); got != w {
						t.Errorf("%s (%s) — table %s:\n got  %s\n want %s", n.name, n.reason, name, got, w)
					}
				}
			})
		}
	}
}

// A DROP COLUMN in a migration's down part is not applied (ADR 0093): the
// column and its index stay, nothing is marked. The up-part twin is the control.
func TestDropColumnForms_DownPartDropIsNotApplied(t *testing.T) {
	up := "CREATE TABLE t (id INT PRIMARY KEY, c INT);\nCREATE INDEX t_c_ix ON t (c);\n"
	down := "ALTER TABLE t DROP COLUMN c;\n"
	for _, s := range []*db.Schema{
		parseSources(t, [2]string{"migrations/1_t.sql", "-- +goose Up\n" + up + "-- +goose Down\n" + down}),
		parseSources(t, [2]string{"migrations/1_t.up.sql", up}, [2]string{"migrations/1_t.down.sql", down}),
	} {
		if got := colFingerprint(colTable(s, "t")); got != "cols=id,c pk=id idx=c fk= proven" {
			t.Errorf("a down-part DROP COLUMN was applied: %s", got)
		}
	}
	s := parseSources(t, [2]string{"migrations/1_t.sql", "-- +goose Up\n" + up + down + "-- +goose Down\nALTER TABLE t ADD COLUMN c INT;\n"})
	if got := colFingerprint(colTable(s, "t")); got != "cols=id pk=id idx= fk= proven" {
		t.Errorf("the up-part DROP COLUMN was not applied: %s", got)
	}
}

// Identifier case (ADR 0095): the column a DROP COLUMN names resolves under the
// dialect's rule, through the same lookup as every other name.
func TestDropColumnForms_TheNameResolvesUnderTheDialectsCaseRule(t *testing.T) {
	for _, tc := range []struct {
		key, sql, want string
	}{
		{"pg", tBase + "CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t DROP COLUMN C;\n", tProven},
		{"my", tBase + "CREATE INDEX t_cd_ix ON t (c, d);\nALTER TABLE t DROP COLUMN C;\n", "cols=id,d,z pk=id idx=d fk= proven"},
		{"ts", tBase + "CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t DROP COLUMN C;\n", "cols=id,d,z pk=id idx=c fk= colmark"},
	} {
		if got := colFingerprint(colTable(parseOne(t, colDialect(tc.key), tc.sql), "t")); got != tc.want {
			t.Errorf("%s:\n got  %s\n want %s", tc.key, got, tc.want)
		}
	}
}

// A bare drop of a column whose name only starts with the letters COLUMN is
// that column (the words are read as tokens, ADR 0096).
func TestDropColumnForms_ABareNameStartingWithColumnIsThatColumn(t *testing.T) {
	for _, key := range []string{"pg", "my"} {
		s := parseOne(t, colDialect(key), "CREATE TABLE t (id INT PRIMARY KEY, columnar INT, z INT);\nCREATE INDEX t_columnar_ix ON t (columnar);\nALTER TABLE t DROP columnar;\n")
		if got := colFingerprint(colTable(s, "t")); got != "cols=id,z pk=id idx= fk= proven" {
			t.Errorf("%s: %s", key, got)
		}
	}
}

// Point 7: an object a column drop removes leaves through the removal path a
// DROP of that object takes (ADR 0094), so its recorded name goes with it: a
// later CREATE INDEX IF NOT EXISTS of the name creates the index again, and a
// later DROP CONSTRAINT IF EXISTS of the unique's name provably names nothing.
// The primary key is named here on purpose: an unnamed one could carry any
// name, so the IF EXISTS drop would stay unresolved for a reason that is not
// the column drop's.
func TestDropColumnForms_RecordedNamesLeaveWithTheObject(t *testing.T) {
	s := parseOne(t, sqlddl.Postgres(),
		"CREATE TABLE t (id INT, c INT, d INT, z INT, CONSTRAINT t_pk PRIMARY KEY (id));\n"+
			"CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t ADD CONSTRAINT t_c_uc UNIQUE (c);\n"+
			"ALTER TABLE t DROP COLUMN c;\n"+
			"CREATE INDEX IF NOT EXISTS t_c_ix ON t (d);\nALTER TABLE t DROP CONSTRAINT IF EXISTS t_c_uc;\n")
	if got := colFingerprint(colTable(s, "t")); got != "cols=id,d,z pk=id idx=d fk= proven" {
		t.Errorf("got %s", got)
	}
	if n := s.Sources["V1__m.sql"].Accounted[db.OutcomeDropResolved]; n != 1 {
		t.Errorf("the IF EXISTS drop of the gone unique's name was not resolved as naming nothing: %d", n)
	}
}
