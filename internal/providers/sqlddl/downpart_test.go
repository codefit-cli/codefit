package sqlddl_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// MIGRATION DOWN PARTS (ADR 0093).
//
// These tests drive the real ParseSchema. They lock three things: a recognized
// down part is not applied and is COUNTED (census) and RECORDED (DownParts); a
// form that is not EXACTLY a recognized one is applied as before (the negative
// fixtures, the dangerous direction — a skip wider than the down part removes
// real schema from the audit); and the census of conventions, each with its
// verdict and the reason for it.

// parseSources parses (path, content) pairs in the given order.
func parseSources(t *testing.T, pairs ...[2]string) *db.Schema {
	t.Helper()
	srcs := make([]providers.SourceFile, 0, len(pairs))
	for _, p := range pairs {
		srcs = append(srcs, providers.SourceFile{Path: p[0], Content: []byte(p[1])})
	}
	s, err := sqlddl.New().ParseSchema(srcs)
	if err != nil {
		t.Fatalf("ParseSchema: %v", err)
	}
	return s
}

func hasTable(s *db.Schema, name string) bool {
	for _, tb := range s.Tables {
		if tb.Name == name {
			return true
		}
	}
	return false
}

func sortedTables(s *db.Schema) string {
	var out []string
	for _, tb := range s.Tables {
		out = append(out, tb.Name)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

const (
	pairUp   = "CREATE TABLE pair_parent (id INT PRIMARY KEY);\nCREATE TABLE pair_child (id INT PRIMARY KEY, parent_id INT REFERENCES pair_parent(id));\n"
	pairDown = "DROP TABLE pair_child;\nDROP TABLE pair_parent;\n"
)

// TestDownPart_SectionIsCountedAndRecorded: the down section's statements are
// in the census as Total and accounted as not-applied, and the section is
// recorded with its marker line, form and statement count.
func TestDownPart_SectionIsCountedAndRecorded(t *testing.T) {
	const file = "migrations/00001_pair.sql"
	s := parseSources(t, [2]string{file, "-- +goose Up\n" + pairUp + "-- +goose Down\n" + pairDown})

	if got := sortedTables(s); got != "pair_child,pair_parent" {
		t.Fatalf("tables = %q, want both up tables", got)
	}
	c := s.Sources[file]
	if c.Total != 4 || c.Accounted[db.OutcomeNotAppliedDownPart] != 2 || c.Unaccounted() != 2 {
		t.Fatalf("census = %+v, want Total 4 with 2 not-applied down statements", c)
	}
	want := []db.DownPart{{Pos: db.Pos{File: file, Line: 4}, Form: db.DownFormGoose, Statements: 2}}
	if !equalDownParts(s.DownParts, want) {
		t.Fatalf("DownParts = %+v, want %+v", s.DownParts, want)
	}
}

// TestDownPart_FileIsCountedAndRecorded: a down file is split and counted but
// none of it is applied; a comment-only down file is still RECORDED (it was
// skipped as a down part) with zero statements.
func TestDownPart_FileIsCountedAndRecorded(t *testing.T) {
	s := parseSources(t,
		[2]string{"migrations/1_pair.up.sql", pairUp},
		[2]string{"migrations/1_pair.down.sql", pairDown},
		[2]string{"migrations/2_note.down.sql", "-- nothing to undo\n"},
	)
	if got := sortedTables(s); got != "pair_child,pair_parent" {
		t.Fatalf("tables = %q, want both up tables", got)
	}
	c := s.Sources["migrations/1_pair.down.sql"]
	if c.Total != 2 || c.Accounted[db.OutcomeNotAppliedDownPart] != 2 {
		t.Fatalf("down-file census = %+v, want Total 2 all not-applied", c)
	}
	want := []db.DownPart{
		{Pos: db.Pos{File: "migrations/1_pair.down.sql"}, WholeFile: true, Form: db.DownFormDotDownSQL, Statements: 2},
		{Pos: db.Pos{File: "migrations/2_note.down.sql"}, WholeFile: true, Form: db.DownFormDotDownSQL, Statements: 0},
	}
	if !equalDownParts(s.DownParts, want) {
		t.Fatalf("DownParts = %+v, want %+v", s.DownParts, want)
	}
}

// TestDownPart_GolangMigratePairDoesNotDependOnOrder is S12 point 5: the pair
// is right BY DESIGN. Before ADR 0093 it was right only because the reader's
// alphabetical order puts `.down.sql` before `.up.sql`; handed the other way
// round, the down file dropped every table the up file created.
func TestDownPart_GolangMigratePairDoesNotDependOnOrder(t *testing.T) {
	up := [2]string{"migrations/1_pair.up.sql", pairUp}
	down := [2]string{"migrations/1_pair.down.sql", pairDown}
	for name, order := range map[string][][2]string{"down first": {down, up}, "up first": {up, down}} {
		s := parseSources(t, order...)
		if got := sortedTables(s); got != "pair_child,pair_parent" {
			t.Fatalf("%s: tables = %q, want both up tables", name, got)
		}
	}
}

// markerFile wraps one candidate marker line between two tables: keep_before is
// always applied; after_marker is applied only if the line is NOT a recognized
// down marker.
func markerFile(marker string) string {
	return "CREATE TABLE keep_before (id INT PRIMARY KEY);\n" + marker + "\nCREATE TABLE after_marker (id INT PRIMARY KEY);\n"
}

// TestDownPart_MarkerGrammar enumerates each tool's marker as its own source
// defines it (ADR 0093 cites every URL), next to the near-misses that must NOT
// open a down section. A negative case is the load-bearing half: a skip wider
// than the down part silently removes real schema from the audit.
func TestDownPart_MarkerGrammar(t *testing.T) {
	cases := []struct {
		marker string
		form   db.DownForm // "" = must be applied, not a down marker
		why    string
		// afterUp puts node-pg-migrate's whole-line up marker on the first line
		// of the file: that tool's down marker is honoured only after one.
		afterUp bool
	}{
		// goose: column 0, "+goose" removed, rest EqualFold "Down".
		{"-- +goose Down", db.DownFormGoose, "goose's documented annotation", false},
		{"-- +goose down", db.DownFormGoose, "goose compares with strings.EqualFold", false},
		{"--+goose Down", db.DownFormGoose, "goose removes every -- and trims", false},
		{"-- +goose Down\r", db.DownFormGoose, "a CRLF file", false},
		{"  -- +goose Down", "", "goose rejects an annotation with leading whitespace", false},
		{"-- +goose Down now", "", "goose's command would be \"Down now\", not Down", false},
		{"-- goose Down", "", "no +goose token", false},
		// dbmate: ^--\s*migrate:down(\s*$|\s+\S+), case-sensitive.
		{"-- migrate:down", db.DownFormDbmate, "dbmate's documented marker", false},
		{"--migrate:down", db.DownFormDbmate, `dbmate allows \s* after --`, false},
		{"-- migrate:down transaction:false", db.DownFormDbmate, "dbmate options after the marker", false},
		{" -- migrate:down", "", "dbmate anchors -- at column 0", false},
		{"-- migrate:downgrade", "", "dbmate requires whitespace or end of line after the marker", false},
		{"-- Migrate:Down", "", "dbmate's expression is case-sensitive", false},
		// sql-migrate: HasPrefix "-- +migrate ", first field exactly "Down".
		{"-- +migrate Down", db.DownFormSQLMigrate, "sql-migrate's documented directive", false},
		{"-- +migrate Down notransaction", db.DownFormSQLMigrate, "sql-migrate options are further fields", false},
		{"-- +migrate down", "", "sql-migrate compares case-sensitively", false},
		{"--  +migrate Down", "", "sql-migrate's prefix has exactly one space", false},
		{"-- +migrateDown", "", "no space after the prefix", false},
		// node-pg-migrate, NARROWED (ADR 0093): the whole line is the marker the
		// tool's template writes, and a down marker counts only after this
		// tool's up marker earlier in the same file.
		{"-- Down Migration", db.DownFormNodePgMigrate, "node-pg-migrate's template marker after its up marker", true},
		{"-- down migration", db.DownFormNodePgMigrate, "node-pg-migrate's expression is case-insensitive", true},
		{"  -- Down Migration", db.DownFormNodePgMigrate, `node-pg-migrate allows ^\s* before --`, true},
		{"---- Down Migration", db.DownFormNodePgMigrate, "node-pg-migrate allows dashes after --", true},
		{"--\tdown\tmigration", db.DownFormNodePgMigrate, "horizontal whitespace around the direction word", true},
		{"-- Down Migration  ", db.DownFormNodePgMigrate, "trailing horizontal whitespace", true},
		{"-- Down Migration", "", "no node-pg-migrate up marker earlier in the file", false},
		{"--\tdown\tmigration", "", "no node-pg-migrate up marker earlier in the file", false},
		{"-- Down migration is not supported: this migration is irreversible.", "", "prose after the marker words", true},
		{"-- Down migrations live in a separate folder.", "", "prose after the marker words", true},
		{"-- DOWN MIGRATION: none", "", "text after the marker words", true},
		{"-- Down Migration extra", "", "anything after `migration` on the line", true},
		{"-- Downgrade migration", "", "node-pg-migrate requires whitespace after the direction word", true},
		{"-- the down migration lives elsewhere", "", "only spaces or dashes may separate -- and the direction", true},
		// tern: the literal separator.
		{"---- create above / drop below ----", db.DownFormTern, "tern's separator", false},
		{"  ---- create above / drop below ----", "", "codefit honours tern's separator only at the start of a line", false},
		{"-- create above / drop below", "", "not tern's separator", false},
		// Liquibase formatted SQL: rollback lines are comments; nothing to skip.
		{"--rollback DROP TABLE keep_before;", "", "a Liquibase rollback is a comment the splitter already discards", false},
		{"-- DOWN", "", "a bare word is no tool's marker", false},
	}
	for _, c := range cases {
		t.Run(strings.TrimSpace(c.marker), func(t *testing.T) {
			const file = "migrations/m.sql"
			src, markerLine := markerFile(c.marker), 2
			if c.afterUp {
				src, markerLine = "-- Up Migration\n"+src, 3
			}
			s := parseSources(t, [2]string{file, src})
			if !hasTable(s, "keep_before") {
				t.Fatalf("keep_before missing — %s", c.why)
			}
			if c.form == "" {
				if !hasTable(s, "after_marker") || len(s.DownParts) != 0 {
					t.Fatalf("%q must NOT open a down section (%s): tables %q, DownParts %+v",
						c.marker, c.why, sortedTables(s), s.DownParts)
				}
				return
			}
			if hasTable(s, "after_marker") {
				t.Fatalf("%q must open a down section (%s), but after_marker was applied", c.marker, c.why)
			}
			want := []db.DownPart{{Pos: db.Pos{File: file, Line: markerLine}, Form: c.form, Statements: 1}}
			if !equalDownParts(s.DownParts, want) {
				t.Fatalf("DownParts = %+v, want %+v", s.DownParts, want)
			}
		})
	}
}

// TestDownPart_MarkerOnlyAtAStatementBoundary: a marker-shaped line that is
// NOT a line comment at a statement boundary is not a marker — inside a string,
// a block comment, a dollar-quoted body, the middle of a statement, or after a
// statement on the same line. Every one of these files is applied whole.
func TestDownPart_MarkerOnlyAtAStatementBoundary(t *testing.T) {
	cases := map[string]string{
		"inside a string":                    "INSERT INTO keep_before (id) VALUES ('\n-- +goose Down\n');\n",
		"inside a block comment":             "/*\n-- migrate:down\n*/\n",
		"inside a dollar-quoted body":        "CREATE FUNCTION f_probe() RETURNS void AS $$\n-- +migrate Down\nBEGIN\nEND;\n$$ LANGUAGE plpgsql;\n",
		"in the middle of a statement":       "CREATE TABLE mid_statement (\n  id INT PRIMARY KEY,\n-- +goose Down\n  label TEXT\n);\n",
		"after a statement on the same line": "CREATE TABLE same_line (id INT PRIMARY KEY); -- Down Migration\n",
	}
	for name, middle := range cases {
		t.Run(name, func(t *testing.T) {
			src := "CREATE TABLE keep_before (id INT PRIMARY KEY);\n" + middle + "CREATE TABLE after_marker (id INT PRIMARY KEY);\n"
			s := parseSources(t, [2]string{"migrations/m.sql", src})
			if !hasTable(s, "after_marker") || len(s.DownParts) != 0 {
				t.Fatalf("a marker %s opened a down section: tables %q, DownParts %+v", name, sortedTables(s), s.DownParts)
			}
		})
	}
}

// TestDownPart_UpMarkerEndsTheSection: a down section ends at the next UP
// marker of the same tool (dbmate files may carry several up/down pairs); the
// statements after it are applied again.
func TestDownPart_UpMarkerEndsTheSection(t *testing.T) {
	src := "-- migrate:up\nCREATE TABLE first_t (id INT PRIMARY KEY);\n-- migrate:down\nDROP TABLE first_t;\n" +
		"-- migrate:up\nCREATE TABLE second_t (id INT PRIMARY KEY);\n-- migrate:down\nDROP TABLE second_t;\n"
	s := parseSources(t, [2]string{"migrations/m.sql", src})
	if got := sortedTables(s); got != "first_t,second_t" {
		t.Fatalf("tables = %q, want first_t,second_t — the up marker after a down section must re-open applying", got)
	}
	want := []db.DownPart{
		{Pos: db.Pos{File: "migrations/m.sql", Line: 3}, Form: db.DownFormDbmate, Statements: 1},
		{Pos: db.Pos{File: "migrations/m.sql", Line: 7}, Form: db.DownFormDbmate, Statements: 1},
	}
	if !equalDownParts(s.DownParts, want) {
		t.Fatalf("DownParts = %+v, want %+v", s.DownParts, want)
	}
}

// TestDownPart_OtherToolsUpMarkerDoesNotEndTheSection: only the SAME tool's up
// marker ends a down section; another tool's is just a comment inside it.
func TestDownPart_OtherToolsUpMarkerDoesNotEndTheSection(t *testing.T) {
	src := "CREATE TABLE keep_before (id INT PRIMARY KEY);\n-- migrate:down\nDROP TABLE keep_before;\n-- +goose Up\nCREATE TABLE still_down (id INT PRIMARY KEY);\n"
	s := parseSources(t, [2]string{"migrations/m.sql", src})
	if got := sortedTables(s); got != "keep_before" {
		t.Fatalf("tables = %q, want keep_before only", got)
	}
}

// TestDownPart_FileNameGrammar enumerates the down-file names next to the
// near-misses that must be applied as before.
func TestDownPart_FileNameGrammar(t *testing.T) {
	cases := []struct {
		name string
		form db.DownForm // "" = applied
		why  string
	}{
		{"1_probe.down.sql", db.DownFormDotDownSQL, "golang-migrate / sqlx"},
		{"20260101000000_probe.down.sql", db.DownFormDotDownSQL, "timestamp version"},
		{"1_probe.down.SQL", db.DownFormDotDownSQL, "the reader selects .sql case-insensitively; golang-migrate accepts any extension"},
		{"down.sql", db.DownFormDieselDownSQL, "diesel's per-migration down file"},
		{"U1__probe.sql", db.DownFormFlywayUndo, "Flyway undo, integer version"},
		{"U0007__probe.sql", db.DownFormFlywayUndo, "leading zeros are an integer"},
		{"shutdown.sql", "", "\"down\" inside a word"},
		{"rundown.sql", "", "\"down\" inside a word"},
		{"probe_down.sql", "", "no .down. direction segment"},
		{"probe.down.sql", "", "no {version}_ prefix: neither golang-migrate nor sqlx reads it as a migration"},
		{"1_probe.DOWN.sql", "", "both tools match the direction word case-sensitively"},
		{"Down.sql", "", "diesel's name is exactly down.sql"},
		{"1_probe.up.sql", "", "an up file"},
		{"up.sql", "", "diesel's up file"},
		{"Users__probe.sql", "", "U followed by letters is not an undo version"},
		{"U__probe.sql", "", "no version"},
		{"U1_probe.sql", "", "Flyway's separator is a double underscore"},
		{"u1__probe.sql", "", "the prefix is matched case-sensitively, like the reader's V"},
		{"U1.1__probe.sql", "", "DECLARED LIMIT: dotted versions, as for V files"},
		{"UNDO1__probe.sql", "", "DECLARED LIMIT: a configured undo prefix other than U"},
		{"V1__probe.sql", "", "a versioned migration"},
		{"R__probe.sql", "", "a Flyway repeatable migration is applied as before"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := "migrations/" + c.name
			s := parseSources(t, [2]string{p, "CREATE TABLE probe_t (id INT PRIMARY KEY);\n"})
			if c.form == "" {
				if !hasTable(s, "probe_t") || len(s.DownParts) != 0 {
					t.Fatalf("%s must be applied (%s): tables %q, DownParts %+v", c.name, c.why, sortedTables(s), s.DownParts)
				}
				return
			}
			want := []db.DownPart{{Pos: db.Pos{File: p}, WholeFile: true, Form: c.form, Statements: 1}}
			if hasTable(s, "probe_t") || !equalDownParts(s.DownParts, want) {
				t.Fatalf("%s must be a down file (%s): tables %q, DownParts %+v", c.name, c.why, sortedTables(s), s.DownParts)
			}
		})
	}
}

// TestDownPart_ConventionCensus is S12 point 6: every down convention of the
// migration tools in scope, with its verdict. "covered" rows prove the up part
// survives; "not covered" rows prove the file is applied as before and say why —
// the declaration COVERAGE.md mirrors.
func TestDownPart_ConventionCensus(t *testing.T) {
	rows := []struct {
		tool, verdict, reason string
		files                 [][2]string
		wantTables            string
	}{
		{"goose", "covered", "-- +goose Down section", [][2]string{{"m/1_a.sql", "-- +goose Up\n" + pairUp + "-- +goose Down\n" + pairDown}}, "pair_child,pair_parent"},
		{"dbmate", "covered", "-- migrate:down section", [][2]string{{"m/1_a.sql", "-- migrate:up\n" + pairUp + "-- migrate:down\n" + pairDown}}, "pair_child,pair_parent"},
		{"sql-migrate", "covered", "-- +migrate Down section", [][2]string{{"m/1_a.sql", "-- +migrate Up\n" + pairUp + "-- +migrate Down\n" + pairDown}}, "pair_child,pair_parent"},
		{"node-pg-migrate", "covered", "-- Down Migration section", [][2]string{{"m/1_a.sql", "-- Up Migration\n" + pairUp + "-- Down Migration\n" + pairDown}}, "pair_child,pair_parent"},
		{"tern", "covered", "---- create above / drop below ---- on its own line", [][2]string{{"m/001_a.sql", pairUp + "---- create above / drop below ----\n" + pairDown}}, "pair_child,pair_parent"},
		{"golang-migrate / sqlx", "covered", "{version}_{title}.down.sql file", [][2]string{{"m/1_a.up.sql", pairUp}, {"m/1_a.down.sql", pairDown}}, "pair_child,pair_parent"},
		{"Flyway", "covered", "U<integer>__ undo file", [][2]string{{"m/V1__a.sql", pairUp}, {"m/U1__a.sql", pairDown}}, "pair_child,pair_parent"},
		{"diesel", "covered", "down.sql in the migration directory", [][2]string{{"m/2026_a/up.sql", pairUp}, {"m/2026_a/down.sql", pairDown}}, "pair_child,pair_parent"},
		{"Liquibase formatted SQL", "nothing to skip", "--rollback lines are comments; the splitter discards them",
			[][2]string{{"m/changelog.sql", "--liquibase formatted sql\n--changeset dev:1\n" + pairUp + "--rollback " + strings.ReplaceAll(strings.TrimSpace(pairDown), "\n", " ") + "\n"}}, "pair_child,pair_parent"},
		{"Flyway", "not covered", "dotted undo version U1.1__ (same limit as V1.1__): applied as before, the down part drops the tables",
			[][2]string{{"m/V1__a.sql", pairUp}, {"m/U1.1__a.sql", pairDown}}, ""},
		{"Flyway", "not covered", "a configured undo prefix other than U: applied as before",
			[][2]string{{"m/V1__a.sql", pairUp}, {"m/UNDO1__a.sql", pairDown}}, ""},
		{"node-pg-migrate", "not covered", "a down marker line with text after `migration`: applied as before",
			[][2]string{{"m/1_a.sql", "-- Up Migration\n" + pairUp + "-- Down Migration: reverses the above\n" + pairDown}}, ""},
		{"node-pg-migrate", "not covered", "a down marker with no up marker earlier in the file: applied as before",
			[][2]string{{"m/1_a.sql", pairUp + "-- Down Migration\n" + pairDown}}, ""},
		{"tern", "not covered", "separator not at the start of its own line (tern splits on it anywhere): applied as before",
			[][2]string{{"m/001_a.sql", pairUp + "  ---- create above / drop below ----\n" + pairDown}}, ""},
	}
	for _, r := range rows {
		t.Run(r.tool+" "+r.verdict+" "+r.reason, func(t *testing.T) {
			s := parseSources(t, r.files...)
			if got := sortedTables(s); got != r.wantTables {
				t.Fatalf("[%s — %s: %s] tables = %q, want %q", r.tool, r.verdict, r.reason, got, r.wantTables)
			}
			if r.verdict != "covered" && len(s.DownParts) != 0 {
				t.Fatalf("[%s — %s] recorded a down part: %+v", r.tool, r.verdict, s.DownParts)
			}
			if r.verdict == "covered" && len(s.DownParts) != 1 {
				t.Fatalf("[%s — covered] DownParts = %+v, want exactly one", r.tool, s.DownParts)
			}
		})
	}
}

// TestDownPart_RepositoryFixturesHaveNoDownPart pins S12 point 4 without reading
// git history: no SQL fixture in this repository carries a down part, so for
// every one of them the parser takes exactly the path it took before ADR 0093 —
// no statement diverted, no record, no new census outcome. (The serialized
// models of the golden fixtures are pinned byte-for-byte by golden_test.go.)
func TestDownPart_RepositoryFixturesHaveNoDownPart(t *testing.T) {
	roots := []string{"testdata", filepath.Join("..", "..", "sensors", "db", "testdata")}
	seen := 0
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".sql") {
				return nil
			}
			content, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			parser := sqlddl.New()
			switch {
			case strings.Contains(filepath.ToSlash(p), "/mysql/"):
				parser = sqlddl.New(sqlddl.WithDialect(sqlddl.MySQL()))
			case strings.Contains(filepath.ToSlash(p), "/tsql/"):
				parser = sqlddl.New(sqlddl.WithDialect(sqlddl.SQLServer()))
			}
			s, err := parser.ParseSchema([]providers.SourceFile{{Path: filepath.ToSlash(p), Content: content}})
			if err != nil {
				return err
			}
			seen++
			if len(s.DownParts) != 0 {
				t.Errorf("%s: recorded down parts %+v", p, s.DownParts)
			}
			for file, c := range s.Sources {
				if c.Accounted[db.OutcomeNotAppliedDownPart] != 0 {
					t.Errorf("%s: census of %s accounts down statements: %+v", p, file, c)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walking %s: %v", root, err)
		}
	}
	// Positive control: the walk must actually have reached the fixtures.
	if seen < 20 {
		t.Fatalf("walked only %d SQL fixtures — the walk is broken, so this test proves nothing", seen)
	}
}

