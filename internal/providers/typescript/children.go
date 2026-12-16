package typescript

import (
	ts "github.com/odvcencio/gotreesitter"

	"github.com/codefit-cli/codefit/internal/core/ruleengine"
	"github.com/codefit-cli/codefit/internal/core/syntax"
)

// [children] THE ONE WAY THIS PACKAGE READS NAMED CHILDREN.
//
// tree-sitter reports a comment as a NAMED child of the node it sits in. Read
// positionally, a comment is "the first argument" of `app.get(/* c */ "/u", h)`,
// "the last argument" of `app.get("/u", h, /* c */)`, "the only child" of
// `await /* c */ params`, and the sibling that separates `@Get(':id')` from its
// method. On the base of docs/specs/comment-transparent-matching.md that hid
// whole routes, dropped class and method guards, lost IDOR, over-fetching and
// N+1 items, and counted `@UseGuards(/* AuthGuard */)` as a guard.
//
// So every read of named children in this package — positional reads, counts,
// await unwraps, sibling scans, full collections, the fallback of [field] and
// the tree walks — goes through codeNamedChildren, which leaves comments out.
// The comment node types are the rule matcher's, from one definition
// (ruleengine.IsCommentType), so a rule and a surface query never disagree on
// what is code. A walk that skips comments loses nothing: no surface visitor
// dispatches on a comment type.
//
// TestChildrenLock_EveryChildReadGoesThroughTheAccessor fails when a production
// file of this package calls, outside its allowlist, a method or function named
// in lockedChildReads (children_lock_test.go): Child, ChildCount, Children,
// NamedChild, NamedChildCount, FieldNameForChild, NextSibling, PrevSibling,
// DescendantForByteRange, NamedDescendantForByteRange, DescendantForPointRange,
// NamedDescendantForPointRange, NodeAtByte, NamedNodeAtByte,
// DescendantForUTF16Range, NamedDescendantForUTF16Range, the ten TreeCursor
// Goto moves to a child or a sibling, NewTreeCursor, NewTreeCursorFromTree,
// TreeCursor, Walk, NewQuery and NewQueryWithOptions. The match is by selector
// name. A read the lock cannot see is one that reaches a child without any of
// those names, for example through a helper defined in another package.
//
// What it does not change: field reads (ChildByField) are not locked and do
// not go through the accessor, and a field read CAN return a comment: in a
// class field with a modifier (`private t /*c*/ = 1`) the parser gives the
// comment the field `value` of public_field_definition
// (TestFieldRead_AModifiedClassFieldGivesItsCommentTheValueField). No field
// read of this package reads `value` on that node type: its `value` reads are
// on variable_declarator, pair and pair_pattern, checked by type at each site.
// A snippet or a bound text is still the source slice, comments included.

// codeNamedChildren returns n's named children with comments left out, in
// order. It is the one loop; every other reader delegates to it.
func codeNamedChildren(n *ts.Node, lang *ts.Language) []*ts.Node {
	if n == nil {
		return nil
	}
	var out []*ts.Node
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c != nil && !ruleengine.IsCommentType(c.Type(lang)) {
			out = append(out, c)
		}
	}
	return out
}

// codeChildren is codeNamedChildren for the provider's syntax.Node. Every
// syntax.Node this provider builds is a tsNode (node.go); nil — the value
// [tsNode.wrap] returns for an absent node — has no children.
func codeChildren(n syntax.Node) []syntax.Node {
	w, ok := n.(tsNode)
	if !ok || w.n == nil {
		return nil
	}
	kids := codeNamedChildren(w.n, w.lang)
	if len(kids) == 0 {
		return nil
	}
	out := make([]syntax.Node, len(kids))
	for i, k := range kids {
		out[i] = w.wrap(k)
	}
	return out
}
