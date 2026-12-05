package mcp_test

import (
	"strings"
	"testing"
)

// More shapes of false-all-clears S10 (ADR 0091), each driven through the REAL
// scan-all handler and the REAL TypeScript provider over a project on disk.
// The first four are forms the S10 defect list names — a route middleware on a
// later line removed, `@UseGuards` removed at method and class level — plus the
// idor category through the real handler. They were found unpinned by the
// independent verification of the change and are kept as regression tests. The
// last two are negative fixtures for declared limits, at handler level.

// assertReopensAfterEdit writes before, scans twice (the item goes known and
// hidden), writes after — the anchor of the fingerprint unchanged — and asserts
// the item reopens as weakened, the saved record now says gap=true, and the
// following scan hides it again.
func assertReopensAfterEdit(t *testing.T, file, category, before, after string, helpers ...string) {
	t.Helper()
	root := reopenProject(t)
	for _, h := range helpers {
		registerHelper(t, root, h)
	}
	mustWrite(t, root, file, before)
	scanAllIn(t, root, "typescript")
	rec := itemFor(t, root, file, category)
	if rec.Gate == nil || rec.Gate.Gap {
		t.Fatalf("fixture: %s/%s must be recorded with no gap first, got %+v", file, category, rec.Gate)
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), file, "second scan")

	mustWrite(t, root, file, after)
	assertReopened(t, scanAllIn(t, root, "typescript"), file, category, "weakened")
	now := itemFor(t, root, file, category)
	if now.FP != rec.FP {
		t.Fatalf("fixture: the fingerprint changed (%s → %s), so this is the `changed` path, not the defect", rec.FP, now.FP)
	}
	if now.Gate == nil || !now.Gate.Gap {
		t.Fatalf("after the reopening the saved record must say gap=true, got %+v", now.Gate)
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), file, "the scan after the reopening")
}

// S10 defect list, "a later-line middleware removed": an Express route whose
// guard is route middleware on a line below the call's first line (the
// fingerprint's anchor), so removing it leaves the fingerprint unchanged.
func TestScanAll_ExpressLaterLineMiddlewareRemovedReopens(t *testing.T) {
	const file = "src/routes/articles.ts"
	before := `import { Router } from 'express';
const router = Router();

router.post('/articles',
  requireAuth,
  async (req, res) => {
    const article = await prisma.article.create({ data: req.body.article });
    res.json({ article });
  });

export default router;
`
	after := strings.Replace(before, "  requireAuth,\n", "", 1)
	if after == before {
		t.Fatal("fixture: the middleware line was not removed")
	}
	assertReopensAfterEdit(t, file, "authz", before, after, "requireAuth")
}

// S10 defect list, "`@UseGuards` removed", at method level.
func TestScanAll_NestMethodUseGuardsRemovedReopens(t *testing.T) {
	const file = "src/admin.controller.ts"
	before := `import { Controller, Post, UseGuards } from '@nestjs/common';

@Controller('admin')
export class AdminController {
  constructor(private readonly prisma: PrismaService) {}

  @Post()
  @UseGuards(RolesGuard)
  async create() {
    return this.prisma.account.create({ data: {} });
  }
}
`
	after := strings.Replace(before, "  @UseGuards(RolesGuard)\n", "", 1)
	if after == before {
		t.Fatal("fixture: the guard line was not removed")
	}
	assertReopensAfterEdit(t, file, "authz", before, after)
}

// S10 defect list, "`@UseGuards` removed", at class level — the guard every
// method inherits.
func TestScanAll_NestClassUseGuardsRemovedReopens(t *testing.T) {
	const file = "src/admin.controller.ts"
	before := `import { Controller, Post, UseGuards } from '@nestjs/common';

@Controller('admin')
@UseGuards(AuthGuard)
export class AdminController {
  constructor(private readonly prisma: PrismaService) {}

  @Post()
  async create() {
    return this.prisma.account.create({ data: {} });
  }
}
`
	after := strings.Replace(before, "@UseGuards(AuthGuard)\n", "", 1)
	if after == before {
		t.Fatal("fixture: the guard line was not removed")
	}
	assertReopensAfterEdit(t, file, "authz", before, after)
}

