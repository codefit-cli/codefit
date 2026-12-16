package typescript_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// SPEC: docs/specs/comment-transparent-matching.md.
//
// A comment inside the construct a rule matches silenced every one of the nine
// shipped TypeScript security rules, because the matcher counted it as a named
// child. These tables run the REAL rule files through the REAL provider
// (AnalyzeSecurity), one table per rule. Every row of commentSilencedRows was
// silent on the base commit — the RED run of this change is the proof, recorded
// in its commit message — and must fire now. The value used for SEC-001 is
// plainly fake.
type commentRuleCase struct {
	label string
	path  string // "" means app/x/route.ts
	src   string
	// want is the comma-joined ids expected to fire, or "" for silence.
	want string
	// why is required when want is "": a silence needs its written reason.
	why string
}

const fakeLiteral = `"fake-value-for-tests-0000"`

var commentSilencedRows = map[string][]commentRuleCase{
	"SEC-001": {
		{label: "comment before the value", src: `const apiKey = /* c */ ` + fakeLiteral + `;`},
		{label: "comment between name and =", src: `const apiKey /* c */ = ` + fakeLiteral + `;`},
		{label: "comment after const", src: `const /* c */ apiKey = ` + fakeLiteral + `;`},
		{label: "line comment after =, forcing a newline", src: "const apiKey = // c\n  " + fakeLiteral + ";"},
		{label: "let, comment before the value", src: `let apiKey = /* c */ ` + fakeLiteral + `;`},
		{label: "var, comment between name and =", src: `var apiKey /* c */ = ` + fakeLiteral + `;`},
		{label: "typed, comment before the type", src: `const apiKey: /* c */ string = ` + fakeLiteral + `;`},
		{label: "object member, comment before the value", src: `const cfg = { apiKey: /* c */ ` + fakeLiteral + `, x: 1 };`},
		{label: "html_comment line before the value", src: "const apiKey =\n<!-- c\n" + fakeLiteral + ";"},
		{label: "html close comment line before the value", src: "const apiKey =\n--> c\n" + fakeLiteral + ";"},
	},
	"SEC-010": {
		{label: "comment before the concatenation", src: `db.query(/* c */ "SELECT * FROM t WHERE id = " + id);`},
		{label: "comment before +", src: `db.query("SELECT * FROM t WHERE id = " /* c */ + id);`},
		{label: "comment after the concatenation", src: `db.query("SELECT * FROM t WHERE id = " + id /* c */);`},
		{label: "comment between object and method", src: `db /* c */ .query("SELECT * FROM t WHERE id = " + id);`},
		{label: "line comment on its own line in the arguments", src: "db.query(\n  // build\n  \"SELECT * FROM t WHERE id = \" + id,\n);"},
		{label: "comment after a trailing comma", src: `db.$queryRawUnsafe("SELECT * FROM t WHERE id = " + id, /* c */);`},
		{label: "html_comment line in the arguments", src: "db.execute(<!-- c\n\"SELECT * FROM t WHERE id = \" + id);"},
	},
	"SEC-011": {
		{label: "comment before the template", src: "db.query(/* c */ `SELECT * FROM t WHERE id = ${id}`);"},
		{label: "comment after the template", src: "db.raw(`SELECT * FROM t WHERE id = ${id}` /* c */);"},
		{label: "line comment after the template, forcing a newline", src: "db.execute(\n  `SELECT * FROM t WHERE id = ${id}`, // c\n);"},
	},
	"SEC-014": {
		{label: "eval, comment before the argument", src: `eval(/* c */ userInput);`},
		{label: "new Function, comment after the argument", src: `new Function(body /* c */);`},
		{label: "eval, line comment after the argument", src: "eval(\n  userInput, // c\n);"},
		{label: "eval, html_comment line before the argument", src: "eval(<!-- c\nuserInput);"},
	},
	"SEC-052": {
		{label: "md5, comment before the argument", src: `const a = md5(/* c */ data);`},
		{label: "md5, comment after the argument", src: `const a = md5(data /* c */);`},
		{label: "md5, comment between callee and arguments", src: `const a = md5 /* c */ (data);`},
		{label: "sha1, line comment after the argument", src: "const a = sha1(\n  data, // c\n);"},
	},
	"SEC-053": {
		{label: "member form, comment before the algorithm", src: `const h = crypto.createHash(/* c */ "md5");`},
		{label: "member form, comment between object and method", src: `const h = crypto /* c */ .createHash("md5");`},
		{label: "bare form, comment after the algorithm", src: `const h = createHash("sha1" /* c */);`},
	},
	"SEC-058": {
		{label: "comment before the call", src: `const token = /* c */ Math.random();`},
		{label: "only a comment inside the empty arguments", src: `const token = Math.random(/* c */);`},
		{label: "let, comment between name and =", src: `let token /* c */ = Math.random().toString(36);`},
		{label: "comment before the radix", src: `const token = Math.random().toString(/* c */ 36);`},
		{label: "comment between Math and random", src: `const token = Math /* c */ .random();`},
		{label: "line comment inside the empty arguments", src: "const token = Math.random(\n  // c\n);"},
	},
	"SEC-079": {
		{label: "comment before the concatenation", src: `const p = {__html: /* c */ a + b};`},
		{label: "comment before +", src: `const p = {__html: a /* c */ + b};`},
		{label: "JSX attribute, comment after +", path: "app/x/page.tsx", src: `const x = <div dangerouslySetInnerHTML={{ __html: a + /* c */ b }} />;`},
	},
	"SEC-080": {
		{label: "comment before the template", src: "const p = {__html: /* c */ `<b>${x}</b>`};"},
		{label: "JSX attribute, line comment before the template", path: "app/x/page.tsx", src: "const x = <div dangerouslySetInnerHTML={{\n  __html: // c\n    `<b>${x}</b>`,\n}} />;"},
	},
}

