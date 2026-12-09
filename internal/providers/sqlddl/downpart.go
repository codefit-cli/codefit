package sqlddl

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// DOWN PARTS (ADR 0093).
//
// Every mainstream migration tool keeps a down part beside the up part, and the
// down part reverses it: it drops what the up part created. This reducer replays
// statements in order, so applying a down part removes from the model the very
// schema the up part declares — the scan comes back empty and the file is
// reported as unread. The reconstructed schema is therefore the result of the UP
// parts only, and the down part is recognized here and NOT applied.
//
// WHY HERE, IN THE PROVIDER. The sensor selects and orders source files; this
// package owns every lexical fact about SQL — split is the sole owner of quote
// and comment knowledge. A down SECTION is marked by a line comment, and the
// marker must never be honoured inside a string, a block comment or a
// dollar-quoted body; only the tokenizer knows where those are. A down FILE is
// recognized here too, so that its statements are still split and COUNTED in
// the statement census (ADR 0068) as deliberately not applied — a file the
// sensor dropped before parsing would be accounted for nowhere. Keeping both in
// one place also means `codefit init`, which resolves and parses a directory
// through the same reader and parser, can never disagree with a scan about it.
//
// THE RULE EVERY MATCHER BELOW OBEYS: a form is recognized only as its tool
// documents it — the grammar was read from each tool's own source or
// documentation, and the URL is cited beside each matcher. Anything that does
// not match one of them EXACTLY is applied as before. A skip is never silent: it
// is recorded on db.Schema.DownParts and counted under
// db.OutcomeNotAppliedDownPart, and the sensor declares it in the scan note.

// golangMigrateDown matches a golang-migrate / sqlx down file:
// `{version}_{title}.down.{extension}`.
//
// golang-migrate: `^([0-9]+)_(.*)\.(down|up)\.(.*)$`
// (https://github.com/golang-migrate/migrate/blob/master/source/parse.go,
// https://github.com/golang-migrate/migrate/blob/master/MIGRATIONS.md).
// sqlx: `<version>_<description>` with the reversible suffix `.down.sql`
// (https://github.com/launchbadge/sqlx/blob/main/sqlx-core/src/migrate/migration_type.rs).
//
// The extension is matched case-insensitively because the reader selects
// `.sql` files case-insensitively and golang-migrate accepts any extension; the
// `down` direction word is matched exactly, as both tools do.
var golangMigrateDown = regexp.MustCompile(`^[0-9]+_.*\.down\.(?i:sql)$`)

// flywayUndo matches a Flyway undo file, `U<version>__<description>.sql`
// (https://documentation.red-gate.com/fd/flyway-undo-sql-migration-prefix-setting-277579046.html:
// default prefix "U", example `U1.1__My_description.sql`).
//
// DECLARED LIMIT — the version is the SAME integer grammar the sensor's reader
// accepts for `V` files (sensors/db flywayVersion, `^V(\d+)__`): a dotted
// version (`U1.1__`) is NOT recognized, exactly as `V1.1__` is not versioned,
// and a project that configured a different undo prefix or separator is not
// recognized either. Such a file is applied as before.
var flywayUndo = regexp.MustCompile(`^U(\d+)__`)

// downFileForm reports whether a source is a down part by NAME, and which form.
// p is the slash-separated source path the sensor hands the parser.
func downFileForm(p string) (db.DownForm, bool) {
	base := path.Base(p)
	switch {
	case golangMigrateDown.MatchString(base):
		return db.DownFormDotDownSQL, true
	case base == "down.sql":
		// diesel: `migrations/<timestamp>_<name>/up.sql` and `down.sql`
		// (https://diesel.rs/guides/getting-started — "Each migration consists
		// of an up.sql file to apply the changes and a down.sql file to revert
		// them"). Exact, case-sensitive name.
		return db.DownFormDieselDownSQL, true
	}
	if m := flywayUndo.FindStringSubmatch(base); m != nil {
		// Same acceptance test as the reader's V grammar: a version that does
		// not fit an int is not a version.
		if _, err := strconv.Atoi(m[1]); err == nil {
			return db.DownFormFlywayUndo, true
		}
	}
	return "", false
}

