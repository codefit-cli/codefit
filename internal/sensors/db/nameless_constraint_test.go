package db_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/surface"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S6c, ADR 0098).
//
// MySQL and MariaDB let the name after CONSTRAINT be omitted even when the word
// is written: `[CONSTRAINT [symbol]] PRIMARY KEY (…)`, `… UNIQUE [INDEX | KEY]
// [index_name] (…)`, `… FOREIGN KEY [index_name] (…) REFERENCES …`,
// `… CHECK (…)`. The reader took the token after CONSTRAINT as the name, so it
// took the KIND KEYWORD as the name and read what was left as something else:
// `ADD CONSTRAINT FOREIGN KEY (c) REFERENCES p (id)` lost its foreign key and
// gained a plain index on c, `ADD CONSTRAINT PRIMARY KEY (id)` lost its key
// (DB-050 fired), `ADD CONSTRAINT UNIQUE KEY (c)` lost its uniqueness, and
// `ADD CONSTRAINT UNIQUE (c)` / `ADD CONSTRAINT CHECK (…)` marked the table.
// In a CREATE TABLE body the missing-comma recovery cut the item at the kind
// keyword and the bare CONSTRAINT left over marked the table. At column level
// the keyword CHECK was recorded as the constraint's name.
//
// The property these tests pin, through the REAL sensor over the REAL SQL
// parser: a statement that writes CONSTRAINT directly followed by an unquoted
// kind keyword is audited exactly as the same statement WITHOUT the word
// CONSTRAINT (its "bare twin") — the same model, the same proven or marked
// state with the same reason, the same note, findings, surface and statement
// census, and the same names for a later DROP. The bare twin is the oracle.
// The reading is not gated by dialect: PostgreSQL and SQL Server refuse the
// form (the kind keywords are reserved words there), so it has one meaning.
//
// The identifiers are invented.

// reConstraintWord is the only bytes a nameless spelling and its bare twin
// differ by: the word CONSTRAINT and the space after it. Removed from BOTH
// digests (case-insensitively), so the reason sentences that contain the word
// are mangled identically on both sides.
var reConstraintWord = regexp.MustCompile(`(?i)\bconstraint\s+`)

// namelessDigest is everything the sensor answers: the whole model (every
// table with its columns, keys, indexes, foreign keys, marks, reasons and the
// statements they carry; the schema's declared statements; the per-file
// statement census), every finding, every surface item and the note.
func namelessDigest(t *testing.T, r sdb.Result) string {
	t.Helper()
	model, err := json.Marshal(r.Schema)
	if err != nil {
		t.Fatalf("marshal the model: %v", err)
	}
	return reConstraintWord.ReplaceAllString(string(model)+"\n"+strings.Join(auditDigest(r), "\n"), "")
}

// structureDigest is what a named twin must share with the bare one: the model
// of every table without the statement texts its marks carry (a name changes
// them), the findings and the surface.
func structureDigest(r sdb.Result) string {
	var out []string
	for _, tb := range r.Schema.Tables {
		out = append(out, tb.Name+" "+colShape(tb)+" note="+tb.Note)
	}
	for _, line := range auditDigest(r) {
		if !strings.HasPrefix(line, "note ") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// namelessDiff shows where two digests first part: the first differing line
// of each, cut to a window around the first differing byte.
func namelessDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl == wl {
			continue
		}
		at := 0
		for at < len(gl) && at < len(wl) && gl[at] == wl[at] {
			at++
		}
		from := max(at-120, 0)
		cut := func(s string) string { return s[min(from, len(s)):min(at+240, len(s))] }
		return fmt.Sprintf("line %d, byte %d:\n  got  …%s…\n  want …%s…", i+1, at, cut(gl), cut(wl))
	}
	return "equal"
}

// namelessQuote quotes an identifier in the dialect's own quoting.
func namelessQuote(key, name string) string {
	switch key {
	case "my":
		return "`" + name + "`"
	case "ts":
		return "[" + name + "]"
	}
	return `"` + name + `"`
}

// namelessDropIndex is the dialect's standalone DROP INDEX of name on t.
func namelessDropIndex(key, name string) string {
	if key == "pg" {
		return "DROP INDEX " + name + ";\n"
	}
	return "DROP INDEX " + name + " ON t;\n"
}

// namelessBody is one constraint body of the census. {N} is the index-name
// slot, present only where the grammar has one; kind and cols say what the
// body declares, for the absolute checks.
type namelessBody struct {
	name, tmpl, kind, cols string
}

var namelessBodies = []namelessBody{
	{"FOREIGN KEY", "FOREIGN KEY {N}(c) REFERENCES p (id)", "fk", "c"},
	{"PRIMARY KEY", "PRIMARY KEY (id)", "pk", "id"},
	{"UNIQUE", "UNIQUE (c)", "uq", "c"},
	{"UNIQUE KEY", "UNIQUE KEY {N}(c)", "uq", "c"},
	{"UNIQUE INDEX", "UNIQUE INDEX {N}(c)", "uq", "c"},
	{"CHECK", "CHECK (c > 0)", "check", ""},
	// Multi-column lists.
	{"FOREIGN KEY two columns", "FOREIGN KEY {N}(c, d) REFERENCES p2 (a, b)", "fk", "c,d"},
	{"PRIMARY KEY two columns", "PRIMARY KEY (id, c)", "pk", "id,c"},
	{"UNIQUE KEY two columns", "UNIQUE KEY {N}(c, d)", "uq", "c,d"},
}

