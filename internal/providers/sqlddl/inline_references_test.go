package sqlddl_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// THE CENSUS OF INLINE REFERENCES WITH NO COLUMN LIST (S13 points 1 and 7,
// ADR 0097).
//
// A column constraint `REFERENCES <table>` written with no column list is the
// reference to the referenced table's primary key under PostgreSQL ("If the
// refcolumn list is omitted, the primary key of the reftable is used") and SQL
// Server. Until ADR 0097 the reader sliced the bounds of the optional,
// unmatched column-list group of reReferences and PANICKED, which ended `codefit
// mcp serve`. The verdict every row below is held to:
//
//   - reads as the table-level form: the inline form produces the model the
//     same foreign key written at table level with no column list produces —
//     `FOREIGN KEY (col) REFERENCES <table>` — the "twin". Same tables, columns,
//     keys, indexes, foreign keys (no referenced columns: the representation of
//     "no column list" that ADR 0095 resolves at the end of the replay, and that
//     ADR 0096 reads as the primary key), same structure marks and their
//     positions. The twin's model is also pinned as a literal, so the oracle
//     itself cannot drift.
//   - not in the dialect's grammar: the form is not written that way under the
//     dialect, with the reason; the row is listed and not run.
//
// MySQL is a declared limit, not a verdict difference: MySQL (InnoDB) documents
// that it parses and IGNORES an inline REFERENCES in a column definition, and
// requires the referenced column list. The reader reads every dialect's inline
// REFERENCES the same way — as it already did with a column list — so under
// MySQL the model can hold a foreign key the server never created. That is
// written in the coverage manifest (db.sqlddl-dialect-limits); it is not changed
// here.

const (
	inlineReadsAsTwin   = "reads as the table-level form"
	inlineNotInGrammar  = "not in the dialect's grammar"
	refFKNoColumns      = "fk=pid>p."
	refCProvenWithPK    = "cols=id,pid pk=id idx= " + refFKNoColumns + " proven"
	refPPlainProvenID   = "cols=id pk=id idx= fk= proven"
	refPNoPKProven      = "cols=id pk= idx= fk= proven"
	refPCompositeProven = "cols=a,b pk=a,b idx= fk= proven"
)

// inlineForm is one way of writing the inline reference with no column list.
// inline and twin are per dialect ("pg", "my", "ts"); a dialect missing from
// inline is out of its grammar, with the reason in notInGrammar. want pins the
// twin's tables, by name, for every dialect the row runs under.
type inlineForm struct {
	name         string
	inline       map[string]string
	twin         map[string]string
	want         map[string]string
	wantBy       map[string]map[string]string // per dialect, when the twin differs by dialect
	notInGrammar map[string]string
}

// quoted spells an identifier quoted the way each dialect quotes it.
func quoted(key, name string) string {
	switch key {
	case "my":
		return "`" + name + "`"
	case "ts":
		return "[" + name + "]"
	}
	return `"` + name + `"`
}

func perDialect(f func(key string) string) map[string]string {
	return map[string]string{"pg": f("pg"), "my": f("my"), "ts": f("ts")}
}

