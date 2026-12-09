package sqlddl_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/sqlddl"
)

// THE CENSUS OF DROP FORMS (S5 point 9, ADR 0094).
//
// Every DROP of an index or a constraint the three dialects' grammars allow,
// each with its verdict, held to the REAL parser's output. The verdicts:
//
//   - removes: the name resolves to exactly one object the model holds in the
//     state just before the statement, and exactly that object leaves the model.
//   - no effect: the statement provably changes nothing the model holds (a named
//     CHECK or DEFAULT, an IF EXISTS of a name nothing could carry). The table
//     stays proven.
//   - marks: the name does not resolve, or the form is one this task resolves
//     by marking (the MySQL ALTER TABLE forms); the table is marked under
//     db.ReasonUnresolvedDrop and keeps its (possibly stale) objects.
//   - declared: the name does not resolve and no table the model holds could
//     carry it; nothing is marked, and the statement is declared on
//     Schema.Unreduced so it is never silent.
//   - unchanged: a near-miss — a form that only LOOKS like an index or
//     constraint drop (a column named like a keyword, a DROP in a string, a
//     comment or a function body, a column-attribute DROP). It is reduced
//     exactly as before ADR 0094.
//
// The fingerprint of a table is its primary key, its indexes (u: for unique),
// its foreign keys and its state: proven, drop (marked by an unresolved DROP)
// or unproven (marked for another reason).

const (
	verdictRemoves   = "removes"
	verdictNoEffect  = "no effect"
	verdictMarks     = "marks"
	verdictDeclared  = "declared"
	verdictUnchanged = "unchanged"
)

func fingerprint(t db.Table) string {
	var idx []string
	for _, ix := range t.Indexes {
		s := strings.Join(ix.Columns, ",")
		if ix.Unique {
			s = "u:" + s
		}
		idx = append(idx, s)
	}
	sort.Strings(idx)
	var fks []string
	for _, fk := range t.ForeignKeys {
		fks = append(fks, strings.Join(fk.Columns, ",")+">"+fk.RefTable+"."+strings.Join(fk.RefColumns, ","))
	}
	sort.Strings(fks)
	var cols []string
	for _, c := range t.Columns {
		cols = append(cols, c.Name)
	}
	state := "proven"
	switch {
	case t.MayHoldDroppedStructure():
		state = "drop"
	case !t.StructureProven():
		state = "unproven"
	}
	return fmt.Sprintf("cols=%s pk=%s idx=%s fk=%s %s",
		strings.Join(cols, ","), strings.Join(t.PrimaryKey, ","), strings.Join(idx, "|"), strings.Join(fks, "|"), state)
}

func parseOne(t *testing.T, d sqlddl.Dialect, src string) *db.Schema {
	t.Helper()
	s, err := sqlddl.New(sqlddl.WithDialect(d)).ParseSchema([]providers.SourceFile{{Path: "V1__m.sql", Content: []byte(src)}})
	if err != nil {
		t.Fatalf("ParseSchema: %v", err)
	}
	return s
}

// Base schemas: every object NAMED, so a drop of one of them must resolve.
const (
	pgBase = `CREATE TABLE p (id INT PRIMARY KEY);
CREATE TABLE a (
  id INT,
  x INT,
  y INT,
  p_id INT,
  CONSTRAINT a_pk PRIMARY KEY (id),
  CONSTRAINT a_x_uq UNIQUE (x),
  CONSTRAINT a_p_fk FOREIGN KEY (p_id) REFERENCES p (id),
  CONSTRAINT a_y_ck CHECK (y > 0)
);
CREATE INDEX a_y_ix ON a (y);
`
	pgBaseA = "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id proven"

	myBase = "CREATE TABLE p (id INT PRIMARY KEY);\n" +
		"CREATE TABLE a (\n" +
		"  id INT,\n" +
		"  x INT,\n" +
		"  y INT,\n" +
		"  p_id INT,\n" +
		"  PRIMARY KEY (id),\n" +
		"  UNIQUE KEY a_x_uq (x),\n" +
		"  KEY a_y_ix (y),\n" +
		"  CONSTRAINT a_p_fk FOREIGN KEY (p_id) REFERENCES p (id),\n" +
		"  CONSTRAINT a_y_ck CHECK (y > 0)\n" +
		");\n"
	myBaseA = "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id proven"

	tsBase = `CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);
CREATE TABLE a (
  id INT,
  x INT,
  y INT CONSTRAINT a_y_df DEFAULT 0,
  p_id INT,
  CONSTRAINT a_pk PRIMARY KEY (id),
  CONSTRAINT a_x_uq UNIQUE (x),
  CONSTRAINT a_p_fk FOREIGN KEY (p_id) REFERENCES p (id)
);
CREATE INDEX a_y_ix ON a (y);
`
	tsBaseA = "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id proven"
)

type dropForm struct {
	name    string
	dialect sqlddl.Dialect
	sql     string
	verdict string
	// want is the fingerprint per table after the statement.
	want map[string]string
}

// contributingForms are the forms whose drop shares its statement with an
// action that adds to the model, so the census traces that statement by
// position rather than accounting it.
var contributingForms = map[string]bool{
	"pg DROP CONSTRAINT then re-ADD in one ALTER":               true,
	"tsql DROP CONSTRAINT then COLUMN in one list":              true,
	"tsql DROP CONSTRAINT list with PERIOD FOR SYSTEM_TIME":     true,
	"tsql DROP CONSTRAINT list with a later CONSTRAINT keyword": true,
}

