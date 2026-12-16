package typescript_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// SPEC: docs/specs/comment-transparent-matching.md, rules A1-A4 and S7.
//
// The surface code read "the first argument", "the last argument", "the only
// child of the await", "the decorator right before this method" straight from
// the named children, and tree-sitter reports a comment as a named child. A
// comment in one of those positions hid a route, dropped a guard, lost an item
// or flipped a fact. The attack round counted the sites; each row below is one
// of them, by file and line range on the base commit.
//
// Every row is checked two ways: the control (no comment) must show `want` —
// so the row exercises the site and cannot pass on an empty surface — and the
// commented source must project to EXACTLY the control's surface. On the base
// commit every row's second check failed (the RED run, recorded in the commit
// message of this change).

type commentSurfaceRow struct {
	site      string // file and line range on the base commit
	path      string
	control   string
	commented string
	want      string // a substring the control's projection must contain
}

// projectSurface renders every surface item of src as one line: category,
// facts, signals and indirect call. Line, snippet, id and fingerprint are left
// out on purpose: a snippet quotes the source, comments included (declared),
// and a line comment may move a line.
func projectSurface(t *testing.T, path, src string) string {
	t.Helper()
	items, err := typescript.New().AnalyzeSurface(providers.SourceFile{Path: path, Content: []byte(src)})
	if err != nil {
		t.Fatalf("AnalyzeSurface(%s): %v", path, err)
	}
	lines := make([]string, 0, len(items))
	for _, it := range items {
		facts := make([]string, 0, len(it.StructuralFacts))
		for k, v := range it.StructuralFacts {
			facts = append(facts, fmt.Sprintf("%s=%t", k, v))
		}
		sort.Strings(facts)
		lines = append(lines, fmt.Sprintf("%s {%s} signals=[%s] indirect=%q",
			it.Category, strings.Join(facts, " "), strings.Join(it.StructuralSignals, " || "), it.IndirectCall))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

const nextRoute = "app/api/users/[id]/route.ts"

var commentSurfaceRows = []commentSurfaceRow{
	// ---- handlers.go ----------------------------------------------------------
	{
		site: "handlers.go 41-45 (Express path, first argument)", path: "src/routes.ts",
		control:   `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		commented: `app.get(/* public */ "/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		want:      "idor {",
	},
	{
		site: "handlers.go 41-45 (Express handler, last argument)", path: "src/routes.ts",
		control:   `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		commented: `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); }, /* end */);`,
		want:      "idor {",
	},
	{
		site: "handlers.go 98-101 (Fastify path, first argument)", path: "src/routes.ts",
		control:   `fastify.get("/u/:id", { preHandler: [requireAuth], handler: async (request, reply) => { const u = await prisma.user.findUnique({ where: { id: request.params.id } }); return u; } });`,
		commented: `fastify.get(/* c */ "/u/:id", { preHandler: [requireAuth], handler: async (request, reply) => { const u = await prisma.user.findUnique({ where: { id: request.params.id } }); return u; } });`,
		want:      "known_authz_detected=true",
	},
	{
		site: "handlers.go 98-101 (Fastify options, last argument)", path: "src/routes.ts",
		control:   `fastify.get("/u/:id", { preHandler: [requireAuth], handler: async (request, reply) => { const u = await prisma.user.findUnique({ where: { id: request.params.id } }); return u; } });`,
		commented: `fastify.get("/u/:id", { preHandler: [requireAuth], handler: async (request, reply) => { const u = await prisma.user.findUnique({ where: { id: request.params.id } }); return u; } } /* c */);`,
		want:      "known_authz_detected=true",
	},
	{
		site: "handlers.go 194-205 (class decorators, sibling scan)", path: "src/users.controller.ts",
		control: "@UseGuards(AuthGuard)\n@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@UseGuards(AuthGuard)\n// controller\n@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "known_authz_detected=true",
	},
	{
		site: "handlers.go 224-245 (method decorators, sibling scan)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @Get(':id') // fetch one\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "idor {",
	},
	{
		site: "handlers.go 224-245 (a comment between guard and verb decorators)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @UseGuards(AuthGuard)\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @UseGuards(AuthGuard)\n  // only admins\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "known_authz_detected=true",
	},
	{
		site: "handlers.go 266-267 (@UseGuards arguments, full collection; S7)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @UseGuards()\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @UseGuards(/* AuthGuard */)\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "known_authz_detected=false",
	},
	{
		site: "handlers.go 321-328 (decorator string argument)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param(/* c */ 'id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "Param('id')",
	},
	{
		site: "handlers.go 258-261 (the decorator's call, read by @UseGuards)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @UseGuards(AuthGuard)\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @/* c */ UseGuards(AuthGuard)\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "known_authz_detected=true",
	},
	{
		site: "handlers.go 303-306 (the decorator's callee)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @/* c */ Get(':id')\n" +
			"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}",
		want: "idor {",
	},

	// ---- idor.go --------------------------------------------------------------
	{
		site: "idor.go 398-399 (await params)", path: nextRoute,
		control:   `export async function GET(req: Request, ctx) { const { id } = await ctx.params; const u = await prisma.user.findUnique({ where: { id } }); return Response.json(u); }`,
		commented: `export async function GET(req: Request, ctx) { const { id } = await /* c */ ctx.params; const u = await prisma.user.findUnique({ where: { id } }); return Response.json(u); }`,
		want:      "destructured params: id",
	},
	{
		site: "idor.go 414-415 (await req.json())", path: nextRoute,
		control:   `export async function POST(req: Request) { const { id } = await req.json(); await prisma.user.delete({ where: { id } }); return Response.json({}); }`,
		commented: `export async function POST(req: Request) { const { id } = await /* c */ req.json(); await prisma.user.delete({ where: { id } }); return Response.json({}); }`,
		want:      "request body field(s): id",
	},
	{
		site: "idor.go 465-468 (searchParams.get key)", path: nextRoute,
		control:   `export async function GET(req) { const id = req.nextUrl.searchParams.get("id"); const u = await prisma.user.findUnique({ where: { id } }); return Response.json(u); }`,
		commented: `export async function GET(req) { const id = req.nextUrl.searchParams.get(/* c */ "id"); const u = await prisma.user.findUnique({ where: { id } }); return Response.json(u); }`,
		want:      "query parameter keys read: id",
	},
	{
		site: "idor.go 672-681 (await unwrap in a bare statement)", path: nextRoute,
		control:   `export async function GET(req) { await requireAuth(req); const u = await prisma.user.findUnique({ where: { id: "1" } }); return Response.json(u); }`,
		commented: `export async function GET(req) { await /* c */ requireAuth(req); const u = await prisma.user.findUnique({ where: { id: "1" } }); return Response.json(u); }`,
		want:      "authz_result_used=false",
	},

	// ---- inputs_http.go -------------------------------------------------------
	{
		site: "inputs_http.go 134-137 (the request parameter)", path: "src/routes.ts",
		control:   `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		commented: `app.get("/u/:id", async (/* request */ req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		want:      "req.params.id",
	},
	{
		site: "inputs_http.go 134-137 (the response parameter)", path: "src/routes.ts",
		control:   `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		commented: `app.get("/u/:id", async (req, /* response */ res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		want:      "overfetch {",
	},

	// ---- nplus1.go ------------------------------------------------------------
	{
		site: "nplus1.go 75-76 (await inside a loop)", path: nextRoute,
		control:   `export async function GET() { const users = await prisma.user.findMany(); for (const u of users) { await prisma.post.findMany({ where: { authorId: u.id } }); } return Response.json(1); }`,
		commented: `export async function GET() { const users = await prisma.user.findMany(); for (const u of users) { await /* c */ prisma.post.findMany({ where: { authorId: u.id } }); } return Response.json(1); }`,
		want:      "awaited_in_loop=true",
	},
	{
		site: "nplus1.go 169 (literal array count)", path: nextRoute,
		control:   `export async function GET() { for (const id of ["a", "b"]) { await prisma.post.findMany({ where: { id } }); } return Response.json(1); }`,
		commented: `export async function GET() { for (const id of ["a", /* c */ "b"]) { await prisma.post.findMany({ where: { id } }); } return Response.json(1); }`,
		want:      "a literal array of 2 element(s)",
	},
	{
		site: "nplus1.go 202-205 (Promise.all argument)", path: nextRoute,
		control:   `export async function GET() { const users = await prisma.user.findMany(); const p = await Promise.all(users.map(async (u) => prisma.post.findMany({ where: { authorId: u.id } }))); return Response.json(p); }`,
		commented: `export async function GET() { const users = await prisma.user.findMany(); const p = await Promise.all(/* c */ users.map(async (u) => prisma.post.findMany({ where: { authorId: u.id } }))); return Response.json(p); }`,
		want:      "promise_all_wrapped=true",
	},
	{
		site: "nplus1.go 229-232 (iteration callback)", path: nextRoute,
		control:   `export async function GET() { const users = await prisma.user.findMany(); users.forEach(async (u) => { await prisma.post.findMany({ where: { authorId: u.id } }); }); return Response.json(1); }`,
		commented: `export async function GET() { const users = await prisma.user.findMany(); users.forEach(/* c */ async (u) => { await prisma.post.findMany({ where: { authorId: u.id } }); }); return Response.json(1); }`,
		want:      "nplus1 {",
	},

	// ---- overfetch.go ---------------------------------------------------------
	{
		site: "overfetch.go 73 (return statement sink)", path: "src/users.controller.ts",
		control: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  async findOne(@Param('id') id: string) { const u = await this.prisma.user.findUnique({ where: { id } }); return u; }\n}",
		commented: "@Controller('users')\nexport class UsersController {\n  @Get(':id')\n" +
			"  async findOne(@Param('id') id: string) { const u = await this.prisma.user.findUnique({ where: { id } }); return /* c */ u; }\n}",
		want: "overfetch {",
	},
	{
		site: "overfetch.go 106-109 (res.json argument)", path: "src/routes.ts",
		control:   `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
		commented: `app.get("/u/:id", async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(/* c */ u); });`,
		want:      "overfetch {",
	},
	{
		site: "overfetch.go 217-220 (Response.json argument)", path: nextRoute,
		control:   `export async function GET(req, { params }) { const u = await prisma.user.findUnique({ where: { id: params.id } }); return Response.json(u); }`,
		commented: `export async function GET(req, { params }) { const u = await prisma.user.findUnique({ where: { id: params.id } }); return Response.json(/* c */ u); }`,
		want:      "overfetch {",
	},
	{
		site: "overfetch.go 298-301 (find options object)", path: nextRoute,
		control:   `export async function GET(req, { params }) { const u = await prisma.user.findUnique({ where: { id: params.id }, select: { id: true } }); return Response.json(u); }`,
		commented: `export async function GET(req, { params }) { const u = await prisma.user.findUnique(/* c */ { where: { id: params.id }, select: { id: true } }); return Response.json(u); }`,
		want:      "field_limiting_detected=true",
	},
	{
		site: "overfetch.go 320-321 (await unwrap of the find)", path: nextRoute,
		control:   `export async function GET(req, { params }) { const u = await prisma.user.findUnique({ where: { id: params.id } }); return Response.json(u); }`,
		commented: `export async function GET(req, { params }) { const u = await /* c */ prisma.user.findUnique({ where: { id: params.id } }); return Response.json(u); }`,
		want:      "overfetch {",
	},

	// ---- serveraction.go ------------------------------------------------------
	{
		site: "serveraction.go 225-228 (formData.get key)", path: "app/actions.ts",
		control:   "\"use server\";\nexport async function update(formData: FormData) { const id = formData.get(\"id\"); await prisma.user.delete({ where: { id } }); }",
		commented: "\"use server\";\nexport async function update(formData: FormData) { const id = formData.get(/* c */ \"id\"); await prisma.user.delete({ where: { id } }); }",
		want:      "reads form field(s): id",
	},
	{
		site: "serveraction.go 249 (the use-server prologue, already safe; kept as a regression row)", path: "app/actions.ts",
		control:   "\"use server\";\nexport async function remove(id: string) { await prisma.user.delete({ where: { id } }); }",
		commented: "// actions\n\"use server\";\nexport async function remove(id: string) { await prisma.user.delete({ where: { id } }); }",
		want:      "server_action=true",
	},
}

// TestCommentSurface_EveryCensusSiteSeesThroughComments is the census table.
func TestCommentSurface_EveryCensusSiteSeesThroughComments(t *testing.T) {
	for _, row := range commentSurfaceRows {
		t.Run(row.site, func(t *testing.T) {
			ctl := projectSurface(t, row.path, row.control)
			if !strings.Contains(ctl, row.want) {
				t.Fatalf("the control does not show %q, so this row does not exercise its site:\n%s", row.want, ctl)
			}
			if got := projectSurface(t, row.path, row.commented); got != ctl {
				t.Errorf("a comment changed the surface\n  control  :\n%s\n  commented:\n%s", ctl, got)
			}
		})
	}
}

// TestCommentSurface_CommentedOutGuardIsNoGuard is S7, stated on its own: a
// @UseGuards whose only argument is commented out applies no guard, exactly
// like @UseGuards().
func TestCommentSurface_CommentedOutGuardIsNoGuard(t *testing.T) {
	src := "@Controller('users')\nexport class UsersController {\n  @UseGuards(/* AuthGuard */)\n  @Get(':id')\n" +
		"  findOne(@Param('id') id: string) { return this.prisma.user.findUnique({ where: { id } }); }\n}"
	items := authzSurface(t, "src/users.controller.ts", src)
	if len(items) != 1 {
		t.Fatalf("want 1 authz item, got %d", len(items))
	}
	if items[0].StructuralFacts["known_authz_detected"] {
		t.Errorf("@UseGuards(/* AuthGuard */) reports known_authz_detected=true: a commented-out guard was "+
			"counted as a guard. Signals: %s", signalsJoined(items[0]))
	}
	// Control: the guard written as code is a guard.
	live := strings.Replace(src, "/* AuthGuard */", "AuthGuard", 1)
	if items := authzSurface(t, "src/users.controller.ts", live); len(items) != 1 || !items[0].StructuralFacts["known_authz_detected"] {
		t.Errorf("control: @UseGuards(AuthGuard) must report known_authz_detected=true, got %+v", items)
	}
}

// TestCommentSurface_QueryFilterSeesThroughComments covers queryfilters.go
// 90-93, which feeds the code x schema cross (ExtractQueryFilters) rather than
// a surface item.
func TestCommentSurface_QueryFilterSeesThroughComments(t *testing.T) {
	render := func(src string) string {
		fs, err := typescript.New().ExtractQueryFilters(providers.SourceFile{Path: "app.ts", Content: []byte(src)})
		if err != nil {
			t.Fatalf("ExtractQueryFilters: %v", err)
		}
		var out []string
		for _, f := range fs {
			out = append(out, fmt.Sprintf("%s %v composite=%t", f.Model, f.Columns, f.Composite))
		}
		return strings.Join(out, "\n")
	}
	ctl := render(`prisma.user.findMany({ where: { tenantId: t, status: s } })`)
	if !strings.Contains(ctl, "[tenantId status] composite=true") {
		t.Fatalf("control: want the composite filter, got %q", ctl)
	}
	if got := render(`prisma.user.findMany(/* c */ { where: { tenantId: t, status: s } })`); got != ctl {
		t.Errorf("a comment before the options object changed the filter: control %q, commented %q", ctl, got)
	}
}

// TestCommentSurface_HTMLCommentBetweenSignatureAndBodyHidesTheHandler pins a
// declared limit: an html_comment is transparent only inside a child list. One
// between a function's signature and its body splits the function into a
// function_signature and a separate statement_block, so the Next.js handler is
// not enumerated, and the parse is still reported complete. HTML-like comments
// are not legal in ES modules (ECMA-262 Annex B.1.1).
func TestCommentSurface_HTMLCommentBetweenSignatureAndBodyHidesTheHandler(t *testing.T) {
	const sig = "export async function GET(req: Request, { params }: { params: { id: string } })"
	const body = "{\n  const u = await prisma.user.findUnique({ where: { id: params.id } });\n  return Response.json(u);\n}\n"
	p := typescript.New()
	control, err := p.AnalyzeFile(providers.SourceFile{Path: nextRoute, Content: []byte(sig + " " + body)})
	if err != nil {
		t.Fatal(err)
	}
	if len(control.Surface) == 0 {
		t.Fatal("control: the handler without the comment must be enumerated")
	}
	split, err := p.AnalyzeFile(providers.SourceFile{Path: nextRoute, Content: []byte(sig + "\n<!-- c\n" + body)})
	if err != nil {
		t.Fatal(err)
	}
	if len(split.Surface) != 0 || !split.Parse.Complete {
		t.Errorf("NOT SEEN (declared): want no surface and a complete parse, got %d items, complete=%t",
			len(split.Surface), split.Parse.Complete)
	}
}

// TestCommentSurface_NonCommentFormsStillUnseen pins forms that are NOT
// comments and still hide a route, each with its reason (declared, not fixed by
// this change).
func TestCommentSurface_NonCommentFormsStillUnseen(t *testing.T) {
	cases := []struct {
		label, src, why string
	}{
		{
			label: "a parenthesized path",
			src:   `app.get(("/u/:id"), async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
			why:   "the first argument is a parenthesized_expression, not the string the route shape requires",
		},
		{
			label: "a path with a type assertion",
			src:   `app.get("/u/:id" as string, async (req, res) => { const u = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(u); });`,
			why:   "the first argument is an as_expression, not a string",
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if got := projectSurface(t, "src/routes.ts", tc.src); got != "" {
				t.Errorf("NOT SEEN (declared): want no surface, got:\n%s\n  why: %s", got, tc.why)
			}
		})
	}
}
