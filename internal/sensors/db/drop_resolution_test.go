package db_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
	sdb "github.com/codefit-cli/codefit/internal/sensors/db"
)

// THE DEFECT THIS FILE CLOSES (S5, ADR 0094).
//
// The SQL-DDL reader used to drop nothing but columns. A standalone `DROP INDEX`
// fell to the reducer's residual branch and vanished, and every `ALTER TABLE …
// DROP <word>` was read as a column drop with <word> as the column name, so
// `DROP CONSTRAINT x` looked for a column called CONSTRAINT. The reconstructed
// table kept an index, a uniqueness, a primary key or a foreign key the real
// database no longer had, and every rule reasoned over it with no warning.
//
// The property these tests pin: for every table that ends the replay with its
// structure proven, its indexes, primary key, uniques and foreign keys are the
// ones the database would have after running the up parts. When codefit cannot
// guarantee that for a table, the table is marked not proven and the scan says
// so — and no rule opines on it.
//
// Every test drives the REAL sensor over the REAL SQL parser on a temp project
// configured the way a user would (schema_paths: [migrations]). The identifiers
// are invented; the SHAPES are the ones measured on four real PostgreSQL
// migration sets (ADR 0094).

// unresolvedDropReason is the words the note and the table carry for a table
// marked by this task. Spelled here, not read from the core constant, so a
// change to the user-facing sentence is a visible test change.
const unresolvedDropReason = "a DROP of an index or a constraint on this table names an object codefit could not resolve"

// dropAudit writes files into <root>/migrations, configures that directory as
// the single schema path, and audits it with the given dialect.
func dropAudit(t *testing.T, dialect sqlddl.Dialect, files map[string]string) sdb.Result {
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
	ctx := writeCfg(t, root, []string{"migrations"})
	res, err := sdb.New(sqlddl.New(sqlddl.WithDialect(dialect))).Audit(ctx)
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if !res.Measured {
		t.Fatalf("Measured=false; note=%q", res.Note)
	}
	return res
}

func pgDropAudit(t *testing.T, files map[string]string) sdb.Result {
	t.Helper()
	return dropAudit(t, sqlddl.Postgres(), files)
}

func surfaceOfCategory(r sdb.Result, cat surface.Category) []findings.SurfaceItem {
	var out []findings.SurfaceItem
	for _, it := range r.Res.Surface {
		if it.Category == string(cat) {
			out = append(out, it)
		}
	}
	return out
}

func findingsWithID(r sdb.Result, id string) []findings.Finding {
	var out []findings.Finding
	for _, f := range r.Res.Findings {
		if f.ID == id {
			out = append(out, f)
		}
	}
	return out
}

func modelTable(t *testing.T, r sdb.Result, name string) coredb.Table {
	t.Helper()
	for _, tb := range r.Schema.Tables {
		if tb.Name == name {
			return tb
		}
	}
	t.Fatalf("table %q not in the model; have %v", name, tableNames(r))
	return coredb.Table{}
}

