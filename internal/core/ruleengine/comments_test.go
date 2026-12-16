package ruleengine_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/ruleengine"
	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// SPEC: docs/specs/comment-transparent-matching.md, rules M1 to M8.
//
// tree-sitter reports a comment as a NAMED child of the node it sits in. The
// matcher compared named-child counts exactly, so a comment inside the matched
// construct silenced the rule, and a comment filling an argument slot made a
// rule fire on code that holds no argument. These tests drive the matcher
// through the real TypeScript parser and Compile/Match, the production path;
// the per-rule tables over the shipped rule files live in the TypeScript
// provider's comment_rules_test.go.

// matchCount compiles one rule with the real parser and counts its findings on
// src. A compile error fails the test: every rule here is valid.
func matchCount(t *testing.T, r ruleengine.Rule, src string) int {
	t.Helper()
	r.Message, r.Severity, r.Dimension = "m", "high", "security"
	compiled, err := ruleengine.Compile([]ruleengine.Rule{r}, tsParse)
	if err != nil {
		t.Fatalf("Compile(%s): %v", r.ID, err)
	}
	root, err := typescript.New().Parse(providers.SourceFile{Path: "f.ts", Content: []byte(src)})
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return len(ruleengine.Match(compiled, root, "f.ts"))
}

// TestComments_TransparentOnTheCodeSide_EveryOperator pins M2 for the four
// pattern-bearing operators. Each row's comment sits where it changed the
// verdict on the base commit (the RED run of this change): the row says what
// the verdict was before and what it must be now.
func TestComments_TransparentOnTheCodeSide_EveryOperator(t *testing.T) {
	cases := []struct {
		name string
		rule ruleengine.Rule
		src  string
		want int
		// before is the verdict on the base commit, kept as documentation of
		// what the comment used to do.
		before string
	}{
		{
			name:   "pattern: a comment before the only argument",
			rule:   ruleengine.Rule{ID: "T-P", Pattern: "foo($X)"},
			src:    "foo(/* c */ x);",
			want:   1,
			before: "silent: the arguments had two named children against the pattern's one",
		},
		{
			name:   "pattern: a line comment after the argument forces a newline",
			rule:   ruleengine.Rule{ID: "T-P", Pattern: "foo($X)"},
			src:    "foo(\n  x, // c\n);",
			want:   1,
			before: "silent",
		},
		{
			name:   "pattern: a comment between object and property",
			rule:   ruleengine.Rule{ID: "T-P", Pattern: "$DB.query($Q)"},
			src:    "db /* c */ .query(q);",
			want:   1,
			before: "silent: the member expression had three named children",
		},
		{
			name:   "pattern: an html_comment line inside the arguments",
			rule:   ruleengine.Rule{ID: "T-P", Pattern: "foo($X)"},
			src:    "foo(<!-- c\nx);",
			want:   1,
			before: "silent: html_comment is a second comment type, by node type",
		},
		{
			name:   "pattern-either: a comment in the second alternative's shape",
			rule:   ruleengine.Rule{ID: "T-E", PatternEither: []string{"bar($X)", "foo($X)"}},
			src:    "foo(x /* c */);",
			want:   1,
			before: "silent",
		},
		{
			name: "pattern-not: a comment no longer hides the excluded shape",
			rule: ruleengine.Rule{ID: "T-N", Pattern: "foo($X)", PatternNot: "foo(bar(1))"},
			src:  "foo(bar(/* c */ 1));",
			want: 0,
			before: "fired: the base pattern ignored the comment one level down while the " +
				"exclusion counted it and failed, so the excluded call was reported",
		},
		{
			name:   "pattern-inside: a comment in the enclosing call",
			rule:   ruleengine.Rule{ID: "T-I", Pattern: "query($X)", PatternInside: "wrap($Y)"},
			src:    "wrap(/* c */ query(x));",
			want:   1,
			before: "silent: the enclosing call did not match, so no range contained the match",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchCount(t, tc.rule, tc.src); got != tc.want {
				t.Errorf("%d findings, want %d\n  src   : %q\n  before: %s", got, tc.want, tc.src, tc.before)
			}
		})
	}
}

