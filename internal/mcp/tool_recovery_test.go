package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// THE SAFETY NET (S13 points 3, 4 and 6; ADR 0097).
//
// Before ADR 0097 a panic inside a tool handler was recovered by nobody — not by
// codefit, not by the MCP SDK — so `codefit mcp serve` ended and the agent's
// call was never answered. Every registered tool now goes through ONE recovery
// point (addTool). A Go panic while a tool's handler runs is answered with an MCP tool error
// (isError: true) that names the tool, says this call audited NOTHING and is not
// a clean result, carries the panic value and asks for a report; the stack goes
// to the log, never into the result; and the server answers the next call. A
// fatal runtime error and a panic in the SDK after the handler returns are not
// caught (ADR 0097, "Not handled"); nothing here claims they are.
//
// These tests drive the REAL server (mcp.NewServer) through a real MCP client
// over the SDK's in-memory transport — the same Server.Run path stdio uses. The
// failure is injected through the one test seam the recovery point holds
// (SetToolEntryProbe); none of these tests runs in parallel.

// connect starts the real codefit server and returns a connected client session.
func connect(t *testing.T) (context.Context, *mcpsdk.ClientSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	serverT, clientT := mcpsdk.NewInMemoryTransports()
	go func() { _ = mcp.NewServer().Run(ctx, serverT) }()
	session, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "codefit-recovery-test", Version: "0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return ctx, session
}

// captureLog routes slog's default logger to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func resultText(res *mcpsdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcpsdk.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

const recoveryYAML = `version: "1"
project:
  name: t
  language: typescript
database:
  type: postgresql
  schema_paths:
    - db/migrations
`

// assertNotAudited checks one answer of the recovery point: an error result
// under the MCP contract, saying the call audited nothing, for tool, carrying
// panicValue, and nothing a caller could read as a scan result.
func assertNotAudited(t *testing.T, tool, panicValue string, res *mcpsdk.CallToolResult) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("%s: the failure was answered as a SUCCESS (isError=false): %q", tool, resultText(res))
	}
	if res.StructuredContent != nil {
		t.Fatalf("%s: the failure carries a structured result, which a caller can read as a scan: %v", tool, res.StructuredContent)
	}
	text := resultText(res)
	for _, want := range []string{
		tool,
		"failed inside codefit",
		"audited NOTHING",
		"NOT a clean result",
		"NOT a reason to consider the change unblocked",
		panicValue,
		"Please report it",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%s: the error does not say %q:\n%s", tool, want, text)
		}
	}
	// The stack belongs to the log, not to the answer.
	for _, leak := range []string{"goroutine ", "runtime/debug", ".go:"} {
		if strings.Contains(text, leak) {
			t.Errorf("%s: the error carries a stack trace (%q):\n%s", tool, leak, text)
		}
	}
	// Never a false clean: the answer cannot be decoded as any scan result.
	var asJSON any
	if err := json.Unmarshal([]byte(text), &asJSON); err == nil {
		t.Errorf("%s: the error text decodes as JSON, so a caller could read it as a result: %s", tool, text)
	}
	for _, key := range []string{`"blocked"`, `"findings"`, `"surface"`, `"measured"`} {
		if strings.Contains(text, key) {
			t.Errorf("%s: the error carries the result key %s", tool, key)
		}
	}
}

func TestToolRecovery_APanickingToolIsAnsweredWithAnErrorAndTheServerLivesOn(t *testing.T) {
	logBuf := captureLog(t)
	const tool = "codefit-scan-db"
	const panicValue = "probe: the reader failed on purpose"
	restore := mcp.SetToolEntryProbe(func(name string) {
		if name == tool {
			panic(panicValue)
		}
	})
	defer restore()
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		".codefit.yaml":              recoveryYAML,
		"db/migrations/V1__init.sql": "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p (id));\n",
	})
	args := map[string]any{"root": root, "language": "typescript"}

	res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("the call was not answered (the server ended?): %v", err)
	}
	assertNotAudited(t, tool, panicValue, res)

	// The stack went to the log, with the tool's name.
	logged := logBuf.String()
	for _, want := range []string{tool, panicValue, "goroutine "} {
		if !strings.Contains(logged, want) {
			t.Errorf("the log does not carry %q:\n%s", want, logged)
		}
	}

	// The same server answers the next call: the same tool, now working.
	restore()
	res, err = session.CallTool(ctx, &mcpsdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("the server did not answer the call after the failure: %v", err)
	}
	if res.IsError {
		t.Fatalf("the call after the failure is an error: %q", resultText(res))
	}
	var out mcp.ScanDBResponse
	data, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(data, &out); err != nil || !out.Measured {
		t.Fatalf("the call after the failure is not a measured scan: err=%v measured=%v note=%q", err, out.Measured, out.Note)
	}
}