func indexColumnSets(tb coredb.Table) []string {
	var out []string
	for _, ix := range tb.Indexes {
		s := strings.Join(ix.Columns, ",")
		if ix.Unique {
			s = "unique:" + s
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Check 1: a dropped index that covered a foreign key now yields the
// missing-index item, and the file that only drops it is not reported unread.
func TestDrop_DroppedIndexThatCoveredAForeignKeyYieldsTheMissingIndexItem(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE owner_acct (id INT PRIMARY KEY);
CREATE TABLE entry_line (id INT PRIMARY KEY, owner_id INT REFERENCES owner_acct(id));
CREATE INDEX entry_line_owner_idx ON entry_line (owner_id);
`,
		"V2__drop_index.sql": "DROP INDEX entry_line_owner_idx;\n",
	})
	if got := surfaceOfCategory(r, surface.CategoryDBFKNoIndex); len(got) != 1 {
		t.Fatalf("db-fk-no-index items = %d, want 1 (the index covering entry_line.owner_id was dropped); surface=%+v", len(got), r.Res.Surface)
	}
	if tb := modelTable(t, r, "entry_line"); !tb.StructureProven() || len(tb.Indexes) != 0 {
		t.Fatalf("entry_line: proven=%v indexes=%v, want proven with no index", tb.StructureProven(), indexColumnSets(tb))
	}
	if strings.Contains(r.Note, "recognized nothing") {
		t.Fatalf("the migration that only drops an index is reported as unread: %q", r.Note)
	}
}

// A file made only of resolved drops leaves no trace in the model — the objects
// it removes are gone — so the floor that declares every configured file that
// contributed nothing names it. The sentence must say what the file did, not
// call its statements "data or permissions".
func TestDrop_AFileOfResolvedDropsIsDeclaredForWhatItDid(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE owner_acct (id INT PRIMARY KEY);
CREATE TABLE entry_line (id INT PRIMARY KEY, owner_id INT REFERENCES owner_acct(id));
CREATE INDEX entry_line_owner_idx ON entry_line (owner_id);
`,
		"V2__drop_index.sql": "DROP INDEX entry_line_owner_idx;\n",
	})
	if strings.Contains(r.Note, "data or permissions") {
		t.Fatalf("a file whose only statement removed an index is described as data or permissions: %q", r.Note)
	}
	if !strings.Contains(r.Note, "remove an index or a constraint codefit resolved by name") ||
		!strings.Contains(r.Note, "V2__drop_index.sql") {
		t.Fatalf("the note does not say the file removed a resolved index or constraint: %q", r.Note)
	}
}

// Check 2: a dropped primary key is gone — DB-050 affirms the table, because the
// database really has no primary key any more — and a dropped unique constraint
// is gone with it.
func TestDrop_DroppedPrimaryKeyAndUniqueAreGone(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE acct (
  id INT,
  email TEXT,
  CONSTRAINT acct_pk PRIMARY KEY (id),
  CONSTRAINT acct_email_uq UNIQUE (email)
);
CREATE UNIQUE INDEX acct_email_ux ON acct (email);
`,
		"V2__drop_keys.sql": `ALTER TABLE acct DROP CONSTRAINT acct_pk;
ALTER TABLE acct DROP CONSTRAINT acct_email_uq;
`,
	})
	tb := modelTable(t, r, "acct")
	if !tb.StructureProven() {
		t.Fatalf("acct marked not proven (%q); both names resolve", tb.Note)
	}
	if len(tb.PrimaryKey) != 0 {
		t.Fatalf("acct primary key = %v, want none (acct_pk was dropped)", tb.PrimaryKey)
	}
	if got := findingsWithID(r, "DB-050"); len(got) != 1 {
		t.Fatalf("DB-050 findings = %d, want 1 (acct has no primary key after the drop)", len(got))
	}
	if got := indexColumnSets(tb); len(got) != 1 || got[0] != "unique:email" {
		t.Fatalf("acct indexes = %v, want only the unique index acct_email_ux", got)
	}
	if got := surfaceOfCategory(r, surface.CategoryDBDupIndex); len(got) != 0 {
		t.Fatalf("db-duplicate-index items = %d, want 0 (the duplicate unique constraint was dropped)", len(got))
	}
}

// Check 3: a drop and re-create of an index in one file yields one index and no
// redundant-index item — the census's seven re-creations on the same leading
// column, in its three spellings.
func TestDrop_DropAndRecreateInOneFileYieldsOneIndex(t *testing.T) {
	const init = `CREATE TABLE item (id INT PRIMARY KEY, sku TEXT, kind TEXT);
CREATE INDEX item_sku_idx ON item (sku);
`
	cases := []struct {
		name, migration string
		want            []string
	}{
		{"same columns", "DROP INDEX item_sku_idx;\nCREATE INDEX item_sku_idx ON item (sku);\n", []string{"sku"}},
		{"wider on the same leading column", "DROP INDEX item_sku_idx;\nCREATE INDEX item_sku_idx ON item (sku, kind);\n", []string{"sku,kind"}},
		{"guarded both ways", "DROP INDEX IF EXISTS item_sku_idx;\nCREATE INDEX IF NOT EXISTS item_sku_idx ON item (sku, kind);\n", []string{"sku,kind"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := pgDropAudit(t, map[string]string{"V1__init.sql": init, "V2__reindex.sql": tc.migration})
			tb := modelTable(t, r, "item")
			if !tb.StructureProven() {
				t.Fatalf("item marked not proven (%q)", tb.Note)
			}
			if got := indexColumnSets(tb); strings.Join(got, ";") != strings.Join(tc.want, ";") {
				t.Fatalf("item indexes = %v, want %v", got, tc.want)
			}
			if n := len(surfaceOfCategory(r, surface.CategoryDBDupIndex)) + len(surfaceOfCategory(r, surface.CategoryDBPrefixRedundantIndex)); n != 0 {
				t.Fatalf("redundant-index items = %d, want 0 (only one index exists)", n)
			}
		})
	}
}

// Check 4: an unresolved drop marks its table, the scan says so, and no rule
// opines on it. The shape is the census's nine: an inline foreign key written
// without a name, dropped by the name PostgreSQL generated for it (which codefit
// does not derive), and re-added right after.
func TestDrop_UnresolvedDropMarksTheTableAndNoRuleOpines(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE parent_doc (id INT PRIMARY KEY);
CREATE TABLE child_doc (
  ref TEXT,
  parent_id INT REFERENCES parent_doc(id)
);
CREATE INDEX child_doc_ref_a ON child_doc (ref);
CREATE INDEX child_doc_ref_b ON child_doc (ref);
`,
		"V2__cascade.sql": `ALTER TABLE child_doc DROP CONSTRAINT IF EXISTS child_doc_parent_id_fkey;
ALTER TABLE child_doc ADD CONSTRAINT child_doc_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES parent_doc(id) ON DELETE CASCADE;
`,
	})
	tb := modelTable(t, r, "child_doc")
	if tb.StructureProven() || !strings.Contains(tb.Note, unresolvedDropReason) {
		t.Fatalf("child_doc proven=%v note=%q, want marked with the unresolved-drop reason", tb.StructureProven(), tb.Note)
	}
	var carried bool
	for _, u := range tb.Unreduced {
		if strings.Contains(u.Text, "DROP CONSTRAINT IF EXISTS child_doc_parent_id_fkey") && u.Pos.File == "migrations/V2__cascade.sql" && u.Pos.Line == 1 {
			carried = true
		}
	}
	if !carried {
		t.Fatalf("child_doc does not carry the drop statement with its position: %+v", tb.Unreduced)
	}
	// No rule opines on child_doc: not DB-050 (it has no key — routed instead),
	// not DB-001 (its foreign keys), not DB-011a (its duplicate indexes).
	if got := findingsWithID(r, "DB-050"); len(got) != 0 {
		t.Fatalf("DB-050 affirmed over a table marked not proven: %+v", got)
	}
	for _, cat := range []surface.Category{surface.CategoryDBFKNoIndex, surface.CategoryDBDupIndex, surface.CategoryDBPrefixRedundantIndex} {
		if got := surfaceOfCategory(r, cat); len(got) != 0 {
			t.Fatalf("%s items = %d over a table marked not proven, want 0: %+v", cat, len(got), got)
		}
	}
	routed := surfaceOfCategory(r, surface.CategoryDBTableStructureUnproven)
	if len(routed) != 1 {
		t.Fatalf("db-table-structure-unproven items = %d, want 1 (child_doc has no primary key)", len(routed))
	}
	if !strings.Contains(r.Note, unresolvedDropReason) || !strings.Contains(r.Note, "child_doc") {
		t.Fatalf("the note does not name the table and the reason: %q", r.Note)
	}
}