// namelessIndexNames are the index-name slot's fillings: absent, unquoted, and
// quoted in the dialect's quoting.
func namelessIndexNames(key string, slot bool) map[string]string {
	if !slot {
		return map[string]string{"no index name": ""}
	}
	return map[string]string{
		"no index name":       "",
		"unquoted index name": "ix_n ",
		"quoted index name":   namelessQuote(key, "ix_n") + " ",
	}
}

const namelessParents = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE p2 (a INT, b INT, PRIMARY KEY (a, b));\n"

// namelessContexts place one constraint item: as an ALTER TABLE … ADD after the
// table already holds a named index (so erasing recorded names would show), as
// an item of the CREATE TABLE body, and glued to the last column of the body
// by a missing comma.
var namelessContexts = map[string]func(item string) string{
	"ALTER TABLE ADD": func(item string) string {
		return namelessParents + "CREATE TABLE t (id INT, c INT, d INT);\nCREATE INDEX t_d_ix ON t (d);\nALTER TABLE t ADD " + item + ";\n"
	},
	"CREATE TABLE body": func(item string) string {
		return namelessParents + "CREATE TABLE t (id INT, c INT, d INT, " + item + ");\nCREATE INDEX t_d_ix ON t (d);\n"
	},
	// The comma before the item is missing: the missing-comma recovery must cut
	// where it cuts the bare twin (before CONSTRAINT, not at the kind keyword).
	"CREATE TABLE body, missing comma": func(item string) string {
		return namelessParents + "CREATE TABLE t (id INT, c INT, d INT " + item + ");\nCREATE INDEX t_d_ix ON t (d);\n"
	},
}

// namelessLaterDrops are the drops of S6c point 5, each run after the form:
// what they do must be what they do after the bare twin.
func namelessLaterDrops(key, kindKeyword string) map[string]string {
	return map[string]string{
		"no drop":                               "",
		"DROP INDEX of a name recorded before":  namelessDropIndex(key, "t_d_ix"),
		"DROP INDEX of the written index name":  namelessDropIndex(key, "ix_n"),
		"DROP INDEX of MySQL's generated name":  namelessDropIndex(key, "c"),
		"DROP CONSTRAINT of the written name":   "ALTER TABLE t DROP CONSTRAINT ix_n;\n",
		"DROP CONSTRAINT IF EXISTS written":     "ALTER TABLE t DROP CONSTRAINT IF EXISTS ix_n;\n",
		"DROP CONSTRAINT IF EXISTS generated":   "ALTER TABLE t DROP CONSTRAINT IF EXISTS t_ibfk_1;\n",
		"DROP CONSTRAINT of the quoted keyword": "ALTER TABLE t DROP CONSTRAINT " + namelessQuote(key, kindKeyword) + ";\n",
		"DROP FOREIGN KEY":                      "ALTER TABLE t DROP FOREIGN KEY ix_n;\n",
		"DROP PRIMARY KEY":                      "ALTER TABLE t DROP PRIMARY KEY;\n",
		"ALTER TABLE DROP INDEX":                "ALTER TABLE t DROP INDEX ix_n;\n",
		"DROP CHECK":                            "ALTER TABLE t DROP CHECK t_chk_1;\n",
	}
}

// TestNamelessConstraint_CensusOfFormsIsReadAsTheBareTwin is the census of S6c
// point 8: every body × {ALTER TABLE ADD, CREATE TABLE body} × index name
// {absent, unquoted, quoted} × dialect × later drop. The nameless spelling must
// produce the bare twin's digest; with no drop, the named twin must produce the
// bare twin's structure (the model holds no names) and the bare twin must hold
// what the body declares, proven.
func TestNamelessConstraint_CensusOfFormsIsReadAsTheBareTwin(t *testing.T) {
	for _, body := range namelessBodies {
		for ctxName, place := range namelessContexts {
			for _, key := range []string{"pg", "my", "ts"} {
				for nameKind, ixName := range namelessIndexNames(key, strings.Contains(body.tmpl, "{N}")) {
					bare := strings.Replace(body.tmpl, "{N}", ixName, 1)
					kindKeyword, _, _ := strings.Cut(bare, " ")
					t.Run(body.name+"/"+ctxName+"/"+key+"/"+nameKind, func(t *testing.T) {
						t.Parallel()
						spellings := []struct{ name, sql, twin string }{
							{"nameless", place("CONSTRAINT " + bare), place(bare)},
						}
						if key == "my" {
							spellings = append(spellings, struct{ name, sql, twin string }{
								"nameless, lower case", place("constraint " + strings.ToLower(bare)), place(strings.ToLower(bare)),
							})
						}
						bareAlone := refAudit(t, sensorDialect(key), place(bare))
						misread := namelessTwinMisread(ctxName, nameKind)
						switch problem := namelessBodyProblem(body, bareAlone); {
						case misread && body.kind != "pk" && body.kind != "check" && problem == "":
							t.Fatalf("the bare twin is read as its body declares now: remove this row from namelessTwinMisread")
						case !misread && problem != "":
							t.Fatalf("the bare twin: %s", problem)
						}
						if got, want := structureDigest(refAudit(t, sensorDialect(key), place("CONSTRAINT k_n "+bare))), structureDigest(bareAlone); got != want {
							t.Errorf("the named twin is audited differently from the bare twin: %s", namelessDiff(got, want))
						}
						for dropName, drop := range namelessLaterDrops(key, kindKeyword) {
							for _, sp := range spellings {
								want := namelessDigest(t, refAudit(t, sensorDialect(key), sp.twin+drop))
								got := namelessDigest(t, refAudit(t, sensorDialect(key), sp.sql+drop))
								if misread && body.kind == "fk" {
									if got == want {
										t.Fatalf("%s, %s: the type reading no longer differs: drop the type exception", sp.name, dropName)
									}
									got, want = namelessTypeBlind(got), namelessTypeBlind(want)
								}
								if got != want {
									t.Errorf("%s, %s: audited differently from the bare twin: %s", sp.name, dropName, namelessDiff(got, want))
								}
							}
						}
					})
				}
			}
		}
	}
}

