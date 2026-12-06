package mcp_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/core/surfaceindex"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// The sensor's tests prove what a DROP of an index or a constraint does to the
// model (ADR 0094). These prove it reaches the agent through the real handlers:
// the `note` of codefit-scan-db and the `db` section of codefit-scan-all — the
// latter including the code×schema cross (DB-010), which runs only there and
// can meet a table an SQL DROP marked, because the Prisma client code of a
// TypeScript project is crossed with whatever schema the paths resolve to.

const dropYAML = `version: "1"
project:
  name: t
  language: typescript
database:
  type: postgresql
  schema_paths:
    - db/migrations
`

// The code filters Account.status, a column the V1 index covers.
const dropCode = `export async function GET() {
  return await prisma.account.findMany({ where: { status: "x" } })
}
`

const dropV1 = `CREATE TABLE "Account" (id INT PRIMARY KEY, status TEXT);
CREATE INDEX account_status_ix ON "Account" (status);
`

func writeDropProj(t *testing.T, v2 string) string {
	t.Helper()
	return writeProj(t, map[string]string{
		".codefit.yaml":                dropYAML,
		"src/handler.ts":               dropCode,
		"db/migrations/V1__init.sql":   dropV1,
		"db/migrations/V2__change.sql": v2,
	})
}

func filteredNoIndex(items []surfaceindex.Entry) int {
	n := 0
	for _, it := range items {
		if it.Category == string(surface.CategoryDBFilteredColumnNoIndex) {
			n++
		}
	}
	return n
}

// A resolved DROP INDEX takes the index out of the model, so the filtered
// column is uncovered and DB-010 says so. Before ADR 0094 the dropped index
// stayed in the model and the cross reported the column covered.
func TestHandleScanAll_DroppedIndexUncoversAFilteredColumn(t *testing.T) {
	resp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: writeDropProj(t, "DROP INDEX account_status_ix;\n"), Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanAll: %v", err)
	}
	if resp.DB == nil || !resp.DB.Measured {
		t.Fatalf("db section absent or not measured: %+v", resp.DB)
	}
	if got := filteredNoIndex(resp.DB.Surface); got != 1 {
		t.Fatalf("DB-010 items = %d, want 1 (the index covering Account.status was dropped); note: %q", got, resp.DB.Note)
	}
}

// An unresolved DROP marks the table; the cross abstains on it — it may still
// hold an index the database no longer has, so neither "covered" nor
// "uncovered" can be said — and the note names the reason and the abstention.
// The table has no index on the filtered column, so without the abstention
// the cross would report it; the control scan, whose drop resolves, proves it
// does.
func TestHandleScanAll_CrossAbstainsOnADropMarkedTable(t *testing.T) {
	const v2 = `ALTER TABLE "Account" DROP CONSTRAINT account_gone;
`
	root := writeProj(t, map[string]string{
		".codefit.yaml":                dropYAML,
		"src/handler.ts":               dropCode,
		"db/migrations/V1__init.sql":   `CREATE TABLE "Account" (id INT PRIMARY KEY, status TEXT);` + "\n",
		"db/migrations/V2__change.sql": v2,
	})
	resp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanAll: %v", err)
	}
	if got := filteredNoIndex(resp.DB.Surface); got != 0 {
		t.Fatalf("DB-010 items = %d over a table an unresolved DROP marked, want 0", got)
	}
	for _, want := range []string{
		"a DROP of an index or a constraint on this table names an object codefit could not resolve",
		"the code×schema cross DB-010/DB-013",
	} {
		if !strings.Contains(resp.DB.Note, want) {
			t.Fatalf("scan-all db.note does not say %q:\n%q", want, resp.DB.Note)
		}
	}

	// Positive control: the same project with a DROP that resolves (a named
	// CHECK) leaves the table proven, and the cross reports the uncovered column.
	control := writeProj(t, map[string]string{
		".codefit.yaml":                dropYAML,
		"src/handler.ts":               dropCode,
		"db/migrations/V1__init.sql":   `CREATE TABLE "Account" (id INT PRIMARY KEY, status TEXT, CONSTRAINT account_ck CHECK (id > 0));` + "\n",
		"db/migrations/V2__change.sql": `ALTER TABLE "Account" DROP CONSTRAINT account_ck;` + "\n",
	})
	cresp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: control, Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanAll (control): %v", err)
	}
	if got := filteredNoIndex(cresp.DB.Surface); got != 1 {
		t.Fatalf("control: DB-010 items = %d, want 1; note: %q", got, cresp.DB.Note)
	}
}

// codefit-scan-db carries the same declaration in its note.
func TestHandleScanDB_NoteNamesTheUnresolvedDrop(t *testing.T) {
	resp, err := mcp.HandleScanDB(mcp.ScanDBRequest{Root: writeDropProj(t, "ALTER TABLE \"Account\" DROP CONSTRAINT account_gone;\n"), Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanDB: %v", err)
	}
	for _, want := range []string{
		"a DROP of an index or a constraint on this table names an object codefit could not resolve",
		": Account.",
		"every rule that reads an index, a key or a foreign key as present",
	} {
		if !strings.Contains(resp.Note, want) {
			t.Fatalf("scan-db note does not say %q:\n%q", want, resp.Note)
		}
	}
}
