# Spec — Comments are transparent in the code a TypeScript rule or surface query reads

**Status:** design contract, written before the code (feature `comment-transparent-matching`).
Like every file in `docs/specs/`, it does not declare delivery state: `COVERAGE.md`, the
coverage manifest and the CHANGELOG say what `main` does.

## The problem, as measured

tree-sitter reports a comment as a **named** child of whatever node it sits inside. Two pieces
of codefit read named children positionally or by count, and both treated a comment as code:

1. **The rule matcher** (`internal/core/ruleengine/matcher.go`) required the pattern node and
   the code node to have exactly the same number of named children. A comment inside the
   matched construct added one, so the pattern stopped matching. All nine shipped TypeScript
   security rules (SEC-001, SEC-010, SEC-011, SEC-014, SEC-058, SEC-079, SEC-080 at high;
   SEC-052, SEC-053 at medium) went silent with a comment in at least one position — before an
   argument, between an object and its property, after the last argument with a line comment
   that forces a newline, and the `html_comment` forms (`<!--` and `-->` at the start of a line).
   The same exact count also produced false positives: `md5(/* x */)` and `eval(/* code */)`
   fired, because the comment filled the argument slot the metavariable was waiting for.
2. **The surface code** of the TypeScript provider (`internal/providers/typescript/`) read
   "the first argument", "the last argument", "the only child of the `await`", "the decorator
   right before this method" and similar positions straight from the named children. A comment
   in one of those positions hid a whole Express or Fastify route, dropped a NestJS class or
   method guard, lost an IDOR, over-fetching or N+1 item, or flipped `awaited_in_loop` and
   `authz_result_used`. The attack round on this design counted 25 logical sites (26 line
   ranges, listed under "Surface sites" below).
3. **A commented-out guard was counted as a guard.** `@UseGuards(/* AuthGuard */)` reported
   `known_authz_detected=true`: the guard collection took every named child of the decorator's
   arguments, and the NestJS guard names are recorded by presence, so the comment's text became
   a guard name.

A comment in a rule *pattern* was the mirror problem: it compiled, the pattern then required a
comment in the code at that exact position, and the rule matched nothing, with no error.

### Census: where comments live in real code

