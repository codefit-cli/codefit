package db_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/config"
	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/schemasource"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// A CONSTRAINT WRITTEN WITH NO NAME (S5, ADR 0094; S6c, ADR 0098).
//
// MySQL and MariaDB let the symbol after CONSTRAINT be omitted:
// `ADD CONSTRAINT UNIQUE KEY (c)`, `ADD CONSTRAINT FOREIGN KEY (…) REFERENCES …`,
// `ADD CONSTRAINT PRIMARY KEY (…)`, `CONSTRAINT CHECK (…)`. Before ADR 0098 the
// reader took the kind keyword as the name and reduced the rest as something
// else (`UNIQUE KEY (pid)` became a plain, non-unique index); ADR 0094 made such
// a table count as holding a constraint any DROP could be naming, so a later
// `DROP CONSTRAINT IF EXISTS <name>` was never judged to name nothing.
//
// Since ADR 0098 the form is reduced as its bare twin — the same statement
// without the word CONSTRAINT — so the unique index IS unique, and a later drop
// behaves exactly as after the bare twin. The full census of forms is in
// nameless_constraint_test.go; these tests keep the sequences the ADR 0094
// review found, with their verdicts updated to the bare twin's: an unnamed
// unique still makes a drop of a name codefit does not derive unresolved
// (marks), and an index name written in the statement is recorded and resolves.
//
// Every test here drives the REAL sensor over the parser production builds:
// `.codefit.yaml` says `database.type: mysql`, and schemasource.ParserForPaths
// picks the dialect from it, exactly as codefit-scan-db does. The identifiers
// are backtick-quoted, which only the MySQL dialect reads as quoting —
// TestDrop_NamelessConstraintFixturesTakeTheMySQLPath proves the path.

// namelessInit is a parent and a child whose constraints all carry a name, so
// before the nameless constraint arrives nothing on child could carry a name
// codefit did not record. child_pid_ix sits on the same column the nameless
// unique lands on, so a rule that still reads child's indexes reports a pair.
const namelessInit = "CREATE TABLE `parent` (`id` INT, CONSTRAINT `parent_pk` PRIMARY KEY (`id`));\n" +
	"CREATE TABLE `child` (`id` INT, `pid` INT, CONSTRAINT `child_pk` PRIMARY KEY (`id`),\n" +
	"  CONSTRAINT `child_parent_fk` FOREIGN KEY (`pid`) REFERENCES `parent` (`id`));\n" +
	"CREATE INDEX `child_pid_ix` ON `child` (`pid`);\n"

