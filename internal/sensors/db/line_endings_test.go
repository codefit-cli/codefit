package db_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S14, ADR 0099).
//
// The SQL reader's word-separating scans (leadingKeyword, firstToken,
// afterLeadingKeyword and the scans built on them) stop at a space, a tab, a
// line feed or '(' but not at a carriage return. In a file saved with CRLF or
// CR line endings, a keyword directly followed by the line break was read with
// the carriage return glued to it. Measured through this sensor on f854d55:
//
//   - CREATE TABLE t (id INT, CONSTRAINT<CRLF>  uq_email UNIQUE (email)) read a
//     column named CONSTRAINT holding the unique, on a table reported as proven;
//   - in a CR-only file with the name unindented, the column was named
//     "CONSTRAINT<CR>uq_email" and the unique or primary key was lost;
//   - ALTER TABLE t ADD<CRLF>COLUMN e INT UNIQUE was not read as a column add;
//   - in a CR-only file, c INT<CR>UNIQUE read UNIQUE into the type and lost it.
//
// The property these tests pin, through the REAL sensor over the REAL SQL
// parser: a file with CRLF or CR line endings is audited exactly as the same
// file with LF line endings — its LF twin is the oracle. The WHOLE file is
// converted. The line break is decided once per file: a lone carriage return
// in a file that also holds a line feed is no line break, and positions,
// snippets and fingerprints around it stay main's
// (TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak).
//
// The identifiers are invented.

// eolEndings are the line-break conventions a migration file can carry.
var eolEndings = []struct{ name, eol string }{{"CRLF", "\r\n"}, {"CR", "\r"}}

// eolConvert writes every line feed of an LF-only text as eol.
func eolConvert(lf, eol string) string { return strings.ReplaceAll(lf, "\n", eol) }

// eolConvertUTF16LE does the same on UTF-16LE bytes, one code unit at a time,
// so a byte pair that only straddles two code units is never touched.
func eolConvertUTF16LE(lf []byte, eol string) []byte {
	var out []byte
	i := 0
	if len(lf) >= 2 && lf[0] == 0xFF && lf[1] == 0xFE {
		out = append(out, lf[:2]...)
		i = 2
	}
	for ; i+1 < len(lf); i += 2 {
		if lf[i] == '\n' && lf[i+1] == 0 {
			for _, c := range []byte(eol) {
				out = append(out, c, 0)
			}
			continue
		}
		out = append(out, lf[i], lf[i+1])
	}
	return append(out, lf[i:]...)
}

// eolFile is one migration file of a project: its name and its bytes.
type eolFile struct {
	name string
	data []byte
}

// eolAudit writes the files into a fresh project, configured in the given
// order, and audits them with the real sensor under the dialect.
func eolAudit(t *testing.T, dialect sqlddl.Dialect, files []eolFile) sdb.Result {
	t.Helper()
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("the audit PANICKED: %v", v)
		}
	}()
	order := make([]string, 0, len(files))
	byName := map[string][]byte{}
	for _, f := range files {
		order = append(order, f.name)
		byName[f.name] = f.data
	}
	res, err := sdb.New(sqlddl.New(sqlddl.WithDialect(dialect))).Audit(inlineProject(t, order, byName))
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	return res
}

// eolDigest is everything the sensor answers: the whole model (every table
// with its columns, keys, indexes, foreign keys, positions, marks, reasons and
// the statements they carry; views, routines and triggers with their bodies;
// the per-file statement census), every finding and surface item with its
// file:line, and the note. Only the snippet and the fingerprint, read by the
// sensor from the source line, are left out (see
// TestLineEndings_CROnlySnippetIsDeclared).
func eolDigest(t *testing.T, r sdb.Result) string {
	t.Helper()
	model, err := json.Marshal(r.Schema)
	if err != nil {
		t.Fatalf("marshal the model: %v", err)
	}
	return fmt.Sprintf("measured=%v\n%s\n%s", r.Measured, model, strings.Join(auditDigest(r), "\n"))
}