Measured over corpora A–D (1,499 `.ts`/`.tsx` files, declaration files excluded; parsed by the
provider's own parser), counting every comment node by the type of its parent:

| parent type | comments |
|---|---:|
| `statement_block` | 5,767 |
| `program` | 4,249 |
| `jsx_expression` | 1,117 |
| `object` | 771 |
| `interface_body` | 727 |
| `class_body` | 137 |
| `array` | 114 |
| `parenthesized_expression` | 44 |
| `arguments` | 28 |
| `member_expression` | 13 |
| `formal_parameters` | 7 |
| `binary_expression` | 5 |
| eleven other parent types (fewer than 50 each) | 99 |
| **total** | **13,078** |

`html_comment` nodes: **0**. Comments are common in blocks and object literals and rare inside
the constructs the nine rules match (arguments, member expressions, binary expressions). That
is why the differential over these corpora (below) can show that the change breaks nothing, and
cannot show that it works: the corpora hold almost none of the target shapes. The tests carry
that proof instead.

## The matcher (rules S5)

What it receives: a compiled pattern node and a code node, both `syntax.Node`. What it returns:
whether the pattern matches and the metavariable bindings, as before.

- **M1 — Transparent kinds, by node TYPE.** A node whose type is `comment` or `html_comment` is
  a comment. The test is the node type, never an "extra" flag: tree-sitter can mark an `ERROR`
  node as an extra, and an `ERROR` node is not a comment. `syntax.Node` exposes no extra flag in
  any case.
- **M2 — Code side only.** When the matcher counts a code node's named children and pairs them
  with the pattern's, it skips comments. This holds for `pattern`, `pattern-either`,
  `pattern-not` and `pattern-inside` alike, because all four go through the same matcher.
- **M3 — The skeleton is unchanged.** `skeleton()` still cuts every named child out of a node's
  text, comments included, so a comment between two tokens (`db /*c*/ .query`) disappears from
  the skeleton exactly as before.
- **M4 — A node holding only comments compares with a childless pattern node by skeleton.**
  `Math.random(/*c*/)` has one named child (the comment) where the pattern `Math.random()` has
  none; they are compared by skeleton, so both read `()`. The comparison fails open when a
  skeleton cannot be read, like every skeleton comparison in the matcher.
- **M5 — A metavariable never binds a comment.**
- **M6 — Object subset matching ignores comment members** (`{ /*c*/ apiKey: "x" }`).
- **M7 — Bound text is the source slice.** A metavariable bound to `a /*c*/ + b` carries the
  comment in its text, and `metavariable-regex`, `metavariable-name` and
  `metavariable-value-veto` read that text. A repeated metavariable compares by text, so
  `$X ... $X` does not match when only one occurrence carries a comment. Declared, not fixed.
- **M8 — A comment in a pattern is a compile error.** Every pattern string is parsed at compile
  time; a parsed pattern that contains a `comment` or `html_comment` node anywhere (leading,
  interior or trailing) fails the whole compile with a located message: the rule id, the
  operator, the pattern text, the comment's text and its byte offset in the pattern. No shipped
  pattern contains one.
- **Cost.** The count and the pairing walk the code node's children without building a slice.

## The surface (rules S6 and S7)

- **A1 — One accessor.** The TypeScript provider reads named children through one function that
  leaves comments out (same two types as M1). It replaces the existing `namedChildren` of
  `practices.go`, which becomes a call to it, and the comment skip in the `"use server"`
  prologue scan of `serveraction.go`. There is no second implementation.
- **A2 — Every read goes through it.** Positional reads, counts, the `await` unwraps, the
  sibling scans (decorator → class, decorator → method), the full collections (`@UseGuards`
  arguments, middleware, `preHandler` arrays), the positional fallback of `field()`, and the
  tree walks. A walk that skips comments loses nothing: no surface visitor dispatches on a
  comment type.
- **A3 — The lock.** A test parses every non-test Go file of the package with `go/ast` and fails
  when a selector named `Child`, `ChildCount`, `Children`, `NamedChild`, `NamedChildCount`,
  `FieldNameForChild`, `NextSibling`, `PrevSibling`, `DescendantForByteRange`,
  `NamedDescendantForByteRange`, `DescendantForPointRange`, `NamedDescendantForPointRange`,
  `NodeAtByte`, `NamedNodeAtByte`, `GotoFirstChild`, `GotoLastChild`, `GotoNextSibling`,
  `GotoPrevSibling`, `GotoFirstNamedChild`, `GotoLastNamedChild`, `GotoNextNamedSibling`,
  `GotoPrevNamedSibling`, `GotoFirstChildForByte`, `GotoFirstChildForPoint`,
  `DescendantForUTF16Range`, `NamedDescendantForUTF16Range`, `NewTreeCursor`,
  `NewTreeCursorFromTree`, `TreeCursor`, `Walk`, `NewQuery` or `NewQueryWithOptions` is used
  anywhere but in an allowlist keyed by file, function and name, whose every entry carries its
  written reason: the `syntax.Node` adapter (`node.go`), the accessor itself, the parse-status
  search for the first ERROR or MISSING node (`parsestatus.go` `firstNode`, an exhaustive walk
  that a comment cannot hide anything from) and the anonymous-token check (`practices.go`
  `hasToken`, which keeps only unnamed children, and a comment is named). The lock also fails
  when an allowlist entry no longer exists.
  - **How the list is derived.** Reflection over the real `*ts.Node`, `*ts.Tree`,
    `*ts.TreeCursor`, `*ts.BoundTree` and `syntax.Node` lists every exported method whose name
    contains `Child`, `Sibling`, `Descendant`, `NodeAt`, `Goto` or `Cursor`, or that returns a
    node; each is either locked or declared not locked with its reason (`ChildByField`,
    `ChildByFieldName`, `GotoChildByFieldID`, `GotoChildByFieldName`: field reads, see A4;
    `Parent`, `GotoParent`: a comment is never a parent; `RootNode`, `RootNodeWithOffset`: the
    root is never a comment; `CurrentNode`: a cursor is built only by a locked constructor and
    moves only by locked moves; `PreGotoState`: a parser state, not a navigation). These five
    are every type of the gotreesitter v0.54.0 root package with a method that returns a node,
    plus the provider's interface. Two exported structs carry a node in a field instead:
    `QueryCapture`, reachable only through a `Query`, whose constructors are locked, and
    `Injection`, reachable only through an `InjectionParser`, which is neither reflected nor
    locked (the package uses none). Other packages of the module are not reflected. Package
    functions cannot be enumerated by reflection; the locked ones were read from the source and
    the test references each, so a rename breaks its build.
  - **What the lock does not see.** It matches by name. A read that reaches a child without
    any of those names — a helper defined in another package, for example — passes it.
  - **Attack-round finding.** The first version matched only `NamedChild` and
    `NamedChildCount`, while the docs said a read "any other way" fails. An independent
    verifier proved that `Child`, `ChildCount`, `Children`, the sibling reads, a cursor and a
    descendant lookup passed it. The lock was widened and the docs now name the list. The
    recheck found the two `*ts.Tree` lookups by UTF-16 range still passing (`*ts.Tree` was not
    reflected); it is now, and so is every method that returns a node.
- **A4 — Field reads are not locked, and a comment CAN carry a field.** `ChildByField` returns
  the field's node. In most shapes a comment carries no field (`const x /*c*/ = 1` gives
  `value` = `1`), but in a class field with a modifier — `private t /*c*/ = 1`,
  `static t /*c*/ = 1`, `abstract t /*c*/ : string`, even `private t = /*c*/ 1` — the parser
  gives the comment the field `value`, so a `value` read on `public_field_definition` returns
  the comment; without a modifier it does not. Measured: that is the only parent type and
  field where a comment carried a field, zero over 13,380 comment nodes of corpora A–D and the
  repository's TypeScript test data, and one shape family in the synthetic probes. The
  provider has 146 field reads with a literal name (117 through `field()`, 29 through the
  practices `field`, 8 direct `ChildByField`); the 12 that read `value` are on
  `variable_declarator` (7), `pair` (3) or `pair_pattern` (2), each checked by type at its
  site, so none reads `public_field_definition`. A test pins the parser fact
  (`TestFieldRead_AModifiedClassFieldGivesItsCommentTheValueField`); a future `value` read on a
  class field must handle it. **Found by the independent verifier**; the first version of this
  rule said a comment never carries a field name.
