package typescript

import (
	"slices"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers"
)

// The TypeScript practices rules (docs/specs/practices-dimension.md, "The
// TypeScript rule set"; ADR 0105) are hand-written Go checks over the syntax
// tree this provider's parser already builds — not YAML rules (ADR 0083 D2).
// They are deterministic affirmations, emitted at Confidence 1.0: a message
// states only the fact its check established and, where the check cannot see
// something that would change the reading (the receiver's type, a check made
// elsewhere, a Request carrying its own signal), it says so. codefit is
// impartial; the agent reading the finding has the project's context and
// judges.
//
// Every check reads node types, field names and identifier text, and skips
// comment nodes wherever it counts or positions arguments, parameters or
// properties, so a comment inside a flagged form, or a form spread over
// several lines, never hides it (TC44).
//
// No check decides what a test file is: the practices sensor applies path
// criticality on the way out (R2).

// practiceCheck is one row of the check table: the rule id, the node type it
// inspects, and the check. The table is THE list of what runs — PracticeCheckIDs
// reads it, and the run-time lock compares it with Capability().Practices.
// Declared before every walk (R7 point 12).
type practiceCheck struct {
	id       string
	nodeType string
	check    func(f *practicesFile, n *ts.Node)
}

// practiceChecks is the check table.
var practiceChecks = []practiceCheck{
	{id: "PRAC-003", nodeType: "predefined_type", check: checkExplicitAny},
	{id: "PRAC-009", nodeType: "call_expression", check: checkUseEffectNoDeps},
	{id: "PRAC-010", nodeType: "call_expression", check: checkAsyncForEach},
	{id: "PRAC-011", nodeType: "call_expression", check: checkFetchNoSignal},
	{id: "PRAC-012", nodeType: "call_expression", check: checkEmptyCatchHandler},
	{id: "PRAC-013", nodeType: "jsx_attribute", check: checkKeyIsMapIndex},
	{id: "PRAC-014", nodeType: "non_null_expression", check: checkEnvNonNull},
}

// checksByNodeType indexes the table for the walk.
var checksByNodeType = func() map[string][]practiceCheck {
	m := map[string][]practiceCheck{}
	for _, c := range practiceChecks {
		m[c.nodeType] = append(m[c.nodeType], c)
	}
	return m
}()

// PracticeCheckIDs returns the sorted, unique ids of the checks the table holds
// (providers.PracticeCheckLister).
func (*Provider) PracticeCheckIDs() []string {
	var ids []string
	for _, c := range practiceChecks {
		if !slices.Contains(ids, c.id) {
			ids = append(ids, c.id)
		}
	}
	slices.Sort(ids)
	return ids
}

var _ providers.PracticeCheckLister = (*Provider)(nil)

// AnalyzePractices runs the TypeScript practices checks over src and returns
// their findings. It parses on its own; AnalyzePracticesFile returns exactly
// these findings, in this order, together with the parse status of the tree
// they came from (TestAnalyzePractices_EqualsAnalyzePracticesFile pins it).
func (p *Provider) AnalyzePractices(src providers.SourceFile) ([]findings.Finding, error) {
	root, err := p.Parse(src)
	if err != nil {
		return nil, err
	}
	return practiceFindings(root.(tsNode), src.Path), nil
}

// AnalyzePracticesFile parses src ONCE and returns, from that one tree, the
// practices findings and its parse status (providers.PracticesFileAnalyzer,
// R7 point 6). The parser recovers from errors, so damage is reported through
// the status; an error means the parser itself could not run.
func (*Provider) AnalyzePracticesFile(src providers.SourceFile) (providers.PracticesAnalysis, error) {
	tree, root, err := parseTree(src)
	if err != nil {
		return providers.PracticesAnalysis{}, err
	}
	return providers.PracticesAnalysis{
		Findings: practiceFindings(root, src.Path),
		Parse:    parseStatusOf(tree),
	}, nil
}