// eolShapes are the constructed shapes of S14: a keyword followed by the line
// break, in every place the reader separates words, plus the line-level forms
// of the tokenizer (comments, batch separators, a down part). Each is written
// with LF and converted whole.
var eolShapes = []struct {
	name string
	sql  func(key string) string
}{
	{"named constraint after the break, CREATE TABLE body (the owner's example)", func(string) string {
		return "CREATE TABLE t (\n  id INT,\n  CONSTRAINT\n    uq_email UNIQUE (email)\n);\n"
	}},
	{"named constraint after the break, unindented name", func(string) string {
		return "CREATE TABLE t (\nid INT,\nemail VARCHAR(60),\nCONSTRAINT\nuq_email UNIQUE (email)\n);\n"
	}},
	{"named primary key after the break, unindented name", func(string) string {
		return "CREATE TABLE t (\nid INT,\nc INT,\nCONSTRAINT\nt_pk PRIMARY KEY (id)\n);\n"
	}},
	{"named constraint after the break, ALTER TABLE ADD, then dropped by name", func(string) string {
		return eolBase + "ALTER TABLE t ADD CONSTRAINT\n  t_uq UNIQUE (c);\nALTER TABLE t DROP CONSTRAINT t_uq;\n"
	}},
	{"named column constraint after the break, then dropped by name", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT CONSTRAINT\n  c_uq UNIQUE);\nALTER TABLE t DROP CONSTRAINT c_uq;\n"
	}},
	{"nameless constraint after the break", func(string) string {
		return eolBase + "ALTER TABLE t ADD CONSTRAINT\nUNIQUE (c);\n"
	}},
	{"ADD + break + COLUMN", func(key string) string {
		if key == "ts" {
			return eolBase + "ALTER TABLE t ADD\ne INT UNIQUE;\n"
		}
		return eolBase + "ALTER TABLE t ADD\nCOLUMN e INT UNIQUE;\n"
	}},
	{"ADD + break + CONSTRAINT", func(string) string {
		return eolBase + "ALTER TABLE t ADD\nCONSTRAINT t_uq UNIQUE (c);\n"
	}},
	{"CREATE + break + TABLE", func(string) string {
		return "CREATE\nTABLE t (id INT PRIMARY KEY, c INT UNIQUE);\n"
	}},
	{"CREATE TABLE + break + name", func(string) string {
		return "CREATE TABLE\nt\n(\nid INT PRIMARY KEY,\nc INT\n);\n"
	}},
	{"CREATE + break + INDEX", func(string) string {
		return eolBase + "CREATE\nINDEX t_c_ix ON t (c);\n"
	}},
	{"CREATE UNIQUE + break + INDEX", func(string) string {
		return eolBase + "CREATE UNIQUE\nINDEX t_c_ux\nON t (c);\n"
	}},
	{"ALTER + break + TABLE", func(string) string {
		return eolBase + "ALTER\nTABLE t\nADD CONSTRAINT t_uq UNIQUE (c);\n"
	}},
	{"PRIMARY + break + KEY, column level", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY\nKEY, c INT);\n"
	}},
	{"PRIMARY + break + KEY, table level", func(string) string {
		return "CREATE TABLE t (id INT, c INT, PRIMARY\nKEY (id));\n"
	}},
	{"PRIMARY + break + KEY, ALTER TABLE ADD", func(string) string {
		return "CREATE TABLE t (id INT, c INT);\nALTER TABLE t ADD PRIMARY\nKEY (id);\n"
	}},
	{"FOREIGN + break + KEY", func(string) string {
		return eolParent + "CREATE TABLE t (id INT PRIMARY KEY, c INT, FOREIGN\nKEY (c) REFERENCES p (id));\n"
	}},
	{"UNIQUE + break + KEY", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT, UNIQUE\nKEY t_c_ux (c));\n"
	}},
	{"NOT + break + NULL", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT NOT\nNULL);\n"
	}},
	{"REFERENCES + break, column level", func(string) string {
		return eolParent + "CREATE TABLE t (id INT PRIMARY KEY, c INT REFERENCES\np (id));\n"
	}},
	{"REFERENCES + break, table level", func(string) string {
		return eolParent + "CREATE TABLE t (id INT PRIMARY KEY, c INT, FOREIGN KEY (c) REFERENCES\np\n(id));\n"
	}},
	{"column type + break + UNIQUE", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT\nUNIQUE);\n"
	}},
	{"column type + break + NOT NULL", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c VARCHAR(10)\nNOT NULL);\n"
	}},
	{"column type + break + PRIMARY KEY", func(string) string {
		return "CREATE TABLE t (id INT\nPRIMARY KEY, c INT);\n"
	}},
	{"column type + break + REFERENCES", func(string) string {
		return eolParent + "CREATE TABLE t (id INT PRIMARY KEY, c INT\nREFERENCES p (id));\n"
	}},
	{"column type + break + DEFAULT", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT\nDEFAULT 0\nNOT NULL);\n"
	}},
	{"column type + break + CONSTRAINT", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT\nCONSTRAINT c_uq UNIQUE);\n"
	}},
	{"DROP + break + COLUMN", func(string) string {
		return eolBase + "CREATE INDEX t_d_ix ON t (d);\nALTER TABLE t DROP\nCOLUMN d;\n"
	}},
	{"DROP + break + CONSTRAINT", func(string) string {
		return eolBase + "ALTER TABLE t ADD CONSTRAINT t_uq UNIQUE (c);\nALTER TABLE t DROP\nCONSTRAINT t_uq;\n"
	}},
	{"DROP + break + INDEX, standalone", func(key string) string {
		return eolBase + "CREATE INDEX t_c_ix ON t (c);\nDROP\nINDEX t_c_ix" + eolDropIndexOn(key) + ";\n"
	}},
	{"DROP INDEX + break + name", func(key string) string {
		return eolBase + "CREATE INDEX t_c_ix ON t (c);\nDROP INDEX\nt_c_ix" + eolDropIndexOn(key) + ";\n"
	}},
	{"DROP + break + INDEX, ALTER TABLE", func(string) string {
		return eolBase + "CREATE INDEX t_c_ix ON t (c);\nALTER TABLE t DROP\nINDEX t_c_ix;\n"
	}},
	{"DROP + break + TABLE", func(string) string {
		return eolBase + "CREATE TABLE u (id INT);\nDROP\nTABLE u;\n"
	}},
	{"a line comment before a statement", func(string) string {
		return eolBase + "-- the unique\nALTER TABLE t ADD CONSTRAINT t_uq UNIQUE (c);\n"
	}},
	{"a line comment inside a statement", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, -- the key\nc INT UNIQUE, -- the unique\nd INT\n);\n"
	}},
	{"a block comment across lines", func(string) string {
		return "/* first\n   second */\nCREATE TABLE t (id INT PRIMARY KEY, /* a\nb */ c INT UNIQUE);\n"
	}},
	{"a multi-line view", func(string) string {
		return eolBase + "CREATE VIEW v AS\nSELECT\n  *\nFROM t;\n"
	}},
	{"a T-SQL GO batch separator", func(string) string {
		return "CREATE TABLE t (id INT PRIMARY KEY, c INT)\nGO\nCREATE UNIQUE INDEX t_c_ux ON t (c)\nGO\nCREATE TABLE u (id INT)\ngo\n"
	}},
	{"a MySQL DELIMITER directive", func(string) string {
		return eolBase + "DELIMITER //\nCREATE TRIGGER t_ai AFTER INSERT ON t FOR EACH ROW\nBEGIN\n  UPDATE t SET c = 1;\nEND//\nDELIMITER ;\nCREATE TABLE u (id INT PRIMARY KEY);\n"
	}},
	{"a goose down part", func(string) string {
		return "-- +goose Up\nCREATE TABLE t (id INT PRIMARY KEY, c INT);\n-- +goose Down\nDROP TABLE t;\n"
	}},
	{"a dbmate down part", func(string) string {
		return "-- migrate:up\nCREATE TABLE t (id INT PRIMARY KEY, c INT);\n\n-- migrate:down\nDROP TABLE t;\n"
	}},
	{"a node-pg-migrate down part, indented marker", func(string) string {
		return "-- Up Migration\nCREATE TABLE t (id INT PRIMARY KEY, c INT);\n  -- Down Migration\nDROP TABLE t;\n"
	}},
}