func inlineForms() []inlineForm {
	pPK := "CREATE TABLE p (id INT PRIMARY KEY);\n"
	wantPC := map[string]string{"p": refPPlainProvenID, "c": refCProvenWithPK}
	addColumn := func(key string) string {
		if key == "ts" {
			return "ADD"
		}
		return "ADD COLUMN"
	}
	return []inlineForm{
		{
			name:   "CREATE TABLE, the referenced table declared before",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   wantPC,
		},
		{
			name:   "CREATE TABLE, the referenced table declared later",
			inline: all3("CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n" + pPK),
			twin:   all3("CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n" + pPK),
			want:   wantPC,
		},
		{
			name:   "CREATE TABLE, the referenced table has no primary key",
			inline: all3("CREATE TABLE p (id INT);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   all3("CREATE TABLE p (id INT);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPNoPKProven, "c": refCProvenWithPK},
		},
		{
			name:   "CREATE TABLE, the referenced table has a composite primary key",
			inline: all3("CREATE TABLE p (a INT, b INT, PRIMARY KEY (a, b));\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   all3("CREATE TABLE p (a INT, b INT, PRIMARY KEY (a, b));\nCREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPCompositeProven, "c": refCProvenWithPK},
		},
		{
			name:   "CREATE TABLE, the referenced table is unknown",
			inline: all3("CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   all3("CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"c": refCProvenWithPK},
		},
		{
			name: "CREATE TABLE, a schema-qualified referenced table",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES public.p);\n",
				"my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES shop.p);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES dbo.p);\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES public.p);\n",
				"my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES shop.p);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES dbo.p);\n",
			},
			want: wantPC,
		},
		{
			name: "CREATE TABLE, every name quoted the dialect's way",
			inline: perDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY, " + quoted(k, "pid") + " INT REFERENCES " + quoted(k, "p") + ");\n"
			}),
			twin: perDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY, " + quoted(k, "pid") + " INT, FOREIGN KEY (" + quoted(k, "pid") +
					") REFERENCES " + quoted(k, "p") + ");\n"
			}),
			want: wantPC,
		},
		{
			// ADR 0095: the reference is mapped onto the declared table at the
			// end of the replay, so the model names p as declared.
			name:   "CREATE TABLE, the referenced table spelled in another case",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES P);\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES P);\n"),
			want:   wantPC,
		},
		{
			name:   "ON DELETE and ON UPDATE actions follow",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p ON DELETE CASCADE ON UPDATE SET NULL);\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p ON DELETE CASCADE ON UPDATE SET NULL);\n"),
			want:   wantPC,
		},
		{
			name: "MATCH FULL follows",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p MATCH FULL);\n",
				"my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p MATCH FULL);\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p MATCH FULL);\n",
				"my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p MATCH FULL);\n",
			},
			want:         wantPC,
			notInGrammar: map[string]string{"ts": "SQL Server's REFERENCES clause has no MATCH option"},
		},
		{
			name: "DEFERRABLE INITIALLY DEFERRED follows",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p DEFERRABLE INITIALLY DEFERRED);\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p DEFERRABLE INITIALLY DEFERRED);\n",
			},
			want: wantPC,
			notInGrammar: map[string]string{
				"my": "MySQL has no deferrable constraints",
				"ts": "SQL Server has no deferrable constraints",
			},
		},
		{
			name:   "NOT NULL before the reference",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL REFERENCES p);\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   wantPC,
		},
		{
			name: "NOT NULL after the reference",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p NOT NULL);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p NOT NULL);\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL, FOREIGN KEY (pid) REFERENCES p);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL, FOREIGN KEY (pid) REFERENCES p);\n",
			},
			want:         wantPC,
			notInGrammar: map[string]string{"my": "MySQL's column definition puts the reference definition last"},
		},
		{
			name: "a CONSTRAINT name before the reference, dropped by that name later",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CONSTRAINT fk_c_p REFERENCES p);\nALTER TABLE c DROP CONSTRAINT fk_c_p;\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CONSTRAINT fk_c_p REFERENCES p);\nALTER TABLE c DROP CONSTRAINT fk_c_p;\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, CONSTRAINT fk_c_p FOREIGN KEY (pid) REFERENCES p);\nALTER TABLE c DROP CONSTRAINT fk_c_p;\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, CONSTRAINT fk_c_p FOREIGN KEY (pid) REFERENCES p);\nALTER TABLE c DROP CONSTRAINT fk_c_p;\n",
			},
			want:         map[string]string{"p": refPPlainProvenID, "c": "cols=id,pid pk=id idx= fk= proven"},
			notInGrammar: map[string]string{"my": "MySQL's column definition takes no CONSTRAINT name before a reference"},
		},
		{
			name: "SQL Server's FOREIGN KEY REFERENCES column constraint",
			inline: map[string]string{
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT FOREIGN KEY REFERENCES p);\n",
			},
			// The twin spells the column as the reader reads this form's column
			// today: SQL Server's FOREIGN KEY keyword is read into the type
			// ("INT FOREIGN KEY", unmapped), with or without a column list — a
			// pre-existing limit pinned by
			// TestInlineReferences_TSQLForeignKeyKeywordIsReadIntoTheType, not
			// changed here.
			twin: map[string]string{
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT FOREIGN KEY, FOREIGN KEY (pid) REFERENCES p);\n",
			},
			want: wantPC,
			notInGrammar: map[string]string{
				"pg": "FOREIGN KEY is not a PostgreSQL column constraint",
				"my": "FOREIGN KEY is not a MySQL column constraint",
			},
		},
		{
			name:   "a CHECK with a parenthesis right after the reference",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p CHECK (pid > 0));\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CHECK (pid > 0), FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   wantPC,
		},
		{
			name:   "a comma glued to the reference",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p,x INT);\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT,x INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPPlainProvenID, "c": "cols=id,pid,x pk=id idx= " + refFKNoColumns + " proven"},
		},
		{
			// The case b83e0c9 was written for: a missing comma glues a
			// table-level key to the column definition, here the one that
			// carries the reference.
			name:   "a missing comma before a table-level key",
			inline: all3(pPK + "CREATE TABLE c (id INT, pid INT REFERENCES p\n PRIMARY KEY (id, pid));\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT, pid INT, FOREIGN KEY (pid) REFERENCES p,\n PRIMARY KEY (id, pid));\n"),
			want:   map[string]string{"p": refPPlainProvenID, "c": "cols=id,pid pk=id,pid idx= " + refFKNoColumns + " proven"},
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table declared before",
			inline: perDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p;\n"
			}),
			twin: perDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p;\n"
			}),
			want: wantPC,
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table declared later",
			inline: perDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p ON DELETE CASCADE;\n" + pPK
			}),
			twin: perDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p ON DELETE CASCADE;\n" + pPK
			}),
			want: wantPC,
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table is unknown",
			inline: perDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p;\n"
			}),
			twin: perDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p;\n"
			}),
			want: map[string]string{"c": refCProvenWithPK},
		},
		{
			// ADR 0096: a reference with no column list references the
			// primary key, so dropping the key column reaches the foreign key —
			// it must, for the inline form exactly as for the table-level one.
			name:   "the referenced primary-key column is dropped afterwards",
			inline: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\nALTER TABLE p DROP COLUMN id;\n"),
			twin:   all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\nALTER TABLE p DROP COLUMN id;\n"),
			wantBy: map[string]map[string]string{
				"pg": {"p": "cols= pk= idx= fk= drop", "c": "cols=id,pid pk=id idx= " + refFKNoColumns + " drop"},
				"my": {"p": "cols= pk=id idx= fk= drop", "c": "cols=id,pid pk=id idx= " + refFKNoColumns + " drop"},
				"ts": {"p": "cols= pk=id idx= fk= drop", "c": "cols=id,pid pk=id idx= " + refFKNoColumns + " drop"},
			},
		},
	}
}