// practicesFile is one file under check: the tree's language and bytes, the
// file-level bindings the name-resolving checks read, and the findings so far.
type practicesFile struct {
	lang     *ts.Language
	src      []byte
	path     string
	tsx      bool
	bindings fileBindings
	out      []findings.Finding
}

// practiceFindings runs every check of the table over one parsed file, in one
// iterative pre-order walk (no recursion: a deeply nested file cannot exhaust
// the stack). Findings come out in source order.
func practiceFindings(root tsNode, path string) []findings.Finding {
	if root.n == nil {
		return nil
	}
	f := &practicesFile{lang: root.lang, src: root.src, path: path, tsx: strings.HasSuffix(path, ".tsx")}
	f.bindings = collectBindings(f, root.n)
	stack := []*ts.Node{root.n}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, c := range checksByNodeType[f.typeOf(n)] {
			c.check(f, n)
		}
		for i := n.NamedChildCount() - 1; i >= 0; i-- {
			if child := n.NamedChild(i); child != nil {
				stack = append(stack, child)
			}
		}
	}
	return f.out
}

// add records one finding at n's line.
func (f *practicesFile) add(id string, sev findings.Severity, n *ts.Node, title, desc, sugg string) {
	f.out = append(f.out, findings.Finding{
		ID:          id,
		Dimension:   findings.DimensionPractices,
		Severity:    sev,
		File:        f.path,
		Line:        int(n.StartPoint().Row) + 1,
		Title:       title,
		Description: desc,
		Suggestion:  sugg,
		Confidence:  1.0,
	})
}

func (f *practicesFile) typeOf(n *ts.Node) string {
	if n == nil {
		return ""
	}
	return n.Type(f.lang)
}

func (f *practicesFile) text(n *ts.Node) string {
	if n == nil {
		return ""
	}
	return n.Text(f.src)
}

func (f *practicesFile) field(n *ts.Node, name string) *ts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(name, f.lang)
}

// namedChildren returns n's named children with comments left out — the one
// place a check counts or positions children, so no check can count a comment.
func (f *practicesFile) namedChildren(n *ts.Node) []*ts.Node {
	if n == nil {
		return nil
	}
	var out []*ts.Node
	for i := 0; i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c != nil && f.typeOf(c) != "comment" {
			out = append(out, c)
		}
	}
	return out
}

// hasToken reports whether n has an anonymous child token with this text (the
// `async` of a function, the `type` of an import).
func (f *practicesFile) hasToken(n *ts.Node, token string) bool {
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c != nil && !c.IsNamed() && f.typeOf(c) == token {
			return true
		}
	}
	return false
}

// stringValue returns the content of a string literal node, and whether n is
// one. Escapes are not decoded: an escaped key is not seen (declared).
func (f *practicesFile) stringValue(n *ts.Node) (string, bool) {
	if f.typeOf(n) != "string" {
		return "", false
	}
	var b strings.Builder
	for _, c := range f.namedChildren(n) {
		if f.typeOf(c) != "string_fragment" {
			return "", false
		}
		b.WriteString(f.text(c))
	}
	return b.String(), true
}

// --- File-level name resolution (PRAC-009, PRAC-011, PRAC-014) ---

// limitNameResolution is shared by every rule that resolves a name: what the
// file-level binding table does not see.
const limitNameResolution = " Names are resolved from the file's own top-level `import` declarations and " +
	"top-level declarations only: a binding re-exported through a local module, `require(…)`, a dynamic " +
	"`import()`, a global declared in another file (`declare global`) and a shadowing binding declared inside " +
	"a function or block are not seen."

// importBinding is one local name a top-level import declaration binds.
type importBinding struct {
	source   string // the module specifier, e.g. "react"
	kind     string // "default", "namespace" or "named"
	imported string // for "named": the exported name (the local name may be an alias)
}