const (
	eolParent = "CREATE TABLE p (id INT PRIMARY KEY);\n"
	eolBase   = "CREATE TABLE t (id INT PRIMARY KEY, c INT, d INT);\n"
)

// eolDropIndexOn is the table clause of a standalone DROP INDEX: PostgreSQL
// names no table, MySQL and SQL Server do.
func eolDropIndexOn(key string) string {
	if key == "pg" {
		return ""
	}
	return " ON t"
}

// TestLineEndings_ConstructedShapesAreReadAsTheLFTwin is the census of
// constructed shapes: every shape × dialect × {CRLF, CR}, the whole file
// converted, must produce the LF twin's digest — model, positions, census,
// findings, surface and note.
func TestLineEndings_ConstructedShapesAreReadAsTheLFTwin(t *testing.T) {
	for _, shape := range eolShapes {
		for _, key := range []string{"pg", "my", "ts"} {
			for _, e := range eolEndings {
				t.Run(shape.name+"/"+key+"/"+e.name, func(t *testing.T) {
					t.Parallel()
					lf := shape.sql(key)
					want := eolDigest(t, eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(lf)}}))
					got := eolDigest(t, eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, e.eol))}}))
					if got != want {
						t.Errorf("audited differently from the LF twin: %s", namelessDiff(got, want))
					}
				})
			}
		}
	}
}