// zeroArgs builds the smallest arguments a tool's advertised input schema
// accepts: every required property at its zero value (the first value of an
// enum). It reads the schema the server itself advertises, so no tool's input
// is written by hand here.
func zeroArgs(t *testing.T, schema any) map[string]any {
	t.Helper()
	m, ok := schema.(map[string]any)
	if !ok {
		t.Fatalf("input schema is %T, want an object", schema)
	}
	props, _ := m["properties"].(map[string]any)
	out := map[string]any{}
	required, _ := m["required"].([]any)
	for _, r := range required {
		name := r.(string)
		out[name] = zeroFor(t, props[name])
	}
	return out
}

func zeroFor(t *testing.T, prop any) any {
	p, _ := prop.(map[string]any)
	if enum, ok := p["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	switch p["type"] {
	case "string":
		return ""
	case "array":
		return []any{}
	case "integer", "number":
		return 0
	case "boolean":
		return false
	case "object":
		return zeroArgs(t, p)
	}
	t.Fatalf("a required property has a schema this test cannot fill: %v", p)
	return nil
}

// Every tool, by construction (S13 point 4): the list is the one the REAL
// server advertises, never a hand-written one. Every tool is called with a
// failure injected at the recovery point's entry; a tool registered without
// going through it never reaches the probe, runs its real handler on empty
// input, and is not answered with the recovery error — and this test fails.
func TestToolRecovery_EveryRegisteredToolGoesThroughTheRecoveryPoint(t *testing.T) {
	captureLog(t)
	var reached []string
	restore := mcp.SetToolEntryProbe(func(name string) {
		reached = append(reached, name)
		panic("probe: failure injected into " + name)
	})
	defer restore()
	ctx, session := connect(t)

	lt, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	if len(lt.Tools) == 0 {
		t.Fatal("the server advertises no tool: the lock below would hold for nothing")
	}
	var advertised []string
	for _, tool := range lt.Tools {
		advertised = append(advertised, tool.Name)
		res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: tool.Name, Arguments: zeroArgs(t, tool.InputSchema)})
		if err != nil {
			t.Fatalf("%s: the call was not answered: %v", tool.Name, err)
		}
		assertNotAudited(t, tool.Name, "probe: failure injected into "+tool.Name, res)
	}
	sort.Strings(advertised)
	sort.Strings(reached)
	if strings.Join(reached, ",") != strings.Join(advertised, ",") {
		t.Fatalf("the recovery point was reached by %v, the server advertises %v", reached, advertised)
	}
}

// The defect that motivated the safety net, through the real server: an inline
// REFERENCES with no column list used to end the server. It is now read, and
// both tools that read the schema answer with the foreign key's missing-index
// item; the server then answers another call.
func TestToolRecovery_InlineReferenceWithNoColumnListIsAnswered(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		".codefit.yaml":              recoveryYAML,
		"db/migrations/V1__init.sql": "CREATE TABLE p (id INT PRIMARY KEY);\nCREATE TABLE c (id INT PRIMARY KEY, pid INT REFERENCES p);\n",
	})
	args := map[string]any{"root": root, "language": "typescript"}

	res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "codefit-scan-db", Arguments: args})
	if err != nil {
		t.Fatalf("codefit-scan-db was not answered: %v", err)
	}
	if res.IsError {
		t.Fatalf("codefit-scan-db answered an error: %q", resultText(res))
	}
	var db mcp.ScanDBResponse
	data, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(data, &db); err != nil || !db.Measured {
		t.Fatalf("codefit-scan-db: err=%v measured=%v note=%q", err, db.Measured, db.Note)
	}
	n := 0
	for _, it := range db.Surface {
		if it.Category == string(surface.CategoryDBFKNoIndex) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("codefit-scan-db db-fk-no-index items = %d, want 1 (the inline foreign key c.pid -> p)", n)
	}

	res, err = session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "codefit-scan-all", Arguments: args})
	if err != nil {
		t.Fatalf("codefit-scan-all was not answered: %v", err)
	}
	if res.IsError {
		t.Fatalf("codefit-scan-all answered an error: %q", resultText(res))
	}
	var all mcp.ScanAllResponse
	data, _ = json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(data, &all); err != nil || all.DB == nil || !all.DB.Measured {
		t.Fatalf("codefit-scan-all: err=%v db=%+v", err, all.DB)
	}
	n = 0
	for _, it := range all.DB.Surface {
		if it.Category == string(surface.CategoryDBFKNoIndex) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("codefit-scan-all db-fk-no-index items = %d, want 1", n)
	}
}

// The skill is the first thing an agent reads: it must say how to read the
// recovery point's answer, in the words the answer itself uses, for a project
// whose language is detected and for one whose language is not.
func TestToolRecovery_TheSkillTeachesHowToReadTheError(t *testing.T) {
	for _, info := range []scaffold.ProjectInfo{{Name: "x", Language: "typescript"}, {Name: "x", Language: "go"}, {Name: "x"}} {
		skill, err := scaffold.RenderSkill(info)
		if err != nil {
			t.Fatalf("RenderSkill(%q): %v", info.Language, err)
		}
		body := string(skill)
		for _, want := range []string{"## When a tool answers an error", "`isError: true`", "audited NOTHING", "NOT audited", "never clean, never unblocked"} {
			if !strings.Contains(body, want) {
				t.Errorf("language %q: the skill does not say %q", info.Language, want)
			}
		}
	}
}