- **S7 — A commented-out guard is not a guard.** `@UseGuards(/* AuthGuard */)` reports
  `known_authz_detected=false`, as `@UseGuards()` does.
- **Snippets keep the comment.** A surface item's snippet is the source's first line, comments
  included; the accessor changes what is read, not what is quoted.

### Surface sites

The attack round's census of positional reads that a comment could displace, by file and line
range on the base commit: `handlers.go` 41-45, 98-101, 194-205, 224-245, 266-267, 321-328,
258-261, 303-306; `idor.go` 398-399, 414-415, 465-468, 672-681, 759; `inputs_http.go` 134-137;
`nplus1.go` 75-76, 169, 202-205, 229-232; `overfetch.go` 73, 106-109, 217-220, 298-301, 320-321;
`queryfilters.go` 90-93; `serveraction.go` 188-189, 225-228. Each one gets a row in the surface
test table: the control source, the same source with a comment at the site, and the fact the
control must show. Two of them were read in code only by the attacker (the `searchParams.get`
key and the `return`-statement over-fetching sink); their rows say whether they could be
exercised.

## What is still not seen (S8)

These forms silence a shipped rule before this change and after it. They are not comments, and
this change does not touch them; each one is a negative fixture with its reason:

- a parenthesized argument (`db.query(("SELECT " + id))`, `md5((data))`);
- a type assertion on the value: `as`, `satisfies`, `as const`, non-null `!`;
- optional chaining (`db?.query(...)`, `db.query?.(...)`);
- type arguments on the call (`prisma.$queryRawUnsafe<User[]>("..." + id)`);
- an extra second argument (`db.query("..." + id, params)`);
- a typed declaration for SEC-058 (`const token: string = Math.random()...`);
- `.toString(36).substring(2)` and `.toString()` with no argument for SEC-058;
- `window.eval(...)`;
- trees with `ERROR` or `MISSING` nodes;
- **found while writing this spec:** whitespace alone inside empty parentheses,
  `Math.random( )` or `Math.random(` newline `)`. The pattern's empty `()` is a childless node,
  compared by exact text, so the space or the newline makes it differ. M4 applies only when the
  code node has comment children, so `Math.random(/*c*/)` fires and `Math.random( )` does not.
  Whitespace-only braces are the same class: `foo({ })` does not match a `foo({})` pattern,
  while `foo({ /* c */ })` does. No shipped rule has an empty-object pattern.