// eolFixtureSets are the SQL fixtures of the repository, each a project of its
// own: every .sql file singly, and the migration directory as the ordered set
// it is. Paths are relative to this package.
func eolFixtureSets(t *testing.T) map[string][]string {
	t.Helper()
	sets := map[string][]string{}
	for _, root := range []string{"testdata", filepath.Join("..", "..", "providers", "sqlddl", "testdata")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(path, ".sql") {
				sets[path] = []string{path}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	dir := filepath.Join("testdata", "migrations_traceless")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var set []string
	for _, e := range entries {
		set = append(set, filepath.Join(dir, e.Name()))
	}
	sort.Strings(set)
	sets[dir] = set
	return sets
}

// eolBodiesAsLF writes every line break of every view, routine and trigger
// body as a line feed. A PostgreSQL dollar-quoted body ($$ … $$) is a string
// constant: its bytes are content and keep their carriage returns (S14 point
// 3), so a CRLF fixture's function body differs from its LF original's by
// exactly those bytes. Only the fixture census applies this, after checking
// nothing else; the constructed shapes compare their bodies byte for byte, and
// a body outside quotes has no carriage return left to rewrite.
func eolBodiesAsLF(r sdb.Result) sdb.Result {
	if r.Schema == nil {
		return r
	}
	lf := strings.NewReplacer("\r\n", "\n", "\r", "\n")
	for i := range r.Schema.Views {
		r.Schema.Views[i].Body.Text = lf.Replace(r.Schema.Views[i].Body.Text)
	}
	for i := range r.Schema.Procedures {
		r.Schema.Procedures[i].Body.Text = lf.Replace(r.Schema.Procedures[i].Body.Text)
	}
	for i := range r.Schema.Triggers {
		r.Schema.Triggers[i].Body.Text = lf.Replace(r.Schema.Triggers[i].Body.Text)
	}
	return r
}

// TestLineEndings_FixturesAreReadAsTheLFTwin is the census over every SQL
// fixture of the repository, under the three dialects: the CRLF and the CR copy
// of each must produce the LF original's digest. The fixtures are LF files
// (checked here, so a fixture that already carries a carriage return cannot
// pass by being compared with itself); the two UTF-16LE encoding twins are
// converted one code unit at a time.
func TestLineEndings_FixturesAreReadAsTheLFTwin(t *testing.T) {
	sets := eolFixtureSets(t)
	if len(sets) < 30 {
		t.Fatalf("found %d fixture sets, want at least 30: the walk is broken", len(sets))
	}
	for setName, paths := range sets {
		var lf []eolFile
		for _, p := range paths {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ContainsRune(string(data), '\r') {
				t.Fatalf("%s already carries a carriage return: it is not an LF original", p)
			}
			lf = append(lf, eolFile{filepath.Base(p), data})
		}
		for _, key := range []string{"pg", "my", "ts"} {
			for _, e := range eolEndings {
				t.Run(setName+"/"+key+"/"+e.name, func(t *testing.T) {
					t.Parallel()
					conv := make([]eolFile, len(lf))
					for i, f := range lf {
						if strings.Contains(f.name, "utf16") {
							conv[i] = eolFile{f.name, eolConvertUTF16LE(f.data, e.eol)}
						} else {
							conv[i] = eolFile{f.name, []byte(eolConvert(string(f.data), e.eol))}
						}
						if string(conv[i].data) == string(f.data) {
							t.Fatalf("%s: the conversion changed nothing", f.name)
						}
					}
					wantR := eolAudit(t, sensorDialect(key), lf)
					gotR := eolBodiesAsLF(eolAudit(t, sensorDialect(key), conv))
					if e.name == "CR" && gotR.Note != wantR.Note && eolUnreadMislabel(gotR.Note, wantR.Note) {
						// The one declared difference of a CR-only file: see
						// TestLineEndings_CROnlyUnreadReasonIsDeclared. Every
						// other sentence of the note, and everything else, is
						// still compared.
						if got, want := eolWithoutUnread(gotR.Note), eolWithoutUnread(wantR.Note); got != want {
							t.Errorf("the note differs beyond the declared unread reason: %s", namelessDiff(got, want))
						}
						gotR.Note = wantR.Note
					}
					if got, want := eolDigest(t, gotR), eolDigest(t, wantR); got != want {
						t.Errorf("audited differently from the LF original: %s", namelessDiff(got, want))
					}
				})
			}
		}
	}
}

// The unread-file note (internal/sensors/db/unread.go) comes first in the
// note: its benign sentences ("N of the M configured schema file(s) <reason>:
// … never ambiguous.") and its defect sentences ("codefit read NOTHING from …").
const eolBenignUnread = "it declares nothing outside whitespace and comments"

var (
	reEOLBenignUnread  = regexp.MustCompile(`^\d+ of the \d+ configured schema file\(s\) .*?never ambiguous\.`)
	reEOLNothingUnread = regexp.MustCompile(`^codefit read NOTHING from .*?(?:codefit did not see it\.|stops claiming to cover it\.)`)
)

// eolUnreadMislabel reports whether got names a file under the benign
// "declares nothing outside whitespace and comments" reason where the LF twin
// gives it another reason.
func eolUnreadMislabel(got, want string) bool {
	return strings.Count(got, eolBenignUnread) > strings.Count(want, eolBenignUnread)
}

// eolWithoutUnread is the note past its leading unread-file sentences.
func eolWithoutUnread(note string) string {
	for {
		note = strings.TrimLeft(note, " ")
		m := reEOLBenignUnread.FindString(note)
		if m == "" {
			m = reEOLNothingUnread.FindString(note)
		}
		if m == "" {
			return note
		}
		note = note[len(m):]
	}
}

// TestLineEndings_MeasuredConsequences pins the readings S14 measured wrong on
// f854d55, in CRLF and CR files, against what the LF twin holds: not only
// "equal to the twin" but the twin's reading itself, so a change that broke
// both alike would still fail here.
func TestLineEndings_MeasuredConsequences(t *testing.T) {
	for _, tc := range []struct {
		name, lf, table, want string
	}{
		{
			"the owner's example: a named unique after CONSTRAINT and a line break",
			"CREATE TABLE t (\n  id INT,\n  CONSTRAINT\n    uq_email UNIQUE (email)\n);\n",
			"t", "cols=id pk= idx=u:email fk= proven",
		},
		{
			"the name unindented after CONSTRAINT and a line break",
			"CREATE TABLE t (\nid INT,\nemail VARCHAR(60),\nCONSTRAINT\nuq_email UNIQUE (email)\n);\n",
			"t", "cols=id,email pk= idx=u:email fk= proven",
		},
		{
			"a named primary key, the name unindented",
			"CREATE TABLE t (\nid INT,\nc INT,\nCONSTRAINT\nt_pk PRIMARY KEY (id)\n);\n",
			"t", "cols=id,c pk=id idx= fk= proven",
		},
		{
			"ADD, a line break, COLUMN",
			"CREATE TABLE t (id INT PRIMARY KEY);\nALTER TABLE t ADD\nCOLUMN e INT UNIQUE;\n",
			"t", "cols=id,e pk=id idx=u:e fk= proven",
		},
		{
			"a column type, a line break, UNIQUE",
			"CREATE TABLE t (id INT PRIMARY KEY, c INT\nUNIQUE);\n",
			"t", "cols=id,c pk=id idx=u:c fk= proven",
		},
	} {
		for _, key := range []string{"pg", "my", "ts"} {
			for _, e := range append([]struct{ name, eol string }{{"LF", "\n"}}, eolEndings...) {
				t.Run(tc.name+"/"+key+"/"+e.name, func(t *testing.T) {
					r := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(tc.lf, e.eol))}})
					if got := colShape(modelTable(t, r, tc.table)); got != tc.want {
						t.Errorf("%s = %s, want %s", tc.table, got, tc.want)
					}
				})
			}
		}
	}
}

