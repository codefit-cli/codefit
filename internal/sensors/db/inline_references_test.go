package db_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S13, ADR 0097).
//
// A column written `pid INT REFERENCES p` — a foreign key to p's primary key,
// with no referenced column list — made the SQL reader panic in every release
// from v0.2.5 on, under the three dialects, in CREATE TABLE and in ALTER TABLE
// ADD COLUMN. Nothing recovered, so `codefit mcp serve` ended and the tool call
// was never answered.
//
// The property these tests pin, through the REAL sensor over the REAL parser:
// the inline form is audited exactly as the same foreign key written at table
// level with no column list, `FOREIGN KEY (pid) REFERENCES p` — the same
// foreign key in the model, the same findings, the same surface, the same note.
// The missing-index item fires on the referencing column. The text-key item
// fires when the referencing column is TEXT under PostgreSQL and MySQL (SQL
// Server's type map has no TEXT, so there the column's type is unmapped and the
// item does not fire, for both forms); the comparison of the two types
// needs the referenced column, which a reference with no column list does not
// name in the model — the same for both forms, declared in the coverage
// manifest, and pinned here so it cannot change silently.

// refAudit audits one migration file under the dialect, with no panic escaping
// as a crash of the test binary: a panic fails the row and names the input.
func refAudit(t *testing.T, dialect sqlddl.Dialect, sql string) (r sdb.Result) {
	t.Helper()
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("the audit PANICKED on\n%s\npanic: %v", sql, v)
		}
	}()
	root := t.TempDir()
	dst := filepath.Join(root, "migrations")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "V1__init.sql"), []byte(sql), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := sdb.New(sqlddl.New(sqlddl.WithDialect(dialect))).Audit(writeCfg(t, root, []string{"migrations"}))
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !res.Measured {
		t.Fatalf("Measured=false; note=%q", res.Note)
	}
	return res
}

// auditDigest is what an agent reads from the sensor, less the source line
// text (each item's snippet and the id derived from it), which differs between
// the two spellings by construction.
func auditDigest(r sdb.Result) []string {
	var out []string
	for _, f := range r.Res.Findings {
		out = append(out, fmt.Sprintf("finding %s %s:%d %s %q %q", f.ID, f.File, f.Line, f.Severity, f.Title, f.Description))
	}
	for _, it := range r.Res.Surface {
		var facts []string
		for k, v := range it.StructuralFacts {
			facts = append(facts, fmt.Sprintf("%s=%v", k, v))
		}
		sort.Strings(facts)
		out = append(out, fmt.Sprintf("surface %s %s:%d signals=%q facts=%v reason=%q",
			it.Category, it.File, it.Line, it.StructuralSignals, facts, it.ReasonToReview))
	}
	sort.Strings(out)
	return append(out, "note "+r.Note)
}

func sensorDialect(key string) sqlddl.Dialect {
	switch key {
	case "my":
		return sqlddl.MySQL()
	case "ts":
		return sqlddl.SQLServer()
	}
	return sqlddl.Postgres()
}