// commentControlRows fire with no comment: the control run for each table, so
// a row cannot pass because its rule never matched anything.
var commentControlRows = map[string]commentRuleCase{
	"SEC-001": {src: `const apiKey = ` + fakeLiteral + `;`},
	"SEC-010": {src: `db.query("SELECT * FROM t WHERE id = " + id);`},
	"SEC-011": {src: "db.query(`SELECT * FROM t WHERE id = ${id}`);"},
	"SEC-014": {src: `eval(userInput);`},
	"SEC-052": {src: `const a = md5(data);`},
	"SEC-053": {src: `const h = crypto.createHash("md5");`},
	"SEC-058": {src: `const token = Math.random();`},
	"SEC-079": {src: `const p = {__html: a + b};`},
	"SEC-080": {src: "const p = {__html: `<b>${x}</b>`};"},
}

// commentNegativeRows must stay silent, each for its written reason: code that
// only exists inside a comment, the false positives a comment used to create,
// and the non-comment forms that silence a rule before and after this change
// (spec, "What is still not seen").
var commentNegativeRows = []commentRuleCase{
	// ---- commented-out vulnerable code ----------------------------------------
	{label: "concatenated query only inside a comment", src: `db.query(/* "SELECT * FROM t WHERE id = " + id */ sql);`,
		why: "the only code argument is a variable; the concatenation is a comment"},
	{label: "dynamic eval only inside a comment", src: `eval(/* userInput */ "1+1");`,
		why: "the only code argument is a constant string, which SEC-014 excludes"},
	{label: "weak algorithm only inside a comment", src: `const h = crypto.createHash(/* "md5" */ "sha256");`,
		why: "the algorithm passed is sha256"},
	{label: "hardcoded secret only inside a comment", src: `const apiKey = /* ` + fakeLiteral + ` */ process.env.KEY;`,
		why: "the value is read from the environment"},
	{label: "Math.random only inside a comment", src: `const token = /* Math.random() */ crypto.randomUUID();`,
		why: "the value comes from a cryptographic generator"},
	{label: "concatenated __html only inside a comment", src: `const p = {__html: /* a + b */ clean};`,
		why: "__html is a variable; SEC-079 matches only an inline concatenation"},
	{label: "a whole vulnerable line commented out", src: "// db.query(\"SELECT * FROM t WHERE id = \" + id);\n/* eval(userInput); */",
		why: "no code at all"},

	// ---- false positives a comment used to create -----------------------------
	{label: "md5 with only a comment as argument", src: `const a = md5(/* x */);`,
		why: "BEHAVIOR CHANGE: fired on the base commit, the comment filled the $X slot; md5() hashes nothing"},
	{label: "eval with only a comment as argument", src: `eval(/* code */);`,
		why: "BEHAVIOR CHANGE: fired on the base commit, the comment filled the $X slot; eval() evaluates nothing"},
	{label: "toString with only a comment as radix", src: `const token = Math.random().toString(/*36*/);`,
		why: "BEHAVIOR CHANGE (declared): fired on the base commit; the argument slot holds no code, so it " +
			"reads like .toString(), which SEC-058 does not declare (see the no-argument row below)"},

	// ---- non-comment forms, silent before and after (declared, not fixed) ------
	{label: "parenthesized concatenation", src: `db.query(("SELECT * FROM t WHERE id = " + id));`,
		why: "NOT SEEN: a parenthesized_expression is not the binary_expression the pattern declares"},
	{label: "parenthesized hash argument is still seen", src: `const a = md5((data));`, want: "SEC-052",
		why: "control for the row above: a metavariable binds the parenthesized node"},
	{label: "as on the argument", src: `db.query(("SELECT * FROM t WHERE id = " + id) as string);`,
		why: "NOT SEEN: an as_expression is not a binary_expression"},
	{label: "satisfies on the value", src: `const apiKey = ` + fakeLiteral + ` satisfies string;`,
		why: "NOT SEEN: $VALUE binds the satisfies_expression, whose text is not one string literal"},
	{label: "as const on the value", src: `const apiKey = ` + fakeLiteral + ` as const;`,
		why: "NOT SEEN: $VALUE binds the as_expression, whose text is not one string literal"},
	{label: "non-null assertion on the callee", src: `const a = md5!(data);`,
		why: "NOT SEEN: md5! is a non_null_expression, not the identifier md5"},
	{label: "optional chaining on the receiver", src: `db?.query("SELECT * FROM t WHERE id = " + id);`,
		why: "NOT SEEN: the member expression carries an optional_chain the pattern does not"},
	{label: "optional call", src: `db.query?.("SELECT * FROM t WHERE id = " + id);`,
		why: "NOT SEEN: the call carries an optional_chain the pattern does not"},
	{label: "type arguments on the call", src: `prisma.$queryRawUnsafe<User[]>("SELECT * FROM t WHERE id = " + id);`,
		why: "NOT SEEN: type_arguments add a named child to the call (backlog: realistic LLM-written shape)"},
	{label: "type arguments on the call, interpolated template", src: "prisma.$queryRawUnsafe<User[]>(`SELECT * FROM t WHERE id = ${id}`);",
		why: "NOT SEEN: the same type_arguments child silences SEC-011 (backlog)"},
	{label: "an extra second argument", src: `db.query("SELECT * FROM t WHERE id = " + id, params);`,
		why: "NOT SEEN: the patterns declare exactly one argument"},
	{label: "typed declaration for Math.random", src: `const token: string = Math.random().toString(36);`,
		why: "NOT SEEN: SEC-058 declares no typed alternative"},
	{label: "toString(36).substring(2)", src: `const token = Math.random().toString(36).substring(2);`,
		why: "NOT SEEN: the outer call is .substring, not a shape SEC-058 declares (backlog)"},
	{label: "toString with no argument", src: `const token = Math.random().toString();`,
		why: "NOT SEEN: SEC-058 declares .toString($R) with one argument"},
	{label: "window.eval", src: `window.eval(userInput);`,
		why: "NOT SEEN: SEC-014 declares the bare eval identifier"},
	{label: "whitespace alone in empty arguments", src: `const token = Math.random( );`,
		why: "NOT SEEN (found while writing the spec): a childless node is compared by exact text, and " +
			"the space differs from the pattern's ()"},
	{label: "newline alone in empty arguments", src: "const token = Math.random(\n);",
		why: "NOT SEEN: same as the row above, with a newline"},
	{label: "a syntax error in the call", src: `db.query("SELECT * FROM t WHERE id = " + id;`,
		why: "NOT SEEN: the tree holds an ERROR node where the arguments should be"},

	// ---- a line break right after `new` (declared, not fixed) ------------------
	{label: "a line comment right after new", src: "const f = new // c\nFunction(code);",
		why: "NOT SEEN: the grammar ends the declaration at the line break after `new`, reads `new` as an " +
			"identifier and Function(code) as a plain call, and the parse is still reported complete " +
			"(TestCommentRules_LineBreakAfterNewIsReportedComplete). The line break is the cause, not the " +
			"comment: the next row has no comment"},
	{label: "a line break right after new, no comment", src: "const f = new\nFunction(code);",
		why: "NOT SEEN: the same misparse as the row above"},
	{label: "a block comment spanning a line after new is still seen", src: "const f = new /* c\n */ Function(code);",
		want: "SEC-014", why: "control: a block comment keeps the new_expression, and the matcher skips it"},

	// ---- HTML-like comments (declared, not fixed) -------------------------------
	{label: "an html comment line inside the arguments is seen", src: "const h = crypto.createHash(\n<!-- c\n\"md5\");",
		want: "SEC-053", why: "control: at the start of a line inside a child list the parser yields an " +
			"html_comment node, and the matcher skips it"},
	{label: "<!-- in the middle of a line is operators", src: "const h = crypto.createHash(\"md5\" <!-- c\n);",
		why: "NOT SEEN: not at the start of a line, `<!--` parses as `<`, `!` and `--`, so the argument is a " +
			"binary_expression, not the string the pattern declares. HTML-like comments are not legal in ES " +
			"modules (ECMA-262 Annex B.1.1)"},
}