// TestComments_ControlsWithoutComments is the control run for the table above:
// the same rules on the same code without the comment give the verdict the
// commented rows must now give. Without it a row could pass because the rule
// never matched anything.
func TestComments_ControlsWithoutComments(t *testing.T) {
	cases := []struct {
		rule ruleengine.Rule
		src  string
		want int
	}{
		{ruleengine.Rule{ID: "T-P", Pattern: "foo($X)"}, "foo(x);", 1},
		{ruleengine.Rule{ID: "T-P", Pattern: "$DB.query($Q)"}, "db.query(q);", 1},
		{ruleengine.Rule{ID: "T-E", PatternEither: []string{"bar($X)", "foo($X)"}}, "foo(x);", 1},
		{ruleengine.Rule{ID: "T-N", Pattern: "foo($X)", PatternNot: "foo(bar(1))"}, "foo(bar(1));", 0},
		{ruleengine.Rule{ID: "T-N", Pattern: "foo($X)", PatternNot: "foo(bar(1))"}, "foo(bar(2));", 1},
		{ruleengine.Rule{ID: "T-I", Pattern: "query($X)", PatternInside: "wrap($Y)"}, "wrap(query(x));", 1},
		{ruleengine.Rule{ID: "T-I", Pattern: "query($X)", PatternInside: "wrap($Y)"}, "other(query(x));", 0},
	}
	for _, tc := range cases {
		if got := matchCount(t, tc.rule, tc.src); got != tc.want {
			t.Errorf("%s on %q: %d findings, want %d", tc.rule.ID, tc.src, got, tc.want)
		}
	}
}

// TestComments_ANodeHoldingOnlyCommentsComparesBySkeleton pins M4: an empty
// argument list holding a comment is the empty argument list of the pattern.
// The whitespace row is the declared limit next to it (spec, "What is still
// not seen"): a childless code node is still compared by exact text.
func TestComments_ANodeHoldingOnlyCommentsComparesBySkeleton(t *testing.T) {
	rule := ruleengine.Rule{ID: "T-EMPTY", Pattern: "foo()"}
	cases := []struct {
		src  string
		want int
		why  string
	}{
		{"foo();", 1, "control"},
		{"foo(/* c */);", 1, "M4: only a comment inside, compared by skeleton"},
		{"foo(\n  // c\n);", 1, "M4 with a line comment"},
		{"foo(/* a */ /* b */);", 1, "M4 with two comments"},
		{"foo(x);", 0, "a real argument is not an empty list"},
		{"foo( );", 0, "DECLARED LIMIT: no comment child, so exact text; the space differs"},
	}
	for _, tc := range cases {
		if got := matchCount(t, rule, tc.src); got != tc.want {
			t.Errorf("%q: %d findings, want %d (%s)", tc.src, got, tc.want, tc.why)
		}
	}
}

// TestComments_WhitespaceOnlyBracesAreNotTheEmptyObject pins a declared limit of
// the same class as `foo( )` above: an empty object is a childless node, so it
// is compared by exact text and `{ }` differs from the pattern's `{}`. A comment
// inside the braces gives the node a child, so M4 applies and it matches. No
// shipped rule has an empty-object pattern.
func TestComments_WhitespaceOnlyBracesAreNotTheEmptyObject(t *testing.T) {
	rule := ruleengine.Rule{ID: "T-EMPTY-OBJ", Pattern: "foo({})"}
	cases := []struct {
		src  string
		want int
		why  string
	}{
		{"foo({});", 1, "control"},
		{"foo({ /* c */ });", 1, "M4: only a comment inside, compared by skeleton"},
		{"foo({ });", 0, "DECLARED LIMIT: no comment child, so exact text; the space differs"},
		{"foo({\n});", 0, "DECLARED LIMIT: same as the row above, with a newline"},
	}
	for _, tc := range cases {
		if got := matchCount(t, rule, tc.src); got != tc.want {
			t.Errorf("%q: %d findings, want %d (%s)", tc.src, got, tc.want, tc.why)
		}
	}
}

// TestComments_AMetavariableNeverBindsAComment pins M5. A bare metavariable
// matches every node the walk visits, comments included, and a metavariable as
// an object member is tried against every member, comments included. Both bound
// the comment on the base commit; the regex makes that observable.
func TestComments_AMetavariableNeverBindsAComment(t *testing.T) {
	cases := []struct {
		name string
		rule ruleengine.Rule
		src  string
	}{
		{
			name: "a bare metavariable pattern",
			rule: ruleengine.Rule{ID: "T-BARE", Pattern: "$X", MetavariableRegex: map[string]string{"$X": `^/\*`}},
			src:  "const a = 1; /* c */",
		},
		{
			name: "a metavariable member of a subset object",
			rule: ruleengine.Rule{ID: "T-OBJ", Pattern: "({...$REST, $X})", MetavariableRegex: map[string]string{"$X": `^/\*`}},
			src:  "f({ /* c */ a: 1 });",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchCount(t, tc.rule, tc.src); got != 0 {
				t.Errorf("%d findings, want 0: a metavariable bound a comment in %q", got, tc.src)
			}
		})
	}
	// Control: the same bare-metavariable rule still binds code its regex accepts.
	ctl := ruleengine.Rule{ID: "T-BARE", Pattern: "$X", MetavariableRegex: map[string]string{"$X": `^zzz$`}}
	if got := matchCount(t, ctl, "zzz;"); got == 0 {
		t.Error("control: the bare metavariable bound nothing, so the rows above prove nothing")
	}
}