func dropForms() []dropForm {
	pg, my, ts := sqlddl.Postgres(), sqlddl.MySQL(), sqlddl.SQLServer()
	return []dropForm{
		// ---------------- PostgreSQL: standalone DROP INDEX ----------------
		{"pg DROP INDEX name", pg, pgBase + "DROP INDEX a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX IF EXISTS name", pg, pgBase + "DROP INDEX IF EXISTS a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX CONCURRENTLY IF EXISTS name", pg, pgBase + "DROP INDEX CONCURRENTLY IF EXISTS a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX schema.name", pg, pgBase + "DROP INDEX public.a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX \"quoted\"", pg, pgBase + "DROP INDEX \"a_y_ix\";\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX name RESTRICT", pg, pgBase + "DROP INDEX a_y_ix RESTRICT;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX list", pg, pgBase + "CREATE INDEX a_x_ix ON a (x, y);\nDROP INDEX a_y_ix, a_x_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg DROP INDEX unique index CASCADE", pg, pgBase + "CREATE UNIQUE INDEX p_id_uq ON p (id);\nDROP INDEX p_id_uq CASCADE;\n", verdictRemoves,
			map[string]string{
				"p": "cols=id pk=id idx= fk= proven",
				// a's foreign key references p; the CASCADE may have taken it.
				"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop",
			}},
		{"pg DROP INDEX unknown, no table holds an unnamed index", pg, pgBase + "DROP INDEX a_never_made;\n", verdictDeclared,
			map[string]string{"a": pgBaseA, "p": "cols=id pk=id idx= fk= proven"}},
		{"pg DROP INDEX unknown, a table holds an unnamed index", pg, pgBase + "CREATE INDEX ON a (x, y);\nDROP INDEX a_x_y_idx;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|x,y|y fk=p_id>p.id drop", "p": "cols=id pk=id idx= fk= proven"}},
		{"pg DROP INDEX of a name two tables hold", pg,
			"CREATE TABLE s1.a (id INT PRIMARY KEY, x INT);\nCREATE TABLE s2.b (id INT PRIMARY KEY, x INT);\n" +
				"CREATE INDEX ix_dup ON s1.a (x);\nCREATE INDEX ix_dup ON s2.b (x);\nDROP INDEX s1.ix_dup;\n", verdictMarks,
			// Schema qualifiers collapse in the model: which index is meant
			// cannot be told, so neither is removed and both tables are marked.
			map[string]string{"a": "cols=id,x pk=id idx=x fk= drop", "b": "cols=id,x pk=id idx=x fk= drop"}},
		{"pg DROP INDEX of a name recorded only in another case", pg, pgBase + "CREATE INDEX A_X_IX ON a (x);\nDROP INDEX a_x_ix;\n", verdictRemoves,
			// PostgreSQL folds both unquoted spellings to a_x_ix: they are one
			// name, so the drop removes the index (ADR 0095; before it, every
			// case-only match marked).
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id proven", "p": "cols=id pk=id idx= fk= proven"}},
		{"pg ALTER INDEX RENAME of a name recorded only in another case, then DROP INDEX new name", pg,
			pgBase + "CREATE INDEX A_X_IX ON a (x);\nALTER INDEX a_x_ix RENAME TO a_x_ix2;\nDROP INDEX a_x_ix2;\n", verdictRemoves,
			// The unquoted spellings are one name in PostgreSQL, so the rename
			// renames A_X_IX and the later drop removes it (ADR 0095).
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id proven"}},
		{"pg DROP INDEX of a UNIQUE constraint's name", pg, pgBase + "DROP INDEX a_x_uq;\n", verdictDeclared,
			// PostgreSQL refuses to drop a constraint's index with DROP INDEX;
			// the name is not an index name codefit recorded.
			map[string]string{"a": pgBaseA}},

		// ---------------- PostgreSQL: ALTER TABLE … DROP CONSTRAINT ----------------
		{"pg DROP CONSTRAINT primary key", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_pk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk= idx=u:x|y fk=p_id>p.id proven"}},
		{"pg DROP CONSTRAINT unique", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"pg DROP CONSTRAINT foreign key", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_p_fk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"pg DROP CONSTRAINT one of two foreign keys", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\nCREATE TABLE q (id INT CONSTRAINT q_pk PRIMARY KEY);\n" +
				"CREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, p_id INT, q_id INT,\n" +
				"  CONSTRAINT c_p_fk FOREIGN KEY (p_id) REFERENCES p (id),\n  CONSTRAINT c_q_fk FOREIGN KEY (q_id) REFERENCES q (id));\n" +
				"ALTER TABLE c DROP CONSTRAINT c_p_fk;\n", verdictRemoves,
			map[string]string{"c": "cols=id,p_id,q_id pk=id idx= fk=q_id>q.id proven"}},
		{"pg DROP CONSTRAINT check", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_y_ck;\n", verdictNoEffect,
			map[string]string{"a": pgBaseA}},
		{"pg DROP CONSTRAINT IF EXISTS name RESTRICT", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT IF EXISTS a_p_fk RESTRICT;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"pg ALTER TABLE ONLY … DROP CONSTRAINT", pg, pgBase + "ALTER TABLE ONLY a DROP CONSTRAINT a_x_uq;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"pg DROP CONSTRAINT unknown", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_never_made;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"pg DROP CONSTRAINT IF EXISTS unknown, every constraint named", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT IF EXISTS a_never_made;\n", verdictNoEffect,
			map[string]string{"a": pgBaseA}},
		{"pg DROP CONSTRAINT IF EXISTS unknown, table has an unnamed primary key", pg, pgBase + "ALTER TABLE p DROP CONSTRAINT IF EXISTS p_pkey;\n", verdictMarks,
			map[string]string{"p": "cols=id pk=id idx= fk= drop"}},
		{"pg DROP CONSTRAINT IF EXISTS unknown, table has an unnamed foreign key", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\nCREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, p_id INT REFERENCES p (id));\n" +
				"ALTER TABLE c DROP CONSTRAINT IF EXISTS c_p_id_fkey;\n", verdictMarks,
			map[string]string{"c": "cols=id,p_id pk=id idx= fk=p_id>p.id drop", "p": "cols=id pk=id idx= fk= proven"}},
		{"pg DROP CONSTRAINT IF EXISTS of a name recorded only in another case", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\nCREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, p_id INT, CONSTRAINT FK_C_P FOREIGN KEY (p_id) REFERENCES p (id));\n" +
				"ALTER TABLE c DROP CONSTRAINT IF EXISTS fk_c_p;\n", verdictRemoves,
			// One name once PostgreSQL folds the unquoted spellings (ADR 0095).
			map[string]string{"c": "cols=id,p_id pk=id idx= fk= proven", "p": "cols=id pk=id idx= fk= proven"}},
		{"pg RENAME CONSTRAINT of a name recorded only in another case, then DROP CONSTRAINT new name", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\nCREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, p_id INT, CONSTRAINT FK_C_P FOREIGN KEY (p_id) REFERENCES p (id));\n" +
				"ALTER TABLE c RENAME CONSTRAINT fk_c_p TO fk_c_p2;\nALTER TABLE c DROP CONSTRAINT IF EXISTS fk_c_p2;\n", verdictRemoves,
			// One name once PostgreSQL folds the unquoted spellings, so the
			// rename renames FK_C_P and the drop removes it (ADR 0095).
			map[string]string{"c": "cols=id,p_id pk=id idx= fk= proven"}},
		{"pg DROP CONSTRAINT IF EXISTS of a CREATE UNIQUE INDEX name, then DROP INDEX IF EXISTS", pg,
			"CREATE TABLE u (id INT, code TEXT, PRIMARY KEY (id));\nCREATE UNIQUE INDEX u_code_uq ON u (code);\n" +
				"ALTER TABLE u DROP CONSTRAINT IF EXISTS u_code_uq;\n", verdictNoEffect,
			// An index already holds the name on this table, so no index-backed
			// constraint can; the unnamed primary key is not it.
			map[string]string{"u": "cols=id,code pk=id idx=u:code fk= proven"}},
		{"pg DROP CONSTRAINT primary key CASCADE", pg, pgBase + "ALTER TABLE p DROP CONSTRAINT IF EXISTS p_pkey CASCADE;\n", verdictMarks,
			map[string]string{
				"p": "cols=id pk=id idx= fk= drop",
				"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop",
			}},
		{"pg DROP CONSTRAINT named primary key CASCADE", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\nCREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, p_id INT CONSTRAINT c_fk REFERENCES p (id));\n" +
				"ALTER TABLE p DROP CONSTRAINT p_pk CASCADE;\n", verdictRemoves,
			map[string]string{"p": "cols=id pk= idx= fk= proven", "c": "cols=id,p_id pk=id idx= fk=p_id>p.id drop"}},
		{"pg inline named constraints", pg,
			"CREATE TABLE p (id INT CONSTRAINT p_pk PRIMARY KEY);\n" +
				"CREATE TABLE c (id INT CONSTRAINT c_pk PRIMARY KEY, x INT CONSTRAINT c_x_uq UNIQUE, p_id INT CONSTRAINT c_fk REFERENCES p (id));\n" +
				"ALTER TABLE c DROP CONSTRAINT c_pk, DROP CONSTRAINT c_x_uq, DROP CONSTRAINT c_fk;\n", verdictRemoves,
			map[string]string{"c": "cols=id,x,p_id pk= idx= fk= proven"}},
		{"pg ADD CONSTRAINT then DROP CONSTRAINT", pg, pgBase + "ALTER TABLE a ADD CONSTRAINT a_xy_uq UNIQUE (x, y);\nALTER TABLE a DROP CONSTRAINT a_xy_uq;\n", verdictRemoves,
			map[string]string{"a": pgBaseA}},
		{"pg DROP CONSTRAINT then re-ADD in one ALTER", pg, pgBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, ADD CONSTRAINT a_x_uq UNIQUE (x, y);\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x,y|y fk=p_id>p.id proven"}},

		// ---------------- PostgreSQL: renames ----------------
		{"pg ALTER INDEX RENAME TO, then DROP INDEX new name", pg, pgBase + "ALTER INDEX a_y_ix RENAME TO a_y_ix2;\nDROP INDEX a_y_ix2;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"pg ALTER INDEX RENAME TO, then DROP INDEX old name", pg, pgBase + "ALTER INDEX a_y_ix RENAME TO a_y_ix2;\nDROP INDEX IF EXISTS a_y_ix;\n", verdictDeclared,
			map[string]string{"a": pgBaseA}},
		{"pg RENAME CONSTRAINT, then DROP CONSTRAINT new name", pg, pgBase + "ALTER TABLE a RENAME CONSTRAINT a_pk TO a_pk2;\nALTER TABLE a DROP CONSTRAINT a_pk2;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk= idx=u:x|y fk=p_id>p.id proven"}},
		{"pg RENAME CONSTRAINT, then DROP CONSTRAINT old name", pg, pgBase + "ALTER TABLE a RENAME CONSTRAINT a_pk TO a_pk2;\nALTER TABLE a DROP CONSTRAINT a_pk;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"pg table RENAME TO, then DROP CONSTRAINT on the new name", pg, pgBase + "ALTER TABLE a RENAME TO a2;\nALTER TABLE a2 DROP CONSTRAINT a_x_uq;\n", verdictMarks,
			// The model keeps the table under its old name (renames are not
			// modeled); the drop on the new name marks the object it affects.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},

		// ---------------- PostgreSQL: near-misses ----------------
		{"pg DROP COLUMN named like a keyword", pg,
			"CREATE TABLE k (id INT PRIMARY KEY, \"constraint\" INT, \"index\" INT, key INT);\n" +
				"CREATE INDEX k_key_ix ON k (key);\n" +
				"ALTER TABLE k DROP COLUMN \"constraint\";\nALTER TABLE k DROP \"index\";\nALTER TABLE k DROP key;\n", verdictUnchanged,
			// Still three column drops, never a constraint or index drop. Since
			// ADR 0096 the drop of `key` also takes k_key_ix, the index that
			// held the column: PostgreSQL drops an index with its column.
			map[string]string{"k": "cols=id pk=id idx= fk= proven"}},
		{"pg ALTER COLUMN … DROP DEFAULT | NOT NULL | IDENTITY | EXPRESSION", pg, pgBase +
			"ALTER TABLE a ALTER COLUMN y DROP DEFAULT;\nALTER TABLE a ALTER COLUMN y DROP NOT NULL;\n" +
			"ALTER TABLE a ALTER COLUMN id DROP IDENTITY IF EXISTS;\nALTER TABLE a ALTER COLUMN x DROP EXPRESSION;\n", verdictUnchanged,
			map[string]string{"a": pgBaseA}},
		{"pg DROP in a string, a comment and a function body", pg, pgBase +
			"INSERT INTO p (id) VALUES (1); -- DROP INDEX a_y_ix;\n" +
			"/* ALTER TABLE a DROP CONSTRAINT a_pk; */\n" +
			"COMMENT ON TABLE a IS 'DROP INDEX a_y_ix; ALTER TABLE a DROP CONSTRAINT a_x_uq';\n" +
			"CREATE FUNCTION f() RETURNS void AS $$ BEGIN DROP INDEX a_y_ix; ALTER TABLE a DROP CONSTRAINT a_pk; END $$ LANGUAGE plpgsql;\n",
			verdictUnchanged, map[string]string{"a": pgBaseA}},
		{"pg drop of a name re-created after an earlier drop", pg, pgBase +
			"DROP INDEX a_y_ix;\nCREATE INDEX a_y_ix ON a (y, x);\nDROP INDEX a_y_ix;\nCREATE INDEX a_y_ix ON a (x);\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|x fk=p_id>p.id proven"}},
		{"pg CREATE INDEX IF NOT EXISTS after the drop re-creates", pg, pgBase +
			"DROP INDEX a_y_ix;\nCREATE INDEX IF NOT EXISTS a_y_ix ON a (y);\n", verdictRemoves,
			map[string]string{"a": pgBaseA}},

		// ---------------- MySQL ----------------
		{"mysql DROP INDEX name ON table", my, myBase + "DROP INDEX a_y_ix ON a;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"mysql DROP INDEX name ON table ALGORITHM LOCK", my, myBase + "DROP INDEX a_y_ix ON a ALGORITHM = INPLACE LOCK = NONE;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"mysql DROP INDEX unique index ON table", my, myBase + "DROP INDEX a_x_uq ON a;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"mysql DROP INDEX unknown ON table", my, myBase + "DROP INDEX a_never_made ON a;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql DROP INDEX ON a table the model does not hold", my, myBase + "DROP INDEX a_y_ix ON elsewhere;\n", verdictDeclared,
			map[string]string{"a": myBaseA}},
		{"mysql two tables hold an index of the same name", my, myBase +
			"CREATE TABLE b (id INT PRIMARY KEY, y INT, KEY a_y_ix (y));\nDROP INDEX a_y_ix ON b;\n", verdictRemoves,
			map[string]string{"a": myBaseA, "b": "cols=id,y pk=id idx= fk= proven"}},
		{"mysql ALTER TABLE DROP PRIMARY KEY", my, myBase + "ALTER TABLE a DROP PRIMARY KEY;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql ALTER TABLE DROP FOREIGN KEY", my, myBase + "ALTER TABLE a DROP FOREIGN KEY a_p_fk;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql ALTER TABLE DROP INDEX", my, myBase + "ALTER TABLE a DROP INDEX a_y_ix;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql ALTER TABLE DROP KEY", my, myBase + "ALTER TABLE a DROP KEY a_y_ix;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql ALTER TABLE DROP CHECK", my, myBase + "ALTER TABLE a DROP CHECK a_y_ck;\n", verdictNoEffect,
			map[string]string{"a": myBaseA}},
		{"mysql ALTER TABLE DROP CONSTRAINT of a unique index", my, myBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"mysql ALTER TABLE DROP CONSTRAINT foreign key", my, myBase + "ALTER TABLE a DROP CONSTRAINT a_p_fk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"mysql ALTER TABLE DROP CONSTRAINT of a name recorded only in another case", my, myBase + "ALTER TABLE a DROP CONSTRAINT A_P_FK;\n", verdictRemoves,
			// Whether MySQL compares constraint names by case depends on a
			// server setting codefit does not read; the table holds exactly one
			// constraint the spelling can name, so the drop removes it (ADR
			// 0095). Two such candidates would mark.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"mysql ALTER TABLE DROP bare column", my, myBase + "ALTER TABLE a DROP x;\n", verdictMarks,
			// Still a column drop, never a constraint drop. Since ADR 0096 the
			// table is marked: x is in the UNIQUE a_x_uq, and what MySQL does
			// to a unique when its column is dropped is not reproduced.
			map[string]string{"a": "cols=id,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"mysql RENAME INDEX, then DROP INDEX new name", my, myBase + "ALTER TABLE a RENAME INDEX a_y_ix TO a_y_ix2;\nDROP INDEX a_y_ix2 ON a;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"mysql RENAME TABLE, then DROP INDEX on the new name", my, myBase + "RENAME TABLE a TO a2;\nDROP INDEX a_y_ix ON a2;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},

		// ---------------- T-SQL ----------------
		{"tsql DROP INDEX name ON table", ts, tsBase + "DROP INDEX a_y_ix ON a;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"tsql DROP INDEX IF EXISTS name ON schema.table", ts, tsBase + "DROP INDEX IF EXISTS a_y_ix ON dbo.a;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"tsql DROP INDEX table.name", ts, tsBase + "DROP INDEX a.a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"tsql DROP INDEX [bracketed].[name]", ts, tsBase + "DROP INDEX [a].[a_y_ix];\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"tsql DROP INDEX unknown ON table", ts, tsBase + "DROP INDEX a_never_made ON a;\n", verdictMarks,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"tsql DROP CONSTRAINT primary key", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_pk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk= idx=u:x|y fk=p_id>p.id proven"}},
		{"tsql DROP CONSTRAINT IF EXISTS unique", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT IF EXISTS a_x_uq;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"tsql bare DROP name is a constraint", ts, tsBase + "ALTER TABLE a DROP a_p_fk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"tsql DROP CONSTRAINT list", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, a_p_fk;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk= proven"}},
		{"tsql DROP CONSTRAINT list with an unknown name", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, IF EXISTS a_never_made_fk;\n", verdictRemoves,
			// Every constraint of a is named, so IF EXISTS of an unknown name
			// is provably nothing; the first name resolves and is removed.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id proven"}},
		{"tsql DROP CONSTRAINT list with a later CONSTRAINT keyword", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, CONSTRAINT a_p_fk;\n", verdictRemoves,
			// Declared limit, as before ADR 0094: an item that itself starts with
			// CONSTRAINT is not read, so its foreign key stays and the table is
			// marked unreduced (not by the drop reason); the first name resolves.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id unproven"}},
		{"tsql DROP PERIOD list with a later CONSTRAINT keyword", ts, tsBase + "ALTER TABLE a DROP PERIOD FOR SYSTEM_TIME, CONSTRAINT a_x_uq, a_p_fk;\n", verdictUnchanged,
			// Declared limit, as before ADR 0094: nothing after the PERIOD item is
			// reduced; the table is marked unreduced, never by the drop reason.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id unproven"}},
		{"tsql DROP CONSTRAINT then COLUMN in one list", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, COLUMN x;\n", verdictRemoves,
			// The constraint is removed; the bare `COLUMN x` continuation is not
			// read, as before ADR 0094 (a column-list gap, not a drop of an index
			// or a constraint), so the table is marked unreduced, never proven.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk=p_id>p.id unproven"}},
		{"tsql DROP CONSTRAINT of a named DEFAULT", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_y_df;\n", verdictNoEffect,
			map[string]string{"a": tsBaseA}},
		{"tsql DROP CONSTRAINT of a DEFAULT added by ALTER … FOR", ts, tsBase + "ALTER TABLE a ADD CONSTRAINT a_x_df DEFAULT 1 FOR x;\nALTER TABLE a DROP CONSTRAINT a_x_df;\n", verdictMarks,
			// Not handled before ADR 0094 either: the ADD … DEFAULT … FOR form is
			// not reduced (it marks the table unreduced on main), so its name is
			// never recorded and the drop of it cannot resolve.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"tsql DROP PERIOD FOR SYSTEM_TIME", ts, tsBase + "ALTER TABLE a DROP PERIOD FOR SYSTEM_TIME;\n", verdictUnchanged,
			// The third alternative of T-SQL's DROP: it removes a system-time
			// period, no index and no constraint. Reduced as before ADR 0094.
			map[string]string{"a": tsBaseA}},
		{"tsql DROP CONSTRAINT list with PERIOD FOR SYSTEM_TIME", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT a_x_uq, PERIOD FOR SYSTEM_TIME, a_p_fk;\n", verdictRemoves,
			// The PERIOD item is reduced like the statement above; the bare
			// names around it are constraints and resolve.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=y fk= proven"}},
		{"tsql DROP CONSTRAINT IF EXISTS of a name recorded only in another case", ts, tsBase + "ALTER TABLE a DROP CONSTRAINT IF EXISTS A_P_FK;\n", verdictRemoves,
			// T-SQL name case follows the collation, which codefit does not
			// read; exactly one constraint can be meant, so it is removed (ADR
			// 0095). Two such candidates would mark.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk= proven"}},
		{"tsql DROP COLUMN", ts, tsBase + "ALTER TABLE a DROP COLUMN x;\n", verdictMarks,
			// Still a column drop. Since ADR 0096 the table is marked: x is in
			// the UNIQUE a_x_uq, and SQL Server refuses to drop a column a
			// constraint uses, so the model and the database disagree.
			map[string]string{"a": "cols=id,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"tsql sp_rename an index, then DROP INDEX new name", ts, tsBase + "EXEC sp_rename N'a.a_y_ix', N'a_y_ix2', N'INDEX';\nDROP INDEX a_y_ix2 ON a;\n", verdictMarks,
			// sp_rename forgets every recorded name: what it renamed is not read.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"tsql sp_rename an index, then DROP INDEX IF EXISTS old name", ts, tsBase + "EXEC sp_rename N'a.a_y_ix', N'a_y_ix2', N'INDEX';\nDROP INDEX IF EXISTS a_y_ix ON a;\n", verdictMarks,
			// The database no longer has an index called a_y_ix, so the drop
			// removes nothing; a stale name would wrongly remove the y index.
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x|y fk=p_id>p.id drop"}},
		{"tsql DROP INDEX schema.table.name", ts, tsBase + "DROP INDEX dbo.a.a_y_ix;\n", verdictRemoves,
			map[string]string{"a": "cols=id,x,y,p_id pk=id idx=u:x fk=p_id>p.id proven"}},
		{"tsql DROP INDEX table.name of another table", ts, tsBase + "CREATE TABLE b (id INT CONSTRAINT b_pk PRIMARY KEY, y INT);\nCREATE INDEX a_y_ix ON b (y);\nDROP INDEX b.a_y_ix;\n", verdictRemoves,
			map[string]string{"a": tsBaseA, "b": "cols=id,y pk=id idx= fk= proven"}},

		// ---------------- A constraint written with no name after CONSTRAINT ----------------
		//
		// MySQL and MariaDB let the symbol be omitted. Since ADR 0098 the item is
		// reduced as its bare twin, the same item without the word CONSTRAINT:
		// the uniqueness, primary key or foreign key it declares is in the model,
		// and a later DROP behaves exactly as after the bare twin. Before ADR 0098
		// the body after the kind keyword was read as something else (a plain
		// index on pid, a lost primary key, a lost foreign key) and the table was
		// remembered as holding a constraint any DROP could be naming; every row
		// below that changed verdict or fingerprint says so.
		{"mysql ADD CONSTRAINT UNIQUE KEY (col) with no name, then DROP CONSTRAINT IF EXISTS col", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nALTER TABLE c DROP CONSTRAINT IF EXISTS pid;\n", verdictMarks,
			// MySQL names the unique index after its first column; codefit does
			// not derive that name, and the unnamed unique could carry it, so the
			// drop marks — as after `ADD UNIQUE KEY (pid)`. The index is unique
			// now (it was a plain one before ADR 0098).
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop", "p": "cols=id pk=id idx= fk= proven"}},
		{"mysql ADD CONSTRAINT UNIQUE KEY name (col) with no symbol, then DROP CONSTRAINT IF EXISTS name", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY uq_pid (pid);\nALTER TABLE c DROP CONSTRAINT IF EXISTS uq_pid;\n", verdictRemoves,
			// Was "marks": the index name written after KEY was not recorded. It
			// is now, as after `ADD UNIQUE KEY uq_pid (pid)`, so the drop removes
			// exactly that index.
			map[string]string{"c": "cols=id,pid pk=id idx= fk=pid>p.id proven"}},
		{"mysql ADD CONSTRAINT UNIQUE INDEX (col) with no name, then DROP CONSTRAINT IF EXISTS col", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE INDEX (pid);\nALTER TABLE c DROP CONSTRAINT IF EXISTS pid;\n", verdictMarks,
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"mysql lower-case add constraint unique key (col), then drop constraint if exists col", my, myNamelessBase +
			"alter table c add constraint unique key (pid);\nalter table c drop constraint if exists pid;\n", verdictMarks,
			// The kind keyword is a keyword in any case.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"mysql CREATE TABLE item CONSTRAINT UNIQUE KEY (col) with no name, then DROP CONSTRAINT IF EXISTS col", my,
			"CREATE TABLE c (id INT, pid INT, CONSTRAINT c_pk PRIMARY KEY (id), CONSTRAINT UNIQUE KEY (pid));\n" +
				"ALTER TABLE c DROP CONSTRAINT IF EXISTS pid;\n", verdictMarks,
			// Same fingerprint as before ADR 0098, for a different reason: the
			// item is no longer cut at its UNIQUE head (which left a bare
			// CONSTRAINT that marked the table unreduced); it is the unnamed
			// unique, as in its bare twin, that makes the drop unresolved.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk= drop"}},
		{"mysql ADD CONSTRAINT PRIMARY KEY (col) with no name, then DROP CONSTRAINT IF EXISTS `PRIMARY`", my,
			"CREATE TABLE d (id INT, x INT);\nALTER TABLE d ADD CONSTRAINT PRIMARY KEY (id);\nALTER TABLE d DROP CONSTRAINT IF EXISTS `PRIMARY`;\n", verdictMarks,
			// The primary key is in the model now (before ADR 0098 it was a plain
			// index on id). It has no recorded name, so a drop of PRIMARY marks.
			map[string]string{"d": "cols=id,x pk=id idx= fk= drop"}},
		{"mysql ADD CONSTRAINT FOREIGN KEY with no name, then DROP CONSTRAINT IF EXISTS the generated name", my,
			"CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE e (id INT, pid INT, CONSTRAINT e_pk PRIMARY KEY (id));\n" +
				"ALTER TABLE e ADD CONSTRAINT FOREIGN KEY (pid) REFERENCES p (id);\nALTER TABLE e DROP CONSTRAINT IF EXISTS e_ibfk_1;\n", verdictMarks,
			// The foreign key is in the model now (before ADR 0098: a plain index
			// on pid and no foreign key); unnamed, it could carry the name.
			map[string]string{"e": "cols=id,pid pk=id idx= fk=pid>p.id drop"}},
		{"mysql CONSTRAINT CHECK with no name, then DROP CONSTRAINT IF EXISTS the generated name", my,
			"CREATE TABLE f (id INT, n INT, CONSTRAINT f_pk PRIMARY KEY (id), CONSTRAINT CHECK (n > 0));\nALTER TABLE f DROP CONSTRAINT IF EXISTS f_chk_1;\n", verdictNoEffect,
			// Was "marks". The CHECK is read as its bare twin `CHECK (n > 0)`: a
			// recognized constraint the model carries no object for, so the
			// table is proven and a drop that could only name it changes nothing
			// the model holds — as after the bare twin.
			map[string]string{"f": "cols=id,n pk=id idx= fk= proven"}},
		{"mysql nameless constraint, then DROP CONSTRAINT without IF EXISTS", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nALTER TABLE c DROP CONSTRAINT pid;\n", verdictMarks,
			// An unresolved name without IF EXISTS always marks.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"mariadb nameless constraint, then DROP INDEX IF EXISTS col ON table", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nDROP INDEX IF EXISTS pid ON c;\n", verdictMarks,
			// The statement names its table and the name does not resolve.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"mysql ADD CONSTRAINT UNIQUE KEY name (col) with no symbol, then DROP INDEX name ON table", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY uq_pid (pid);\nDROP INDEX uq_pid ON c;\n", verdictRemoves,
			// Was "marks": the index name written after KEY is recorded now, as in
			// the bare twin, so the drop removes exactly that index.
			map[string]string{"c": "cols=id,pid pk=id idx= fk=pid>p.id proven"}},
		{"mysql nameless constraint, then DROP INDEX of the keyword quoted as a name", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nDROP INDEX `UNIQUE` ON c;\n", verdictMarks,
			// The kind keyword is never recorded as a name, so the quoted name
			// UNIQUE resolves to nothing; the table is named, so it marks.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"mysql nameless constraint, then a named foreign key dropped by its name", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nALTER TABLE c DROP CONSTRAINT c_p_fk;\n", verdictRemoves,
			// A name that resolves to exactly one recorded object removes exactly
			// it; the unique (plain before ADR 0098) stays.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk= proven"}},
		{"mysql nameless constraint, table renamed away and back, then DROP CONSTRAINT IF EXISTS", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT UNIQUE KEY (pid);\nRENAME TABLE c TO c2;\nRENAME TABLE c2 TO c;\nALTER TABLE c DROP CONSTRAINT IF EXISTS pid;\n", verdictMarks,
			// The unnamed unique travels with the table, not with its name.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id drop"}},
		{"pg nameless CHECK (every dialect reads it), then DROP INDEX IF EXISTS naming no table", pg,
			"CREATE TABLE f (id INT PRIMARY KEY, n INT, CONSTRAINT CHECK (n > 0));\nDROP INDEX IF EXISTS f_gone;\n", verdictDeclared,
			// Not valid PostgreSQL (it requires a name after CONSTRAINT); every
			// dialect reads the form as its bare twin (ADR 0098). Was "marks":
			// the table no longer counts as holding a constraint of unknown
			// shape, no table holds an unnamed index, so the drop is only
			// declared — as after `CHECK (n > 0)`.
			map[string]string{"f": "cols=id,n pk=id idx= fk= proven"}},
		{"tsql nameless constraint (every dialect reads it), then DROP CONSTRAINT IF EXISTS", ts,
			"CREATE TABLE g (id INT CONSTRAINT g_pk PRIMARY KEY, x INT);\nALTER TABLE g ADD CONSTRAINT UNIQUE (x);\nALTER TABLE g DROP CONSTRAINT IF EXISTS g_never;\n", verdictMarks,
			// Not valid T-SQL either; read as `ADD UNIQUE (x)`: the unique is in
			// the model now (before ADR 0098 nothing was added and the table was
			// marked unreduced), unnamed, so it could carry the name.
			map[string]string{"g": "cols=id,x pk=id idx=u:x fk= drop"}},

		// Negative fixtures: these must NOT change.
		{"mysql CONSTRAINT with an ordinary name, then DROP CONSTRAINT IF EXISTS unknown", my, myNamelessBase +
			"ALTER TABLE c ADD CONSTRAINT uq_x UNIQUE (pid);\nALTER TABLE c DROP CONSTRAINT IF EXISTS never_made;\n", verdictNoEffect,
			// Every constraint of c carries a recorded name, so nothing could
			// carry the unknown one.
			map[string]string{"c": "cols=id,pid pk=id idx=u:pid fk=pid>p.id proven"}},
		{"mysql names that only start with a keyword, then DROP CONSTRAINT IF EXISTS unknown", my, myKeywordPrefixNames +
			"ALTER TABLE h DROP CONSTRAINT IF EXISTS never_made;\n", verdictNoEffect,
			// unique_email, check1, primary_x and foreign_ref are names: the
			// keyword test is on the whole token.
			map[string]string{"h": "cols=id,email,n,pid pk=id idx=u:email fk=pid>p.id proven"}},
		{"mysql names that only start with a keyword, each dropped by its name", my, myKeywordPrefixNames +
			"ALTER TABLE h DROP CONSTRAINT primary_x;\nALTER TABLE h DROP CONSTRAINT unique_email;\n" +
			"ALTER TABLE h DROP CONSTRAINT check1;\nALTER TABLE h DROP CONSTRAINT foreign_ref;\n", verdictRemoves,
			map[string]string{"h": "cols=id,email,n,pid pk= idx= fk= proven"}},
		{"mysql `UNIQUE` quoted as a name, dropped by it", my,
			"CREATE TABLE q (id INT PRIMARY KEY, x INT, CONSTRAINT `UNIQUE` UNIQUE KEY (x));\nALTER TABLE q DROP CONSTRAINT `UNIQUE`;\n", verdictRemoves,
			// A quoted identifier spelled like a keyword is a real name.
			map[string]string{"q": "cols=id,x pk=id idx= fk= proven"}},
		{"pg \"FOREIGN\" quoted as a name, dropped by it", pg,
			"CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE q (id INT PRIMARY KEY, pid INT, CONSTRAINT \"FOREIGN\" FOREIGN KEY (pid) REFERENCES p (id));\n" +
				"ALTER TABLE q DROP CONSTRAINT \"FOREIGN\";\n", verdictRemoves,
			map[string]string{"q": "cols=id,pid pk=id idx= fk= proven"}},
		{"pg \"CHECK\" quoted as a name, then DROP CONSTRAINT IF EXISTS unknown", pg,
			"CREATE TABLE q (id INT CONSTRAINT q_pk PRIMARY KEY, n INT, CONSTRAINT \"CHECK\" CHECK (n > 0));\nALTER TABLE q DROP CONSTRAINT IF EXISTS never_made;\n", verdictNoEffect,
			map[string]string{"q": "cols=id,n pk=id idx= fk= proven"}},
		{"tsql [PRIMARY] quoted as a name, dropped by it", ts,
			"CREATE TABLE q (id INT, x INT, CONSTRAINT [PRIMARY] PRIMARY KEY (id));\nALTER TABLE q DROP CONSTRAINT [PRIMARY];\n", verdictRemoves,
			map[string]string{"q": "cols=id,x pk= idx= fk= proven"}},
		{"tsql \"UNIQUE\" quoted as a name, dropped by it", ts,
			"CREATE TABLE q (id INT CONSTRAINT q_pk PRIMARY KEY, x INT, CONSTRAINT \"UNIQUE\" UNIQUE (x));\nALTER TABLE q DROP CONSTRAINT \"UNIQUE\";\n", verdictRemoves,
			map[string]string{"q": "cols=id,x pk=id idx= fk= proven"}},
	}
}

// myNamelessBase is a parent and a child whose constraints all carry a name.
const myNamelessBase = "CREATE TABLE p (id INT PRIMARY KEY);\n" +
	"CREATE TABLE c (id INT, pid INT, CONSTRAINT c_pk PRIMARY KEY (id), CONSTRAINT c_p_fk FOREIGN KEY (pid) REFERENCES p (id));\n"

// myKeywordPrefixNames holds one constraint of each kind whose name starts with
// the kind's keyword.
const myKeywordPrefixNames = "CREATE TABLE p (id INT PRIMARY KEY);\n" +
	"CREATE TABLE h (id INT, email VARCHAR(9), n INT, pid INT,\n" +
	"  CONSTRAINT primary_x PRIMARY KEY (id), CONSTRAINT unique_email UNIQUE (email),\n" +
	"  CONSTRAINT check1 CHECK (n > 0), CONSTRAINT foreign_ref FOREIGN KEY (pid) REFERENCES p (id));\n"

// TestDropForms_Census holds every listed form to its verdict and fingerprint.
func TestDropForms_Census(t *testing.T) {
	for _, f := range dropForms() {
		t.Run(f.name, func(t *testing.T) {
			s := parseOne(t, f.dialect, f.sql)
			for name, want := range f.want {
				var got string
				for _, tb := range s.Tables {
					if tb.Name == name {
						got = fingerprint(tb)
					}
				}
				if got != want {
					t.Errorf("table %s:\n got  %s\n want %s", name, got, want)
				}
			}
			census := s.Sources["V1__m.sql"]
			switch f.verdict {
			case verdictRemoves, verdictNoEffect:
				if !contributingForms[f.name] && census.Accounted[db.OutcomeDropResolved] == 0 {
					t.Errorf("verdict %q but no statement accounted as a resolved drop: %+v", f.verdict, census)
				}
			case verdictDeclared:
				if len(s.Unreduced) == 0 {
					t.Errorf("verdict %q but the statement is not declared on Schema.Unreduced", f.verdict)
				}
			case verdictMarks:
				marked := false
				for _, tb := range s.Tables {
					marked = marked || tb.MayHoldDroppedStructure()
				}
				if !marked {
					t.Errorf("verdict %q but no table is marked by an unresolved drop", f.verdict)
				}
			case verdictUnchanged:
				if census.Accounted[db.OutcomeDropResolved] != 0 {
					t.Errorf("a near-miss was accounted as a resolved drop: %+v", census)
				}
			}
			if f.verdict != verdictMarks && f.verdict != verdictRemoves {
				for _, tb := range s.Tables {
					if tb.MayHoldDroppedStructure() {
						t.Errorf("verdict %q but %s is marked by an unresolved drop", f.verdict, tb.Name)
					}
				}
			}
		})
	}
}

// A DROP inside a migration's DOWN part is not applied (ADR 0093): the index
// it names stays in the model and nothing is marked — the same file read as
// before ADR 0094, the drop just has a real effect now when it is in an up part.
func TestDropForms_DownPartDropIsNotApplied(t *testing.T) {
	up := "CREATE TABLE a (id INT PRIMARY KEY, y INT);\nCREATE INDEX a_y_ix ON a (y);\n"
	down := "DROP INDEX a_y_ix;\nALTER TABLE a DROP CONSTRAINT a_pkey;\n"
	for _, s := range []*db.Schema{
		parseSources(t, [2]string{"migrations/1_a.sql", "-- +goose Up\n" + up + "-- +goose Down\n" + down}),
		parseSources(t, [2]string{"migrations/1_a.up.sql", up}, [2]string{"migrations/1_a.down.sql", down}),
	} {
		var got string
		for _, tb := range s.Tables {
			if tb.Name == "a" {
				got = fingerprint(tb)
			}
		}
		if want := "cols=id,y pk=id idx=y fk= proven"; got != want {
			t.Errorf("a down-part DROP was applied:\n got  %s\n want %s", got, want)
		}
	}
}

// The same DROP in an up part does take effect — the positive control for the
// test above, so it cannot pass because DROP INDEX is ignored altogether.
func TestDropForms_UpPartDropIsApplied(t *testing.T) {
	s := parseSources(t, [2]string{"migrations/1_a.sql",
		"-- +goose Up\nCREATE TABLE a (id INT PRIMARY KEY, y INT);\nCREATE INDEX a_y_ix ON a (y);\nDROP INDEX a_y_ix;\n-- +goose Down\nCREATE INDEX a_y_ix ON a (y);\n"})
	for _, tb := range s.Tables {
		if tb.Name == "a" && fingerprint(tb) != "cols=id,y pk=id idx= fk= proven" {
			t.Fatalf("an up-part DROP INDEX was not applied: %s", fingerprint(tb))
		}
	}
}