func TestInlineReferences_AuditedAsTheTableLevelForm(t *testing.T) {
	const p = "CREATE TABLE p (id INT PRIMARY KEY);\n"
	add := map[string]string{"pg": "ADD COLUMN", "my": "ADD COLUMN", "ts": "ADD"}
	for _, tc := range []struct {
		name         string
		inline, twin func(key string) string
		fkNoIndex    int            // db-fk-no-index items on c.pid
		textType     int            // db-fk-text-type items
		textTypeBy   map[string]int // per dialect, where it differs
	}{
		{
			name:   "CREATE TABLE",
			inline: func(string) string { return p + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n" },
			twin: func(string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\n"
			},
			fkNoIndex: 1,
		},
		{
			name: "ALTER TABLE ADD COLUMN",
			inline: func(k string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + add[k] + " pid INT REFERENCES p;\n"
			},
			twin: func(k string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY);\nALTER TABLE c " + add[k] + " pid INT; ALTER TABLE c ADD FOREIGN KEY (pid) REFERENCES p;\n"
			},
			fkNoIndex: 1,
		},
		{
			name: "an index covers the referencing column",
			inline: func(string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\nCREATE INDEX c_pid ON c (pid);\n"
			},
			twin: func(string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY, pid INT, FOREIGN KEY (pid) REFERENCES p);\nCREATE INDEX c_pid ON c (pid);\n"
			},
			fkNoIndex: 0,
		},
		{
			name:   "a TEXT column references an integer primary key",
			inline: func(string) string { return p + "CREATE TABLE c (id INT PRIMARY KEY, pid TEXT REFERENCES p);\n" },
			twin: func(string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY, pid TEXT, FOREIGN KEY (pid) REFERENCES p);\n"
			},
			fkNoIndex: 1, textType: 1,
			// SQL Server's type map has no TEXT (deprecated there), so the
			// column's type is unmapped and the text-key item has nothing to
			// read — the same for the table-level form.
			textTypeBy: map[string]int{"ts": 0},
		},
		{
			// The declared limit: with no referenced column in the model, the
			// type comparison has nothing to compare against, for both forms.
			name:   "a VARCHAR column references an integer primary key",
			inline: func(string) string { return p + "CREATE TABLE c (id INT PRIMARY KEY, pid VARCHAR(20) REFERENCES p);\n" },
			twin: func(string) string {
				return p + "CREATE TABLE c (id INT PRIMARY KEY, pid VARCHAR(20), FOREIGN KEY (pid) REFERENCES p);\n"
			},
			fkNoIndex: 1, textType: 0,
		},
	} {
		for _, key := range []string{"pg", "my", "ts"} {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				twin := refAudit(t, sensorDialect(key), tc.twin(key))
				got := refAudit(t, sensorDialect(key), tc.inline(key))

				c := modelTable(t, got, "c")
				if len(c.ForeignKeys) != 1 || c.ForeignKeys[0].RefTable != "p" ||
					strings.Join(c.ForeignKeys[0].Columns, ",") != "pid" || len(c.ForeignKeys[0].RefColumns) != 0 {
					t.Fatalf("c.ForeignKeys = %+v, want one pid -> p with no referenced column list", c.ForeignKeys)
				}
				if !c.StructureProven() {
					t.Fatalf("c is not proven: %q", c.Note)
				}
				fkNoIndex := surfaceOfCategory(got, surface.CategoryDBFKNoIndex)
				if len(fkNoIndex) != tc.fkNoIndex {
					t.Fatalf("db-fk-no-index items = %d, want %d", len(fkNoIndex), tc.fkNoIndex)
				}
				for _, it := range fkNoIndex {
					if !strings.Contains(strings.Join(it.StructuralSignals, " "), "pid") {
						t.Errorf("the missing-index item does not name the referencing column: %q", it.StructuralSignals)
					}
				}
				wantText := tc.textType
				if n, ok := tc.textTypeBy[key]; ok {
					wantText = n
				}
				if n := len(surfaceOfCategory(got, surface.CategoryDBFKTextType)); n != wantText {
					t.Fatalf("db-fk-text-type items = %d, want %d", n, wantText)
				}

				gd, td := auditDigest(got), auditDigest(twin)
				if strings.Join(gd, "\n") != strings.Join(td, "\n") {
					t.Fatalf("the inline form is audited differently from the table-level form:\ninline:\n  %s\ntable-level:\n  %s",
						strings.Join(gd, "\n  "), strings.Join(td, "\n  "))
				}
			})
		}
	}
}

// A quoted referenced name holding a character the reader's name pattern does
// not read (a hyphen, a space, a non-ASCII letter) is read TRUNCATED at that
// character, inline and table-level alike, with or without a column list — a
// declared limit (db.sqlddl-dialect-limits; the model reading is pinned in
// internal/providers/sqlddl). What the agent reads, pinned here so a fix is a
// visible change: the missing-index item names the truncated table, and the
// scan is not silent — the note reports the CREATE TABLE of the quoted name as
// one statement that could not be reduced, at its file and line.
func TestInlineReferences_QuotedNameReadTruncatedIsReportedAsAnUnreducedStatement(t *testing.T) {
	for _, key := range []string{"pg", "my", "ts"} {
		name := map[string]string{"pg": `"order-items"`, "my": "`order-items`", "ts": "[order items]"}[key]
		t.Run(key, func(t *testing.T) {
			r := refAudit(t, sensorDialect(key), "CREATE TABLE "+name+" (id INT PRIMARY KEY);\n"+
				"CREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES "+name+"(id));\n")
			fkNoIndex := surfaceOfCategory(r, surface.CategoryDBFKNoIndex)
			if len(fkNoIndex) != 1 || !strings.Contains(fkNoIndex[0].ReasonToReview, "(pid -> order)") {
				t.Fatalf("db-fk-no-index items = %+v, want one naming (pid -> order)", fkNoIndex)
			}
			const wantNote = "1 statement(s) affecting an unidentified table could not be reduced (migrations/V1__init.sql:1)."
			if !strings.HasPrefix(r.Note, wantNote) {
				t.Fatalf("note = %q, want it to start with %q", r.Note, wantNote)
			}
		})
	}
}
