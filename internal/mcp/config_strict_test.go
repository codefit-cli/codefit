package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// These tests lock R4 of S8 (false-all-clears, ADR 0101): a .codefit.yaml that
// .codefit.yaml's strict format rejects reaches the agent as a TOOL ERROR from
// every tool that reads the config, never as an answer carrying a score or
// `blocked`.
//
// The defect, measured on main 3c78534 through `codefit mcp serve`: with
// `project.path_criticality.test: ["src/**"]` and the misspelled
// `sensors.security.test_severty: keep`, a project holding a critical
// credential under src/ answered `blocked: false`, score 100, in scan-security
// and scan-all. The misspelled key was dropped without a word, so the default
// test_severity (info) applied instead of the `keep` the developer wrote.
//
// They drive the REAL server (mcp.NewServer) through a real MCP client over the
// SDK's in-memory transport (connect and resultText live in
// tool_recovery_test.go), on a project written to a temp dir.

const strictCfgHead = "version: \"1\"\nproject:\n  name: t\n  language: typescript\n" +
	"  path_criticality:\n    test: [\"src/**\"]\n"

// misspelledKeepCfg is the measured false all-clear.
const misspelledKeepCfg = strictCfgHead + "sensors:\n  security:\n    test_severty: keep\n"

// ignoreCfg uses the PRD's ignore form, which nothing ever read.
const ignoreCfg = "version: \"1\"\nproject:\n  name: t\n  language: typescript\n" +
	"ignore:\n  paths: [\"src/keys.ts\"]\n  findings:\n    - id: SEC-001\n      reason: \"test key\"\n"

// configReadingTools are the seven tools that load .codefit.yaml, with arguments
// that reach the load. They cover all four load paths: runSecurity
// (scan-security, scan-endpoint, baseline-prune, baseline-record-verdict, and
// scan-all's security pass), scan-all's own load, scan-db's, and
// check-practices'. check-practices is listed twice: for go, which it runs, and
// for typescript, which it answers measured: false — the config loads before
// that answer, so a broken config is a tool error either way.
// baseline-record-verdict needs one verdict: an empty batch returns before any
// analysis, so it reads no config.
var configReadingTools = []struct {
	name string
	args func(root string) map[string]any
}{
	{"codefit-scan-security", func(root string) map[string]any { return map[string]any{"root": root, "language": "typescript"} }},
	{"codefit-scan-all", func(root string) map[string]any { return map[string]any{"root": root, "language": "typescript"} }},
	{"codefit-scan-db", func(root string) map[string]any { return map[string]any{"root": root, "language": "typescript"} }},
	{"codefit-scan-endpoint", func(root string) map[string]any {
		return map[string]any{"root": root, "language": "typescript", "file": "src/keys.ts"}
	}},
	{"codefit-baseline-prune", func(root string) map[string]any { return map[string]any{"root": root, "language": "typescript"} }},
	{"codefit-check-practices", func(root string) map[string]any { return map[string]any{"root": root, "language": "go"} }},
	{"codefit-check-practices", func(root string) map[string]any { return map[string]any{"root": root, "language": "typescript"} }},
	{"codefit-baseline-record-verdict", func(root string) map[string]any {
		return map[string]any{"root": root, "language": "typescript", "verdicts": []map[string]any{{
			"surface_id": "x", "category": "authz", "file": "src/keys.ts", "line": 1,
			"verdict": "not_vulnerable", "reasoning": "r", "confidence": 0.9,
		}}}
	}},
}

func strictProject(t *testing.T, cfg string) string {
	t.Helper()
	return writeProj(t, map[string]string{
		".codefit.yaml": cfg,
		"src/keys.ts":   "export const apiKey = \"" + syntheticKey + "\";\n",
	})
}

func callTool(t *testing.T, ctx context.Context, session *mcpsdk.ClientSession, name string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: the call was not answered: %v", name, err)
	}
	return res
}

