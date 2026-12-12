package mcp_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// The rules added with the Go rule set (docs/specs/practices-dimension.md, "The
// Go rule set"), driven through the REAL server and a real MCP client on
// projects written to t.TempDir() — the bytes an agent receives.

// findingsOf returns the response's findings with rule id.
func findingsOf(resp mcp.CheckPracticesResponse, id string) []mcp.PracticesFinding {
	var out []mcp.PracticesFinding
	for _, f := range resp.Findings {
		if f.ID == id {
			out = append(out, f)
		}
	}
	return out
}

// assertGoLimitsServed checks that the response's coverage carries exactly the
// limits the Go provider declares, rule by rule — read from Capability, never a
// list kept in this test.
func assertGoLimitsServed(t *testing.T, c mcp.PracticesCoverage) {
	t.Helper()
	entry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	declared := entry.New(nil).Capability().Practices
	var want []mcp.PracticesLimit
	for _, l := range declared.Limits {
		want = append(want, mcp.PracticesLimit{ID: l.ID, Limit: l.Limit})
	}
	if len(want) == 0 {
		t.Fatal("vacuum: the Go provider declares no practices limit")
	}
	if !slices.Equal(c.Limits, want) {
		t.Errorf("coverage.limits = %+v, want the provider's declared limits %+v", c.Limits, want)
	}
	for _, id := range declared.Declared {
		if !slices.ContainsFunc(c.Limits, func(l mcp.PracticesLimit) bool { return l.ID == id && l.Limit != "" }) {
			t.Errorf("rule %s is served without its declared limit", id)
		}
	}
}

// PRAC-006 through the tool: the library function that exits is reported, the
// entry point and TestMain are not, and the coverage block carries the rule's
// declared limit.
func TestCheckPractices_ProcessExitOutsideMain(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		"cmd/app/main.go": "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.Exit(run())\n}\n\nfunc run() int { return 0 }\n",
		"lib/lib.go":      "package lib\n\nimport \"log\"\n\nfunc Load() {\n\tlog.Fatalf(\"cannot load\")\n}\n",
		"lib/lib_test.go": "package lib\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\tos.Exit(m.Run())\n}\n",
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})

	got := findingsOf(resp, "PRAC-006")
	if len(got) != 1 || got[0].File != "lib/lib.go" || got[0].Line != 6 {
		t.Fatalf("want one PRAC-006 at lib/lib.go:6, got %+v", got)
	}
	if !strings.Contains(got[0].Description, "log.Fatalf") || !strings.Contains(got[0].Description, "deferred functions do not run") {
		t.Errorf("PRAC-006 description does not state the fact it checked: %q", got[0].Description)
	}
	if got[0].Fingerprint == "" || got[0].Baseline != "new" {
		t.Errorf("PRAC-006 finding %+v: want a fingerprint and baseline new", got[0])
	}
	if resp.Counts == nil || resp.Counts.ByRule["PRAC-006"] != 1 || resp.Counts.Total != 1 {
		t.Errorf("counts = %+v, want one PRAC-006 and nothing else", resp.Counts)
	}
	assertGoCoverage(t, resp.Coverage, "provider defaults")
	assertGoLimitsServed(t, resp.Coverage)
}

// The tool description is the only thing an agent reads before choosing the
// tool. It names every practices rule the Go provider declares — read from
// Capability, so a rule added without teaching the description fails here.
func TestCheckPractices_DescriptionNamesEveryDeclaredGoRule(t *testing.T) {
	ctx, session := connect(t)
	lt, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	for _, tool := range lt.Tools {
		if tool.Name == practicesTool {
			desc = tool.Description
		}
	}
	if desc == "" {
		t.Fatalf("%s is not listed, or has no description", practicesTool)
	}
	entry, ok := registry.ByName("go")
	if !ok {
		t.Fatal("go is not registered")
	}
	declared := entry.New(nil).Capability().Practices.Declared
	if len(declared) == 0 {
		t.Fatal("vacuum: the Go provider declares no practices rule")
	}
	for _, id := range declared {
		if !strings.Contains(desc, id) {
			t.Errorf("the %s description does not name %s", practicesTool, id)
		}
	}
}

// PRAC-007 and PRAC-008 through the tool: a client request through
// http.DefaultClient and a package-level ListenAndServe in func main are
// reported; the configured server and http.DefaultClient.Do (decision (d)) are
// not; log.Fatal in func main is not PRAC-006.
func TestCheckPractices_HTTPRules(t *testing.T) {
	ctx, session := connect(t)
	root := writeProj(t, map[string]string{
		"cmd/srv/main.go": "package main\n\nimport (\n\t\"log\"\n\t\"net/http\"\n)\n\n" +
			"func main() {\n\tlog.Fatal(http.ListenAndServe(\":8080\", nil))\n}\n",
		"client/client.go": "package client\n\nimport \"net/http\"\n\n" +
			"func Fetch(u string) (*http.Response, error) {\n\treturn http.Get(u)\n}\n\n" +
			"func Send(r *http.Request) (*http.Response, error) {\n\treturn http.DefaultClient.Do(r)\n}\n",
		"server/server.go": "package server\n\nimport (\n\t\"net/http\"\n\t\"time\"\n)\n\n" +
			"func Start() error {\n\tsrv := &http.Server{Addr: \":8080\", ReadHeaderTimeout: time.Second}\n" +
			"\treturn srv.ListenAndServe()\n}\n",
	})
	resp := checkPractices(t, ctx, session, map[string]any{"root": root, "language": "go"})

	if got := findingsOf(resp, "PRAC-007"); len(got) != 1 || got[0].File != "client/client.go" || got[0].Line != 6 ||
		!strings.Contains(got[0].Description, "http.Get") {
		t.Errorf("want one PRAC-007 at client/client.go:6 naming http.Get (not the Do call), got %+v", got)
	}
	if got := findingsOf(resp, "PRAC-008"); len(got) != 1 || got[0].File != "cmd/srv/main.go" || got[0].Line != 9 ||
		!strings.Contains(got[0].Description, "http.ListenAndServe") {
		t.Errorf("want one PRAC-008 at cmd/srv/main.go:9, got %+v", got)
	}
	if got := findingsOf(resp, "PRAC-006"); len(got) != 0 {
		t.Errorf("log.Fatal in func main is not PRAC-006, got %+v", got)
	}
	if resp.Counts == nil || resp.Counts.Total != 2 || resp.Counts.ByRule["PRAC-007"] != 1 || resp.Counts.ByRule["PRAC-008"] != 1 {
		t.Errorf("counts = %+v, want one PRAC-007 and one PRAC-008 and nothing else", resp.Counts)
	}
	assertGoCoverage(t, resp.Coverage, "provider defaults")
	assertGoLimitsServed(t, resp.Coverage)
}
