package typescript

import (
	"testing"

	"github.com/codefit-cli/codefit/internal/core/syntax"
	"github.com/codefit-cli/codefit/internal/providers"
)

// SPEC: docs/specs/comment-transparent-matching.md, rules A1 and A2. These pin
// the accessor and the positional fallback of field() on trees the REAL parser
// builds; the surface-level rows are in comment_surface_test.go.

func parseForChildren(t *testing.T, path, src string) syntax.Node {
	t.Helper()
	root, err := (&Provider{}).Parse(providers.SourceFile{Path: path, Content: []byte(src)})
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return root
}

func firstOfType(n syntax.Node, typ string) syntax.Node {
	if n == nil {
		return nil
	}
	if n.Type() == typ {
		return n
	}
	for _, c := range codeChildren(n) {
		if hit := firstOfType(c, typ); hit != nil {
			return hit
		}
	}
	return nil
}

// TestCodeChildren_LeavesBothCommentTypesOut: the arguments below hold a
// comment, an html_comment and two code children; the accessor returns the two
// code children, in order.
func TestCodeChildren_LeavesBothCommentTypesOut(t *testing.T) {
	root := parseForChildren(t, "x.ts", "f(/* c */ a,\n<!-- h\nb);")
	args := firstOfType(root, "arguments")
	if args == nil {
		t.Fatal("no arguments node")
	}
	if args.NamedChildCount() != 4 {
		t.Fatalf("precondition: the parser gives the arguments 4 named children (2 of them comments), got %d",
			args.NamedChildCount())
	}
	got := codeChildren(args)
	if len(got) != 2 || string(got[0].Text()) != "a" || string(got[1].Text()) != "b" {
		texts := make([]string, len(got))
		for i, c := range got {
			texts[i] = string(c.Text())
		}
		t.Fatalf("codeChildren = %q, want [a b]", texts)
	}
	if codeChildren(nil) != nil {
		t.Error("codeChildren(nil) must be nil")
	}
}

// TestField_PositionalFallbackSkipsComments covers idor.go:759 on the base
// commit. The fallback runs only when the grammar field is absent; a declarator
// without an initializer is the shape where it is. With a comment between the
// name and the type annotation, the fallback returned the comment as the
// "value"; without the comment it returns the type annotation (a quirk of the
// fallback that predates this change and is not changed by it). The commented
// declarator must read exactly like the control. No surface caller makes the
// difference observable (each one ignores both values), so the helper is pinned
// directly on the real parser's tree.
func TestField_PositionalFallbackSkipsComments(t *testing.T) {
	read := func(src string) string {
		vd := firstOfType(parseForChildren(t, "x.ts", src), "variable_declarator")
		if vd == nil {
			t.Fatalf("no variable_declarator in %q", src)
		}
		if vd.ChildByField("value") != nil {
			t.Fatalf("precondition: %q has a value field, so the fallback is not reached", src)
		}
		v := field(vd, "value", 1)
		if v == nil {
			return "<nil>"
		}
		return v.Type()
	}
	ctl := read("let v: number;")
	if ctl != "type_annotation" {
		t.Fatalf("control: the fallback on let v: number; read %s, want type_annotation", ctl)
	}
	if got := read("let v /* c */: number;"); got != ctl {
		t.Errorf("field(declarator, value, 1) with a comment read %s, the control reads %s: the fallback "+
			"took a comment for a child", got, ctl)
	}
}

// TestPracticesNamedChildren_IsTheSameAccessor: the practice checks read through
// the shared loop, so an html_comment is left out there too (a declared
// behavior change: they already left out comment).
func TestPracticesNamedChildren_IsTheSameAccessor(t *testing.T) {
	root := parseForChildren(t, "x.ts", "f(/* c */ a,\n<!-- h\nb);")
	tsRoot := root.(tsNode)
	f := &practicesFile{lang: tsRoot.lang, src: tsRoot.src}
	args := firstOfType(root, "arguments").(tsNode)
	got := f.namedChildren(args.n)
	if len(got) != 2 || f.text(got[0]) != "a" || f.text(got[1]) != "b" {
		t.Fatalf("practices namedChildren returned %d children, want a and b", len(got))
	}
}
