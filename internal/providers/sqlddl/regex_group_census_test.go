package sqlddl_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// THE CENSUS OF REGULAR-EXPRESSION GROUP POSITIONS (S13 point 2, ADR 0097).
//
// The S13 crash was one form of mistake: a FindStringSubmatchIndex result
// sliced at the bounds of an OPTIONAL group that did not match, whose bounds
// are -1. This census lists every place in the reader's production code that
// takes positions from a regular-expression match — every Find…Index call, and
// every call of firstTopLevelMatch, which hands such a slice to its caller — with
// a verdict, written by reading the code, that says why it cannot do that:
//
//   - whole match: only the match's own bounds (m[0], m[1]) are read, which a
//     non-nil match always has.
//   - mandatory group: the group read is not optional in the pattern, so a
//     non-nil match always sets it.
//   - optional and guarded: the group may be unmatched, and every read checks
//     it first.
//   - passes through: the slice is returned; each caller is its own row.
//
// The list is NOT written by hand from memory: it is derived from the package's
// own source with go/ast, and the test fails when a site exists that has no row
// (a new site must be judged here) or a row names a site that no longer exists.
// It is an INVENTORY, not a guard check: what the test proves is that every site
// has a row, not that the row's verdict is right. The verdicts are claims from
// reading; a wrong one passes here.
//
// The string forms (FindStringSubmatch and kin) cannot panic on a missing group
// the same way — an unmatched group is an empty string — unless that empty
// value is then indexed or sliced. The second test finds every such second
// index on a submatch value; there is none.

type groupSite struct {
	verdict, why string
}

func groupCensus() map[string]groupSite {
	return map[string]groupSite{
		"reduce.go cutRunOn reCreateTable.FindStringSubmatchIndex": {
			"whole match", "reads loc[1], the match's end, to find the body's '('; nil is checked",
		},
		"reduce.go firstTopLevelStatementHead reRunOnStatementHead.FindAllStringIndex": {
			"whole match", "a FindAll…Index (no submatch) result holds only whole-match bounds; reads m[0]",
		},
		"reduce.go reduceCreateTable reCreateTable.FindStringSubmatchIndex": {
			"mandatory group", "slices group 2, the table name (\"?[\\w\".]+\"?) with no '?'; group 1, IF NOT EXISTS, is " +
				"optional and only compared with -1, never sliced; the match is non-nil because apply dispatches here only " +
				"when reCreateTable matches, and cutRunOn's host keeps the matched head",
		},
		"reduce.go firstTopLevelMatch re.FindAllStringSubmatchIndex": {
			"passes through", "reads m[0] (whole match) to test the depth, returns the slice; its callers are rows",
		},
		"reduce.go readPartitioning firstTopLevelMatch(tail, rePartitionBy)": {
			"whole match", "rePartitionBy has no group; partitionByClause reads m[0] and m[1]",
		},
		"reduce.go readPartitioning firstTopLevelMatch(tail, rePartitionSchemeOn)": {
			"mandatory group", "partitionSchemeClause slices group 1, the scheme name (\"?[\\w]+\"?) with no '?', and reads m[0], m[1]",
		},
		"reduce.go partitionOfDeclaration firstTopLevelMatch(text, rePartitionOf)": {
			"whole match", "rePartitionOf has no group; reads m[0]",
		},
		"reduce.go applyColumn reReferences.FindStringSubmatchIndex": {
			"optional and guarded", "group 2, the referenced column list, is OPTIONAL; it was sliced unguarded and panicked " +
				"(S13) — fixed here: referenceAt reads it only when m[4] >= 0, group 1 (the table) is mandatory; reached by " +
				"TestInlineReferences_NoColumnListReadsAsTheTableLevelForm",
		},
		"reduce.go parseForeignKey reReferences.FindStringSubmatchIndex": {
			"optional and guarded", "the same match read through the same referenceAt as the inline form (before ADR 0097 " +
				"this site used FindStringSubmatch, whose unmatched group is \"\"); reached by every table-level twin of " +
				"TestInlineReferences_NoColumnListReadsAsTheTableLevelForm",
		},
		"reduce.go applyCreateIndex reCreateIndex.FindStringSubmatchIndex": {
			"mandatory group", "reads loc[14], the start of group 7, the column list \\(([^)]*)\\) with no '?'; nil is checked",
		},
	}
}