// namelessBodyProblem holds the bare twin to what its body declares, so the
// census cannot pass by two spellings being read wrong the same way. It
// returns what is wrong, or "".
func namelessBodyProblem(body namelessBody, r sdb.Result) string {
	var tb coredb.Table
	for _, x := range r.Schema.Tables {
		if x.Name == "t" {
			tb = x
		}
	}
	if !tb.StructureProven() {
		return fmt.Sprintf("t is not proven: %q", tb.Note)
	}
	// p and p2 have a primary key: every DB-050 is t's.
	db050 := len(findingsWithID(r, "DB-050"))
	if body.kind != "pk" && db050 == 0 {
		return fmt.Sprintf("DB-050 does not fire on t, which has no primary key: %v", findingIDs(r))
	}
	switch body.kind {
	case "fk":
		if len(tb.ForeignKeys) != 1 || strings.Join(tb.ForeignKeys[0].Columns, ",") != body.cols {
			return fmt.Sprintf("t.ForeignKeys = %+v, want one on (%s)", tb.ForeignKeys, body.cols)
		}
	case "pk":
		if strings.Join(tb.PrimaryKey, ",") != body.cols || db050 != 0 {
			return fmt.Sprintf("t.PrimaryKey = %v, DB-050 on t = %d: want (%s) and no DB-050", tb.PrimaryKey, db050, body.cols)
		}
	case "uq":
		if !strings.Contains(";"+strings.Join(indexColumnSets(tb), ";")+";", ";unique:"+body.cols+";") {
			return fmt.Sprintf("t.Indexes = %v, want a unique index on (%s)", indexColumnSets(tb), body.cols)
		}
	case "check":
		if len(tb.ForeignKeys) != 0 || len(tb.PrimaryKey) != 0 || strings.Join(indexColumnSets(tb), ";") != "d" {
			return fmt.Sprintf("t = %s, want a CHECK to add nothing the model holds", colShape(tb))
		}
	}
	return ""
}

// namelessTwinMisread names the census rows whose BARE TWIN is itself not read
// as its body declares — a limit older than ADR 0098 that the nameless
// spelling, read as its twin, shares. A quoted index name after FOREIGN KEY,
// UNIQUE KEY or UNIQUE INDEX is not a cut point of the missing-comma recovery
// (headEndsAtColumnList admits only an unquoted name), so the glued item is
// read as part of column d: the foreign key or the uniqueness lands on d, not
// on the columns the body lists. Each such row must STILL be misread (it fails
// when the limit is lifted, so the row is removed then), and the nameless
// spelling must match its twin — for a foreign key, except for d's type, see
// namelessTypeBlind.
func namelessTwinMisread(ctxName, nameKind string) bool {
	return ctxName == "CREATE TABLE body, missing comma" && nameKind == "quoted index name"
}

// reNamelessColumnType blanks every column's type reading: in the misread rows
// with a foreign key, the twin reads d's type as "INT FOREIGN KEY …", unknown
// (FOREIGN ends a column type in no dialect), while the nameless spelling ends
// it at CONSTRAINT and reads INT.
var reNamelessColumnType = regexp.MustCompile(`"Type":"[^"]*","RawType":"(?:\\.|[^"\\])*"`)

func namelessTypeBlind(digest string) string {
	return reNamelessColumnType.ReplaceAllString(digest, `"Type":…`)
}

