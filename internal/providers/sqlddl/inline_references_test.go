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

// THE INLINE REFERENCES WITH NO COLUMN LIST (the v0.2.11 crash fix).
//
// A column constraint `REFERENCES <table>` written with no column list is the
// reference to the referenced table's primary key under PostgreSQL ("If the
// refcolumn list is omitted, the primary key of the reftable is used") and SQL
// Server. Up to v0.2.10 the reader sliced the bounds of reReferences' optional,
// unmatched column-list group ("slice bounds out of range [:-1]") and PANICKED,
// which ended `codefit mcp serve`. The verdict every row below is held to:
//
//   - reads as the table-level form: the inline form produces the model the
//     same foreign key written at table level with no column list produces —
//     `FOREIGN KEY (col) REFERENCES <table>` — the "twin": same tables,
//     columns, keys, indexes, foreign keys (no referenced columns: the
//     representation of "no column list" this line's table-level reading
//     already uses), same completeness and the same lines. The twin's model is
//     also pinned as a literal, so the oracle itself cannot drift.
//   - not in the dialect's grammar: the form is not written that way under the
//     dialect, with the reason; the row is listed and not run.
//
// MySQL is a declared limit, not a verdict difference: MySQL (InnoDB) parses
// and ignores an inline REFERENCES in a column definition, while the reader
// reads every dialect's inline REFERENCES the same way, as it already did with
// a column list.

const (
	refFKNoCols   = "fk=pid>p."
	refCWithPK    = "cols=id,pid pk=id idx= " + refFKNoCols + " complete"
	refPPlainID   = "cols=id pk=id idx= fk= complete"
	refPNoPK      = "cols=id pk= idx= fk= complete"
	refPComposite = "cols=a,b pk=a,b idx= fk= complete"
)

// refForm is one way of writing the inline reference with no column list.
// inline and twin are per dialect ("pg", "my", "ts"); a dialect missing from
// inline is out of its grammar, with the reason in notInGrammar. want pins the
// twin's tables, by name.
type refForm struct {
	name         string
	inline       map[string]string
	twin         map[string]string
	want         map[string]string
	notInGrammar map[string]string
}

func refDialect(key string) sqlddl.Dialect {
	switch key {
	case "my":
		return sqlddl.MySQL()
	case "ts":
		return sqlddl.SQLServer()
	}
	return sqlddl.Postgres()
}

func refAll3(src string) map[string]string { return map[string]string{"pg": src, "my": src, "ts": src} }

func refPerDialect(f func(key string) string) map[string]string {
	return map[string]string{"pg": f("pg"), "my": f("my"), "ts": f("ts")}
}

// refQuoted spells an identifier quoted the way each dialect quotes it.
func refQuoted(key, name string) string {
	switch key {
	case "my":
		return "`" + name + "`"
	case "ts":
		return "[" + name + "]"
	}
	return `"` + name + `"`
}