// configuredAudit writes files into <root>/migrations, writes a .codefit.yaml
// naming that directory and dbType, and audits it with the parser production
// picks for that configuration.
func configuredAudit(t *testing.T, dbType string, files map[string]string) sdb.Result {
	t.Helper()
	root := t.TempDir()
	dst := filepath.Join(root, "migrations")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	yaml := "project:\n  name: nameless\n  language: typescript\ndatabase:\n  type: " + dbType + "\n  schema_paths:\n    - migrations\n"
	if err := os.WriteFile(filepath.Join(root, ".codefit.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(root, ".codefit.yaml"))
	if err != nil {
		t.Fatalf("loading test .codefit.yaml: %v", err)
	}
	parser, note := schemasource.ParserForPaths(root, cfg.Database.SchemaPaths, cfg.Database.Type)
	if parser == nil {
		t.Fatalf("no parser for database.type %q: %s", dbType, note)
	}
	res, err := sdb.New(parser).Audit(auditctx.AuditContext{ProjectRoot: root, Config: cfg})
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	return res
}

func findingIDs(r sdb.Result) []string {
	var out []string
	for _, f := range r.Res.Findings {
		out = append(out, f.ID)
	}
	sort.Strings(out)
	return out
}

func surfaceCategories(r sdb.Result) []string {
	var out []string
	for _, it := range r.Res.Surface {
		out = append(out, it.Category)
	}
	sort.Strings(out)
	return out
}

// The fixtures below are read by the MySQL dialect, not by the PostgreSQL
// default: with database.type mysql the backtick-quoted `child` is the table
// child; read as PostgreSQL, backticks are not quoting and no table is called
// child. Without this, every test in the file could pass on the wrong dialect.
func TestDrop_NamelessConstraintFixturesTakeTheMySQLPath(t *testing.T) {
	has := func(r sdb.Result, name string) bool {
		if r.Schema == nil {
			return false
		}
		for _, tb := range r.Schema.Tables {
			if tb.Name == name {
				return true
			}
		}
		return false
	}
	files := map[string]string{"V1__init.sql": namelessInit}
	if r := configuredAudit(t, "mysql", files); !r.Measured || !has(r, "child") {
		t.Fatalf("database.type mysql: measured=%v tables=%v, want the table child", r.Measured, tableNames(r))
	}
	if r := configuredAudit(t, "postgresql", files); has(r, "child") {
		t.Fatalf("database.type postgresql also yields a table child (%v): the control cannot tell the dialects apart", tableNames(r))
	}
}

// The sequences the ADR 0094 review found, each on the MySQL path: a
// constraint written with no name, then an IF EXISTS drop of the name MySQL
// would have given it. The unnamed unique the bare twin holds could carry that
// name, so the table must end marked by the unresolved-drop reason, keep every
// object it held (a mark never removes), carry the drop with its position, be
// named in the note, and be read by no rule that reads an index, a key or a
// foreign key as present.
func TestDrop_NamelessConstraintThenIfExistsDropMarksTheTable(t *testing.T) {
	cases := []struct {
		name, add, drop string
		// carried is the text the mark carries, quoting canonicalized: the
		// ALTER TABLE action, or the whole standalone statement.
		carried string
	}{
		{"UNIQUE KEY (col), dropped by the column's name",
			"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY (`pid`);\n",
			"ALTER TABLE `child` DROP CONSTRAINT IF EXISTS `pid`;\n", `DROP CONSTRAINT IF EXISTS "pid"`},
		{"UNIQUE INDEX (col), dropped by the column's name",
			"ALTER TABLE `child` ADD CONSTRAINT UNIQUE INDEX (`pid`);\n",
			"ALTER TABLE `child` DROP CONSTRAINT IF EXISTS `pid`;\n", `DROP CONSTRAINT IF EXISTS "pid"`},
		{"standalone DROP INDEX IF EXISTS … ON (MariaDB)",
			"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY (`pid`);\n",
			"DROP INDEX IF EXISTS `pid` ON `child`;\n", `DROP INDEX IF EXISTS "pid" ON "child"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := configuredAudit(t, "mysql", map[string]string{
				"V1__init.sql": namelessInit + tc.add,
				"V2__drop.sql": tc.drop,
			})
			if !r.Measured {
				t.Fatalf("Measured=false; note=%q", r.Note)
			}
			tb := modelTable(t, r, "child")
			if tb.StructureProven() || !tb.MayHoldDroppedStructure() || !strings.Contains(tb.Note, unresolvedDropReason) {
				t.Fatalf("child proven=%v drop-marked=%v note=%q: a drop that may name the unnamed unique counted as naming nothing",
					tb.StructureProven(), tb.MayHoldDroppedStructure(), tb.Note)
			}
			var carried bool
			for _, u := range tb.Unreduced {
				if u.Text == tc.carried &&
					u.Pos.File == "migrations/V2__drop.sql" && u.Pos.Line == 1 {
					carried = true
				}
			}
			if !carried {
				t.Fatalf("child does not carry the drop with its position: %+v", tb.Unreduced)
			}
			// A mark never removes: the primary key, the foreign key, the
			// unique from the nameless constraint and child_pid_ix stay.
			if strings.Join(tb.PrimaryKey, ",") != "id" || len(tb.ForeignKeys) != 1 ||
				strings.Join(indexColumnSets(tb), ";") != "pid;unique:pid" {
				t.Fatalf("child pk=%v fks=%d indexes=%v, want pk=id, one foreign key, indexes [pid unique:pid]",
					tb.PrimaryKey, len(tb.ForeignKeys), indexColumnSets(tb))
			}
			if p := modelTable(t, r, "parent"); !p.StructureProven() {
				t.Fatalf("parent marked (%q): only child holds the unnamed unique", p.Note)
			}
			if !strings.Contains(r.Note, unresolvedDropReason) || !strings.Contains(r.Note, "child") {
				t.Fatalf("the note does not name child and the reason: %q", r.Note)
			}
			if strings.Contains(r.Note, "remove an index or a constraint codefit resolved by name") {
				t.Fatalf("the file whose drop marked child is declared as a file of resolved drops: %q", r.Note)
			}
			for _, cat := range []surface.Category{surface.CategoryDBFKNoIndex, surface.CategoryDBDupIndex, surface.CategoryDBPrefixRedundantIndex} {
				if got := surfaceOfCategory(r, cat); len(got) != 0 {
					t.Fatalf("%s items = %d over a table that may hold a dropped index, want 0: %+v", cat, len(got), got)
				}
			}
			if got := findingIDs(r); len(got) != 0 {
				t.Fatalf("findings = %v, want none (both tables have a primary key; child is drop-marked)", got)
			}
		})
	}
}

// Before ADR 0098 this sequence marked: the index name written after KEY was
// not recorded. Read as its bare twin `ADD UNIQUE KEY uq_pid (pid)`, the name
// is recorded, so the drop resolves and removes exactly that index; the table
// stays proven and the file is declared as one of resolved drops.
func TestDrop_NamelessConstraintWithAnIndexNameIsDroppedByThatName(t *testing.T) {
	r := configuredAudit(t, "mysql", map[string]string{
		"V1__init.sql": namelessInit + "ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY `uq_pid` (`pid`);\n",
		"V2__drop.sql": "ALTER TABLE `child` DROP CONSTRAINT IF EXISTS `uq_pid`;\n",
	})
	tb := modelTable(t, r, "child")
	if !tb.StructureProven() || tb.Note != "" {
		t.Fatalf("child proven=%v note=%q, want proven: the drop names the recorded index", tb.StructureProven(), tb.Note)
	}
	if strings.Join(tb.PrimaryKey, ",") != "id" || len(tb.ForeignKeys) != 1 ||
		strings.Join(indexColumnSets(tb), ";") != "pid" {
		t.Fatalf("child pk=%v fks=%d indexes=%v, want pk=id, one foreign key, only child_pid_ix",
			tb.PrimaryKey, len(tb.ForeignKeys), indexColumnSets(tb))
	}
}

// With no DROP, the symbol-less forms are reduced as their bare twin: the
// unique index on pid is unique (before ADR 0098 it was a plain index, a
// duplicate of child_pid_ix). The table is proven.
func TestDrop_NamelessConstraintWithoutADropIsReducedAsTheBareTwin(t *testing.T) {
	for _, add := range []string{
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY (`pid`);\n",
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY `uq_pid` (`pid`);\n",
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE INDEX (`pid`);\n",
	} {
		t.Run(strings.TrimSpace(add), func(t *testing.T) {
			r := configuredAudit(t, "mysql", map[string]string{"V1__init.sql": namelessInit + add})
			tb := modelTable(t, r, "child")
			if !tb.StructureProven() || tb.Note != "" || len(tb.Unreduced) != 0 {
				t.Fatalf("child proven=%v note=%q unreduced=%+v, want proven", tb.StructureProven(), tb.Note, tb.Unreduced)
			}
			if strings.Join(tb.PrimaryKey, ",") != "id" || len(tb.ForeignKeys) != 1 ||
				strings.Join(indexColumnSets(tb), ";") != "pid;unique:pid" {
				t.Fatalf("child pk=%v fks=%d indexes=%v, want pk=id, one foreign key, indexes [pid unique:pid]",
					tb.PrimaryKey, len(tb.ForeignKeys), indexColumnSets(tb))
			}
			if got := strings.Join(findingIDs(r), ","); got != "" {
				t.Fatalf("findings = %q, want none", got)
			}
			if got := strings.Join(surfaceCategories(r), ","); got != wantNamelessNoDropSurface {
				t.Fatalf("surface = %q, want %q", got, wantNamelessNoDropSurface)
			}
			if r.Note != wantNamelessNoDropNote {
				t.Fatalf("note changed:\n got  %q\n want %q", r.Note, wantNamelessNoDropNote)
			}
			twin := configuredAudit(t, "mysql", map[string]string{"V1__init.sql": namelessInit + strings.Replace(add, "CONSTRAINT ", "", 1)})
			if got, want := strings.Join(surfaceCategories(r), ",")+"|"+strings.Join(findingIDs(r), ",")+"|"+r.Note,
				strings.Join(surfaceCategories(twin), ",")+"|"+strings.Join(findingIDs(twin), ",")+"|"+twin.Note; got != want {
				t.Fatalf("not the bare twin's answer:\n got  %q\n twin %q", got, want)
			}
		})
	}
}

// The bare twin's answer, also checked live above: no duplicate pair any more
// (the unique index and child_pid_ix are not duplicates), no finding, no note.
const (
	wantNamelessNoDropSurface = "db-no-timestamps,db-no-timestamps"
	wantNamelessNoDropNote    = ""
)