// TestNamelessConstraint_MeasuredConsequences are the consequences measured on
// main before the change, one per sub-test, each asserted as an absolute fact
// about the model and the findings (MySQL, where the form is legal).
func TestNamelessConstraint_MeasuredConsequences(t *testing.T) {
	const child = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, d INT);\nCREATE INDEX t_d_ix ON t (d);\n"
	my := sensorDialect("my")
	proven := func(t *testing.T, tb coredb.Table) {
		t.Helper()
		if !tb.StructureProven() || tb.Note != "" || len(tb.Unreduced) != 0 {
			t.Fatalf("t is not proven: note=%q unreduced=%+v", tb.Note, tb.Unreduced)
		}
	}
	for _, fk := range []string{"FOREIGN KEY (c) REFERENCES p (id)", "FOREIGN KEY ix_n (c) REFERENCES p (id)"} {
		t.Run("ADD CONSTRAINT "+fk+" keeps the foreign key and its missing-index item", func(t *testing.T) {
			r := refAudit(t, my, child+"ALTER TABLE t ADD CONSTRAINT "+fk+";\n")
			tb := modelTable(t, r, "t")
			proven(t, tb)
			if len(tb.ForeignKeys) != 1 || tb.ForeignKeys[0].RefTable != "p" || strings.Join(tb.ForeignKeys[0].Columns, ",") != "c" {
				t.Fatalf("t.ForeignKeys = %+v, want c -> p", tb.ForeignKeys)
			}
			if got := strings.Join(indexColumnSets(tb), ";"); got != "d" {
				t.Fatalf("t.Indexes = %q, want only d (no index fabricated on c)", got)
			}
			if n := len(surfaceOfCategory(r, surface.CategoryDBFKNoIndex)); n != 1 {
				t.Fatalf("db-fk-no-index items = %d, want 1", n)
			}
		})
	}
	t.Run("ADD CONSTRAINT PRIMARY KEY keeps the key and DB-050 stays silent on t", func(t *testing.T) {
		r := refAudit(t, my, child+"ALTER TABLE t ADD CONSTRAINT PRIMARY KEY (id);\n")
		tb := modelTable(t, r, "t")
		proven(t, tb)
		if strings.Join(tb.PrimaryKey, ",") != "id" || strings.Join(indexColumnSets(tb), ";") != "d" {
			t.Fatalf("t pk=%v indexes=%v, want pk=id and only the index on d", tb.PrimaryKey, indexColumnSets(tb))
		}
		if got := findingsWithID(r, "DB-050"); len(got) != 0 {
			t.Fatalf("DB-050 fires: %+v", got)
		}
	})
	for _, uq := range []string{"UNIQUE KEY (c)", "UNIQUE INDEX (c)", "UNIQUE KEY uq_name (c)", "UNIQUE (c)"} {
		t.Run("ADD CONSTRAINT "+uq+" keeps the uniqueness and leaves the table proven", func(t *testing.T) {
			tb := modelTable(t, refAudit(t, my, child+"ALTER TABLE t ADD CONSTRAINT "+uq+";\n"), "t")
			proven(t, tb)
			if got := strings.Join(indexColumnSets(tb), ";"); got != "d;unique:c" {
				t.Fatalf("t.Indexes = %q, want d;unique:c", got)
			}
		})
	}
	t.Run("ADD CONSTRAINT CHECK leaves the table proven", func(t *testing.T) {
		tb := modelTable(t, refAudit(t, my, child+"ALTER TABLE t ADD CONSTRAINT CHECK (c > 0);\n"), "t")
		proven(t, tb)
	})
	for item, want := range map[string]string{
		"CONSTRAINT FOREIGN KEY (c) REFERENCES p (id)": "pk= idx= fk=c>p.id",
		"CONSTRAINT PRIMARY KEY (id)":                  "pk=id idx= fk=",
		"CONSTRAINT UNIQUE KEY (c)":                    "pk= idx=u:c fk=",
		"CONSTRAINT UNIQUE KEY uq_name (c)":            "pk= idx=u:c fk=",
		"CONSTRAINT UNIQUE INDEX (c)":                  "pk= idx=u:c fk=",
		"CONSTRAINT UNIQUE (c)":                        "pk= idx=u:c fk=",
		"CONSTRAINT CHECK (c > 0)":                     "pk= idx= fk=",
		// A backtick-quoted index name: the item was not cut at all, and was
		// read as its body after the keyword.
		"CONSTRAINT FOREIGN KEY `ix_n` (c) REFERENCES p (id)": "pk= idx= fk=c>p.id",
		"CONSTRAINT UNIQUE KEY `uq_name` (c)":                 "pk= idx=u:c fk=",
	} {
		t.Run("CREATE TABLE body item "+item+" is read as the constraint and leaves the table proven", func(t *testing.T) {
			tb := modelTable(t, refAudit(t, my, "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, "+item+");\n"), "t")
			proven(t, tb)
			if got := colShape(tb); got != "cols=id,c "+want+" proven" {
				t.Fatalf("t = %s, want cols=id,c %s proven", got, want)
			}
		})
	}
	t.Run("the ALTER form erases no recorded name: later drops of written and earlier names resolve", func(t *testing.T) {
		r := refAudit(t, my, child+"ALTER TABLE t ADD CONSTRAINT UNIQUE KEY uq_name (c);\nDROP INDEX uq_name ON t;\nDROP INDEX t_d_ix ON t;\n")
		tb := modelTable(t, r, "t")
		proven(t, tb)
		if got := strings.Join(indexColumnSets(tb), ";"); got != "" {
			t.Fatalf("t.Indexes = %q, want both indexes dropped by their names", got)
		}
	})
	const col = "CREATE TABLE t (id INT PRIMARY KEY, c INT CONSTRAINT CHECK (c > 0));\n"
	t.Run("column level: a DROP CONSTRAINT of `CHECK` does not resolve against the keyword", func(t *testing.T) {
		// A drop of a constraint called CHECK names nothing the table holds:
		// unresolved, the table is marked, as after `c INT CHECK (c > 0)`.
		tb := modelTable(t, refAudit(t, my, col+"ALTER TABLE t DROP CONSTRAINT `CHECK`;\n"), "t")
		if !tb.MayHoldDroppedStructure() {
			t.Fatalf("t = %s note=%q: the drop resolved against the keyword", colShape(tb), tb.Note)
		}
	})
	t.Run("column level: a real constraint named `CHECK` is not ambiguous with the keyword", func(t *testing.T) {
		// The only constraint so named: its drop resolves, the table stays proven.
		tb := modelTable(t, refAudit(t, my, col+"ALTER TABLE t ADD CONSTRAINT `CHECK` CHECK (id > 0);\nALTER TABLE t DROP CONSTRAINT `CHECK`;\n"), "t")
		proven(t, tb)
	})
}

// TestNamelessConstraint_MalformedBodyItemMarks pins the one place where the
// nameless spelling is deliberately NOT its bare twin: a PRIMARY or FOREIGN with
// no KEY after it. The bare twin of such a CREATE TABLE body item is read as a
// column named after the reserved word (a limit of the twin, older than ADR
// 0098); the nameless item marks the table as a statement that could not be
// reduced, exactly as it did before ADR 0098 and exactly as the ALTER TABLE
// spelling does with or without CONSTRAINT. No phantom column is added.
func TestNamelessConstraint_MalformedBodyItemMarks(t *testing.T) {
	for _, item := range []string{"CONSTRAINT PRIMARY", "CONSTRAINT FOREIGN", "CONSTRAINT PRIMARY x", "CONSTRAINT FOREIGN (c) REFERENCES p (id)"} {
		for _, key := range []string{"pg", "my", "ts"} {
			t.Run(item+"/"+key, func(t *testing.T) {
				for ctxName, sql := range map[string]string{
					"CREATE TABLE body": "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, " + item + ");\n",
					"ALTER TABLE ADD":   "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT);\nALTER TABLE t ADD " + item + ";\n",
				} {
					tb := modelTable(t, refAudit(t, sensorDialect(key), sql), "t")
					if got := colShape(tb); got != "cols=id,c pk= idx= fk= unproven" || !strings.Contains(tb.Note, string(coredb.ReasonUnreducedTableStatement)) {
						t.Errorf("%s: t = %s note=%q, want cols=id,c and marked as a statement that could not be reduced", ctxName, got, tb.Note)
					}
				}
			})
		}
	}
}

