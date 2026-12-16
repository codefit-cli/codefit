package typescript_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// SPEC: docs/specs/comment-transparent-matching.md, rule A3.
//
// tree-sitter reports a comment as a named child. Every read of named children
// in this package goes through ONE accessor that leaves comments out
// (children.go); a read that bypasses it can count or position a comment as
// code again — which is how 25 surface sites hid routes and dropped guards.
// This lock fails when production code in this package calls NamedChild or
// NamedChildCount anywhere but in the allowlist below. Every entry carries its
// written reason, and an entry that no longer matches any call is a failure
// too, so the allowlist cannot rot into a blanket exemption.
var namedChildReadAllowlist = map[string]string{
	"node.go:NamedChildCount": "the syntax.Node adapter: tsNode.NamedChildCount implements the interface " +
		"by forwarding to the gotreesitter node. It is the raw read the accessor is built on, not a consumer.",
	"node.go:NamedChild": "the syntax.Node adapter: tsNode.NamedChild implements the interface by " +
		"forwarding to the gotreesitter node.",
	"children.go:codeNamedChildren": "the accessor itself: the one loop that reads every named child and " +
		"leaves comments out.",
}

// namedChildReads returns "file:enclosing function" for every selector named
// NamedChild or NamedChildCount in the Go source files of dir that are not
// tests, with the count of occurrences.
func namedChildReads(t *testing.T, dir string) map[string]int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	out := map[string]int{}
	files := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		files++
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				// A package-level var initializer can read children too.
				ast.Inspect(decl, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok && isNamedChildRead(sel) {
						out[name+":<package level>"]++
					}
					return true
				})
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && isNamedChildRead(sel) {
					out[name+":"+fn.Name.Name]++
				}
				return true
			})
		}
	}
	if files == 0 {
		t.Fatalf("no production Go file found in %s: the lock would pass by vacuity", dir)
	}
	return out
}

func isNamedChildRead(sel *ast.SelectorExpr) bool {
	return sel.Sel.Name == "NamedChild" || sel.Sel.Name == "NamedChildCount"
}

func TestChildrenLock_EveryNamedChildReadGoesThroughTheAccessor(t *testing.T) {
	reads := namedChildReads(t, ".")
	var offenders []string
	for site, n := range reads {
		if _, ok := namedChildReadAllowlist[site]; !ok {
			offenders = append(offenders, site+" ("+strconv.Itoa(n)+" reads)")
		}
	}
	sort.Strings(offenders)
	for _, o := range offenders {
		t.Errorf("%s reads named children directly; read them through codeChildren (or the practices "+
			"namedChildren, which delegates to it), or add an allowlist entry with its written reason", o)
	}
	for site := range namedChildReadAllowlist {
		if reads[site] == 0 {
			t.Errorf("allowlist entry %q matches no read: remove it (a ghost entry is a blanket exemption)", site)
		}
	}
}

// TestChildrenLock_TheScanFindsARead is the positive control: the scanner, run
// over a file that reads a named child, reports it. Without it an always-empty
// scan would pass the lock above.
func TestChildrenLock_TheScanFindsARead(t *testing.T) {
	dir := t.TempDir()
	src := "package p\n\nfunc g(n interface{ NamedChild(int) any }) any { return n.NamedChild(0) }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := namedChildReads(t, dir); got["x.go:g"] != 1 {
		t.Fatalf("the scanner missed a NamedChild read: %v", got)
	}
}