- **found by the independent verifier:** a line break right after `new`. In
  `const f = new // c` followed by `Function(code);` on the next line, the grammar ends the
  declaration after `new`, reads `new` as an identifier and `Function(code)` as a plain call, so
  SEC-014 is lost, and the parse is still reported complete. Measured: the line break is the
  cause, not the comment — `new` then a newline with no comment is lost the same way, and a
  block comment that spans the line (`new /* c` newline `*/ Function(code)`) is seen.
- **found by the independent verifier:** HTML-like comments outside a child list. The
  transparency holds only where the parser yields an `html_comment` node inside a child list
  (`<!--` or `-->` at the start of a line inside arguments, an object or a block). Elsewhere
  `<!--` parses as the operators `<`, `!` and `--`: `crypto.createHash("md5" <!-- c` newline
  `)` is a binary expression and SEC-053 is lost. An `html_comment` between a function's
  signature and its body splits the function into a `function_signature` and a separate
  `statement_block`, so a Next.js handler written that way is not enumerated, and the parse is
  still reported complete. HTML-like comments are not legal in ES modules (ECMA-262 Annex
  B.1.1), and the census found none.

Behavior changes a user can notice:

- `md5(/* x */)` and `eval(/* code */)` stop firing (they were false positives).
- `const token = Math.random().toString(/*36*/)` fired before and does not fire after: the
  argument slot holds no code, so it reads like `.toString()`, which never fired.
- `@UseGuards(/* AuthGuard */)` reports `known_authz_detected=false`.
- The practice checks read children through the same accessor, so they now also leave out
  `html_comment` nodes (they already left out `comment`).

## Tests

All driven by the real parser and the real rule files, never by hand-built nodes:

- one table per shipped TypeScript security rule (nine), with a comment at each position that
  silenced it, including line comments that force a newline and `html_comment` variants;
- the false positives above stop firing; `Math.random().toString(/*36*/)` stops firing;
- negative fixtures: commented-out vulnerable code stays silent; every form under "What is
  still not seen" stays silent, each with its written reason;
- the compile rejection of a comment inside a pattern: leading, interior and trailing, for every
  pattern-bearing operator;
- the surface table above, and S7;
- the lock A3.

## Verification

A differential between the base commit and this change, through the real tools
(`codefit-scan-security`, `codefit-scan-all`, the `codefit-surface-*` tools,
`codefit-check-practices`) over corpora A–D, the repository's TypeScript test data and the
repository itself as a Go project, plus `codefit-coverage` for TypeScript and Go. Expected:
byte-identical everywhere except `codefit-coverage` for TypeScript, which gains the new limits.
Any other difference is either explained as intended or fixed and pinned.