// TestNamelessConstraint_KindKeywordAwayFromKEYMarksInTheBody pins the one
// declared difference the malformed item has a wider shape for: in a CREATE
// TABLE body, PRIMARY or FOREIGN separated from KEY by a tab, two or more
// spaces or a line break (LF, CRLF or CR). The nameless spelling marks the table as a statement
// that could not be reduced, as `CONSTRAINT PRIMARY` with no KEY does; its
// bare twin reads a column named after the reserved word, the key lost and the
// table proven — a defect of the bare reading older than ADR 0098, not changed
// here. The twin's reading is pinned too, so this row fails when it is fixed.
func TestNamelessConstraint_KindKeywordAwayFromKEYMarksInTheBody(t *testing.T) {
	for _, sep := range []string{"\t", "  ", "\n", "\r\n", "\r"} {
		for _, body := range []struct{ kw, rest, twinShape string }{
			{"PRIMARY", "KEY (id)", "cols=id,c,PRIMARY pk= idx= fk= proven"},
			{"FOREIGN", "KEY (c) REFERENCES p (id)", "cols=id,c,FOREIGN pk= idx= fk=FOREIGN>p.id proven"},
		} {
			for _, key := range []string{"pg", "my", "ts"} {
				t.Run(fmt.Sprintf("%s%qKEY/%s", body.kw, sep, key), func(t *testing.T) {
					place := func(item string) string {
						return "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, " + item + ");\n"
					}
					item := body.kw + sep + body.rest
					tb := modelTable(t, refAudit(t, sensorDialect(key), place("CONSTRAINT "+item)), "t")
					if got := colShape(tb); got != "cols=id,c pk= idx= fk= unproven" || !strings.Contains(tb.Note, string(coredb.ReasonUnreducedTableStatement)) {
						t.Errorf("nameless: t = %s note=%q, want cols=id,c and marked as a statement that could not be reduced", got, tb.Note)
					}
					if got := colShape(modelTable(t, refAudit(t, sensorDialect(key), place(item)), "t")); got != body.twinShape {
						t.Errorf("the bare twin: t = %s, want %s (its own older reading)", got, body.twinShape)
					}
				})
			}
		}
	}
}

// namelessColumnForms are what the column reader accepts after a bare
// CONSTRAINT, each with its bare twin; kw is the keyword that is never a name.
//
// One row differs from its twin, and only in the column's TYPE: the bare
// `c INT FOREIGN KEY REFERENCES p (id)` (SQL Server's inline foreign key) is
// typed "INT FOREIGN KEY", unknown, in every dialect — FOREIGN is in no
// dialect's set of words that end a column type — while the nameless spelling
// ends the type at CONSTRAINT, which is in that set, and reads INT. The foreign
// key, the marks, the note, the census and the names are the twin's. The
// twin's type reading is a limit older than this change and is not changed
// here; typeDivergence pins exactly that one difference, so the row fails
// when the twin is fixed.
var namelessColumnForms = []struct {
	kw, def        string
	typeDivergence bool
}{
	{"CHECK", "c INT {C}CHECK (c > 0)", false},
	{"CHECK", "c INT {C}CHECK (c > 0) NOT ENFORCED", false},
	{"UNIQUE", "c INT {C}UNIQUE", false},
	{"PRIMARY", "c INT {C}PRIMARY KEY", false},
	{"REFERENCES", "c INT {C}REFERENCES p (id)", false},
	{"FOREIGN", "c INT {C}FOREIGN KEY REFERENCES p (id)", true},
	{"NOT", "c INT {C}NOT NULL", false},
	{"NULL", "c INT {C}NULL", false},
	{"DEFAULT", "c INT {C}DEFAULT 0", false},
}

// The twin's and the nameless spelling's reading of c's type in the one row
// that differs.
const (
	namelessTwinType = `"Type":"unknown","RawType":"INT FOREIGN KEY"`
	namelessOwnType  = `"Type":"int","RawType":"INT"`
)