func refForms() []refForm {
	pPK := "CREATE TABLE p (id INT PRIMARY KEY);\n"
	wantPC := map[string]string{"p": refPPlainID, "c": refCWithPK}
	addColumn := func(key string) string {
		if key == "ts" {
			return "ADD"
		}
		return "ADD COLUMN"
	}
	return []refForm{
		{
			name:   "CREATE TABLE, the referenced table declared before",
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   wantPC,
		},
		{
			name:   "CREATE TABLE, the referenced table declared later",
			inline: refAll3("CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n" + pPK),
			twin:   refAll3("CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n" + pPK),
			want:   wantPC,
		},
		{
			name:   "CREATE TABLE, the referenced table has no primary key",
			inline: refAll3("CREATE TABLE p (id INT);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   refAll3("CREATE TABLE p (id INT);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPNoPK, "c": refCWithPK},
		},
		{
			name:   "CREATE TABLE, the referenced table has a composite primary key",
			inline: refAll3("CREATE TABLE p (a INT, b INT, PRIMARY KEY (a, b));\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   refAll3("CREATE TABLE p (a INT, b INT, PRIMARY KEY (a, b));\nCREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPComposite, "c": refCWithPK},
		},
		{
			name:   "CREATE TABLE, the referenced table is unknown",
			inline: refAll3("CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n"),
			twin:   refAll3("CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"c": refCWithPK},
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
			inline: refPerDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY, " + refQuoted(k, "pid") + " INT REFERENCES " + refQuoted(k, "p") + ");\n"
			}),
			twin: refPerDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY, " + refQuoted(k, "pid") + " INT, FOREIGN KEY (" + refQuoted(k, "pid") +
					") REFERENCES " + refQuoted(k, "p") + ");\n"
			}),
			want: wantPC,
		},
		{
			name:   "CREATE TABLE, the referenced table spelled in another case",
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES P);\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES P);\n"),
			want:   map[string]string{"p": refPPlainID, "c": "cols=id,pid pk=id idx= fk=pid>P. complete"},
		},
		{
			name:   "ON DELETE and ON UPDATE actions follow",
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p ON DELETE CASCADE ON UPDATE SET NULL);\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p ON DELETE CASCADE ON UPDATE SET NULL);\n"),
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
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL REFERENCES p);\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT NOT NULL, FOREIGN KEY (pid) REFERENCES p);\n"),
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
			name: "a CONSTRAINT name before the reference",
			inline: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CONSTRAINT fk_c_p REFERENCES p);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CONSTRAINT fk_c_p REFERENCES p);\n",
			},
			twin: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, CONSTRAINT fk_c_p FOREIGN KEY (pid) REFERENCES p);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, CONSTRAINT fk_c_p FOREIGN KEY (pid) REFERENCES p);\n",
			},
			want:         wantPC,
			notInGrammar: map[string]string{"my": "MySQL's column definition takes no CONSTRAINT name before a reference"},
		},
		{
			name:   "a CHECK with a parenthesis right after the reference",
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p CHECK (pid > 0));\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT CHECK (pid > 0), FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   wantPC,
		},
		{
			name:   "a comma glued to the reference",
			inline: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p,x INT);\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT,x INT, FOREIGN KEY (pid) REFERENCES p);\n"),
			want:   map[string]string{"p": refPPlainID, "c": "cols=id,pid,x pk=id idx= " + refFKNoCols + " complete"},
		},
		{
			// A missing comma glues a table-level key to the column definition,
			// here the one that carries the reference.
			name:   "a missing comma before a table-level key",
			inline: refAll3(pPK + "CREATE TABLE c (id INT, pid INT REFERENCES p\n PRIMARY KEY (id, pid));\n"),
			twin:   refAll3(pPK + "CREATE TABLE c (id INT, pid INT, FOREIGN KEY (pid) REFERENCES p,\n PRIMARY KEY (id, pid));\n"),
			want:   map[string]string{"p": refPPlainID, "c": "cols=id,pid pk=id,pid idx= " + refFKNoCols + " complete"},
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table declared before",
			inline: refPerDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p;\n"
			}),
			twin: refPerDialect(func(k string) string {
				return pPK + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p;\n"
			}),
			want: wantPC,
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table declared later",
			inline: refPerDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p ON DELETE CASCADE;\n" + pPK
			}),
			twin: refPerDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p ON DELETE CASCADE;\n" + pPK
			}),
			want: wantPC,
		},
		{
			name: "ALTER TABLE ADD COLUMN, the referenced table is unknown",
			inline: refPerDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT REFERENCES p;\n"
			}),
			twin: refPerDialect(func(k string) string {
				return "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + addColumn(k) + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p;\n"
			}),
			want: map[string]string{"c": refCWithPK},
		},
	}
}