// TestCommentRules_LineBreakAfterNewIsReportedComplete pins the part of the
// `new` limit a reader cannot see in the findings: the parse status says the
// tree covers the whole file, so nothing tells the agent a construct was lost.
func TestCommentRules_LineBreakAfterNewIsReportedComplete(t *testing.T) {
	p := typescript.New()
	for _, src := range []string{"const f = new // c\nFunction(code);", "const f = new\nFunction(code);"} {
		fa, err := p.AnalyzeFile(providers.SourceFile{Path: "app/x/route.ts", Content: []byte(src)})
		if err != nil {
			t.Fatalf("analyze: %v", err)
		}
		if len(fa.Findings) != 0 || !fa.Parse.Complete {
			t.Errorf("%q: findings=%d complete=%t, want 0 findings and a complete parse (declared limit)",
				src, len(fa.Findings), fa.Parse.Complete)
		}
	}
}

func runCommentRuleCase(t *testing.T, p *typescript.Provider, tc commentRuleCase) {
	t.Helper()
	if tc.want == "" && tc.why == "" {
		t.Fatal("a silence must carry a written reason")
	}
	path := tc.path
	if path == "" {
		path = "app/x/route.ts"
	}
	fs, err := p.AnalyzeSecurity(providers.SourceFile{Path: path, Content: []byte(tc.src)})
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	var ids []string
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	if got := strings.Join(ids, ","); got != tc.want {
		t.Errorf("fired %q, want %q\n  src : %q\n  note: %s", got, tc.want, tc.src, tc.why)
	}
}