// refDialect maps a row key to its dialect.
func refDialect(key string) sqlddl.Dialect { return colDialect(key) }

// parseNoPanic parses src as the given dialect and turns a panic of the reader
// into a test failure naming the input, so a crash shows per row instead of
// ending the test binary. Production code has no such recover (S13 point 5).
func parseNoPanic(t *testing.T, d sqlddl.Dialect, src string) (s *db.Schema) {
	t.Helper()
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("the reader PANICKED on\n%s\npanic: %v", src, v)
		}
	}()
	s, err := sqlddl.New(sqlddl.WithDialect(d)).ParseSchema([]providers.SourceFile{{Path: "V1__m.sql", Content: []byte(src)}})
	if err != nil {
		t.Fatalf("ParseSchema: %v", err)
	}
	return s
}

// tableDigest is everything the model holds for one table that a rule reads,
// plus its structure marks: the reasons and the lines of the marks. The text a
// mark carries is left out on purpose — it is the source's own spelling of the
// statement, which differs between the two forms by construction.
func tableDigest(tb db.Table) string {
	var fkLines, markLines []string
	for _, fk := range tb.ForeignKeys {
		fkLines = append(fkLines, fmt.Sprint(fk.Pos.Line))
	}
	for _, u := range tb.Unreduced {
		markLines = append(markLines, fmt.Sprint(u.Pos.Line))
	}
	var cols []string
	for _, c := range tb.Columns {
		cols = append(cols, fmt.Sprintf("%s:%s:%s:null=%v", c.Name, c.RawType, c.Type, c.Nullable))
	}
	return fmt.Sprintf("%s | columns=%s | fk-lines=%s | note=%q | mark-lines=%s",
		fingerprint(tb), strings.Join(cols, ","), strings.Join(fkLines, ","), tb.Note, strings.Join(markLines, ","))
}