// blockedOf reads `blocked` from a successful answer, as the agent receives it.
func blockedOf(t *testing.T, name string, res *mcpsdk.CallToolResult) bool {
	t.Helper()
	if res.IsError {
		t.Fatalf("%s: answered an error, want a result: %s", name, resultText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s: marshal: %v", name, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("%s: unmarshal: %v", name, err)
	}
	var blocked bool
	if err := json.Unmarshal(top["blocked"], &blocked); err != nil {
		t.Fatalf("%s: the answer carries no readable blocked (%s): %v", name, top["blocked"], err)
	}
	return blocked
}

// assertConfigRejected checks one answer: an MCP tool error naming what is
// wrong, carrying nothing a caller could read as a scan result.
func assertConfigRejected(t *testing.T, tool string, res *mcpsdk.CallToolResult, wants ...string) {
	t.Helper()
	text := resultText(res)
	if !res.IsError {
		t.Errorf("%s: a rejected config was answered as a SUCCESS (isError=false): %.400s", tool, text)
		return
	}
	if res.StructuredContent != nil {
		t.Errorf("%s: the error carries a structured result, which a caller can read as a scan: %v", tool, res.StructuredContent)
	}
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s: the error does not say %q:\n%s", tool, want, text)
		}
	}
	for _, key := range []string{`"blocked"`, `"score"`, `"findings"`, `"measured"`} {
		if strings.Contains(text, key) {
			t.Errorf("%s: the error carries the result key %s:\n%s", tool, key, text)
		}
	}
}

// Control first: the SAME project with the key spelled right blocks. Without it,
// an error below could come from the project rather than the config.
func TestConfigStrict_CorrectSpellingBlocks(t *testing.T) {
	ctx, session := connect(t)
	root := strictProject(t, strictCfgHead+"sensors:\n  security:\n    test_severity: keep\n")
	for _, tool := range []string{"codefit-scan-security", "codefit-scan-all"} {
		if !blockedOf(t, tool, callTool(t, ctx, session, tool, map[string]any{"root": root, "language": "typescript"})) {
			t.Errorf("%s: test_severity: keep on a critical under a test path must block (control)", tool)
		}
	}
}

func TestConfigStrict_MisspelledKeyIsAToolError(t *testing.T) {
	ctx, session := connect(t)
	root := strictProject(t, misspelledKeepCfg)
	for _, tool := range configReadingTools {
		res := callTool(t, ctx, session, tool.name, tool.args(root))
		assertConfigRejected(t, tool.name, res,
			"loading project config",
			`.codefit.yaml:9: unknown key "sensors.security.test_severty": it is not part of the .codefit.yaml format`,
			"Remove each one, or fix its spelling or nesting.")
	}
}

func TestConfigStrict_IgnoreIsAToolError(t *testing.T) {
	ctx, session := connect(t)
	root := strictProject(t, ignoreCfg)
	for _, tool := range configReadingTools {
		res := callTool(t, ctx, session, tool.name, tool.args(root))
		assertConfigRejected(t, tool.name, res,
			"loading project config",
			".codefit.yaml:5: ignore has no effect in this version of codefit",
			"codefit-baseline-accept")
	}
}

// R9, through the handlers: forms the strict format does NOT catch, measured.
// They still load, and they still change nothing. A row that starts failing has
// been caught by a later change: move it out of ADR 0101's list.
func TestConfigStrict_DeclaredNonCoverageStillHasNoEffect(t *testing.T) {
	ctx, session := connect(t)
	cases := []struct {
		name, cfg, reason string
	}{
		{"sensors.security.enabled: false", "version: \"1\"\nproject:\n  name: t\n  language: typescript\nsensors:\n  security:\n    enabled: false\n",
			"a declared key no code reads: the security sensor still runs and still blocks"},
		{"a test glob that matches nothing", "version: \"1\"\nproject:\n  name: t\n  language: typescript\n  path_criticality:\n    test: [\"scr/**\"]\n",
			"a misspelled glob is a valid value: it classifies nothing, so the critical under src/ still blocks"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := strictProject(t, tc.cfg)
			if !blockedOf(t, "codefit-scan-security", callTool(t, ctx, session, "codefit-scan-security", map[string]any{"root": root, "language": "typescript"})) {
				t.Errorf("declared as having no effect (%s), but the answer is no longer blocked", tc.reason)
			}
		})
	}
}
