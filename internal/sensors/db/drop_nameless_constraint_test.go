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

// A CONSTRAINT WRITTEN WITH NO NAME (S5, ADR 0094; raised by a review of the
// first commit of this change and confirmed with the real sensor).
//
// MySQL and MariaDB let the symbol after CONSTRAINT be omitted:
// `ADD CONSTRAINT UNIQUE KEY (c)`, `ADD CONSTRAINT FOREIGN KEY (…) REFERENCES …`,
// `ADD CONSTRAINT PRIMARY KEY (…)`, `CONSTRAINT CHECK (…)`. The reader takes
// the token after CONSTRAINT as the name, so it took the kind keyword as the
// name and reduced the rest as something else (`UNIQUE KEY (pid)` became a
// plain, non-unique index). That mis-reduction is older than ADR 0094 and is
// deliberately NOT fixed here.
//
// What ADR 0094 made worse, and what these tests pin: the table holds a
// constraint whose name the reader never established, so a later
// `DROP CONSTRAINT IF EXISTS <name>` cannot be judged to name nothing. Before
// the fix, such a drop was counted as provably empty, the table stayed proven
// with an index the database no longer has, and the migration file that held
// the drop was declared as fully accounted for.
//
// Every test here drives the REAL sensor over the parser production builds:
// `.codefit.yaml` says `database.type: mysql`, and schemasource.ParserForPaths
// picks the dialect from it, exactly as codefit-scan-db does. The identifiers
// are backtick-quoted, which only the MySQL dialect reads as quoting —
// TestDrop_NamelessConstraintFixturesTakeTheMySQLPath proves the path.

// namelessInit is a parent and a child whose constraints all carry a name, so
// before the nameless constraint arrives nothing on child could carry a name
// codefit did not record. child_pid_ix sits on the same column the
// mis-reduced index lands on, so a rule that still reads child's indexes
// reports a duplicate pair.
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

// The three sequences the review found, each on the MySQL path: a constraint
// written with no name, then an IF EXISTS drop of the name MySQL would have
// given it. The table must end marked by the unresolved-drop reason, keep
// every object it held (a mark never removes), carry the drop with its
// position, be named in the note, and be read by no rule that reads an index,
// a key or a foreign key as present.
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
		{"UNIQUE KEY name (col), dropped by that name",
			"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY `uq_pid` (`pid`);\n",
			"ALTER TABLE `child` DROP CONSTRAINT IF EXISTS `uq_pid`;\n", `DROP CONSTRAINT IF EXISTS "uq_pid"`},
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
				t.Fatalf("child proven=%v drop-marked=%v note=%q: a drop that may name the nameless constraint counted as naming nothing",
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
			// stale index from the nameless constraint and child_pid_ix stay.
			if strings.Join(tb.PrimaryKey, ",") != "id" || len(tb.ForeignKeys) != 1 ||
				strings.Join(indexColumnSets(tb), ";") != "pid;pid" {
				t.Fatalf("child pk=%v fks=%d indexes=%v, want pk=id, one foreign key, indexes [pid pid]",
					tb.PrimaryKey, len(tb.ForeignKeys), indexColumnSets(tb))
			}
			if p := modelTable(t, r, "parent"); !p.StructureProven() {
				t.Fatalf("parent marked (%q): only child holds the nameless constraint", p.Note)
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

// The previous behaviour, pinned: with no DROP, the symbol-less forms are
// reduced exactly as before this change — including the mis-reduction (the
// uniqueness is lost and the index is plain), which stays deliberately. The
// table is proven, so the duplicate index on pid is reported, and nothing else.
// This is the output the head before the change gave, captured through the
// same entry point.
func TestDrop_NamelessConstraintWithoutADropIsReducedAsBefore(t *testing.T) {
	for _, add := range []string{
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY (`pid`);\n",
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE KEY `uq_pid` (`pid`);\n",
		"ALTER TABLE `child` ADD CONSTRAINT UNIQUE INDEX (`pid`);\n",
	} {
		t.Run(strings.TrimSpace(add), func(t *testing.T) {
			r := configuredAudit(t, "mysql", map[string]string{"V1__init.sql": namelessInit + add})
			tb := modelTable(t, r, "child")
			if !tb.StructureProven() || tb.Note != "" || len(tb.Unreduced) != 0 {
				t.Fatalf("child proven=%v note=%q unreduced=%+v, want proven as before", tb.StructureProven(), tb.Note, tb.Unreduced)
			}
			if strings.Join(tb.PrimaryKey, ",") != "id" || len(tb.ForeignKeys) != 1 ||
				strings.Join(indexColumnSets(tb), ";") != "pid;pid" {
				t.Fatalf("child pk=%v fks=%d indexes=%v, want pk=id, one foreign key, indexes [pid pid] (the mis-reduction, unchanged)",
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
		})
	}
}

// Captured on the head before this change (986ffc9) through configuredAudit.
const (
	wantNamelessNoDropSurface = "db-duplicate-index,db-no-timestamps,db-no-timestamps"
	wantNamelessNoDropNote    = ""
)