// schemaDigest digests every table, by name, and the schema-level losses.
func schemaDigest(s *db.Schema) map[string]string {
	out := map[string]string{}
	for _, tb := range s.Tables {
		out[tb.Name] = tableDigest(tb)
	}
	out["<schema>"] = fmt.Sprintf("unreduced=%d", len(s.Unreduced))
	return out
}

func TestInlineReferences_NoColumnListReadsAsTheTableLevelForm(t *testing.T) {
	for _, f := range inlineForms() {
		for _, key := range []string{"pg", "my", "ts"} {
			inline, ok := f.inline[key]
			if !ok {
				if f.notInGrammar[key] == "" {
					t.Errorf("%s/%s: no input and no written reason", f.name, key)
				}
				continue
			}
			t.Run(f.name+"/"+key, func(t *testing.T) {
				twin := parseNoPanic(t, refDialect(key), f.twin[key])
				// The oracle is pinned: the twin's own model is the literal.
				pinned := f.want
				if w, ok := f.wantBy[key]; ok {
					pinned = w
				}
				for name, want := range pinned {
					if fp := fingerprint(colTable(twin, name)); fp != want {
						t.Fatalf("the table-level twin's %s = %s, want %s (the oracle moved)", name, fp, want)
					}
				}
				if len(twin.Tables) != len(pinned) {
					t.Fatalf("the twin has %d tables, the row pins %d", len(twin.Tables), len(pinned))
				}
				got := parseNoPanic(t, refDialect(key), inline)
				gd, td := schemaDigest(got), schemaDigest(twin)
				names := make([]string, 0, len(td))
				for n := range td {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					if gd[n] != td[n] {
						t.Errorf("%s:\n inline     %s\n table-level %s", n, gd[n], td[n])
					}
				}
				if len(gd) != len(td) {
					t.Errorf("inline tables %v, table-level tables %v", gd, td)
				}
			})
		}
	}
}