// sectionMarker is what a line comment at a statement boundary says about down
// sections: nothing, the start of a down section of form, or an up marker of
// form's tool (which ends that tool's down section).
type sectionMarker struct {
	form db.DownForm
	up   bool
}

// dbmateDown / dbmateUp are dbmate's own expressions, verbatim minus the (?m)
// flag, which is unnecessary on a single line
// (https://github.com/amacneil/dbmate/blob/main/pkg/dbmate/migration.go):
// `(?m)^--\s*migrate:up(\s*$|\s+\S+)` / `(?m)^--\s*migrate:down(\s*$|\s+\S+)`.
// Case-sensitive, `--` at column 0.
var (
	dbmateDown = regexp.MustCompile(`^--\s*migrate:down(\s*$|\s+\S+)`)
	dbmateUp   = regexp.MustCompile(`^--\s*migrate:up(\s*$|\s+\S+)`)
)

// nodePgMigrateDown / nodePgMigrateUp recognize node-pg-migrate's SQL-file
// markers in a deliberately NARROWED form. The tool's own expression, with
// flags "im" (https://github.com/salsita/node-pg-migrate/blob/main/src/sqlMigration.ts),
// is `^\s*--(?:[^\S\r\n]|-)*${direction}[^\S\r\n]+migration` — a PREFIX
// match. Applied to every .sql file of every project, that prefix also matches
// ordinary prose ("-- Down migration is not supported: …"), and the rest of an
// UP file was then silently skipped. Closing that blindness outranks covering
// every spelling the tool accepts (ADR 0093), so codefit honours only:
//
//   - the WHOLE line as the marker the tool's template writes: "--", the tool's
//     optional run of horizontal whitespace or dashes, the direction word,
//     horizontal whitespace, "migration", optional trailing horizontal
//     whitespace, end of line — case-insensitive, as the tool is; and
//   - a DOWN marker only after this tool's UP marker appeared earlier in the
//     same file (downNeedsEarlierUp; split tracks it).
//
// DECLARED LIMIT — a marker line with anything after "migration", or a down
// marker with no up marker before it, is applied as before.
var (
	nodePgMigrateDown = regexp.MustCompile(`(?i)^--(?:[^\S\r\n]|-)*down[^\S\r\n]+migration[^\S\r\n]*$`)
	nodePgMigrateUp   = regexp.MustCompile(`(?i)^--(?:[^\S\r\n]|-)*up[^\S\r\n]+migration[^\S\r\n]*$`)
)

// downNeedsEarlierUp reports whether a down marker of form opens a section only
// when the same tool's up marker appeared earlier in the same file. Only
// node-pg-migrate needs it: its marker is plain words a person can also write
// as prose, while every other tool's marker carries a token no prose uses
// (+goose, migrate:, +migrate, tern's separator).
func downNeedsEarlierUp(form db.DownForm) bool {
	return form == db.DownFormNodePgMigrate
}

// ternSeparator is tern's split string
// (https://github.com/jackc/tern/blob/master/migrate/migrate.go:
// `strings.SplitN(string(body), "---- create above / drop below ----", 2)`).
//
// DECLARED LIMIT — tern splits on the string ANYWHERE in the body; codefit
// honours it only as a line comment that starts a line at a statement
// boundary, the only place it can appear without also being part of a
// statement. Elsewhere the file is applied as before.
const ternSeparator = "---- create above / drop below ----"

// sqlMigratePrefix is sql-migrate's directive prefix
// (https://github.com/rubenv/sql-migrate/blob/master/sqlparse/sqlparse.go:
// `sqlCmdPrefix = "-- +migrate "`, matched with strings.HasPrefix on the raw
// line, then `strings.Fields` and a case-sensitive "Up" / "Down").
const sqlMigratePrefix = "-- +migrate "

