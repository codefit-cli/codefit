package db_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	auditctx "github.com/codefit-cli/codefit/internal/core/context"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S12, ADR 0093).
//
// Every mainstream migration tool keeps a DOWN part next to the up part: a
// section of the same file (goose, dbmate, sql-migrate, node-pg-migrate, tern)
// or a sibling file (golang-migrate and sqlx `.down.sql`, diesel `down.sql`,
// Flyway undo `U<version>__`). The down part reverses the up part — it drops
// what the up part created.
//
// The sensor had no notion of it. It replayed EVERY statement of every .sql file
// in one pass, so a goose migration created its tables and then dropped them:
// the final model was empty, the scan was not measured, and the note said
// "codefit read NOTHING … recognized nothing in it at all" about a file whose
// every statement had been parsed. golang-migrate pairs came out right only
// because `N_x.down.sql` sorts before `N_x.up.sql`.
//
// Every test here drives the REAL sensor with the REAL SQL parser over a real
// temp project, one layout per project, configured the way a user would
// (schema_paths: [migrations]). The identifiers are invented.

// ledgerUp creates one table WITHOUT a primary key (DB-050 must affirm it) that
// holds a foreign key with no covering index (DB-001 must route it to a
// db-fk-no-index surface item). A test that sees neither did not audit the up
// part.
const ledgerUp = `CREATE TABLE ledger_owner (id INT PRIMARY KEY, label TEXT);
CREATE TABLE ledger_entry (entry_ref INT, owner_id INT REFERENCES ledger_owner(id), amount INT);
`

// ledgerDown reverses ledgerUp, exactly as a down part does.
const ledgerDown = `DROP TABLE ledger_entry;
DROP TABLE ledger_owner;
`

// downProject writes files (name -> content) into <root>/<dir> and configures
// dir as the single schema path.
func downProject(t *testing.T, dir string, files map[string]string) auditctx.AuditContext {
	t.Helper()
	root := t.TempDir()
	dst := filepath.Join(root, filepath.FromSlash(dir))
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return writeCfg(t, root, []string{dir})
}

func auditDown(t *testing.T, ctx auditctx.AuditContext) sdb.Result {
	t.Helper()
	res, err := sdb.New(sqlddl.New()).Audit(ctx)
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	return res
}

func tableNames(r sdb.Result) []string {
	if r.Schema == nil {
		return nil
	}
	var out []string
	for _, tb := range r.Schema.Tables {
		out = append(out, tb.Name)
	}
	sort.Strings(out)
	return out
}

// downLayouts are the layouts S12 names, plus the three further conventions
// whose grammar was verified from a primary source (see ADR 0093 for each URL).
// declared is what the down-part sentence must name for the layout: a file, or a
// file:line marker position.
var downLayouts = []struct {
	name     string
	dir      string
	files    map[string]string
	declared []string
}{
	{
		name: "goose single file",
		dir:  "migrations",
		files: map[string]string{
			"00001_create_ledger.sql": "-- +goose Up\n" + ledgerUp + "\n-- +goose Down\n" + ledgerDown,
		},
		declared: []string{"migrations/00001_create_ledger.sql:5"},
	},
	{
		name: "dbmate single file",
		dir:  "migrations",
		files: map[string]string{
			"20260101000000_create_ledger.sql": "-- migrate:up\n" + ledgerUp + "\n-- migrate:down\n" + ledgerDown,
		},
		declared: []string{"migrations/20260101000000_create_ledger.sql:5"},
	},
	{
		name: "sql-migrate single file",
		dir:  "migrations",
		files: map[string]string{
			"1_create_ledger.sql": "-- +migrate Up\n" + ledgerUp + "\n-- +migrate Down\n" + ledgerDown,
		},
		declared: []string{"migrations/1_create_ledger.sql:5"},
	},
	{
		name: "node-pg-migrate SQL file",
		dir:  "migrations",
		files: map[string]string{
			"1700000000000_create-ledger.sql": "-- Up Migration\n" + ledgerUp + "\n-- Down Migration\n" + ledgerDown,
		},
		declared: []string{"migrations/1700000000000_create-ledger.sql:5"},
	},
	{
		name: "tern single file",
		dir:  "migrations",
		files: map[string]string{
			"001_create_ledger.sql": ledgerUp + "\n---- create above / drop below ----\n" + ledgerDown,
		},
		declared: []string{"migrations/001_create_ledger.sql:4"},
	},
	{
		name: "Flyway versioned plus undo",
		dir:  "migrations",
		files: map[string]string{
			"V1__create_ledger.sql": ledgerUp,
			"U1__create_ledger.sql": ledgerDown,
		},
		declared: []string{"migrations/U1__create_ledger.sql"},
	},
	{
		name: "golang-migrate pair",
		dir:  "migrations",
		files: map[string]string{
			"1_create_ledger.up.sql":   ledgerUp,
			"1_create_ledger.down.sql": ledgerDown,
		},
		declared: []string{"migrations/1_create_ledger.down.sql"},
	},
	{
		name: "diesel migration directory",
		dir:  "migrations/2026-01-01-000000_create_ledger",
		files: map[string]string{
			"up.sql":   ledgerUp,
			"down.sql": ledgerDown,
		},
		declared: []string{"migrations/2026-01-01-000000_create_ledger/down.sql"},
	},
}