// The negative fixtures (S13 point 7): text that holds the word REFERENCES but
// is not an inline reference with no column list. Each is read with no panic and
// yields exactly the model written next to it — no foreign key where there is no
// reference, and a reference WITH a column list keeps the result it had.
func TestInlineReferences_NegativeFixtures(t *testing.T) {
	pPK := "CREATE TABLE p (id INT PRIMARY KEY);\n"
	for _, tc := range []struct {
		name, why string
		inputs    map[string]string
		table     string
		want      string
	}{
		{
			name:   "REFERENCES inside a string literal",
			why:    "a DEFAULT string is data; the keyword is not at top level",
			inputs: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid VARCHAR(20) DEFAULT 'REFERENCES p');\n"),
			table:  "c", want: "cols=id,pid pk=id idx= fk= proven",
		},
		{
			name:   "REFERENCES inside a line comment",
			why:    "comments are removed before the statement is reduced",
			inputs: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT -- REFERENCES p\n);\n"),
			table:  "c", want: "cols=id,pid pk=id idx= fk= proven",
		},
		{
			name:   "REFERENCES inside a block comment",
			why:    "comments are removed before the statement is reduced",
			inputs: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT /* REFERENCES p */);\n"),
			table:  "c", want: "cols=id,pid pk=id idx= fk= proven",
		},
		{
			name: "REFERENCES inside a function body",
			why:  "a routine body is not reduced as table DDL",
			inputs: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT);\n" +
					"CREATE FUNCTION f() RETURNS void AS $$ BEGIN CREATE TABLE x (pid INT REFERENCES p); END $$ LANGUAGE plpgsql;\n",
			},
			table: "c", want: "cols=id,pid pk=id idx= fk= proven",
		},
		{
			name:   "a column named references",
			why:    "the first token of a column definition is its name",
			inputs: map[string]string{"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, \"references\" INT);\n", "my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, `references` INT);\n", "ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, [references] INT);\n"},
			table:  "c", want: "cols=id,references pk=id idx= fk= proven",
		},
		{
			name:   "a reference WITH a column list",
			why:    "the column list is read as before, byte for byte",
			inputs: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p (id));\n"),
			table:  "c", want: "cols=id,pid pk=id idx= fk=pid>p.id proven",
		},
		{
			name:   "a reference WITH a column list and no space before it",
			why:    "the column list is read as before, byte for byte",
			inputs: all3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p(id) CHECK (pid > 0));\n"),
			table:  "c", want: "cols=id,pid pk=id idx= fk=pid>p.id proven",
		},
	} {
		for key, src := range tc.inputs {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				s := parseNoPanic(t, refDialect(key), src)
				if got := fingerprint(colTable(s, tc.table)); got != tc.want {
					t.Fatalf("%s = %s, want %s (%s)", tc.table, got, tc.want, tc.why)
				}
			})
		}
	}
}

// A down part is never applied (ADR 0093), so an inline reference with no
// column list inside one is never reduced; the up part's twin is the control
// that the same text, applied, is read.
func TestInlineReferences_DownPartIsNotApplied(t *testing.T) {
	up := "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE c (id INT PRIMARY KEY);\n"
	add := "ALTER TABLE c ADD COLUMN pid INT REFERENCES p;\n"
	down := parseSourcesNoPanic(t, "migrations/1_t.sql", "-- +goose Up\n"+up+"-- +goose Down\n"+add)
	if got := fingerprint(colTable(down, "c")); got != "cols=id pk=id idx= fk= proven" {
		t.Errorf("a down-part inline reference was applied: %s", got)
	}
	applied := parseSourcesNoPanic(t, "migrations/1_t.sql", "-- +goose Up\n"+up+add)
	if got := fingerprint(colTable(applied, "c")); got != refCProvenWithPK {
		t.Errorf("the up-part inline reference was not read: %s", got)
	}
}

// parseSourcesNoPanic is parseSources for one file under the default dialect,
// with the reader's panic turned into a failure like parseNoPanic.
func parseSourcesNoPanic(t *testing.T, path, src string) (s *db.Schema) {
	t.Helper()
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("the reader PANICKED on\n%s\npanic: %v", src, v)
		}
	}()
	return parseSources(t, [2]string{path, src})
}