// The note's sentence for a table an unresolved DROP marked says what really
// happened on it: not only the absence-based rules abstained, every rule that
// reads an index, a key or a foreign key as present did too — the code×schema
// cross included, so the declared exception that the cross "may still emit
// surface items over these tables" must not be said of them.
func TestDrop_NoteSaysPresenceRulesAndTheCrossAbstainedOnADropMarkedTable(t *testing.T) {
	const presence = "every rule that reads an index, a key or a foreign key as present " +
		"(DB-011a, DB-011b, DB-051 and the code×schema cross DB-010/DB-013)"
	const exception = "does not consult this completeness signal and may still emit surface items over these tables."
	const onlyDropMarked = "It abstains on the tables an unresolved DROP marked."

	only := pgDropAudit(t, map[string]string{
		"V1__init.sql":   "CREATE TABLE ledger (id INT PRIMARY KEY, code TEXT);\n",
		"V2__change.sql": "ALTER TABLE ledger DROP CONSTRAINT ledger_gone;\n",
	})
	if !strings.Contains(only.Note, presence) {
		t.Fatalf("drop-marked table: the note does not say the presence rules abstained: %q", only.Note)
	}
	if strings.Contains(only.Note, exception) {
		t.Fatalf("drop-marked table only: the note still says the cross may emit over it: %q", only.Note)
	}

	// Mixed: one table marked by the drop, one never declared. The exception is
	// true of the second and stays, word for word; it is qualified for the first.
	mixed := pgDropAudit(t, map[string]string{
		"V1__init.sql":   "CREATE TABLE ledger (id INT PRIMARY KEY, code TEXT);\n",
		"V2__change.sql": "ALTER TABLE ledger DROP CONSTRAINT ledger_gone;\nALTER TABLE ghost_tab ADD COLUMN memo TEXT;\n",
	})
	if !strings.Contains(mixed.Note, exception) || !strings.Contains(mixed.Note, onlyDropMarked) {
		t.Fatalf("mixed: the note must keep the exception for the other table and qualify it for the drop-marked one: %q", mixed.Note)
	}
	if strings.Count(mixed.Note, presence) != 1 {
		t.Fatalf("mixed: the presence sentence must be said once, of the drop-marked group only: %q", mixed.Note)
	}
}