// matchSectionMarker classifies one line comment that sits at a statement
// boundary. comment runs from the comment opener to the end of its line (no
// newline); column0 is true when the comment opener is the first byte of the
// line, leadingBlank when only spaces or tabs precede it.
//
// It returns ok=false for every comment that is not EXACTLY a recognized
// marker, and that direction is the safe one: an unrecognized marker leaves
// the file applied as before.
func matchSectionMarker(comment string, column0, leadingBlank bool) (sectionMarker, bool) {
	comment = strings.TrimRight(comment, "\r")
	if column0 {
		// goose (https://github.com/pressly/goose/blob/master/internal/sqlparser/parser.go):
		// a line that starts with "--" and contains "+goose" is an annotation;
		// leading whitespace is rejected; the command is what remains after
		// removing every "--" and the first "+goose", trimmed, compared with
		// strings.EqualFold.
		if strings.HasPrefix(comment, "--") && strings.Contains(comment, "+goose") {
			cmd := strings.ReplaceAll(comment, "--", "")
			cmd = strings.TrimSpace(strings.Replace(cmd, "+goose", "", 1))
			switch {
			case strings.EqualFold(cmd, "Down"):
				return sectionMarker{form: db.DownFormGoose}, true
			case strings.EqualFold(cmd, "Up"):
				return sectionMarker{form: db.DownFormGoose, up: true}, true
			}
			return sectionMarker{}, false
		}
		switch {
		case dbmateDown.MatchString(comment):
			return sectionMarker{form: db.DownFormDbmate}, true
		case dbmateUp.MatchString(comment):
			return sectionMarker{form: db.DownFormDbmate, up: true}, true
		}
		if strings.HasPrefix(comment, sqlMigratePrefix) {
			if f := strings.Fields(comment[len(sqlMigratePrefix):]); len(f) > 0 {
				switch f[0] {
				case "Down":
					return sectionMarker{form: db.DownFormSQLMigrate}, true
				case "Up":
					return sectionMarker{form: db.DownFormSQLMigrate, up: true}, true
				}
			}
			return sectionMarker{}, false
		}
		if strings.HasPrefix(comment, ternSeparator) {
			return sectionMarker{form: db.DownFormTern}, true
		}
	}
	if column0 || leadingBlank {
		switch {
		case nodePgMigrateDown.MatchString(comment):
			return sectionMarker{form: db.DownFormNodePgMigrate}, true
		case nodePgMigrateUp.MatchString(comment):
			return sectionMarker{form: db.DownFormNodePgMigrate, up: true}, true
		}
	}
	return sectionMarker{}, false
}

// lineCommentPosition reports, for a comment opener at s[i], whether it is the
// first byte of its line and whether only spaces or tabs precede it on the line.
// A line starts after a line feed or a carriage return, whatever the file's
// line-ending convention (ADR 0099).
func lineCommentPosition(s string, i int) (column0, leadingBlank bool) {
	start := strings.LastIndexAny(s[:i], "\r\n") + 1
	if start == i {
		return true, true
	}
	return false, strings.Trim(s[start:i], " \t") == ""
}

// skipDownStatement records that one statement of file belongs to a down part
// and was deliberately not applied: one census count, accounted under
// OutcomeNotAppliedDownPart, and one more statement on the matching DownPart.
// line is the down marker's line for a section, 0 for a whole file.
func (b *builder) skipDownStatement(file string, form db.DownForm, line int, wholeFile bool) {
	b.countStatement(file)
	b.account(file, db.OutcomeNotAppliedDownPart)
	b.downPart(file, form, line, wholeFile).Statements++
}

// downPart returns the DownPart for (file, line), appending it in encounter
// order the first time — so the record order is source order, deterministic.
func (b *builder) downPart(file string, form db.DownForm, line int, wholeFile bool) *db.DownPart {
	if n := len(b.downParts); n > 0 {
		last := &b.downParts[n-1]
		if last.Pos.File == file && last.Pos.Line == line {
			return last
		}
	}
	b.downParts = append(b.downParts, db.DownPart{Pos: db.Pos{File: file, Line: line}, WholeFile: wholeFile, Form: form})
	return &b.downParts[len(b.downParts)-1]
}
