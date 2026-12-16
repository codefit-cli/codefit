package typescript_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	ts "github.com/odvcencio/gotreesitter"

	"github.com/codefit-cli/codefit/internal/core/syntax"
)

// SPEC: docs/specs/comment-transparent-matching.md, rule A3.
//
// tree-sitter reports a comment as a named child. Every read of children in
// this package goes through ONE accessor that leaves comments out
// (children.go); a read that bypasses it can count or position a comment as
// code again — which is how 25 surface sites hid routes and dropped guards.
//
// This lock fails when production code in this package calls one of the
// methods in lockedChildReads anywhere but in the allowlist below. The lock is
// by NAME: it matches a selector with that name on any receiver, so it cannot
// be fooled by a type alias or a wrapper, and it would also flag an unrelated
// method of the same name (none exists in the package today). Every allowlist
// entry carries its written reason, and an entry that no longer matches any
// call is a failure too, so the allowlist cannot rot into a blanket exemption.

// lockedChildReads is every method or function of the node API that can hand
// back, count or position a comment. How the list was derived, and how it is
// kept true (TestChildrenLock_TheLockedListIsTheRealAPI):
//
//   - Reflection over the real types *ts.Node, *ts.Tree, *ts.TreeCursor,
//     *ts.BoundTree and the syntax.Node interface lists every exported method
//     whose name contains Child, Sibling, Descendant, NodeAt, Goto or Cursor, or
//     that returns a node (*ts.Node, []*ts.Node, syntax.Node, []syntax.Node).
//     Each one is either in this list or in notLockedChildReads with its
//     reason; a method the library adds in an upgrade fails the test until
//     someone decides. These four are every exported type of the gotreesitter
//     v0.54.0 root package with a method that returns a node (read from its
//     source). Two exported structs carry a node in a field instead:
//     QueryCapture, reachable only through a Query, whose constructors are
//     locked below, and Injection, reachable only through an InjectionParser,
//     which is neither reflected nor locked (the package uses none). Other
//     packages of the gotreesitter module are not reflected.
//   - Package-level functions cannot be enumerated by reflection. The ones
//     here (cursor constructors, the tree walker, query constructors) were read
//     from the gotreesitter v0.54.0 source; the test references each one, so a
//     rename or removal breaks the build of the test.
var lockedChildReads = []string{
	// *ts.Node and syntax.Node: positional reads, counts and full collections.
	"Child", "ChildCount", "Children", "NamedChild", "NamedChildCount", "FieldNameForChild",
	// *ts.Node: siblings.
	"NextSibling", "PrevSibling",
	// *ts.Node: lookups by position, which return a comment when the position
	// falls inside one.
	"DescendantForByteRange", "NamedDescendantForByteRange", "DescendantForPointRange",
	"NamedDescendantForPointRange", "NodeAtByte", "NamedNodeAtByte",
	// *ts.Tree: the same lookups by UTF-16 position (NodeAtByte and
	// NamedNodeAtByte above also exist on *ts.Tree).
	"DescendantForUTF16Range", "NamedDescendantForUTF16Range",
	// *ts.TreeCursor: every move to a child or a sibling.
	"GotoFirstChild", "GotoLastChild", "GotoNextSibling", "GotoPrevSibling", "GotoFirstNamedChild",
	"GotoLastNamedChild", "GotoNextNamedSibling", "GotoPrevNamedSibling", "GotoFirstChildForByte",
	"GotoFirstChildForPoint",
	// Cursor constructors (package functions and *ts.BoundTree.TreeCursor).
	"NewTreeCursor", "NewTreeCursorFromTree", "TreeCursor",
	// The tree walker visits comments as nodes.
	"Walk",
	// Query constructors: a wildcard or anchored query pattern can capture a
	// comment.
	"NewQuery", "NewQueryWithOptions",
}

// lockedPackageFuncs are the entries of lockedChildReads that are package
// functions, referenced here so the test stops compiling if the library
// renames or removes one.
var lockedPackageFuncs = map[string]any{
	"NewTreeCursor":         ts.NewTreeCursor,
	"NewTreeCursorFromTree": ts.NewTreeCursorFromTree,
	"Walk":                  ts.Walk,
	"NewQuery":              ts.NewQuery,
	"NewQueryWithOptions":   ts.NewQueryWithOptions,
}