// refParse parses src as the given dialect and turns a panic of the reader
// into a test failure naming the input, so a crash shows per row instead of
// ending the test binary. Production code has no such recover.
func refParse(t *testing.T, d sqlddl.Dialect, src string) (s *db.Schema) {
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

// refTable returns the table named name, or an empty table when there is none.
func refTable(s *db.Schema, name string) db.Table {
	for _, tb := range s.Tables {
		if tb.Name == name {
			return tb
		}
	}
	return db.Table{}
}

// refFingerprint is the part of a table a rule reads: columns, primary key,
// indexes, foreign keys (local>table.referenced) and completeness.
func refFingerprint(tb db.Table) string {
	var cols, idx, fks []string
	for _, c := range tb.Columns {
		cols = append(cols, c.Name)
	}
	for _, ix := range tb.Indexes {
		idx = append(idx, fmt.Sprintf("%s/u=%v", strings.Join(ix.Columns, "+"), ix.Unique))
	}
	for _, fk := range tb.ForeignKeys {
		fks = append(fks, strings.Join(fk.Columns, "+")+">"+fk.RefTable+"."+strings.Join(fk.RefColumns, "+"))
	}
	state := "complete"
	if !tb.Complete {
		state = "incomplete"
	}
	return fmt.Sprintf("cols=%s pk=%s idx=%s fk=%s %s", strings.Join(cols, ","), strings.Join(tb.PrimaryKey, ","),
		strings.Join(idx, ";"), strings.Join(fks, ";"), state)
}

// refDigest is everything the model holds for one table, plus the lines of its
// foreign keys and its unreduced marks. The text a mark carries is left out on
// purpose: it is the source's own spelling, which differs between the two forms
// by construction.
func refDigest(tb db.Table) string {
	var cols, fkLines, markLines []string
	for _, c := range tb.Columns {
		cols = append(cols, fmt.Sprintf("%s:%s:%s:null=%v", c.Name, c.RawType, c.Type, c.Nullable))
	}
	for _, fk := range tb.ForeignKeys {
		fkLines = append(fkLines, fmt.Sprint(fk.Pos.Line))
		if fk.RefColumns == nil {
			fkLines = append(fkLines, "refcols=nil")
		}
	}
	for _, u := range tb.Unreduced {
		markLines = append(markLines, fmt.Sprint(u.Pos.Line))
	}
	return fmt.Sprintf("%s | columns=%s | fk-lines=%s | note=%q | mark-lines=%s",
		refFingerprint(tb), strings.Join(cols, ","), strings.Join(fkLines, ","), tb.Note, strings.Join(markLines, ","))
}

func refSchemaDigest(s *db.Schema) map[string]string {
	out := map[string]string{}
	for _, tb := range s.Tables {
		out[tb.Name] = refDigest(tb)
	}
	out["<schema>"] = fmt.Sprintf("unreduced=%d", len(s.Unreduced))
	return out
}

func TestInlineReferences_NoColumnListReadsAsTheTableLevelForm(t *testing.T) {
	for _, f := range refForms() {
		for _, key := range []string{"pg", "my", "ts"} {
			inline, ok := f.inline[key]
			if !ok {
				if f.notInGrammar[key] == "" {
					t.Errorf("%s/%s: no input and no written reason", f.name, key)
				}
				continue
			}
			t.Run(f.name+"/"+key, func(t *testing.T) {
				twin := refParse(t, refDialect(key), f.twin[key])
				for name, want := range f.want {
					if fp := refFingerprint(refTable(twin, name)); fp != want {
						t.Fatalf("the table-level twin's %s = %s, want %s (the oracle moved)", name, fp, want)
					}
				}
				if len(twin.Tables) != len(f.want) {
					t.Fatalf("the twin has %d tables, the row pins %d", len(twin.Tables), len(f.want))
				}
				got := refParse(t, refDialect(key), inline)
				gd, td := refSchemaDigest(got), refSchemaDigest(twin)
				names := make([]string, 0, len(td))
				for n := range td {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					if gd[n] != td[n] {
						t.Errorf("%s:\n inline      %s\n table-level %s", n, gd[n], td[n])
					}
				}
				if len(gd) != len(td) {
					t.Errorf("inline tables %v, table-level tables %v", gd, td)
				}
			})
		}
	}
}

// The negative fixtures: text that holds the word REFERENCES but is not an
// inline reference with no column list. Each is read with no panic and yields
// exactly the model written next to it — no foreign key where there is no
// reference, and a reference WITH a column list keeps the result it had on
// v0.2.10.
func TestInlineReferences_NegativeFixtures(t *testing.T) {
	pPK := "CREATE TABLE p (id INT PRIMARY KEY);\n"
	for _, tc := range []struct {
		name, why string
		inputs    map[string]string
		want      string
	}{
		{
			name:   "REFERENCES inside a string literal",
			why:    "a DEFAULT string is data; the keyword is not at top level",
			inputs: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid VARCHAR(20) DEFAULT 'REFERENCES p');\n"),
			want:   "cols=id,pid pk=id idx= fk= complete",
		},
		{
			name:   "REFERENCES inside a line comment",
			why:    "comments are removed before the statement is reduced",
			inputs: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT -- REFERENCES p\n);\n"),
			want:   "cols=id,pid pk=id idx= fk= complete",
		},
		{
			name:   "REFERENCES inside a block comment",
			why:    "comments are removed before the statement is reduced",
			inputs: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT /* REFERENCES p */);\n"),
			want:   "cols=id,pid pk=id idx= fk= complete",
		},
		{
			name: "a column named references",
			why:  "the first token of a column definition is its name",
			inputs: map[string]string{
				"pg": pPK + "CREATE TABLE c (id INT PRIMARY KEY, \"references\" INT);\n",
				"my": pPK + "CREATE TABLE c (id INT PRIMARY KEY, `references` INT);\n",
				"ts": pPK + "CREATE TABLE c (id INT PRIMARY KEY, [references] INT);\n",
			},
			want: "cols=id,references pk=id idx= fk= complete",
		},
		{
			name:   "a reference WITH a column list",
			why:    "the column list is read as before, byte for byte",
			inputs: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p (id));\n"),
			want:   "cols=id,pid pk=id idx= fk=pid>p.id complete",
		},
		{
			name:   "a reference WITH a column list and no space before it",
			why:    "the column list is read as before, byte for byte",
			inputs: refAll3(pPK + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p(id) CHECK (pid > 0));\n"),
			want:   "cols=id,pid pk=id idx= fk=pid>p.id complete",
		},
	} {
		for key, src := range tc.inputs {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				s := refParse(t, refDialect(key), src)
				if got := refFingerprint(refTable(s, "c")); got != tc.want {
					t.Fatalf("c = %s, want %s (%s)", got, tc.want, tc.why)
				}
			})
		}
	}
}