// eolColumn returns the named column of table, failing when there is none.
func eolColumn(t *testing.T, r sdb.Result, table, column string) (name, rawType string) {
	t.Helper()
	for _, c := range modelTable(t, r, table).Columns {
		if c.Name == column {
			return c.Name, c.RawType
		}
	}
	t.Fatalf("no column %q in %s; have %s", column, table, colShape(modelTable(t, r, table)))
	return "", ""
}

// TestLineEndings_NegativeFixturesKeepTheirReading lists what a carriage
// return must NOT change, each with its reason.
func TestLineEndings_NegativeFixturesKeepTheirReading(t *testing.T) {
	for _, key := range []string{"pg", "my", "ts"} {
		d := sensorDialect(key)
		q := func(s string) string { return namelessQuote(key, s) }
		for _, e := range append([]struct{ name, eol string }{{"LF", "\n"}}, eolEndings...) {
			conv := func(lf string) []eolFile { return []eolFile{{"V1__init.sql", []byte(eolConvert(lf, e.eol))}} }

			// A quoted identifier is a name whatever bytes it holds: a carriage
			// return inside it is part of the name, not a line break.
			t.Run(key+"/"+e.name+"/a carriage return inside a quoted identifier is part of the name", func(t *testing.T) {
				r := eolAudit(t, d, conv("CREATE TABLE t (id INT PRIMARY KEY, "+q("a\rb")+" INT);\n"))
				if name, _ := eolColumn(t, r, "t", "a\rb"); name != "a\rb" {
					t.Errorf("column name = %q, want %q", name, "a\rb")
				}
				if got, want := colShape(modelTable(t, r, "t")), "cols=id,a\rb pk=id idx= fk= proven"; got != want {
					t.Errorf("t = %q, want %q", got, want)
				}
			})

			// A string literal is a value: a carriage return inside it is a byte
			// of the value. The ENUM's raw type carries the literal verbatim.
			t.Run(key+"/"+e.name+"/a carriage return inside a string literal is a byte of the value", func(t *testing.T) {
				r := eolAudit(t, d, conv("CREATE TABLE t (id INT PRIMARY KEY, c ENUM('a\rb', 'c') NOT NULL);\n"))
				if _, raw := eolColumn(t, r, "t", "c"); raw != "ENUM('a\rb', 'c')" {
					t.Errorf("c's raw type = %q, want %q", raw, "ENUM('a\rb', 'c')")
				}
			})

			// A default expression's literal is a value too. T-SQL's ADD
			// CONSTRAINT … DEFAULT … FOR is not reduced, so the table carries the
			// item's text: the carriage return inside the literal stays in it,
			// and the line break outside the literal is the LF twin's.
			t.Run(key+"/"+e.name+"/a carriage return inside a default expression's literal is a byte of the value", func(t *testing.T) {
				r := eolAudit(t, d, conv("CREATE TABLE t (id INT PRIMARY KEY, c VARCHAR(10));\nALTER TABLE t ADD CONSTRAINT df_c DEFAULT\n('a\rb') FOR c;\n"))
				tb := modelTable(t, r, "t")
				const want = "DEFAULT\n('a\rb') FOR c"
				if len(tb.Unreduced) != 1 || tb.Unreduced[0].Text != want || tb.Unreduced[0].Pos.Line != 2 {
					t.Errorf("unreduced = %q, want one item %q at line 2", fmt.Sprintf("%+v", tb.Unreduced), want)
				}
			})
		}
	}

	// A PostgreSQL dollar-quoted body is a string constant: the server keeps
	// its bytes, carriage returns included, so the body the model holds keeps
	// them too. The routine is still read (its position is the LF twin's).
	t.Run("pg/a carriage return inside a dollar-quoted body is content", func(t *testing.T) {
		const lf = "CREATE TABLE t (id INT PRIMARY KEY);\nCREATE FUNCTION f() RETURNS int AS $$\nBEGIN\n  RETURN 1;\nEND\n$$ LANGUAGE plpgsql;\n"
		for _, e := range append([]struct{ name, eol string }{{"LF", "\n"}}, eolEndings...) {
			r := eolAudit(t, sensorDialect("pg"), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, e.eol))}})
			if len(r.Schema.Procedures) != 1 {
				t.Fatalf("%s: %d routines, want 1", e.name, len(r.Schema.Procedures))
			}
			p := r.Schema.Procedures[0]
			want := "$$" + eolConvert("\nBEGIN\n  RETURN 1;\nEND\n", e.eol) + "$$"
			if !strings.Contains(p.Body.Text, want) || p.Pos.Line != 2 {
				t.Errorf("%s: body %q at line %d, want it to hold %q at line 2", e.name, p.Body.Text, p.Pos.Line, want)
			}
		}
	})

	// A file with no carriage return is read as before: the reading of the
	// owner's example in LF is pinned exactly (its unique on email), and no
	// text of the model holds a carriage return it was not given.
	t.Run("an LF file with no carriage return", func(t *testing.T) {
		for _, key := range []string{"pg", "my", "ts"} {
			r := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte("CREATE TABLE t (\n  id INT,\n  CONSTRAINT\n    uq_email UNIQUE (email)\n);\n")}})
			if got, want := colShape(modelTable(t, r, "t")), "cols=id pk= idx=u:email fk= proven"; got != want {
				t.Errorf("%s: t = %s, want %s", key, got, want)
			}
			if strings.ContainsRune(eolDigest(t, r), '\r') {
				t.Errorf("%s: the digest of an LF file holds a carriage return", key)
			}
		}
	})
}