// Check 5: an IF EXISTS drop that provably refers to nothing changes nothing.
// The table holds only named constraints, so the name cannot be one it holds
// without codefit having recorded it.
func TestDrop_IfExistsOfANameNothingHoldsChangesNothing(t *testing.T) {
	const init = `CREATE TABLE tag_label (id INT, label TEXT, CONSTRAINT tag_label_pk PRIMARY KEY (id));
CREATE INDEX tag_label_label_idx ON tag_label (label);
`
	with := pgDropAudit(t, map[string]string{
		"V1__init.sql":    init,
		"V2__cleanup.sql": "ALTER TABLE tag_label DROP CONSTRAINT IF EXISTS tag_label_never_made;\n",
	})
	without := pgDropAudit(t, map[string]string{"V1__init.sql": init})
	got, want := modelTable(t, with, "tag_label"), modelTable(t, without, "tag_label")
	if !got.StructureProven() {
		t.Fatalf("tag_label marked not proven (%q) by a drop that refers to nothing", got.Note)
	}
	if strings.Join(indexColumnSets(got), ";") != strings.Join(indexColumnSets(want), ";") ||
		strings.Join(got.PrimaryKey, ",") != strings.Join(want.PrimaryKey, ",") || len(got.Columns) != len(want.Columns) {
		t.Fatalf("tag_label changed: got pk=%v idx=%v cols=%d, want pk=%v idx=%v cols=%d",
			got.PrimaryKey, indexColumnSets(got), len(got.Columns), want.PrimaryKey, indexColumnSets(want), len(want.Columns))
	}
	if strings.Contains(with.Note, "recognized nothing") {
		t.Fatalf("the migration whose only statement provably did nothing is reported as unread: %q", with.Note)
	}
}

// The IF EXISTS exception is narrow: a table holding a constraint written
// without a name could be holding the very constraint the statement names, so
// the drop marks it (the "not in scope" clause of S5: an unknown name is never
// treated as harmless when the table holds unnamed constraints).
func TestDrop_IfExistsOnATableWithAnUnnamedConstraintMarksIt(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql":    "CREATE TABLE tag_note (id INT PRIMARY KEY, body TEXT UNIQUE);\n",
		"V2__cleanup.sql": "ALTER TABLE tag_note DROP CONSTRAINT IF EXISTS tag_note_body_key;\n",
	})
	if tb := modelTable(t, r, "tag_note"); tb.StructureProven() || !strings.Contains(tb.Note, unresolvedDropReason) {
		t.Fatalf("tag_note proven=%v note=%q, want marked: the name may be the unnamed unique's", tb.StructureProven(), tb.Note)
	}
}