// productionFiles parses the package's non-test Go files.
func productionFiles(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", p, err)
		}
		files[p] = f
	}
	if len(files) == 0 {
		t.Fatal("no production file found: the census would hold for nothing")
	}
	return fset, files
}

var reIndexMethod = regexp.MustCompile(`^Find\w*Index$`)

// indexSites returns every call in f that yields match positions, keyed as the
// census keys them.
func indexSites(file string, f *ast.File) []string {
	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if reIndexMethod.MatchString(fun.Sel.Name) {
					out = append(out, file+" "+fn.Name.Name+" "+types.ExprString(fun))
				}
			case *ast.Ident:
				if fun.Name == "firstTopLevelMatch" {
					var args []string
					for _, a := range call.Args {
						args = append(args, types.ExprString(a))
					}
					out = append(out, file+" "+fn.Name.Name+" firstTopLevelMatch("+strings.Join(args, ", ")+")")
				}
			}
			return true
		})
	}
	return out
}

func TestRegexGroupPositionCensus(t *testing.T) {
	_, files := productionFiles(t)
	found := map[string]bool{}
	for name, f := range files {
		for _, s := range indexSites(name, f) {
			found[s] = true
		}
	}
	census := groupCensus()
	var keys []string
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		row, ok := census[k]
		if !ok {
			t.Errorf("a site takes positions from a regular-expression match and has no census row — judge it here: %s", k)
			continue
		}
		if row.verdict == "" || row.why == "" {
			t.Errorf("census row %s has no written verdict", k)
		}
	}
	for k := range census {
		if !found[k] {
			t.Errorf("census row names a site that no longer exists: %s", k)
		}
	}
	// The site the S13 crash came from must be among the ones found: a positive
	// probe that the walk sees what it is meant to see.
	if !found["reduce.go applyColumn reReferences.FindStringSubmatchIndex"] {
		t.Fatalf("the walk does not see the applyColumn site; found %v", keys)
	}
}

// secondIndexSites finds every index or slice applied to one value of a
// non-All submatch result (m[k][…]), where m is a name the same function binds
// to a FindStringSubmatch / FindSubmatch call, or is the call itself.
func secondIndexSites(fset *token.FileSet, f *ast.File) []string {
	var out []string
	isSubmatchCall := func(e ast.Expr) bool {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && (sel.Sel.Name == "FindStringSubmatch" || sel.Sel.Name == "FindSubmatch")
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		bound := map[string]bool{}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok {
				for i, rhs := range as.Rhs {
					if i < len(as.Lhs) && isSubmatchCall(rhs) {
						if id, ok := as.Lhs[i].(*ast.Ident); ok {
							bound[id.Name] = true
						}
					}
				}
			}
			return true
		})
		isSubmatchValue := func(e ast.Expr) bool {
			ix, ok := e.(*ast.IndexExpr)
			if !ok {
				return false
			}
			if isSubmatchCall(ix.X) {
				return true
			}
			id, ok := ix.X.(*ast.Ident)
			return ok && bound[id.Name]
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch e := n.(type) {
			case *ast.IndexExpr:
				if isSubmatchValue(e.X) {
					out = append(out, fset.Position(e.Pos()).String()+" "+types.ExprString(e))
				}
			case *ast.SliceExpr:
				if isSubmatchValue(e.X) {
					out = append(out, fset.Position(e.Pos()).String()+" "+types.ExprString(e))
				}
			}
			return true
		})
	}
	return out
}

func TestRegexGroupPositionCensus_NoSubmatchValueIsIndexed(t *testing.T) {
	fset, files := productionFiles(t)
	for _, f := range files {
		for _, s := range secondIndexSites(fset, f) {
			t.Errorf("a submatch value is indexed or sliced — an unmatched group is \"\" there: %s", s)
		}
	}
	// Positive probe: the same walk over a source that does it finds both forms.
	probe := `package p
import "regexp"
var re = regexp.MustCompile("(a)?")
func f(s string) byte {
	m := re.FindStringSubmatch(s)
	_ = re.FindStringSubmatch(s)[1][1:]
	return m[1][0]
}`
	pf, err := parser.ParseFile(fset, "probe.go", probe, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := secondIndexSites(fset, pf); len(got) != 2 {
		t.Fatalf("the walk finds %d of the 2 indexed submatch values in the probe: %v", len(got), got)
	}
}