// eolMixedTail is the three statements after the carriage return of every
// row of TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak.
const eolMixedTail = "CREATE TABLE p (id INT PRIMARY KEY);\n" +
	"CREATE TABLE a (id INT, pid INT REFERENCES p (id));\n" +
	"CREATE TABLE b (id INT, pid INT REFERENCES p (id));\n"

// eolMainTail is what f854d55 (main before ADR 0099) reports for
// eolMixedTail with table p on line p, measured through that commit's binary
// over a project laid out as eolAudit lays it out (V1__init.sql), in an LF and
// in a CRLF file alike. A fingerprint hashes the line's text, not its number,
// so the same three statements carry the same fingerprints on any line.
func eolMainTail(p int) []string {
	const a, b = "CREATE TABLE a (id INT, pid INT REFERENCES p (id));", "CREATE TABLE b (id INT, pid INT REFERENCES p (id));"
	return []string{
		fmt.Sprintf("finding DB-050 %d 83795a8f1100", p+1),
		fmt.Sprintf("finding DB-050 %d 90737bb74c45", p+2),
		fmt.Sprintf("surface db-fk-no-index %d 4642e46c25df %q", p+1, a),
		fmt.Sprintf("surface db-fk-no-index %d 8254375b5ef9 %q", p+2, b),
		fmt.Sprintf("surface db-no-timestamps %d 23f11a7d703e %q", p, "CREATE TABLE p (id INT PRIMARY KEY);"),
		fmt.Sprintf("surface db-no-timestamps %d 360b857b174b %q", p+1, a),
		fmt.Sprintf("surface db-no-timestamps %d 866a92660622 %q", p+2, b),
	}
}