// A QUOTED REFERENCED NAME THE NAME PATTERN DOES NOT READ WHOLE — the second
// trigger of the same crash, pinned so a change is visible.
//
// reReferences reads the referenced name as `"?[\w".]+"?`, and Go's \w is ASCII
// letters, digits and underscore. A quoted name holding a hyphen, a space or a
// non-ASCII letter is therefore read only up to that character, and the column
// list that follows is not reached: its group is unmatched. Up to v0.2.10 the
// inline form PANICKED on it even WITH a column list; the table-level form did
// not panic and already read the truncated name. Both forms, with and without a
// column list, in the three dialects' quoting, must now be read the same way
// and nothing may panic. Reading such names whole is a change to the name
// pattern, not made here.
func TestInlineReferences_QuotedNameOutsideTheNamePatternReadsAsTheTableLevelForm(t *testing.T) {
	for _, n := range []struct{ name, char, wantFK string }{
		{"order-items", "a hyphen", "fk=pid>order."},
		{"order items", "a space", "fk=pid>order."},
		{"pä", "a non-ASCII letter", "fk=pid>p."},
	} {
		for _, list := range []string{"", "(id)"} {
			for _, key := range []string{"pg", "my", "ts"} {
				head := "CREATE TABLE " + refQuoted(key, n.name) + " (id INT PRIMARY KEY);\n"
				ref := refQuoted(key, n.name) + list
				inline := head + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES " + ref + ");\n"
				twin := head + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES " + ref + ");\n"
				t.Run(fmt.Sprintf("%s/list=%q/%s", n.char, list, key), func(t *testing.T) {
					twinSchema := refParse(t, refDialect(key), twin)
					// The oracle is pinned: the twin reads the truncated name, with
					// no referenced column, and does not reduce the quoted table.
					want := "cols=id,pid pk=id idx= " + n.wantFK + " complete"
					if fp := refFingerprint(refTable(twinSchema, "c")); fp != want || len(twinSchema.Tables) != 1 {
						t.Fatalf("the table-level twin's c = %s (%d tables), want %s and only c (the oracle moved)",
							fp, len(twinSchema.Tables), want)
					}
					td := refSchemaDigest(twinSchema)
					gd := refSchemaDigest(refParse(t, refDialect(key), inline))
					if fmt.Sprint(gd) != fmt.Sprint(td) {
						t.Errorf("inline and table-level differ:\n inline      %v\n table-level %v", gd, td)
					}
				})
			}
		}
	}
}