// TestNamelessConstraint_ColumnLevelIsReadAsTheBareTwin is the column-level
// census of S6c point 4: in a CREATE TABLE body and in ALTER TABLE … ADD
// COLUMN, under the three dialects, followed by the drops that would find a
// keyword recorded as a name.
func TestNamelessConstraint_ColumnLevelIsReadAsTheBareTwin(t *testing.T) {
	addColumn := map[string]string{"pg": "ADD COLUMN", "my": "ADD COLUMN", "ts": "ADD"}
	for _, form := range namelessColumnForms {
		for _, key := range []string{"pg", "my", "ts"} {
			for ctxName, place := range map[string]func(def string) string{
				"CREATE TABLE body": func(def string) string {
					return "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, d INT, " + def + ");\n"
				},
				"ALTER TABLE ADD COLUMN": func(def string) string {
					return "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, d INT);\nALTER TABLE t " + addColumn[key] + " " + def + ";\n"
				},
			} {
				t.Run(strings.ReplaceAll(form.def, "{C}", "")+"/"+ctxName+"/"+key, func(t *testing.T) {
					t.Parallel()
					q := namelessQuote(key, form.kw)
					nameless := place(strings.Replace(form.def, "{C}", "CONSTRAINT ", 1))
					bare := place(strings.Replace(form.def, "{C}", "", 1))
					for dropName, drop := range map[string]string{
						"no drop":                         "",
						"DROP CONSTRAINT of the keyword":  "ALTER TABLE t DROP CONSTRAINT " + q + ";\n",
						"DROP CONSTRAINT IF EXISTS":       "ALTER TABLE t DROP CONSTRAINT IF EXISTS " + q + ";\n",
						"a real constraint of that name":  "ALTER TABLE t ADD CONSTRAINT " + q + " CHECK (d > 0);\nALTER TABLE t DROP CONSTRAINT " + q + ";\n",
						"DROP INDEX of the keyword":       namelessDropIndex(key, q),
						"DROP CHECK of the keyword":       "ALTER TABLE t DROP CHECK " + q + ";\n",
						"DROP CONSTRAINT IF EXISTS other": "ALTER TABLE t DROP CONSTRAINT IF EXISTS t_chk_1;\n",
					} {
						want := namelessDigest(t, refAudit(t, sensorDialect(key), bare+drop))
						if form.typeDivergence {
							if strings.Count(want, namelessTwinType) != 1 {
								t.Fatalf("%s: the twin no longer reads c's type as %s: drop typeDivergence from this row", dropName, namelessTwinType)
							}
							want = strings.Replace(want, namelessTwinType, namelessOwnType, 1)
						}
						if got := namelessDigest(t, refAudit(t, sensorDialect(key), nameless+drop)); got != want {
							t.Errorf("%s: audited differently from the bare twin: %s", dropName, namelessDiff(got, want))
						}
					}
				})
			}
		}
	}
}