// TestDownParts_UpPartIsAuditedAndDownPartIsDeclared is S12 points 1, 2, 3 and
// 5 through the real sensor: for every recognized layout the up part reaches the
// rules (tables, a DB-050 finding, a DB-001 surface item), the down part does
// not undo it, nothing is reported as read-nothing, and the skip is DECLARED in
// the note with the file (or the marker's file:line) that was not applied.
func TestDownParts_UpPartIsAuditedAndDownPartIsDeclared(t *testing.T) {
	for _, layout := range downLayouts {
		t.Run(layout.name, func(t *testing.T) {
			res := auditDown(t, downProject(t, layout.dir, layout.files))
			t.Logf("note: %s", res.Note)

			if !res.Measured {
				t.Fatalf("Measured=false — the up part never reached the rules; note: %q", res.Note)
			}
			if got, want := strings.Join(tableNames(res), ","), "ledger_entry,ledger_owner"; got != want {
				t.Fatalf("tables = %q, want %q — the down part was applied over the up part", got, want)
			}
			var db050, db001 int
			for _, f := range res.Res.Findings {
				if f.ID == "DB-050" && strings.Contains(f.Description, "ledger_entry") {
					db050++
				}
			}
			for _, s := range res.Res.Surface {
				if s.Category == string(surface.CategoryDBFKNoIndex) {
					db001++
				}
			}
			if db050 != 1 || db001 != 1 {
				t.Fatalf("DB-050 findings on ledger_entry = %d, DB-001 surface items = %d; want 1 and 1", db050, db001)
			}
			if strings.Contains(res.Note, "read NOTHING") || strings.Contains(res.Note, "recognized nothing") {
				t.Fatalf("a down part was reported as unread: %q", res.Note)
			}
			if !strings.Contains(res.Note, "did NOT apply") {
				t.Fatalf("the skip is silent — the note does not declare the down part: %q", res.Note)
			}
			for _, d := range layout.declared {
				// Exactly once: in the down-part sentence, and in no unread
				// sentence beside it — a down file is declared, never also
				// listed as a file that contributed nothing.
				if n := strings.Count(res.Note, d); n != 1 {
					t.Fatalf("the note names %q %d time(s), want exactly 1 (as a down part): %q", d, n, res.Note)
				}
			}
		})
	}
}

// TestDownParts_UpOnlyControlHasNoDeclaration is the control: the same up part
// with no down part anywhere audits the same way and its note stays EMPTY — the
// down-part sentence never appears where nothing was skipped.
func TestDownParts_UpOnlyControlHasNoDeclaration(t *testing.T) {
	res := auditDown(t, downProject(t, "migrations", map[string]string{"V1__create_ledger.sql": ledgerUp}))
	if !res.Measured {
		t.Fatalf("Measured=false on an up-only project; note: %q", res.Note)
	}
	if got, want := strings.Join(tableNames(res), ","), "ledger_entry,ledger_owner"; got != want {
		t.Fatalf("tables = %q, want %q", got, want)
	}
	if res.Note != "" {
		t.Fatalf("an up-only project must have an empty note, got %q", res.Note)
	}
	if res.Schema != nil && len(res.Schema.DownParts) != 0 {
		t.Fatalf("an up-only project recorded down parts: %+v", res.Schema.DownParts)
	}
}

