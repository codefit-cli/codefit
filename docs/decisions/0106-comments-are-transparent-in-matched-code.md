# 0106 — Comments are transparent in matched code, forbidden in patterns, and read through one accessor

Date: 2026-12-16
Status: accepted
Feature `comment-transparent-matching`; contract in
[the spec](../specs/comment-transparent-matching.md). Builds on
[ADR 0083](0083-detection-is-per-language-the-rule-engine-is-typescripts.md) (the rule engine is
TypeScript's detection mechanism). No earlier ADR is edited.

## Context

tree-sitter reports a comment as a **named** child of the node it sits in. Two parts of codefit
read named children and took a comment for code:

- the rule matcher compared named-child counts exactly, so a comment inside the matched construct
  silenced each of the nine shipped TypeScript security rules at some position, and a comment
  filling an argument slot made `md5(/* x */)` and `eval(/* code */)` fire;
- the TypeScript provider's surface code read arguments, decorators and `await` operands by
  position, so a comment hid routes, dropped guards, lost items, flipped facts, and counted
  `@UseGuards(/* AuthGuard */)` as a guard.

An attack on the first draft of the fix showed that a positional helper for the surface code
would miss 8 of the 25 unsafe sites (counts, `await` unwraps, sibling scans and full collections
are not positional reads), and that a comment in a rule pattern compiled and then matched
nothing.

## Decision

1. **The matcher skips comments on the code side, by node type.** `comment` and `html_comment`
   are skipped when a code node's children are counted and paired, for every pattern-bearing
   operator. The test is the node type, never an "extra" flag (an `ERROR` node can be an extra).
   `skeleton()` is unchanged: it still cuts every named child out, comments included. A
   metavariable never binds a comment; a code node holding only comments compares with a
   childless pattern node by skeleton. A bound metavariable keeps the source slice, comments
   included.
2. **A comment in a pattern is a compile error**, located by rule id, operator, pattern, comment
   text and byte offset.
3. **The TypeScript provider reads named children through one accessor** (`children.go`) that
   leaves the same two types out. The practice checks' existing `namedChildren` delegates to it,
   and so does the `"use server"` prologue scan; every positional read, count, `await` unwrap,
   sibling scan, full collection, the fallback of `field()` and the tree walks go through it. A
   `go/ast` test fails when production code in the package calls, outside an allowlist whose
   every entry carries its reason, a method or function named `Child`, `ChildCount`,
   `Children`, `NamedChild`, `NamedChildCount`, `FieldNameForChild`, `NextSibling`,
   `PrevSibling`, `DescendantForByteRange`, `NamedDescendantForByteRange`,
   `DescendantForPointRange`, `NamedDescendantForPointRange`, `NodeAtByte`, `NamedNodeAtByte`,
   `GotoFirstChild`, `GotoLastChild`, `GotoNextSibling`, `GotoPrevSibling`,
   `GotoFirstNamedChild`, `GotoLastNamedChild`, `GotoNextNamedSibling`, `GotoPrevNamedSibling`,
   `GotoFirstChildForByte`, `GotoFirstChildForPoint`, `DescendantForUTF16Range`,
   `NamedDescendantForUTF16Range`, `NewTreeCursor`, `NewTreeCursorFromTree`,
   `TreeCursor`, `Walk`, `NewQuery` or `NewQueryWithOptions`. A second test derives that list
   from the real node API by reflection over `*ts.Node`, `*ts.Tree`, `*ts.TreeCursor`,
   `*ts.BoundTree` and `syntax.Node` — every method whose name contains `Child`, `Sibling`,
   `Descendant`, `NodeAt`, `Goto` or `Cursor`, or that returns a node — so a method the library
   adds fails until it is decided. Those four library types are every type of the gotreesitter
   v0.54.0 root package with a method that returns a node. Two exported structs carry a node
   in a field instead: `QueryCapture`, reachable only through a `Query`, whose constructors are
   locked, and `Injection`, reachable only through an `InjectionParser`, which is neither
   reflected nor locked. Other packages of the module are not reflected. The match is by
   name: a read through a helper in another package is not seen. The first version of this
   lock matched only `NamedChild` and `NamedChildCount`; an independent verifier proved that
   `Child`, `ChildCount`, `Children`, the sibling reads, a cursor and a descendant lookup
   passed it, and a recheck proved the same for the `*ts.Tree` lookups by UTF-16 range; the
   lock was widened both times in the same change.
   **Field reads are not locked, and they CAN return a comment.** In a class field with a
   modifier (`private t /*c*/ = 1`, `static`, `abstract`, `readonly`) the parser gives the
   comment the field `value` of `public_field_definition`; without a modifier it does not. It
   is the only parent type and field measured where a comment carries a field (none over
   13,380 comment nodes of corpora A–D and the repository's TypeScript test data). The
   provider's 146 field reads include 12 of `value`, all on `variable_declarator`, `pair` or
   `pair_pattern` and type-checked at each site, so none reads that node today; a test pins the
   parser fact for whoever adds one. An earlier draft of this ADR said a comment never carries
   a field name; the independent verifier disproved it.
4. **One definition of a comment.** `ruleengine.IsCommentType` is exported and the provider's
   accessor calls it, so a rule and a surface query never disagree on what is code. The names
   are JS/TS grammar facts living in the core, the same call the matcher already makes for
   metavariable syntax and trivial wrappers.
5. **Non-comment forms that silence a rule are declared, not fixed here**: parentheses, `as`,
   `satisfies`, non-null `!`, optional chaining, type arguments, an extra argument and the rest
   of the list under `ts.comments-and-unmatched-forms`, each pinned as a negative fixture.

## Alternatives rejected

- **Filter comments inside the `syntax.Node` adapter** (make `tsNode.NamedChild` skip them). The
  matcher's skeleton cuts named children out of the node's text to find its own tokens; an adapter
  that hid comments would leave their text in the skeleton and break every comparison next to a
  comment. It would also change what the parse-status and practice code see, without a decision
  for each.
- **Decide by "extra" instead of by type.** tree-sitter can mark an `ERROR` node as an extra, and
  `syntax.Node` exposes no such flag.
- **A positional helper for the surface code only.** Measured by the attack: it misses counts,
  unwraps, sibling scans and collections — 8 of 25 sites.
- **Strip comments from the source before parsing.** Byte offsets and lines would no longer match
  the file, and snippets and finding lines would move.

## Consequences

- Behavior a user can notice: `md5(/* x */)`, `eval(/* code */)` and
  `Math.random().toString(/*36*/)` no longer fire; `@UseGuards(/* AuthGuard */)` reports
  `known_authz_detected=false`; the practice checks also leave out `html_comment`.
- A differential through the real MCP handlers over four private corpora, the repository's
  TypeScript test data and the repository as a Go project gave byte-identical output for
  `codefit-scan-security`, `codefit-scan-all`, `codefit-check-practices` and the four
  `codefit-surface-*` tools; `codefit-coverage` differs only by the new TypeScript entry. The
  corpora hold few of the target shapes (28 comments inside argument lists in 1,499 files), so
  this shows the change breaks nothing; the tests show that it works.
- Matching cost on the largest corpus rose about 5% (median 6.03 s to 6.36 s for
  `AnalyzeSecurity` over its files): counting code children reads each child once more, and no
  slice is built per comparison.