func equalDownParts(got, want []db.DownPart) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestDownPart_MySQLDashDashNeedsWhitespace pins a DECLARED LIMIT: under the
// MySQL dialect "--" opens a comment only when whitespace follows it (MySQL's
// own rule, Dialect.LineComments RequireBoundaryAfter), so a marker spelled
// with "--" directly followed by a non-space — goose's "--+goose Down",
// node-pg-migrate's "---- Down Migration", tern's separator — is statement
// text there, never a comment, and opens no down section. The control row
// shows the same tool's marker with a space IS recognized under MySQL.
func TestDownPart_MySQLDashDashNeedsWhitespace(t *testing.T) {
	mysql := sqlddl.New(sqlddl.WithDialect(sqlddl.MySQL()))
	cases := []struct {
		name, src  string
		recognized bool
	}{
		{"goose --+goose Down", "-- +goose Up\nCREATE TABLE m_goose (id INT PRIMARY KEY);\n--+goose Down\nDROP TABLE m_goose;\n", false},
		{"node-pg-migrate ---- Down Migration", "-- Up Migration\nCREATE TABLE m_np (id INT PRIMARY KEY);\n---- Down Migration\nDROP TABLE m_np;\n", false},
		{"tern separator", "CREATE TABLE m_tern (id INT PRIMARY KEY);\n---- create above / drop below ----\nDROP TABLE m_tern;\n", false},
		{"control: goose -- +goose Down", "-- +goose Up\nCREATE TABLE m_ctl (id INT PRIMARY KEY);\n-- +goose Down\nDROP TABLE m_ctl;\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := mysql.ParseSchema([]providers.SourceFile{{Path: "migrations/m.sql", Content: []byte(c.src)}})
			if err != nil {
				t.Fatalf("ParseSchema: %v", err)
			}
			t.Logf("tables=%q downParts=%+v census=%+v", sortedTables(s), s.DownParts, s.Sources["migrations/m.sql"])
			if got := len(s.DownParts) == 1; got != c.recognized {
				t.Fatalf("recognized=%v, want %v: DownParts %+v", got, c.recognized, s.DownParts)
			}
		})
	}
}
