package mcp_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// The sensor's own tests prove a migration down part is not applied and is
// declared (ADR 0093). These prove the declaration TRAVELS: an agent reads the
// `note` of codefit-scan-db and the `db.note` of codefit-scan-all, never the
// sensor's Result, so a declaration lost in the adapter is a silent skip.

const downPartsYAML = `version: "1"
project:
  name: t
  language: typescript
database:
  type: postgresql
  schema_paths:
    - db/migrations
`

// A goose migration: the up part creates a table without a primary key (DB-050
// affirms it), the down part drops it again.
const downPartsGooseMigration = `-- +goose Up
CREATE TABLE ledger_line (entry_ref INT, amount INT);

-- +goose Down
DROP TABLE ledger_line;
`

func writeDownPartsProj(t *testing.T) string {
	t.Helper()
	return writeProj(t, map[string]string{
		".codefit.yaml":                         downPartsYAML,
		"db/migrations/00001_create_ledger.sql": downPartsGooseMigration,
	})
}

const downPartsDeclared = "codefit did NOT apply the down section of 1 migration file(s) — 1 statement(s), from the down marker on: db/migrations/00001_create_ledger.sql:4 (goose `-- +goose Down` section)."

func TestHandleScanDB_DownSectionIsDeclaredAndUpPartAudited(t *testing.T) {
	resp, err := mcp.HandleScanDB(mcp.ScanDBRequest{Root: writeDownPartsProj(t), Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanDB: %v", err)
	}
	if !resp.Measured {
		t.Fatalf("measured=false — the up part never reached the rules; note: %q", resp.Note)
	}
	if !hasDB050(resp.Findings) {
		t.Fatalf("no DB-050 over the up part's table; findings: %+v", resp.Findings)
	}
	if !strings.Contains(resp.Note, downPartsDeclared) {
		t.Fatalf("scan-db note does not declare the down section:\n got: %q\nwant substring: %q", resp.Note, downPartsDeclared)
	}
	if strings.Contains(resp.Note, "read NOTHING") {
		t.Fatalf("scan-db note reports the migration as unread: %q", resp.Note)
	}
}

func TestHandleScanAll_DownSectionIsDeclaredInDBNote(t *testing.T) {
	resp, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: writeDownPartsProj(t), Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanAll: %v", err)
	}
	if resp.DB == nil || !resp.DB.Measured {
		t.Fatalf("db section absent or not measured: %+v", resp.DB)
	}
	if !hasDB050(resp.DB.Findings) {
		t.Fatalf("no DB-050 over the up part's table in scan-all; findings: %+v", resp.DB.Findings)
	}
	if !strings.Contains(resp.DB.Note, downPartsDeclared) {
		t.Fatalf("scan-all db.note does not declare the down section:\n got: %q\nwant substring: %q", resp.DB.Note, downPartsDeclared)
	}
}

func hasDB050(fs []findings.Finding) bool {
	for _, f := range fs {
		if f.ID == "DB-050" && strings.Contains(f.Description, "ledger_line") {
			return true
		}
	}
	return false
}
