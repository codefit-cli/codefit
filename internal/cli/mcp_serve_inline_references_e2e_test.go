package cli_test

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codefit-cli/codefit/internal/mcp"
)

// The crash this delivery closes (S13, ADR 0097), on the path an agent runs: a
// built `codefit mcp serve` spoken to over stdio. In every release from v0.2.5
// on, a migration with `pid INT REFERENCES p` — an inline foreign key with no
// column list — made the reader panic; nothing recovered, the process exited
// with code 2 and the agent's call was never answered. Under each dialect the
// call is now answered with the foreign key in the audit, and the same process
// answers the next call.
func TestMCPServe_InlineReferenceWithNoColumnListIsAnswered(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary; skipped in -short")
	}
	bin := buildCodefit(t)
	for _, dialect := range []string{"postgresql", "mysql", "sqlserver"} {
		t.Run(dialect, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, ".codefit.yaml", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n"+
				"database:\n  type: "+dialect+"\n  schema_paths:\n    - db/migrations\n")
			writeFixture(t, root, "db/migrations/V1__init.sql",
				"CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n")

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "codefit-e2e", Version: "0"}, nil)
			session, err := client.Connect(ctx, &mcpsdk.CommandTransport{Command: exec.Command(bin, "mcp", "serve")}, nil)
			if err != nil {
				t.Fatalf("handshake with `codefit mcp serve`: %v", err)
			}
			defer func() { _ = session.Close() }()

			args := map[string]any{"root": root, "language": "typescript"}
			for call := 1; call <= 2; call++ {
				res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "codefit-scan-db", Arguments: args})
				if err != nil {
					t.Fatalf("call %d to codefit-scan-db was never answered (the server process ended): %v", call, err)
				}
				if res.IsError {
					t.Fatalf("call %d to codefit-scan-db answered an error: %+v", call, res.Content)
				}
				var out mcp.ScanDBResponse
				data, _ := json.Marshal(res.StructuredContent)
				if err := json.Unmarshal(data, &out); err != nil || !out.Measured {
					t.Fatalf("call %d: err=%v measured=%v note=%q", call, err, out.Measured, out.Note)
				}
				n := 0
				for _, it := range out.Surface {
					if it.Category == "db-fk-no-index" {
						n++
					}
				}
				if n != 1 {
					t.Fatalf("call %d: db-fk-no-index items = %d, want 1 (the inline foreign key c.pid -> p)", call, n)
				}
			}
		})
	}
}