// TestCommentRules_EveryShippedRuleSeesThroughComments is one table per rule.
func TestCommentRules_EveryShippedRuleSeesThroughComments(t *testing.T) {
	p := typescript.New()
	for _, id := range loadedSecurityRuleIDs(t) {
		rows := commentSilencedRows[id]
		ctl, hasCtl := commentControlRows[id]
		if len(rows) == 0 || !hasCtl {
			t.Errorf("shipped rule %s has no comment table or no control: every shipped rule needs both", id)
			continue
		}
		t.Run(id+"/control", func(t *testing.T) {
			ctl.want = id
			runCommentRuleCase(t, p, ctl)
		})
		for _, tc := range rows {
			tc.want = id
			t.Run(id+"/"+tc.label, func(t *testing.T) { runCommentRuleCase(t, p, tc) })
		}
	}
	if len(commentSilencedRows) != len(loadedSecurityRuleIDs(t)) {
		t.Errorf("the comment tables name %d rules, %d ship: a table for a rule that no longer ships "+
			"is a ghost", len(commentSilencedRows), len(loadedSecurityRuleIDs(t)))
	}
}

// TestCommentRules_NegativeFixtures pins every silence with its reason.
func TestCommentRules_NegativeFixtures(t *testing.T) {
	p := typescript.New()
	for _, tc := range commentNegativeRows {
		t.Run(tc.label, func(t *testing.T) { runCommentRuleCase(t, p, tc) })
	}
}