// S10 point 3 (every gated category), idor through the real handler: a lookup
// through a service (frontier, no gap) that becomes a local Prisma access keyed
// by the route param (a gap) under the same first line.
func TestScanAll_IdorThatBecomesALocalAccessReopens(t *testing.T) {
	const file = "app/orders/[id]/route.ts"
	before := `
export async function GET(req: Request, { params }: { params: { id: string } }) {
  const order = await orderService.get(params.id);
  return Response.json(order);
}
`
	after := `
export async function GET(req: Request, { params }: { params: { id: string } }) {
  const order = await prisma.order.findUnique({ where: { id: params.id } });
  return Response.json(order);
}
`
	assertReopensAfterEdit(t, file, "idor", before, after)
}

// Negative fixture, declared not covered: authorization by a NestJS GLOBAL
// guard. Reason: codefit detects @UseGuards on the method or its class only;
// app.useGlobalGuards in the bootstrap file is never read as the handler's
// guard, so the handler had a gap from the first scan, and removing the global
// guard changes nothing codefit measured — the item stays known and hidden.
func TestScanAll_NestGlobalGuardRemovalIsNotCovered(t *testing.T) {
	const controller = "src/admin.controller.ts"
	root := reopenProject(t)
	mustWrite(t, root, "src/main.ts", `import { NestFactory } from '@nestjs/core';

async function bootstrap() {
  const app = await NestFactory.create(AppModule);
  app.useGlobalGuards(new AuthGuard());
  await app.listen(3000);
}
bootstrap();
`)
	mustWrite(t, root, controller, `import { Controller, Post } from '@nestjs/common';

@Controller('admin')
export class AdminController {
  constructor(private readonly prisma: PrismaService) {}

  @Post()
  async create() {
    return this.prisma.account.create({ data: {} });
  }
}
`)
	first := scanAllIn(t, root, "typescript")
	if !hasActionableFile(first.Actionable.Endpoints, controller) {
		t.Fatalf("fixture: a controller guarded only globally must be actionable on the first scan; actionable=%v",
			filesOf(first.Actionable.Endpoints))
	}
	mustBeHidden(t, scanAllIn(t, root, "typescript"), controller, "second scan")

	mustWrite(t, root, "src/main.ts", `import { NestFactory } from '@nestjs/core';

async function bootstrap() {
  const app = await NestFactory.create(AppModule);
  await app.listen(3000);
}
bootstrap();
`)
	mustBeHidden(t, scanAllIn(t, root, "typescript"), controller, "declared limit: global guard removed")
}

// Negative fixture, declared not covered: the DB schema items of scan-all's db
// section. Reason: their categories have no gap notion (report.SurfaceGate says
// not gated), so the baseline records no gate for them and keeps hiding them by
// fingerprint alone, exactly as before ADR 0091.
func TestScanAll_DBSchemaItemKeepsThePreviousBaselineBehaviour(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml": unresolvedYAMLWithSchema,
		"db/schema.sql": `CREATE TABLE users (
  id INT PRIMARY KEY
);
CREATE TABLE orders (
  id INT PRIMARY KEY,
  user_id INT REFERENCES users(id)
);
`,
	})
	first := scanAllIn(t, root, "python")
	if first.DB == nil || !first.DB.Measured || first.DB.Count == 0 {
		t.Fatalf("fixture: the db section must show surface on the first scan, got %+v", first.DB)
	}
	var dbItems int
	for _, it := range loadBaseline(t, root).Items {
		if !strings.HasPrefix(it.Category, "db-") {
			continue
		}
		dbItems++
		if it.Gate != nil {
			t.Errorf("a DB schema item must carry no gate record (no gap notion), got %+v on %s", it.Gate, it.Category)
		}
	}
	if dbItems == 0 {
		t.Fatal("fixture: no db-* item reached the baseline — this test proves nothing")
	}

	second := scanAllIn(t, root, "python")
	if second.DB == nil || second.DB.Count != 0 || second.Baseline.Reopened != 0 {
		t.Errorf("the second scan must hide the known DB items and reopen nothing; db=%+v reopened=%d",
			second.DB, second.Baseline.Reopened)
	}
	if second.Baseline.Known == 0 {
		t.Errorf("the DB items must be counted known on the second scan, delta=%+v", second.Baseline)
	}
}
