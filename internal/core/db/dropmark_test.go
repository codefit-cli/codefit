package db_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// reasonConstants reads every constant declared with type Reason from this
// package's source, so a reason added later is in the census without anyone
// remembering to list it here.
func reasonConstants(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "db.go", nil, 0)
	if err != nil {
		t.Fatalf("parsing db.go: %v", err)
	}
	out := map[string]string{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			id, ok := vs.Type.(*ast.Ident)
			if !ok || id.Name != "Reason" {
				continue
			}
			for i, name := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok {
					t.Fatalf("Reason constant %s is not a string literal", name.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquoting %s: %v", name.Name, err)
				}
				out[name.Name] = v
			}
		}
	}
	if len(out) < 7 {
		t.Fatalf("found %d Reason constants, want at least the seven known today: %v", len(out), out)
	}
	if out["ReasonUnresolvedDrop"] != string(db.ReasonUnresolvedDrop) {
		t.Fatalf("census does not see ReasonUnresolvedDrop as declared: %v", out)
	}
	return out
}

// TestReasons_NoneContainsAnother: Note is a "; "-joined list of reasons and
// both MarkUnproven's dedup and MayHoldDroppedStructure test membership by
// substring. A reason whose text contains another's would make a table marked
// only for the longer one read as marked for the shorter one too.
func TestReasons_NoneContainsAnother(t *testing.T) {
	reasons := reasonConstants(t)
	for a, av := range reasons {
		for b, bv := range reasons {
			if a != b && strings.Contains(av, bv) {
				t.Errorf("%s contains %s (%q in %q)", a, b, bv, av)
			}
		}
	}
}

// TestTable_MayHoldDroppedStructure_OnlyForTheDropReason: the predicate is true
// for a table marked under ReasonUnresolvedDrop, ReasonAmbiguousName (ADR 0095)
// or ReasonColumnDropNotReproduced (ADR 0096) — each extends the predicate
// rather than adding a parallel one — alone or among other reasons, and false
// for every other reason: the narrowness that keeps projects that never drop
// anything and spell every name one way audited exactly as before.
func TestTable_MayHoldDroppedStructure_OnlyForTheDropReason(t *testing.T) {
	pos := db.Pos{File: "V2__x.sql", Line: 1}
	for name, v := range reasonConstants(t) {
		var tb db.Table
		tb.Complete = true
		tb.MarkUnproven(db.Reason(v), "ALTER TABLE t DROP CONSTRAINT c;", pos)
		want := name == "ReasonUnresolvedDrop" || name == "ReasonAmbiguousName" || name == "ReasonColumnDropNotReproduced"
		if got := tb.MayHoldDroppedStructure(); got != want {
			t.Errorf("marked only under %s: MayHoldDroppedStructure=%v, want %v", name, got, want)
		}
	}

	var tb db.Table
	tb.Complete = true
	if tb.MayHoldDroppedStructure() {
		t.Fatal("an unmarked table reads as drop-marked")
	}
	tb.MarkUnproven(db.ReasonUnreducedTableStatement, "ALTER TABLE t SET x;", pos)
	tb.MarkUnproven(db.ReasonUnresolvedDrop, "DROP INDEX gone;", pos)
	if !tb.MayHoldDroppedStructure() || tb.StructureProven() {
		t.Fatalf("marked under two reasons: MayHoldDroppedStructure=%v StructureProven=%v, want true/false (note=%q)",
			tb.MayHoldDroppedStructure(), tb.StructureProven(), tb.Note)
	}

	var amb db.Table
	amb.Complete = true
	amb.MarkUnproven(db.ReasonPartitionChildInheritsStructure, "CREATE TABLE c PARTITION OF p DEFAULT;", pos)
	amb.MarkUnproven(db.ReasonAmbiguousName, "ALTER TABLE Ledger ADD COLUMN note INT;", pos)
	if !amb.MayHoldDroppedStructure() || amb.StructureProven() {
		t.Fatalf("marked by an ambiguous name among another reason: MayHoldDroppedStructure=%v StructureProven=%v (note=%q)",
			amb.MayHoldDroppedStructure(), amb.StructureProven(), amb.Note)
	}
	if !db.NoteMayHoldStaleStructure(amb.Note) || db.NoteMayHoldStaleStructure(string(db.ReasonPartitionChildInheritsStructure)) {
		t.Fatal("NoteMayHoldStaleStructure disagrees with the table predicate")
	}

	var col db.Table
	col.Complete = true
	col.MarkUnproven(db.ReasonTableNeverDeclared, "ALTER TABLE t ADD COLUMN x INT;", pos)
	col.MarkUnproven(db.ReasonColumnDropNotReproduced, "ALTER TABLE t DROP COLUMN x;", pos)
	if !col.MayHoldDroppedStructure() || col.StructureProven() || !db.NoteMayHoldStaleStructure(col.Note) {
		t.Fatalf("marked by a column drop among another reason: MayHoldDroppedStructure=%v StructureProven=%v (note=%q)",
			col.MayHoldDroppedStructure(), col.StructureProven(), col.Note)
	}
}