// eolItems is every finding and surface item of r as line, fingerprint and,
// for a surface item, snippet: what the baseline and the agent see of it.
func eolItems(r sdb.Result) string {
	var out []string
	for _, f := range r.Res.Findings {
		out = append(out, fmt.Sprintf("finding %s %d %s", f.ID, f.Line, f.Fingerprint))
	}
	for _, it := range r.Res.Surface {
		out = append(out, fmt.Sprintf("surface %s %d %s %q", it.Category, it.Line, it.Fingerprint, it.Snippet))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak pins the per-file
// line-ending rule (ADR 0099). A file that holds a line feed breaks its lines
// at the line feed; a carriage return directly before it belongs to the break
// (CRLF). A lone carriage return in such a file counts no line, does not end a
// "--" comment and starts no line: outside quoted content it separates words
// as a space does, inside it stays content. Every row's positions, snippets
// and fingerprints are therefore main's, written as literals measured through
// f854d55's binary (eolMainTail), in an LF file and in a CRLF file, under the
// three dialects. The one item that differs is one main read wrongly because
// the carriage return was glued to a word, and the row says so.
func TestLineEndings_ALoneCROutsideACROnlyFileIsNoLineBreak(t *testing.T) {
	type row struct {
		name string
		// lf builds the row's file with LF endings; the CRLF variant converts
		// every line feed, so a "\r\n" already in it becomes "\r\r\n".
		lf func(key string) string
		// first is the row's own items before the tail, which starts with
		// table p on line pLine.
		first func(key string) []string
		pLine int
		// spaceTwin: the row's model is its twin's with a space for the lone
		// carriage return.
		spaceTwin bool
		// absent is a table the row must not read.
		absent string
	}
	noTimestamps := func(line int, fp, snippet string) []string {
		return []string{fmt.Sprintf("surface db-no-timestamps %d %s %q", line, fp, snippet)}
	}
	rows := []row{
		{
			name: "inside a string literal",
			lf: func(string) string {
				return "CREATE TABLE t (id INT PRIMARY KEY, note VARCHAR(20) DEFAULT 'line1\rline2');\n" + eolMixedTail
			},
			first: func(string) []string {
				return noTimestamps(1, "89ac96bc1e06", "CREATE TABLE t (id INT PRIMARY KEY, note VARCHAR(20) DEFAULT 'line1\rline2');")
			},
			pLine: 2,
		},
		{
			name: "inside a quoted identifier",
			lf: func(key string) string {
				return "CREATE TABLE t (id INT PRIMARY KEY, " + namelessQuote(key, "a\rb") + " INT);\n" + eolMixedTail
			},
			first: func(key string) []string {
				fp := map[string]string{"pg": "332de1ff109e", "my": "19482f79653d", "ts": "8cc97adc3379"}[key]
				return noTimestamps(1, fp, "CREATE TABLE t (id INT PRIMARY KEY, "+namelessQuote(key, "a\rb")+" INT);")
			},
			pLine: 2,
		},
		{
			name: "inside a block comment",
			lf:   func(string) string { return "CREATE TABLE t (id INT PRIMARY KEY /* one\rtwo */);\n" + eolMixedTail },
			first: func(string) []string {
				return noTimestamps(1, "c7e3aa8f4d97", "CREATE TABLE t (id INT PRIMARY KEY /* one\rtwo */);")
			},
			pLine: 2,
		},
		{
			// Main read INT<CR>PRIMARY as one word and reported t without a
			// primary key (DB-050 on line 1, fingerprint e3f508145af2). That
			// finding is the one item this row drops on purpose: the carriage
			// return separates the words, so the key is read.
			name:      "between two words outside quotes",
			lf:        func(string) string { return "CREATE TABLE t (id INT\rPRIMARY KEY);\n" + eolMixedTail },
			first:     func(string) []string { return noTimestamps(1, "22bc2150b134", "CREATE TABLE t (id INT\rPRIMARY KEY);") },
			pLine:     2,
			spaceTwin: true,
		},
		{
			name:  "before a CRLF, as \\r\\r\\n",
			lf:    func(string) string { return "CREATE TABLE t (id INT PRIMARY KEY);\r\n" + eolMixedTail },
			first: func(string) []string { return noTimestamps(1, "22bc2150b134", "CREATE TABLE t (id INT PRIMARY KEY);") },
			pLine: 2,
		},
		{
			name: "inside a -- comment, which still runs to the line feed",
			lf: func(string) string {
				return "-- note\rCREATE TABLE x (id INT);\nCREATE TABLE t (id INT PRIMARY KEY);\n" + eolMixedTail
			},
			first:     func(string) []string { return noTimestamps(2, "22bc2150b134", "CREATE TABLE t (id INT PRIMARY KEY);") },
			pLine:     3,
			spaceTwin: true,
			absent:    "x",
		},
	}
	for _, rw := range rows {
		for _, key := range []string{"pg", "my", "ts"} {
			for _, e := range []struct{ name, eol string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
				t.Run(rw.name+"/"+key+"/"+e.name, func(t *testing.T) {
					src := eolConvert(rw.lf(key), e.eol)
					r := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(src)}})
					want := append(rw.first(key), eolMainTail(rw.pLine)...)
					sort.Strings(want)
					if got := eolItems(r); got != strings.Join(want, "\n") {
						t.Errorf("items:\n%s\nwant main's:\n%s", got, strings.Join(want, "\n"))
					}
					for i, name := range []string{"p", "a", "b"} {
						if got := modelTable(t, r, name).Pos.Line; got != rw.pLine+i {
							t.Errorf("table %s on line %d, want %d", name, got, rw.pLine+i)
						}
					}
					if rw.absent != "" {
						for _, tb := range r.Schema.Tables {
							if tb.Name == rw.absent {
								t.Errorf("table %s was read out of a comment", rw.absent)
							}
						}
					}
					if rw.spaceTwin {
						twinSrc := eolConvert(strings.ReplaceAll(rw.lf(key), "\r", " "), e.eol)
						twin := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(twinSrc)}})
						if got, want := eolDigest(t, r), eolDigest(t, twin); got != want {
							t.Errorf("model and items differ from the twin with a space for the carriage return:\n%s\nwant:\n%s", got, want)
						}
					}
				})
			}
		}
	}
}

// TestLineEndings_CROnlyUnreadReasonIsDeclared pins a declared difference of a
// file with CR line endings only, which lives outside the SQL reader: the
// sensor's own check of whether a file holds anything but whitespace and
// comments (declaresSomething, internal/sensors/db/unread.go) ends a line
// comment at a line feed only, so in a CR-only file a "--" comment runs to the
// end of the file. A file the reader takes nothing from is then reported under
// the benign reason "it declares nothing outside whitespace and comments"
// where its LF twin gets its own reason. It mislabels, it never silences: the
// file is still named in the note, and the model, findings and surface are the
// twin's. This row fails when that check learns the carriage return; drop the
// declared difference from the fixture census then.
func TestLineEndings_CROnlyUnreadReasonIsDeclared(t *testing.T) {
	for _, tc := range []struct{ name, lf, lfReason string }{
		{"data and permissions only", "-- seed\nINSERT INTO r (n) VALUES ('a');\nGRANT SELECT ON r TO reader;\n", "every statement in them is data or permissions"},
		{"nothing the reader recognizes", "-- unknown\nFROBNICATE r;\n", eolNothingUnreadLead},
	} {
		for _, key := range []string{"pg", "my", "ts"} {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				lf := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(tc.lf)}})
				crlf := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(tc.lf, "\r\n"))}})
				cr := eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(tc.lf, "\r"))}})
				if !strings.Contains(lf.Note, tc.lfReason) || strings.Contains(lf.Note, eolBenignUnread) {
					t.Fatalf("the LF twin's note = %q, want the reason %q", lf.Note, tc.lfReason)
				}
				if crlf.Note != lf.Note {
					t.Errorf("CRLF note = %q, want the LF twin's %q", crlf.Note, lf.Note)
				}
				if !strings.Contains(cr.Note, eolBenignUnread) || !strings.Contains(cr.Note, "V1__init.sql") {
					t.Errorf("CR note = %q, want the declared benign reason naming the file", cr.Note)
				}
			})
		}
	}
}