// TestDownParts_OnlyDownFilesIsNotMeasuredAndStillDeclared: a schema path whose
// only files are down parts contributes nothing to the model, so the scan is not
// a measurement — and the note must still say WHY (the files were down parts),
// never come back empty and never call them unread.
func TestDownParts_OnlyDownFilesIsNotMeasuredAndStillDeclared(t *testing.T) {
	res := auditDown(t, downProject(t, "migrations", map[string]string{
		"1_create_ledger.down.sql": ledgerDown,
		"U2__drop_more.sql":        "DROP TABLE ledger_extra;\n",
	}))
	if res.Measured {
		t.Fatalf("Measured=true over a path that holds only down parts")
	}
	if strings.Contains(res.Note, "read NOTHING") {
		t.Fatalf("down files reported as unread: %q", res.Note)
	}
	if !strings.Contains(res.Note, "did NOT apply") {
		t.Fatalf("note does not declare the down parts: %q", res.Note)
	}
	for _, want := range []string{"migrations/1_create_ledger.down.sql", "migrations/U2__drop_more.sql"} {
		if n := strings.Count(res.Note, want); n != 1 {
			t.Fatalf("note names %q %d time(s), want exactly 1 (as a down part): %q", want, n, res.Note)
		}
	}
}

// TestDownParts_UpPartThatAddsNothingIsNotCalledUnread: a goose migration whose
// up part is pure data and whose down part is DDL. Every statement is accounted
// for (data in the up part, a deliberately skipped down part), so the file is
// NOT blind — but it is not "data or permissions" only either. The benign
// reason must say so, and the down part must be declared.
func TestDownParts_UpPartThatAddsNothingIsNotCalledUnread(t *testing.T) {
	res := auditDown(t, downProject(t, "migrations", map[string]string{
		"00001_create_ledger.sql": "-- +goose Up\n" + ledgerUp + "-- +goose Down\n" + ledgerDown,
		"00002_seed_ledger.sql":   "-- +goose Up\nINSERT INTO ledger_owner (id, label) VALUES (1, 'a');\n-- +goose Down\nALTER TABLE ledger_owner DROP COLUMN label;\n",
	}))
	if !res.Measured {
		t.Fatalf("Measured=false; note: %q", res.Note)
	}
	if strings.Contains(res.Note, "read NOTHING") {
		t.Fatalf("a fully accounted file was reported as unread: %q", res.Note)
	}
	if strings.Contains(res.Note, "every statement in them is data or permissions") {
		t.Fatalf("a file with a DDL down part was described as data or permissions only: %q", res.Note)
	}
	if !strings.Contains(res.Note, "migrations/00002_seed_ledger.sql:3") {
		t.Fatalf("the seed file's down section is not declared: %q", res.Note)
	}
}

// accountsProbe is a table without a primary key: DB-050 must affirm it. A
// test that does not see that finding did not audit the statement.
const accountsProbe = "CREATE TABLE accounts_probe (id INT, owner_id INT);\n"

func hasDB050On(r sdb.Result, table string) bool {
	for _, f := range r.Res.Findings {
		if f.ID == "DB-050" && strings.Contains(f.Description, table) {
			return true
		}
	}
	return false
}