// TestComments_ObjectSubsetIgnoresCommentMembers pins M6 on the scoped
// ellipsis, with the comment before, between and after the required members.
func TestComments_ObjectSubsetIgnoresCommentMembers(t *testing.T) {
	rule := ruleengine.Rule{ID: "T-SUB", Pattern: "({...$REST, apiKey: $V})"}
	for _, src := range []string{
		"f({ apiKey: v });",
		"f({ /* c */ apiKey: v });",
		"f({ a: 1, /* c */ apiKey: v, // c\n b: 2 });",
		"f({ apiKey: v /* c */ });",
	} {
		if got := matchCount(t, rule, src); got != 1 {
			t.Errorf("%q: %d findings, want 1", src, got)
		}
	}
}

// TestComments_BoundTextKeepsTheComment pins M7 as DECLARED behavior: a bound
// metavariable's text is the source slice, interior comments included, and a
// repeated metavariable compares by text. Not a defect being fixed here; the
// row exists so that changing it is a decision, not an accident.
func TestComments_BoundTextKeepsTheComment(t *testing.T) {
	repeated := ruleengine.Rule{ID: "T-REP", Pattern: "f($X, $X)"}
	if got := matchCount(t, repeated, "f(a.b, a.b);"); got != 1 {
		t.Fatalf("control: f($X, $X) on f(a.b, a.b) gave %d findings, want 1", got)
	}
	if got := matchCount(t, repeated, "f(a /* c */ .b, a.b);"); got != 0 {
		t.Errorf("DECLARED: a repeated metavariable compares by text, and one occurrence carries a "+
			"comment; got %d findings, want 0", got)
	}

	regex := ruleengine.Rule{ID: "T-TXT", Pattern: "f($X)", MetavariableRegex: map[string]string{"$X": `/\* c \*/`}}
	if got := matchCount(t, regex, "f(a /* c */ + b);"); got != 1 {
		t.Errorf("DECLARED: the bound text of a + b carries its interior comment and the regex reads "+
			"it; got %d findings, want 1", got)
	}
}

// TestCompile_RejectsACommentInAPattern pins M8. On the base commit each of
// these compiled cleanly and then matched nothing, because the pattern required
// a comment at that exact position in the code. The error must locate the
// failure: rule id, operator, pattern text, the comment and its offset.
func TestCompile_RejectsACommentInAPattern(t *testing.T) {
	positions := []struct {
		name    string
		pattern string
		comment string
		offset  string
	}{
		{"leading", "/* c */ eval($X)", "/* c */", "byte 0"},
		{"interior", "eval(/* c */ $X)", "/* c */", "byte 5"},
		{"trailing", "eval($X) // c", "// c", "byte 9"},
		{"interior html_comment", "eval(<!-- c\n$X)", "<!-- c", "byte 5"},
	}
	for _, pos := range positions {
		ops := []struct {
			op   string
			rule ruleengine.Rule
		}{
			{"pattern", ruleengine.Rule{ID: "T-CMT", Pattern: pos.pattern}},
			{"pattern-either", ruleengine.Rule{ID: "T-CMT", PatternEither: []string{goodPattern, pos.pattern}}},
			{"pattern-not", ruleengine.Rule{ID: "T-CMT", Pattern: goodPattern, PatternNot: pos.pattern}},
			{"pattern-inside", ruleengine.Rule{ID: "T-CMT", Pattern: goodPattern, PatternInside: pos.pattern}},
		}
		for _, o := range ops {
			t.Run(pos.name+"/"+o.op, func(t *testing.T) {
				r := o.rule
				r.Message, r.Severity, r.Dimension = "m", "high", "security"
				compiled, err := ruleengine.Compile([]ruleengine.Rule{r}, tsParse)
				if err == nil {
					t.Fatalf("Compile accepted a pattern holding a comment (%d rules): it would match "+
						"only code with a comment at that position", len(compiled))
				}
				if compiled != nil {
					t.Errorf("a failed compile returned %d rules", len(compiled))
				}
				// The error quotes the pattern and the comment with %q, so a
				// newline inside either reads as \n in the message.
				want := []string{"T-CMT", strconv.Quote(pos.pattern), strconv.Quote(pos.comment), pos.offset, "comment"}
				if o.op != "pattern" {
					want = append(want, o.op)
				}
				for _, w := range want {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not contain %q", err.Error(), w)
					}
				}
			})
		}
	}
}

// TestCompile_ACommentLookalikeInAStringIsNotAComment is the control for the
// rejection above: comment-shaped text inside a string literal is a string.
func TestCompile_ACommentLookalikeInAStringIsNotAComment(t *testing.T) {
	r := ruleengine.Rule{ID: "T-STR", Message: "m", Severity: "high", Dimension: "security", Pattern: `foo("/* c */")`}
	if _, err := ruleengine.Compile([]ruleengine.Rule{r}, tsParse); err != nil {
		t.Fatalf("a pattern whose string literal looks like a comment was rejected: %v", err)
	}
}