// notLockedChildReads are the methods the reflection filter finds that are
// not locked, each with its reason.
var notLockedChildReads = map[string]string{
	"ChildByField": "syntax.Node and *ts.BoundTree: a field read. NOT because a comment never carries a " +
		"field: in a class field with a modifier (`private t /*c*/ = 1`) the parser gives the comment the " +
		"field `value`, so a `value` read on public_field_definition returns the comment " +
		"(TestFieldRead_AModifiedClassFieldGivesItsCommentTheValueField). Field reads are not locked " +
		"because every production field read of `value` is on variable_declarator, pair or pair_pattern " +
		"(type-checked at each site), never on public_field_definition, and that is the only parent type " +
		"and field where a comment carried a field in the synthetic shapes of the spec; over 13,380 comment " +
		"nodes of corpora A-D and the repository's TypeScript test data none did.",
	"ChildByFieldName": "*ts.Node: the same field read as ChildByField, with the same limit.",
	"GotoChildByFieldID": "*ts.TreeCursor: a field move, with the same limit as ChildByField; the package " +
		"builds no cursor (the constructors are locked).",
	"GotoChildByFieldName": "*ts.TreeCursor: the same field move as GotoChildByFieldID.",
	"Parent":               "*ts.Node: moves up. A comment has no children, so no node's parent is a comment.",
	"RootNode": "*ts.Tree and *ts.BoundTree: the root, which is the program node (or an ERROR node when " +
		"the parse stops), never a comment.",
	"RootNodeWithOffset": "*ts.Tree: the same root as RootNode.",
	"CurrentNode": "*ts.TreeCursor: the node the cursor is on; a cursor is built only by a locked " +
		"constructor and reaches a child only by a locked move.",
	"GotoParent": "*ts.TreeCursor: moves up. A comment has no children, so no node's parent is a " +
		"comment and the cursor never lands on one going up.",
	"PreGotoState": "*ts.Node: a parser state id, not a navigation; the filter matches it only because " +
		"its name contains Goto.",
}

// childAPIName is the reflection filter that finds candidate methods.
var childAPIName = regexp.MustCompile(`Child|Sibling|Descendant|NodeAt|Goto|Cursor`)

// childReadAllowlist is keyed "file:enclosing function:method".
var childReadAllowlist = map[string]string{
	"node.go:NamedChildCount:NamedChildCount": "the syntax.Node adapter: tsNode.NamedChildCount implements " +
		"the interface by forwarding to the gotreesitter node. It is the raw read the accessor is built on, " +
		"not a consumer.",
	"node.go:NamedChild:NamedChild": "the syntax.Node adapter: tsNode.NamedChild implements the interface " +
		"by forwarding to the gotreesitter node.",
	"children.go:codeNamedChildren:NamedChildCount": "the accessor itself: the one loop that reads every " +
		"named child and leaves comments out.",
	"children.go:codeNamedChildren:NamedChild": "the accessor itself.",
	"parsestatus.go:firstNode:ChildCount": "an exhaustive pre-order search for the first ERROR or MISSING " +
		"node (its three callers pass IsError, IsMissing or both). It visits every child, so a comment " +
		"only adds one more visited node: it cannot hide a node or shift a position, and a comment is " +
		"neither ERROR nor MISSING.",
	"parsestatus.go:firstNode:Child": "the same exhaustive search as firstNode:ChildCount.",
	"practices.go:hasToken:ChildCount": "keeps only ANONYMOUS children (the `async` of a function, the " +
		"`type` of an import); a comment is a named node, so it is skipped by the IsNamed check.",
	"practices.go:hasToken:Child": "the same anonymous-token loop as hasToken:ChildCount.",
}