// TestDownParts_NodePgMigrateProseIsNotAMarker: node-pg-migrate's own
// expression is a prefix match, so ordinary prose about migrations matched it
// and silently skipped the rest of an UP file. The recognized form is now the
// whole-line marker the tool's template writes, and only after that tool's up
// marker earlier in the same file (ADR 0093). Every file below must audit
// exactly as before: measured, the DB-050 finding present, no down-part
// declaration.
func TestDownParts_NodePgMigrateProseIsNotAMarker(t *testing.T) {
	cases := []struct {
		name, dir, file, comment string
	}{
		{"irreversible note", "db", "V1__init.sql", "-- Down migration is not supported: this migration is irreversible."},
		{"plural prose", "db", "V1__init.sql", "-- Down migrations live in a separate folder."},
		{"upper case with text", "db", "V1__init.sql", "-- DOWN MIGRATION: none"},
		{"tab-separated whole line, no up marker", "db", "V1__init.sql", "--\tdown\tmigration"},
		{"whole line, no up marker", "db", "V1__init.sql", "-- Down Migration"},
		{"golang-migrate up file", "db", "1_init.up.sql", "-- Down migration: see 1_init.down.sql"},
		{"diesel up.sql", "db/2026-01-01-000000_init", "up.sql", "-- Down migration: see down.sql"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := auditDown(t, downProject(t, c.dir, map[string]string{c.file: c.comment + "\n" + accountsProbe}))
			if !res.Measured {
				t.Fatalf("Measured=false — the comment %q opened a down section; note: %q", c.comment, res.Note)
			}
			if !hasDB050On(res, "accounts_probe") {
				t.Fatalf("no DB-050 on accounts_probe — the statement after %q was skipped; note: %q", c.comment, res.Note)
			}
			if strings.Contains(res.Note, "did NOT apply") {
				t.Fatalf("%q was declared as a down part: %q", c.comment, res.Note)
			}
		})
	}
}

// TestDownParts_UpMarkerEndsDownSectionMidStatement: a down part whose last
// statement has no terminator must not swallow the next up part. Inside a down
// section the same tool's up marker ends it even mid-statement: the pending
// text is one down statement, and what follows is up. dbmate documents several
// up/down pairs in one file; the goose row shows the rule is not dbmate-only.
func TestDownParts_UpMarkerEndsDownSectionMidStatement(t *testing.T) {
	cases := []struct {
		name, file, up, down string
	}{
		{"dbmate", "20260101000000_two.sql", "-- migrate:up", "-- migrate:down"},
		{"goose", "00001_two.sql", "-- +goose Up", "-- +goose Down"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := c.up + "\nCREATE TABLE two_first (id INT PRIMARY KEY);\n" +
				c.down + "\nDROP TABLE two_first\n" +
				c.up + "\nCREATE TABLE two_second (id INT);\n" +
				c.down + "\nDROP TABLE two_second;\n"
			res := auditDown(t, downProject(t, "migrations", map[string]string{c.file: src}))
			if got, want := strings.Join(tableNames(res), ","), "two_first,two_second"; got != want {
				t.Fatalf("tables = %q, want %q; note: %q", got, want, res.Note)
			}
			if !hasDB050On(res, "two_second") {
				t.Fatalf("no DB-050 on two_second — the second up part was swallowed by the down section; note: %q", res.Note)
			}
			for _, want := range []string{
				"the down section of 1 migration file(s) — 2 statement(s)",
				"migrations/" + c.file + ":3",
				"migrations/" + c.file + ":7",
			} {
				if !strings.Contains(res.Note, want) {
					t.Fatalf("note lacks %q: %q", want, res.Note)
				}
			}
		})
	}
}

// TestDownParts_DownMarkerMidStatementInUpPartIsNotHonoured is the opposite
// direction, which does NOT change: a down marker in the middle of an up
// statement is not a marker, and the whole statement is applied.
func TestDownParts_DownMarkerMidStatementInUpPartIsNotHonoured(t *testing.T) {
	src := "-- migrate:up\nCREATE TABLE mid_probe (\n  id INT,\n-- migrate:down\n  label TEXT\n);\n"
	res := auditDown(t, downProject(t, "migrations", map[string]string{"20260101000000_mid.sql": src}))
	if got := strings.Join(tableNames(res), ","); got != "mid_probe" {
		t.Fatalf("tables = %q, want mid_probe; note: %q", got, res.Note)
	}
	cols := 0
	for _, tb := range res.Schema.Tables {
		cols = len(tb.Columns)
	}
	if cols != 2 || !hasDB050On(res, "mid_probe") || strings.Contains(res.Note, "did NOT apply") {
		t.Fatalf("columns=%d, DB-050=%v, note=%q — a mid-statement down marker was honoured", cols, hasDB050On(res, "mid_probe"), res.Note)
	}
}