// The census's two drops of a name that belongs to a CREATE UNIQUE INDEX, not
// to a constraint: in PostgreSQL `DROP CONSTRAINT IF EXISTS` of an index name
// is a no-op, and because that name is already taken by an index of the same
// table, no index-backed constraint the table holds unnamed can carry it. The
// `DROP INDEX IF EXISTS` that follows removes the index.
func TestDrop_ConstraintDropOfAnIndexNameThenIndexDrop(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE user_acct (id SERIAL PRIMARY KEY, handle TEXT);
CREATE UNIQUE INDEX user_acct_handle_key ON user_acct (handle);
`,
		"V2__relax.sql": `ALTER TABLE user_acct DROP CONSTRAINT IF EXISTS user_acct_handle_key;
DROP INDEX IF EXISTS user_acct_handle_key;
`,
	})
	tb := modelTable(t, r, "user_acct")
	if !tb.StructureProven() {
		t.Fatalf("user_acct marked not proven (%q)", tb.Note)
	}
	if len(tb.Indexes) != 0 || len(tb.PrimaryKey) != 1 {
		t.Fatalf("user_acct indexes=%v pk=%v, want no index and the primary key kept", indexColumnSets(tb), tb.PrimaryKey)
	}
}

// The census, reproduced on its shapes: under the earlier wording (mark the
// table on every such DROP) every table below would end the replay not
// audited; resolving by name marks exactly the one that drops a name no
// migration created.
func TestDrop_CensusShapesMarkOnlyTheTableThatDropsAnUnknownName(t *testing.T) {
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql": `CREATE TABLE shape_owner (id INT PRIMARY KEY);
CREATE TABLE shape_named (id INT PRIMARY KEY, code TEXT, CONSTRAINT shape_named_code_uq UNIQUE (code));
CREATE TABLE shape_index (id INT PRIMARY KEY, title TEXT);
CREATE UNIQUE INDEX shape_index_title_key ON shape_index (title);
CREATE TABLE shape_recreate (id INT PRIMARY KEY, created_on DATE, kind TEXT);
CREATE INDEX shape_recreate_created_idx ON shape_recreate (created_on);
CREATE TABLE shape_inline_fk (id INT PRIMARY KEY, owner_id INT REFERENCES shape_owner(id));
`,
		"V2__changes.sql": `ALTER TABLE shape_named DROP CONSTRAINT shape_named_code_uq;
DROP INDEX IF EXISTS shape_named_code_uq;
ALTER TABLE shape_index DROP CONSTRAINT IF EXISTS shape_index_title_key;
DROP INDEX IF EXISTS shape_index_title_key;
DROP INDEX shape_recreate_created_idx;
CREATE INDEX shape_recreate_created_idx ON shape_recreate (created_on, kind);
ALTER TABLE shape_inline_fk DROP CONSTRAINT IF EXISTS shape_inline_fk_owner_id_fkey;
ALTER TABLE shape_inline_fk ADD CONSTRAINT shape_inline_fk_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES shape_owner(id) ON DELETE CASCADE;
`,
	})
	var marked []string
	for _, tb := range r.Schema.Tables {
		if !tb.StructureProven() {
			marked = append(marked, tb.Name)
		}
	}
	if strings.Join(marked, ",") != "shape_inline_fk" {
		t.Fatalf("tables marked not proven = %v, want only [shape_inline_fk]", marked)
	}
	for name, want := range map[string]string{"shape_named": "", "shape_index": "", "shape_recreate": "created_on,kind"} {
		if got := strings.Join(indexColumnSets(modelTable(t, r, name)), ";"); got != want {
			t.Errorf("%s indexes = %q, want %q", name, got, want)
		}
	}
}