// A QUOTED REFERENCED NAME THE NAME PATTERN DOES NOT READ WHOLE — a declared
// limit (db.sqlddl-dialect-limits), pinned here so a fix is a visible change.
//
// reReferences reads the referenced name as `"?[\w".]+"?`, and Go's \w is ASCII
// letters, digits and underscore. A quoted name holding a hyphen, a space or a
// non-ASCII letter is therefore read only up to that character, and the column
// list that follows is not reached. Before ADR 0097 the inline form PANICKED on
// it even WITH a column list (the list group was unmatched and its bounds were
// sliced); the table-level form did not panic and already read the truncated
// name. Today both forms, with and without a column list, in the three
// dialects' quoting, are read the same truncated way and nothing panics:
//
//   - the foreign key points at the truncated name ("order-items" and
//     "order items" become order, "pä" becomes p), with no referenced column,
//     whether or not a table by that name exists;
//   - the CREATE TABLE of the quoted name is not reduced: that table is not in
//     the model and the schema keeps one unreduced statement, which the sensor
//     reports as a note (pinned in internal/sensors/db).
//
// Reading such names whole is a change to the name pattern, out of scope here.
func TestInlineReferences_QuotedNameOutsideTheNamePatternIsReadTruncated(t *testing.T) {
	for _, n := range []struct{ name, char, wantFK string }{
		{"order-items", "a hyphen", "fk=pid>order."},
		{"order items", "a space", "fk=pid>order."},
		{"pä", "a non-ASCII letter", "fk=pid>p."},
	} {
		for _, list := range []string{"", "(id)"} {
			for _, form := range []string{"inline", "table-level"} {
				for _, key := range []string{"pg", "my", "ts"} {
					ref := quoted(key, n.name) + list
					col := "pid INT REFERENCES " + ref
					if form == "table-level" {
						col = "pid INT, FOREIGN KEY (pid) REFERENCES " + ref
					}
					src := "CREATE TABLE " + quoted(key, n.name) + " (id INT PRIMARY KEY);\n" +
						"CREATE TABLE c (id INT PRIMARY KEY, " + col + ");\n"
					label := fmt.Sprintf("%s/list=%q/%s/%s", n.char, list, form, key)
					t.Run(label, func(t *testing.T) {
						s := parseNoPanic(t, refDialect(key), src)
						want := "cols=id,pid pk=id idx= " + n.wantFK + " proven"
						if got := fingerprint(colTable(s, "c")); got != want {
							t.Errorf("c = %s, want %s (the declared truncated reading of a quoted name with %s)", got, want, n.char)
						}
						if len(s.Tables) != 1 {
							var names []string
							for _, tb := range s.Tables {
								names = append(names, tb.Name)
							}
							t.Errorf("tables = %v, want only c: the CREATE TABLE of the quoted name is not reduced", names)
						}
						if len(s.Unreduced) != 1 {
							t.Errorf("schema unreduced = %d, want 1: the CREATE TABLE of the quoted name", len(s.Unreduced))
						}
					})
				}
			}
		}
	}
}

// SQL Server's `<column> <type> FOREIGN KEY REFERENCES <table>` column
// constraint: the dialect's modifier vocabulary has no FOREIGN, so the keyword
// pair is read into the column's type and the type is unmapped. That was so
// before ADR 0097 with a column list and is so without one; the foreign key
// itself is read. A declared limit (db.sqlddl-dialect-limits), pinned here so a
// fix is a visible change.
func TestInlineReferences_TSQLForeignKeyKeywordIsReadIntoTheType(t *testing.T) {
	for _, src := range []string{
		"CREATE TABLE c (id INT PRIMARY KEY, pid INT FOREIGN KEY REFERENCES p (id));\n",
		"CREATE TABLE c (id INT PRIMARY KEY, pid INT FOREIGN KEY REFERENCES p);\n",
	} {
		c := colTable(parseNoPanic(t, sqlddl.SQLServer(), src), "c")
		if len(c.Columns) != 2 || c.Columns[1].RawType != "INT FOREIGN KEY" || c.Columns[1].Type != db.TypeUnknown {
			t.Errorf("%s: columns = %+v, want pid with RawType \"INT FOREIGN KEY\" and an unmapped type", src, c.Columns)
		}
		if len(c.ForeignKeys) != 1 || c.ForeignKeys[0].RefTable != "p" {
			t.Errorf("%s: foreign keys = %+v, want the one to p", src, c.ForeignKeys)
		}
	}
}
