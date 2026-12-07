package db_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// T-SQL's ALTER TABLE … DROP has three alternatives — [CONSTRAINT] [IF EXISTS]
// name, COLUMN …, and PERIOD FOR SYSTEM_TIME. The third removes a system-time
// period: no index, no constraint. It must never be read as a drop of a
// constraint called PERIOD, so the table is not marked and the audit is the
// one it was before ADR 0094 (DB-052 still asks about audit timestamps).
func TestDrop_TSQLDropPeriodForSystemTimeIsNotAConstraintDrop(t *testing.T) {
	for name, create := range map[string]string{
		"with a PERIOD clause": "CREATE TABLE t (id INT PRIMARY KEY, a INT, vf DATETIME2 GENERATED ALWAYS AS ROW START NOT NULL, " +
			"vt DATETIME2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (vf, vt));\n",
		"without a PERIOD clause": "CREATE TABLE t (id INT PRIMARY KEY, a INT);\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := dropAudit(t, sqlddl.SQLServer(), map[string]string{
				"V1__init.sql":   create,
				"V2__period.sql": "ALTER TABLE t SET (SYSTEM_VERSIONING = OFF);\nALTER TABLE t DROP PERIOD FOR SYSTEM_TIME;\n",
			})
			tb := modelTable(t, r, "t")
			if tb.MayHoldDroppedStructure() || !tb.StructureProven() {
				t.Fatalf("t proven=%v note=%q: DROP PERIOD FOR SYSTEM_TIME was read as a constraint drop", tb.StructureProven(), tb.Note)
			}
			if strings.Contains(r.Note, unresolvedDropReason) {
				t.Fatalf("the note blames an unresolved index or constraint drop: %q", r.Note)
			}
			if got := surfaceOfCategory(r, surface.CategoryDBNoTimestamps); len(got) != 1 {
				t.Fatalf("db-no-timestamps items = %d, want 1 (DB-052 must still opine on t)", len(got))
			}
		})
	}
}

// A dropped name spelled in another case than its declaration: PostgreSQL
// folds an unquoted FK_T_P to fk_t_p, so the two spellings are one name and the
// drop removes what it names (ADR 0095 — before it, every case-only match
// marked and removed nothing). A quoted "FK_T_P" keeps its case and is another
// name: the drop names nothing, exactly as the database reads it.
func TestDrop_ACaseDifferentSpellingResolvesUnderTheDialectRule(t *testing.T) {
	t.Run("DROP CONSTRAINT IF EXISTS", func(t *testing.T) {
		r := pgDropAudit(t, map[string]string{
			"V1__init.sql": `CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);
CREATE TABLE t (id INT CONSTRAINT t_pk PRIMARY KEY, pid INT, CONSTRAINT FK_T_P FOREIGN KEY (pid) REFERENCES p (id));
CREATE INDEX t_pid ON t (pid);
`,
			"V2__drop.sql": "ALTER TABLE t DROP CONSTRAINT IF EXISTS fk_t_p;\n",
		})
		tb := modelTable(t, r, "t")
		if !tb.StructureProven() || len(tb.ForeignKeys) != 0 {
			t.Fatalf("t proven=%v note=%q fks=%+v: fk_t_p names FK_T_P in PostgreSQL, want it removed and t proven",
				tb.StructureProven(), tb.Note, tb.ForeignKeys)
		}
		if strings.Contains(r.Note, unresolvedDropReason) {
			t.Fatalf("the note blames an unresolved drop: %q", r.Note)
		}
	})
	t.Run("DROP INDEX naming no table", func(t *testing.T) {
		r := pgDropAudit(t, map[string]string{
			"V1__init.sql": `CREATE TABLE a (id INT PRIMARY KEY, x INT);
CREATE INDEX IX_A ON a (x);
CREATE INDEX a_x_again ON a (x);
`,
			"V2__drop.sql": "DROP INDEX ix_a;\n",
		})
		tb := modelTable(t, r, "a")
		if !tb.StructureProven() || len(tb.Indexes) != 1 {
			t.Fatalf("a proven=%v indexes=%v: ix_a names IX_A in PostgreSQL, want one index left and a proven",
				tb.StructureProven(), indexColumnSets(tb))
		}
		if got := surfaceOfCategory(r, surface.CategoryDBDupIndex); len(got) != 0 {
			t.Fatalf("db-duplicate-index items = %d after one of the two was dropped, want 0", len(got))
		}
	})
	t.Run("a quoted declaration keeps its case", func(t *testing.T) {
		r := pgDropAudit(t, map[string]string{
			"V1__init.sql": `CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);
CREATE TABLE t (id INT CONSTRAINT t_pk PRIMARY KEY, pid INT, CONSTRAINT "FK_T_P" FOREIGN KEY (pid) REFERENCES p (id));
CREATE INDEX t_pid ON t (pid);
`,
			"V2__drop.sql": "ALTER TABLE t DROP CONSTRAINT IF EXISTS fk_t_p;\n",
		})
		tb := modelTable(t, r, "t")
		if !tb.StructureProven() || len(tb.ForeignKeys) != 1 {
			t.Fatalf("t proven=%v note=%q fks=%+v: \"FK_T_P\" is not fk_t_p, want the key kept and t proven",
				tb.StructureProven(), tb.Note, tb.ForeignKeys)
		}
	})
	t.Run("a name that matches nothing even ignoring case", func(t *testing.T) {
		r := pgDropAudit(t, map[string]string{
			"V1__init.sql": `CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);
CREATE TABLE t (id INT CONSTRAINT t_pk PRIMARY KEY, pid INT, CONSTRAINT FK_T_P FOREIGN KEY (pid) REFERENCES p (id));
CREATE INDEX IX_A ON t (pid);
`,
			"V2__drop.sql": "ALTER TABLE t DROP CONSTRAINT IF EXISTS zz_nothing;\nDROP INDEX IF EXISTS zz_nothing_ix;\n",
		})
		tb := modelTable(t, r, "t")
		if !tb.StructureProven() || len(tb.ForeignKeys) != 1 || len(tb.Indexes) != 1 {
			t.Fatalf("t proven=%v note=%q fks=%d idx=%d: a name nothing carries must change nothing",
				tb.StructureProven(), tb.Note, len(tb.ForeignKeys), len(tb.Indexes))
		}
	})
}