// TestNamelessConstraint_NegativeFixturesAreNotRead is S6c point 8's list of
// forms that must NOT change: each is held to the reading it had before.
func TestNamelessConstraint_NegativeFixturesAreNotRead(t *testing.T) {
	for _, key := range []string{"pg", "my", "ts"} {
		d := sensorDialect(key)
		q := func(s string) string { return namelessQuote(key, s) }
		const base = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, d INT);\n"
		baseShape := colShape(modelTable(t, refAudit(t, d, base), "t"))
		bodies := map[string]string{
			"PRIMARY": "PRIMARY KEY (id)", "UNIQUE": "UNIQUE (c)",
			"FOREIGN": "FOREIGN KEY (c) REFERENCES p (id)", "CHECK": "CHECK (c > 0)",
		}
		t.Run(key+"/a quoted keyword is a name", func(t *testing.T) {
			for kw, body := range bodies {
				r := refAudit(t, d, base+"ALTER TABLE t ADD CONSTRAINT "+q(kw)+" "+body+";\nALTER TABLE t DROP CONSTRAINT "+q(kw)+";\n")
				if got := colShape(modelTable(t, r, "t")); got != baseShape {
					t.Errorf("%s: after add and drop by the quoted name t = %s, want %s", kw, got, baseShape)
				}
			}
		})
		t.Run(key+"/a name that starts with a keyword is a name", func(t *testing.T) {
			for name, body := range map[string]string{
				"primary_x": bodies["PRIMARY"], "uniqueness": bodies["UNIQUE"], "foreign_x": bodies["FOREIGN"], "checker": bodies["CHECK"],
			} {
				r := refAudit(t, d, base+"ALTER TABLE t ADD CONSTRAINT "+name+" "+body+";\nALTER TABLE t DROP CONSTRAINT "+name+";\n")
				if got := colShape(modelTable(t, r, "t")); got != baseShape {
					t.Errorf("%s: after add and drop by name t = %s, want %s", name, got, baseShape)
				}
			}
		})
		t.Run(key+"/column level: a quoted keyword or a name that starts with one is a name", func(t *testing.T) {
			for _, name := range []string{q("CHECK"), q("UNIQUE"), "checker", "uniqueness", "references_x", "not_null_c", "default_c"} {
				r := refAudit(t, d, "CREATE TABLE t (id INT PRIMARY KEY, c INT CONSTRAINT "+name+" CHECK (c > 0));\n"+
					"ALTER TABLE t DROP CONSTRAINT "+name+";\n")
				if got, want := colShape(modelTable(t, r, "t")), "cols=id,c pk=id idx= fk= proven"; got != want {
					t.Errorf("%s: after a drop by the column constraint's name t = %s, want %s", name, got, want)
				}
			}
		})
		t.Run(key+"/CONSTRAINT in a string literal or a comment is data", func(t *testing.T) {
			for name, sql := range map[string]string{
				"string literal": "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c VARCHAR(60) DEFAULT 'CONSTRAINT UNIQUE KEY (c)', d INT);\n",
				"line comment":   base + "-- ALTER TABLE t ADD CONSTRAINT UNIQUE KEY (c);\n",
				"block comment":  base + "/* ALTER TABLE t ADD CONSTRAINT FOREIGN KEY (c) REFERENCES p (id); */\n",
			} {
				if got := colShape(modelTable(t, refAudit(t, d, sql), "t")); got != baseShape {
					t.Errorf("%s: t = %s, want %s", name, got, baseShape)
				}
			}
		})
		t.Run(key+"/a column named constraint, quoted", func(t *testing.T) {
			r := refAudit(t, d, "CREATE TABLE t (id INT PRIMARY KEY, "+q("constraint")+" INT, UNIQUE ("+q("constraint")+"));\n")
			if got, want := colShape(modelTable(t, r, "t")), "cols=id,constraint pk=id idx=u:constraint fk= proven"; got != want {
				t.Errorf("t = %s, want %s", got, want)
			}
			// A quoted "constraint" right before a head glued by a missing comma
			// (here a column type of that name) is not the preamble of a
			// nameless constraint: the cut stays at the head.
			r = refAudit(t, d, "CREATE TABLE t (id INT PRIMARY KEY, c "+q("constraint")+" UNIQUE (c));\n")
			if got, want := colShape(modelTable(t, r, "t")), "cols=id,c pk=id idx=u:c fk= proven"; got != want {
				t.Errorf("t = %s, want %s", got, want)
			}
		})
		t.Run(key+"/CONSTRAINT as the last word of an unterminated statement", func(t *testing.T) {
			for _, sql := range []string{base + "ALTER TABLE t ADD CONSTRAINT", base + "ALTER TABLE t ADD CONSTRAINT;\n"} {
				tb := modelTable(t, refAudit(t, d, sql), "t")
				if tb.StructureProven() || !strings.Contains(tb.Note, string(coredb.ReasonUnreducedTableStatement)) {
					t.Errorf("%q: t proven=%v note=%q, want marked as a statement that could not be reduced", sql, tb.StructureProven(), tb.Note)
				}
			}
		})
		t.Run(key+"/a named constraint followed by a missing comma", func(t *testing.T) {
			r := refAudit(t, d, "CREATE TABLE t (id INT, c INT CONSTRAINT t_pk PRIMARY KEY (id) CONSTRAINT t_uq UNIQUE (c));\nALTER TABLE t DROP CONSTRAINT t_uq;\n")
			if got, want := colShape(modelTable(t, r, "t")), "cols=id,c pk=id idx= fk= proven"; got != want {
				t.Errorf("t = %s, want %s", got, want)
			}
		})
	}
	t.Run("a named constraint after a line break of any convention is not read as nameless", func(t *testing.T) {
		// Only the nameless form is read as its bare twin. A named constraint
		// written `CONSTRAINT<line break>  name …` keeps its name — in the body
		// and on ALTER TABLE ADD alike, the unique on c, and a later drop by
		// that name removes it — under every line-ending convention, as in
		// its LF twin (ADR 0099; before it, CRLF and CR read a column named
		// CONSTRAINT holding the unique).
		for _, eol := range []string{"\n", "\r\n", "\r"} {
			for _, key := range []string{"pg", "my", "ts"} {
				d := sensorDialect(key)
				const read = "cols=id,c pk=id idx=u:c fk= proven"
				const dropped = "cols=id,c pk=id idx= fk= proven"
				const want = read + " | " + read + " | " + dropped
				body := strings.ReplaceAll("CREATE TABLE t (id INT PRIMARY KEY, c INT, CONSTRAINT\n  t_uq UNIQUE (c));\n", "\n", eol)
				alter := strings.ReplaceAll("CREATE TABLE t (id INT PRIMARY KEY, c INT);\nALTER TABLE t ADD CONSTRAINT\n  t_uq UNIQUE (c);\n", "\n", eol)
				drop := strings.ReplaceAll("ALTER TABLE t DROP CONSTRAINT t_uq;\n", "\n", eol)
				got := colShape(modelTable(t, refAudit(t, d, body), "t")) + " | " + colShape(modelTable(t, refAudit(t, d, alter), "t")) +
					" | " + colShape(modelTable(t, refAudit(t, d, alter+drop), "t"))
				if got != want {
					t.Errorf("%s %q: t = %s, want %s", key, eol, got, want)
				}
			}
		}
	})
	t.Run("pg/column level: generated is a name, not a keyword", func(t *testing.T) {
		// GENERATED is not a reserved word in PostgreSQL, so it is a legal
		// constraint name there and is deliberately not in the keyword set.
		r := refAudit(t, sensorDialect("pg"), "CREATE TABLE t (id INT PRIMARY KEY, c INT CONSTRAINT generated CHECK (c > 0));\n"+
			"ALTER TABLE t DROP CONSTRAINT generated;\n")
		if got, want := colShape(modelTable(t, r, "t")), "cols=id,c pk=id idx= fk= proven"; got != want {
			t.Errorf("t = %s, want %s", got, want)
		}
	})
	t.Run("pg/CONSTRAINT in a function body is data", func(t *testing.T) {
		d := sensorDialect("pg")
		const base = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, d INT);\n"
		want := colShape(modelTable(t, refAudit(t, d, base), "t"))
		r := refAudit(t, d, base+"CREATE FUNCTION f() RETURNS void AS $$ ALTER TABLE t ADD CONSTRAINT UNIQUE (c); $$ LANGUAGE sql;\n")
		if got := colShape(modelTable(t, r, "t")); got != want {
			t.Errorf("t = %s, want %s", got, want)
		}
	})
	t.Run("my/CONSTRAINT in a migration's down part is not applied", func(t *testing.T) {
		d := sensorDialect("my")
		const base = "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, c INT, d INT);\n"
		want := colShape(modelTable(t, refAudit(t, d, base), "t"))
		r := refAudit(t, d, "-- +goose Up\n"+base+"-- +goose Down\nALTER TABLE t ADD CONSTRAINT UNIQUE KEY (c);\n")
		if got := colShape(modelTable(t, r, "t")); got != want {
			t.Errorf("t = %s, want %s", got, want)
		}
	})
}

// namelessLineEndings are the line breaks a migration file can carry. The
// whole file is converted, so every statement — not only the break after
// CONSTRAINT — is written with them.
var namelessLineEndings = map[string]string{"LF": "\n", "CRLF": "\r\n", "CR": "\r"}