// fileBindings is the file-level binding table: the local names bound by value
// imports, and the other top-level value declarations.
type fileBindings struct {
	imports  map[string]importBinding
	declared map[string]bool
}

// bound reports whether the file binds name at top level, by import or by
// declaration.
func (b fileBindings) bound(name string) bool {
	_, imported := b.imports[name]
	return imported || b.declared[name]
}

// collectBindings reads the top-level statements of the file. Type-only imports
// (`import type …`, `import { type X }`) bind no value and are left out.
func collectBindings(f *practicesFile, root *ts.Node) fileBindings {
	b := fileBindings{imports: map[string]importBinding{}, declared: map[string]bool{}}
	for _, stmt := range f.namedChildren(root) {
		switch f.typeOf(stmt) {
		case "import_statement":
			collectImport(f, stmt, b)
		case "export_statement":
			if d := f.field(stmt, "declaration"); d != nil {
				collectDeclaration(f, d, b)
			}
		default:
			collectDeclaration(f, stmt, b)
		}
	}
	return b
}

func collectImport(f *practicesFile, stmt *ts.Node, b fileBindings) {
	if f.hasToken(stmt, "type") {
		return // import type …
	}
	source, ok := f.stringValue(f.field(stmt, "source"))
	if !ok {
		return
	}
	for _, c := range f.namedChildren(stmt) {
		if f.typeOf(c) != "import_clause" {
			continue
		}
		for _, part := range f.namedChildren(c) {
			switch f.typeOf(part) {
			case "identifier":
				b.imports[f.text(part)] = importBinding{source: source, kind: "default"}
			case "namespace_import":
				for _, id := range f.namedChildren(part) {
					if f.typeOf(id) == "identifier" {
						b.imports[f.text(id)] = importBinding{source: source, kind: "namespace"}
					}
				}
			case "named_imports":
				for _, spec := range f.namedChildren(part) {
					if f.typeOf(spec) != "import_specifier" || f.hasToken(spec, "type") {
						continue
					}
					name := f.field(spec, "name")
					local := name
					if alias := f.field(spec, "alias"); alias != nil {
						local = alias
					}
					imported := f.text(name)
					if v, ok := f.stringValue(name); ok {
						imported = v
					}
					b.imports[f.text(local)] = importBinding{source: source, kind: "named", imported: imported}
				}
			}
		}
	}
}

// collectDeclaration records the value names a top-level declaration binds.
func collectDeclaration(f *practicesFile, d *ts.Node, b fileBindings) {
	switch f.typeOf(d) {
	case "function_declaration", "generator_function_declaration", "class_declaration",
		"abstract_class_declaration", "enum_declaration", "function_signature":
		if name := f.field(d, "name"); name != nil {
			b.declared[f.text(name)] = true
		}
	case "lexical_declaration", "variable_declaration":
		for _, decl := range f.namedChildren(d) {
			if f.typeOf(decl) == "variable_declarator" {
				collectPatternNames(f, f.field(decl, "name"), b)
			}
		}
	case "ambient_declaration":
		for _, inner := range f.namedChildren(d) {
			collectDeclaration(f, inner, b)
		}
	case "import_alias":
		if names := f.namedChildren(d); len(names) > 0 && f.typeOf(names[0]) == "identifier" {
			b.declared[f.text(names[0])] = true
		}
	}
}

// collectPatternNames records every identifier a binding pattern binds.
func collectPatternNames(f *practicesFile, p *ts.Node, b fileBindings) {
	if p == nil {
		return
	}
	switch f.typeOf(p) {
	case "identifier", "shorthand_property_identifier_pattern":
		b.declared[f.text(p)] = true
		return
	case "pair_pattern":
		collectPatternNames(f, f.field(p, "value"), b)
		return
	case "assignment_pattern", "object_assignment_pattern":
		collectPatternNames(f, f.field(p, "left"), b)
		return
	}
	for _, c := range f.namedChildren(p) {
		collectPatternNames(f, c, b)
	}
}