// childReads returns "file:enclosing function:method" for every selector whose
// name is in lockedChildReads, in the Go source files of dir that are not
// tests, with the count of occurrences.
func childReads(t *testing.T, dir string) map[string]int {
	t.Helper()
	locked := map[string]bool{}
	for _, m := range lockedChildReads {
		locked[m] = true
	}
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
			scope := "<package level>" // a package-level var initializer can read children too
			if fn, ok := decl.(*ast.FuncDecl); ok {
				scope = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && locked[sel.Sel.Name] {
					out[name+":"+scope+":"+sel.Sel.Name]++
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

func TestChildrenLock_EveryChildReadGoesThroughTheAccessor(t *testing.T) {
	reads := childReads(t, ".")
	var offenders []string
	for site, n := range reads {
		if _, ok := childReadAllowlist[site]; !ok {
			offenders = append(offenders, site+" ("+strconv.Itoa(n)+" reads)")
		}
	}
	sort.Strings(offenders)
	for _, o := range offenders {
		t.Errorf("%s reads children directly; read them through codeChildren (or the practices "+
			"namedChildren, which delegates to it), or add an allowlist entry with its written reason", o)
	}
	for site := range childReadAllowlist {
		if reads[site] == 0 {
			t.Errorf("allowlist entry %q matches no read: remove it (a ghost entry is a blanket exemption)", site)
		}
	}
}

// TestChildrenLock_TheLockedListIsTheRealAPI keeps lockedChildReads derived from
// the library instead of from memory: every candidate method of the real types
// is decided (locked or not locked with a reason), and every decided name
// exists in the real API.
func TestChildrenLock_TheLockedListIsTheRealAPI(t *testing.T) {
	types := []reflect.Type{
		reflect.TypeOf((*ts.Node)(nil)),
		reflect.TypeOf((*ts.Tree)(nil)),
		reflect.TypeOf((*ts.TreeCursor)(nil)),
		reflect.TypeOf((*ts.BoundTree)(nil)),
		reflect.TypeOf((*syntax.Node)(nil)).Elem(),
	}
	nodeOut := map[reflect.Type]bool{
		reflect.TypeOf((*ts.Node)(nil)):            true,
		reflect.TypeOf([]*ts.Node(nil)):            true,
		reflect.TypeOf((*syntax.Node)(nil)).Elem(): true,
		reflect.TypeOf([]syntax.Node(nil)):         true,
	}
	locked := map[string]bool{}
	for _, m := range lockedChildReads {
		locked[m] = true
	}
	real := map[string]bool{}
	surfaced := map[string]bool{} // the methods the filter flags
	for _, typ := range types {
		for i := 0; i < typ.NumMethod(); i++ {
			m := typ.Method(i)
			name := m.Name
			real[name] = true
			handsOutANode := false
			for o := 0; o < m.Type.NumOut(); o++ {
				handsOutANode = handsOutANode || nodeOut[m.Type.Out(o)]
			}
			if !childAPIName.MatchString(name) && !handsOutANode {
				continue
			}
			surfaced[name] = true
			if _, skip := notLockedChildReads[name]; !locked[name] && !skip {
				t.Errorf("%s.%s can reach a child, a sibling or a cursor: add it to lockedChildReads, or to "+
					"notLockedChildReads with its written reason", typ, name)
			}
		}
	}
	for name := range lockedPackageFuncs {
		real[name] = true
	}
	for _, name := range lockedChildReads {
		if !real[name] {
			t.Errorf("lockedChildReads names %q, which is not a method of the node API nor a referenced "+
				"package function", name)
		}
	}
	for name := range notLockedChildReads {
		// A not-locked entry the filter does not flag is a ghost: the filter
		// went blind to it, or it left the API.
		if !surfaced[name] {
			t.Errorf("notLockedChildReads names %q, which the filter no longer flags on the node API", name)
		}
	}
}

// TestChildrenLock_TheScanFindsEveryLockedRead is the positive control: the
// scanner, run over a file that calls every locked name — and, written out, the
// forms an independent verifier proved the first lock missed — reports each.
// Without it an always-empty scan would pass the lock above.
func TestChildrenLock_TheScanFindsEveryLockedRead(t *testing.T) {
	verifierForms := map[string]string{
		"child":       "n.Child(i)",
		"childCount":  "n.ChildCount()",
		"children":    "n.Children()",
		"nextSibling": "n.NextSibling()",
		"prevSibling": "n.PrevSibling()",
		"cursor":      "ts.NewTreeCursor(n, nil).GotoFirstChild()",
		"descendant":  "n.NamedDescendantForByteRange(0, 1)",
		"treeNamed":   "t.NamedDescendantForUTF16Range(1, 2)",
		"tree":        "t.DescendantForUTF16Range(1, 2)",
	}
	dir := t.TempDir()
	var src strings.Builder
	src.WriteString("package p\n\n")
	for name, form := range verifierForms {
		src.WriteString("func " + name + "() { _ = " + form + " }\n")
	}
	for _, m := range lockedChildReads {
		src.WriteString("func each" + m + "() { _ = n." + m + "() }\n")
	}
	src.WriteString("var pkgLevel = n.Child(0)\n")
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	got := childReads(t, dir)
	for name, form := range verifierForms {
		found := 0
		for site, n := range got {
			if strings.HasPrefix(site, "x.go:"+name+":") {
				found += n
			}
		}
		if found == 0 {
			t.Errorf("the scanner missed %s", form)
		}
	}
	for _, m := range lockedChildReads {
		if got["x.go:each"+m+":"+m] != 1 {
			t.Errorf("the scanner missed a %s read", m)
		}
	}
	if got["x.go:<package level>:Child"] != 1 {
		t.Errorf("the scanner missed a package-level read: %v", got)
	}
}