// eolNothingUnreadLead opens the unread note's "read NOTHING" sentence.
const eolNothingUnreadLead = "codefit read NOTHING from"

// TestLineEndings_CROnlySnippetIsDeclared pins the other declared difference
// of a CR-only file, also outside the SQL reader: the sensor reads a surface
// item's snippet, and hashes a finding's or surface item's fingerprint, from
// the source line at its position, splitting the file at line feeds only
// (lineAt, internal/sensors/db/db.go). A CR-only file is one such line, so an
// item on line 2 or later gets an empty snippet and the fingerprint of an empty
// line, where its LF and CRLF twins get the line. The position itself is the
// LF twin's. This row fails when the sensor learns the carriage return.
func TestLineEndings_CROnlySnippetIsDeclared(t *testing.T) {
	const lf = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT PRIMARY KEY, pid INT REFERENCES p (id));\n"
	item := func(r sdb.Result) (line int, snippet, fingerprint string) {
		t.Helper()
		for _, it := range r.Res.Surface {
			if it.Category == "db-fk-no-index" {
				return it.Line, it.Snippet, it.Fingerprint
			}
		}
		t.Fatalf("no db-fk-no-index item; surface = %v", auditDigest(r))
		return 0, "", ""
	}
	for _, key := range []string{"pg", "my", "ts"} {
		t.Run(key, func(t *testing.T) {
			lfLine, lfSnippet, lfPrint := item(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(lf)}}))
			crlfLine, crlfSnippet, crlfPrint := item(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, "\r\n"))}}))
			crLine, crSnippet, crPrint := item(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, "\r"))}}))
			if lfLine != 2 || lfSnippet != "CREATE TABLE t (id INT PRIMARY KEY, pid INT REFERENCES p (id));" {
				t.Fatalf("LF item at %d snippet %q, want line 2 and its text", lfLine, lfSnippet)
			}
			if crlfLine != lfLine || crlfSnippet != lfSnippet || crlfPrint != lfPrint {
				t.Errorf("CRLF item %d %q %s, want the LF twin's %d %q %s", crlfLine, crlfSnippet, crlfPrint, lfLine, lfSnippet, lfPrint)
			}
			if crLine != lfLine || crSnippet != "" || crPrint == lfPrint {
				t.Errorf("CR item %d %q %s, want line %d with the declared empty snippet and another fingerprint", crLine, crSnippet, crPrint, lfLine)
			}
		})
	}
}

// TestLineEndings_CROnlyPositionAfterAQuotedBreakIsDeclared pins the one
// position a CR-only file does not share with its LF twin. A line break inside
// a string literal, a quoted identifier or a dollar-quoted body is content and
// keeps its bytes (S14 point 3); the statement still starts on its line,
// because in a CR-only file the tokenizer counts every carriage return as a
// line break, quoted content included, but a position INSIDE the statement is
// counted from the line feeds of the statement's text, so an item after such a
// break is placed short by it. The next statement is on its line again.
func TestLineEndings_CROnlyPositionAfterAQuotedBreakIsDeclared(t *testing.T) {
	const lf = "CREATE TABLE p (id INT PRIMARY KEY);\n" +
		"CREATE TABLE t (id INT PRIMARY KEY, c VARCHAR(10) DEFAULT 'a\nb',\n" +
		"d INT REFERENCES p (id));\n" +
		"CREATE TABLE u (id INT PRIMARY KEY);\n"
	lines := func(r sdb.Result) string {
		t.Helper()
		var d int
		for _, c := range modelTable(t, r, "t").Columns {
			if c.Name == "d" {
				d = c.Pos.Line
			}
		}
		return fmt.Sprintf("d=%d u=%d", d, modelTable(t, r, "u").Pos.Line)
	}
	for _, key := range []string{"pg", "my", "ts"} {
		t.Run(key, func(t *testing.T) {
			if got := lines(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(lf)}})); got != "d=4 u=5" {
				t.Fatalf("LF: %s, want d=4 u=5", got)
			}
			if got := lines(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, "\r\n"))}})); got != "d=4 u=5" {
				t.Errorf("CRLF: %s, want the LF twin's d=4 u=5", got)
			}
			if got := lines(eolAudit(t, sensorDialect(key), []eolFile{{"V1__init.sql", []byte(eolConvert(lf, "\r"))}})); got != "d=3 u=5" {
				t.Errorf("CR: %s, want the declared d=3 u=5", got)
			}
		})
	}
}