// namelessLineEndingContexts are namelessContexts plus the one context whose
// dispatch reads the item's leading keyword a second time: a continuation item
// of an ALTER TABLE … ADD list.
func namelessLineEndingContexts() map[string]func(item string) string {
	out := map[string]func(item string) string{
		"ALTER TABLE ADD list continuation": func(item string) string {
			return namelessParents + "CREATE TABLE t (id INT, c INT, d INT);\nCREATE INDEX t_d_ix ON t (d);\nALTER TABLE t ADD e INT, " + item + ";\n"
		},
	}
	for name, place := range namelessContexts {
		out[name] = place
	}
	return out
}

// TestNamelessConstraint_LineEndingsAreReadAsTheBareTwin is the census across
// line endings: every body × {ALTER TABLE ADD, ADD list continuation, CREATE
// TABLE body, missing comma} × index name {absent, unquoted} × dialect × {LF,
// CRLF, CR}, with a line
// break between CONSTRAINT and the kind keyword and the whole file converted.
// The bare twin carries the same line break right after its item, so the
// item starts on the same line in both spellings (an item's position is the
// line it starts on) and every later statement keeps its line. The nameless spelling must produce
// the bare twin's digest, and the bare twin must hold what its body declares,
// proven.
//
// What it guards: before ADR 0098 recognized the nameless spelling across a
// CRLF or CR break, the body item was read as a column named CONSTRAINT — the
// key or the foreign key lost, the table proven, DB-050 firing — and the ALTER
// item the same way. Since ADR 0099 the tokenizer hands the reader every line
// break outside quoted content as a line feed, so the CRLF and CR rows are
// also guarded by the line-ending census (line_endings_test.go). LF is the
// control: it read as the twin already.
//
// A quoted index name is left out: after a missing comma the twin itself is
// misread with it (namelessTwinMisread), on any line ending.
func TestNamelessConstraint_LineEndingsAreReadAsTheBareTwin(t *testing.T) {
	for _, body := range namelessBodies {
		for ctxName, place := range namelessLineEndingContexts() {
			for _, key := range []string{"pg", "my", "ts"} {
				for nameKind, ixName := range namelessIndexNames(key, strings.Contains(body.tmpl, "{N}")) {
					if nameKind == "quoted index name" {
						continue
					}
					for eolName, eol := range namelessLineEndings {
						bare := strings.Replace(body.tmpl, "{N}", ixName, 1)
						t.Run(body.name+"/"+ctxName+"/"+key+"/"+nameKind+"/"+eolName, func(t *testing.T) {
							t.Parallel()
							convert := func(sql string) string { return strings.ReplaceAll(sql, "\n", eol) }
							twin := refAudit(t, sensorDialect(key), convert(place(bare+"\n")))
							if problem := namelessBodyProblem(body, twin); problem != "" {
								t.Fatalf("the bare twin: %s", problem)
							}
							got := namelessDigest(t, refAudit(t, sensorDialect(key), convert(place("CONSTRAINT\n  "+bare))))
							if want := namelessDigest(t, twin); got != want {
								t.Errorf("audited differently from the bare twin: %s", namelessDiff(got, want))
							}
						})
					}
				}
			}
		}
	}
}

// TestNamelessConstraint_ColumnLevelLineEndingsAreReadAsTheBareTwin is the
// column-level census across line endings: every column form × {CREATE TABLE
// body, ALTER TABLE ADD COLUMN} × dialect × {LF, CRLF, CR}, with a line break
// between CONSTRAINT and the keyword and the whole file converted. The twin
// carries the same line break right after its definition, so every statement
// keeps its line. Both a later drop of the keyword as a name and no drop.
func TestNamelessConstraint_ColumnLevelLineEndingsAreReadAsTheBareTwin(t *testing.T) {
	addColumn := map[string]string{"pg": "ADD COLUMN", "my": "ADD COLUMN", "ts": "ADD"}
	for _, form := range namelessColumnForms {
		for _, key := range []string{"pg", "my", "ts"} {
			for ctxName, place := range map[string]func(def string) string{
				"CREATE TABLE body": func(def string) string {
					return "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, d INT, " + def + ");\n"
				},
				"ALTER TABLE ADD COLUMN": func(def string) string {
					return "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE t (id INT, d INT);\nALTER TABLE t " + addColumn[key] + " " + def + ";\n"
				},
			} {
				for eolName, eol := range namelessLineEndings {
					t.Run(strings.ReplaceAll(form.def, "{C}", "")+"/"+ctxName+"/"+key+"/"+eolName, func(t *testing.T) {
						t.Parallel()
						convert := func(sql string) string { return strings.ReplaceAll(sql, "\n", eol) }
						nameless := place(strings.Replace(form.def, "{C}", "CONSTRAINT\n  ", 1))
						bare := place(strings.Replace(form.def, "{C}", "", 1) + "\n")
						for dropName, drop := range map[string]string{
							"no drop":                        "",
							"DROP CONSTRAINT of the keyword": "ALTER TABLE t DROP CONSTRAINT " + namelessQuote(key, form.kw) + ";\n",
						} {
							want := namelessDigest(t, refAudit(t, sensorDialect(key), convert(bare+drop)))
							if form.typeDivergence {
								if strings.Count(want, namelessTwinType) != 1 {
									t.Fatalf("%s: the twin no longer reads c's type as %s: drop typeDivergence from this row", dropName, namelessTwinType)
								}
								want = strings.Replace(want, namelessTwinType, namelessOwnType, 1)
							}
							if got := namelessDigest(t, refAudit(t, sensorDialect(key), convert(nameless+drop))); got != want {
								t.Errorf("%s: audited differently from the bare twin: %s", dropName, namelessDiff(got, want))
							}
						}
					})
				}
			}
		}
	}
}
