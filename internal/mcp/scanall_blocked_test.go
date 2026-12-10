package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// These tests lock S1 of the false-all-clears feature: codefit-scan-all reports
// `blocked`, computed by the same core rule codefit-scan-security uses
// (scoring.IsBlocked), over the security findings of the run.
//
// The defect they close: the scan-all tool description and the skill codefit
// init generates both told the agent how to read `blocked` from scan-all, and
// the scan-all response never carried the key. An agent reads an absent
// `blocked` as "not blocked", so a project holding a critical security finding
// read as clean through codefit's primary tool while scan-security, over the
// same files, said blocked=true.
//
// Every assertion reads the MARSHALLED response — the bytes the agent receives
// — because the defect lived there: "the key is absent" and "the key is false"
// are different statements on the wire and identical in a Go struct.

// syntheticKey is a synthetic, credential-shaped value (the Anthropic key shape
// layer 1 matches) — the same synthetic value the security sensor's own tests
// use. Layer 1 affirms it at critical severity with certainty 1.0, which is what
// makes scoring.IsBlocked fire. It is assembled from two halves on purpose: the
// whole literal in THIS file would be a new SEC-001 site in codefit's own
// self-audit census; only the fixture written to the temp dir holds it whole.
const syntheticKey = "sk-ant-" + "api03-AbCdEf1234567890"

// credentialLine is a TypeScript source line holding syntheticKey.
const credentialLine = `export const vendorToken = "` + syntheticKey + `";` + "\n"

// cleanRoute is one endpoint with nothing deterministic to affirm.
const cleanRoute = "export async function GET() { return Response.json({}); }\n"

// tsYAMLWithPathClasses classifies test and example paths, so the RF-10
// severity adjustment the security sensor applies is exercised by real config.
// test_severity is unset: the default (info) is what a project gets.
const tsYAMLWithPathClasses = `version: "1"
project:
  name: t
  language: typescript
  framework: next
  path_criticality:
    production:
      - "app/**"
      - "src/**"
    test:
      - "**/*.test.ts"
    example:
      - "examples/**"
`

// scanAllWire runs the REAL scan-all handler and returns the top-level keys of
// the response exactly as they cross the wire.
func scanAllWire(t *testing.T, req mcp.ScanAllRequest) (mcp.ScanAllResponse, map[string]json.RawMessage) {
	t.Helper()
	resp, err := mcp.HandleScanAll(req)
	if err != nil {
		t.Fatalf("HandleScanAll: %v", err)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal scan-all response: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal scan-all response: %v", err)
	}
	return resp, top
}

// wireBlocked reads `blocked` off the wire. It fails the test when the key is
// ABSENT — absence is the defect, never an acceptable answer — and returns nil
// when the key is present and null.
func wireBlocked(t *testing.T, top map[string]json.RawMessage) *bool {
	t.Helper()
	raw, ok := top["blocked"]
	if !ok {
		t.Fatalf("the scan-all response carries no `blocked` key at all — an agent reads that absence as "+
			"\"not blocked\" (keys present: %v)", keysOf(top))
	}
	if string(raw) == "null" {
		return nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("`blocked` is neither a boolean nor null on the wire: %s", raw)
	}
	return &b
}

func keysOf(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// scanSecurityBlocked runs the REAL scan-security handler over the same input
// and returns its `blocked` — the reference scan-all must agree with.
func scanSecurityBlocked(t *testing.T, root, language string, changed []string) (bool, []findings.Finding) {
	t.Helper()
	resp, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: language, ChangedFiles: changed})
	if err != nil {
		t.Fatalf("HandleScanSecurity: %v", err)
	}
	return resp.Blocked, resp.Findings
}

func hasFinding(fs []findings.Finding, id string, sev findings.Severity, file string) bool {
	for _, f := range fs {
		if f.ID == id && f.Severity == sev && f.File == file {
			return true
		}
	}
	return false
}

// Rule 1 — a critical security finding in the scanned code makes scan-all
// report blocked=true, the same answer scan-security gives for the same files.
func TestScanAllBlocked_CriticalSecurityFindingBlocks(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLNoDB,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})

	secBlocked, secFindings := scanSecurityBlocked(t, root, "typescript", nil)
	// Probe: the fixture really produces the critical, and scan-security really
	// blocks on it. Without this, a fixture that stopped matching would turn the
	// assertion below into a test of nothing.
	if !hasFinding(secFindings, "SEC-001", findings.SeverityCritical, "src/lib/keys.ts") || !secBlocked {
		t.Fatalf("probe broken: scan-security must report a critical SEC-001 in src/lib/keys.ts and "+
			"blocked=true over this fixture (blocked=%v, findings=%+v)", secBlocked, secFindings)
	}

	_, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	got := wireBlocked(t, top)
	if got == nil || !*got {
		t.Errorf("scan-all `blocked` = %s over a project with a critical security finding; "+
			"scan-security says true for the same files", top["blocked"])
	}
}

// Rule 2 — no critical: the key is PRESENT and false, never absent and never
// null. "Measured and not blocked" must be a statement, not a silence.
func TestScanAllBlocked_NoCriticalIsPresentAndFalse(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":  tsYAMLNoDB,
		"app/x/route.ts": cleanRoute,
	})
	secBlocked, _ := scanSecurityBlocked(t, root, "typescript", nil)
	if secBlocked {
		t.Fatal("probe broken: scan-security reports blocked over a project with no critical")
	}

	_, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	got := wireBlocked(t, top)
	if got == nil {
		t.Fatalf("scan-all `blocked` is null over a project whose security dimension WAS measured — null " +
			"means not measured; this pass measured and found no critical, which is `false`")
	}
	if *got {
		t.Errorf("scan-all `blocked` = true over a project with no critical security finding")
	}
}

// Rule 3 — under changed_files, `blocked` describes the scanned slice only, and
// the response says so in the same bytes: scope.mode is "partial" and the scope
// note names `blocked`. Both directions are checked: a slice without the
// critical is false (and declared partial), a slice with it is true.
func TestScanAllBlocked_ScopedRunReflectsTheScannedSliceOnly(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLNoDB,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})

	cases := []struct {
		name    string
		changed []string
		want    bool
	}{
		{"slice without the critical", []string{"app/x/route.ts"}, false},
		{"slice with the critical", []string{"src/lib/keys.ts"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			secBlocked, _ := scanSecurityBlocked(t, root, "typescript", tc.changed)
			if secBlocked != tc.want {
				t.Fatalf("probe broken: scan-security over %v says blocked=%v, want %v", tc.changed, secBlocked, tc.want)
			}

			resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript", ChangedFiles: tc.changed})
			got := wireBlocked(t, top)
			if got == nil || *got != tc.want {
				t.Errorf("scan-all over changed_files=%v: `blocked` = %s, want %v (scan-security agrees with %v)",
					tc.changed, top["blocked"], tc.want, secBlocked)
			}
			if resp.Scope.Mode != "partial" {
				t.Errorf("scope.mode = %q, want \"partial\": a narrowed `blocked` must be declared narrowed", resp.Scope.Mode)
			}
			if !strings.Contains(resp.Scope.Note, "`blocked`") {
				t.Errorf("scope.note does not name `blocked`, so a partial `blocked: false` reads as the "+
					"project-wide claim it is not: %q", resp.Scope.Note)
			}
		})
	}
}

// Rule 4 — when the security dimension was NOT measured (no security provider
// resolves for the language; the DB dimension ran on its own), `blocked` is
// null — the scan-all convention for "not measured" (summary.security,
// score.by_dimension.security) — and security.measured=false with its note says
// why in the same response. It is never `false`: false would claim codefit
// looked at the code and found no critical.
//
// The fixture carries a credential-shaped string in a source file on purpose:
// nothing measured it, so neither true nor false may be reported for it.
func TestScanAllBlocked_SecurityNotMeasuredIsNull(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   unresolvedYAMLWithSchema,
		"db/schema.sql":   unresolvedNoPKSchema,
		"src/lib/keys.py": `VENDOR_TOKEN = "` + syntheticKey + `"` + "\n",
	})

	resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "python"})
	if resp.Security.Measured || resp.Security.Note == "" {
		t.Fatalf("probe broken: this fixture must leave security NOT measured with a note, got %+v", resp.Security)
	}
	if string(top["blocked"]) != "null" {
		// wireBlocked first, so an ABSENT key reports as the absence defect.
		got := wireBlocked(t, top)
		t.Errorf("scan-all `blocked` = %v when the security dimension was not measured; want null "+
			"(not measured), never a boolean that claims the code was looked at", *got)
	}
}

// assertScanAllMatchesScanSecurity is THE parity assertion between the two
// tools, folded here from the three copies that compared `blocked` alone: for
// the same files, scan-all's `blocked` equals scan-security's, and scan-all's
// score.by_dimension.security equals scan-security's `score`. Since S2 (ADR
// 0100) both values move with an acceptance, and a tool that applied it alone
// would fail here. Callers pass fixtures with no agent verdict: a security
// `vulnerable` verdict reaches scan-all's score only, by design.
func assertScanAllMatchesScanSecurity(t *testing.T, all mcp.ScanAllResponse, sec mcp.ScanResponse) {
	t.Helper()
	if all.Blocked == nil || *all.Blocked != sec.Blocked {
		got, _ := json.Marshal(all.Blocked)
		t.Errorf("scan-all blocked = %s, scan-security blocked = %v over the same files", got, sec.Blocked)
	}
	score := all.Score.ByDimension[findings.DimensionSecurity]
	if score == nil || *score != sec.Score {
		got, _ := json.Marshal(score)
		t.Errorf("scan-all score.by_dimension.security = %s, scan-security score = %d over the same files", got, sec.Score)
	}
}

// Parity — for the same input, scan-all's `blocked` and security score equal
// scan-security's, across both outcomes. Both are the real handlers over the
// same files on disk.
func TestScanAllBlocked_ParityWithScanSecurity(t *testing.T) {
	cases := map[string]map[string]string{
		"with a critical": {
			".codefit.yaml":   tsYAMLNoDB,
			"app/x/route.ts":  cleanRoute,
			"src/lib/keys.ts": credentialLine,
		},
		"without a critical": {
			".codefit.yaml":  tsYAMLNoDB,
			"app/x/route.ts": cleanRoute,
		},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			root := writeProj(t, files)
			sec, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript"})
			if err != nil {
				t.Fatalf("HandleScanSecurity: %v", err)
			}
			resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
			wireBlocked(t, top) // an ABSENT key reports as the absence defect first
			assertScanAllMatchesScanSecurity(t, resp, sec)
		})
	}
}

// S2 (ADR 0100) — a critical accepted with codefit-baseline-accept no longer
// blocks, in scan-all exactly as in scan-security, and the security score of
// both stops counting it. Until S2 this test locked the opposite (both still
// blocked: nothing in production set Finding.Baselined); it flips here, in both
// tools at once, which is the change it existed to force being made on purpose.
func TestScanAllBlocked_AcceptedCriticalUnblocksInBoth(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLNoDB,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})
	// First scan writes the baseline; the critical becomes a tracked item.
	scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root})
	if err != nil {
		t.Fatalf("HandleBaselineList: %v", err)
	}
	var fps []string
	for _, e := range list.Items {
		if e.File == "src/lib/keys.ts" {
			fps = append(fps, e.Fingerprint)
		}
	}
	if len(fps) == 0 {
		t.Fatalf("probe broken: the first scan-all tracked nothing in src/lib/keys.ts: %+v", list.Items)
	}
	if _, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{
		Root: root, Fingerprints: fps, Reason: "synthetic fixture: accepted in this test",
	}); err != nil {
		t.Fatalf("HandleBaselineAccept: %v", err)
	}

	resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	if resp.Baseline.Acknowledged == 0 {
		t.Fatalf("probe broken: the accepted item is not reported acknowledged: %+v", resp.Baseline)
	}
	sec, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("HandleScanSecurity: %v", err)
	}
	got := wireBlocked(t, top)
	if got == nil || *got || sec.Blocked {
		t.Errorf("an accepted critical: scan-all `blocked` = %s, scan-security `blocked` = %v; both must be "+
			"false (S2 changes both together, never one)", top["blocked"], sec.Blocked)
	}
	assertScanAllMatchesScanSecurity(t, resp, sec)
}

// Negative fixtures — real inputs that must NOT set `blocked`, each with the
// reason written down. Every case asserts the key is present and false, and
// that its probe really produced what the reason claims.
func TestScanAllBlocked_NegativeFixtures(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		files  map[string]string
		// probe checks the fixture produced the finding the reason talks about,
		// read from the REAL scan-security run over the same files.
		probe func(t *testing.T, fs []findings.Finding, resp mcp.ScanAllResponse)
	}{
		{
			name: "credential in a test file",
			reason: "RF-10: a security finding on a path classified test is re-weighted by " +
				"sensors.security.test_severity, whose default forces it to info; an info finding never blocks",
			files: map[string]string{
				".codefit.yaml":        tsYAMLWithPathClasses,
				"app/x/route.ts":       cleanRoute,
				"src/lib/keys.test.ts": credentialLine,
			},
			probe: func(t *testing.T, fs []findings.Finding, _ mcp.ScanAllResponse) {
				if !hasFinding(fs, "SEC-001", findings.SeverityInfo, "src/lib/keys.test.ts") {
					t.Fatalf("probe broken: no info-degraded SEC-001 in the test file: %+v", fs)
				}
			},
		},
		{
			name:   "credential in an example file",
			reason: "a path classified example forces every finding to info; an info finding never blocks",
			files: map[string]string{
				".codefit.yaml":    tsYAMLWithPathClasses,
				"app/x/route.ts":   cleanRoute,
				"examples/demo.ts": credentialLine,
			},
			probe: func(t *testing.T, fs []findings.Finding, _ mcp.ScanAllResponse) {
				if !hasFinding(fs, "SEC-001", findings.SeverityInfo, "examples/demo.ts") {
					t.Fatalf("probe broken: no info-forced SEC-001 in the example file: %+v", fs)
				}
			},
		},
		{
			name: "high-severity security finding only",
			reason: "the blocking rule is critical-only: SEC-014 (eval on dynamic input) is high, " +
				"it lowers the score and never blocks",
			files: map[string]string{
				".codefit.yaml":  tsYAMLNoDB,
				"app/x/route.ts": cleanRoute,
				"src/lib/run.ts": "export function run(code: string) { return eval(code); }\n",
			},
			probe: func(t *testing.T, fs []findings.Finding, _ mcp.ScanAllResponse) {
				if !hasFinding(fs, "SEC-014", findings.SeverityHigh, "src/lib/run.ts") {
					t.Fatalf("probe broken: no high SEC-014 in src/lib/run.ts: %+v", fs)
				}
			},
		},
		{
			name: "database finding with clean code",
			reason: "the blocking rule reads the SECURITY dimension only; a db finding of any severity never " +
				"blocks. No db rule emits critical today, so the realistic case is a db finding beside clean code",
			files: map[string]string{
				".codefit.yaml":        tsYAMLWithDB,
				"prisma/schema.prisma": noPKSchema,
				"app/x/route.ts":       cleanRoute,
			},
			probe: func(t *testing.T, _ []findings.Finding, resp mcp.ScanAllResponse) {
				if resp.Summary.DB == nil || resp.Summary.DB.DeterministicFindings == 0 {
					t.Fatalf("probe broken: the db dimension affirmed nothing over a model with no primary key: %+v",
						resp.Summary.DB)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProj(t, tc.files)
			secBlocked, secFindings := scanSecurityBlocked(t, root, "typescript", nil)
			resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
			tc.probe(t, secFindings, resp)
			got := wireBlocked(t, top)
			if got == nil || *got {
				t.Errorf("scan-all `blocked` = %s, want false. Reason it must not block: %s",
					top["blocked"], tc.reason)
			}
			if secBlocked {
				t.Errorf("scan-security blocked over the same files — the parity reference itself moved. Reason it must not block: %s",
					tc.reason)
			}
		})
	}
}

// Negative fixture, the one that guards the finding SET — an agent's persisted
// `vulnerable` verdict at critical severity reaches the score (ADR 0081) and
// must never reach `blocked`: that gate is reserved for what codefit affirms
// deterministically, so a probabilistic judgment cannot force a hard block
// (PRD §18). Computing `blocked` over the scored set instead of the security
// sensor's own findings would turn this to true.
func TestScanAllBlocked_AgentVerdictNeverBlocks(t *testing.T) {
	root := copyFixture(t)
	before, _ := scoreOf(t, root)

	sec, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("scan-security: %v", err)
	}
	if sec.Blocked {
		t.Fatal("probe broken: the sample fixture already blocks before any verdict")
	}
	var target *findings.SurfaceItem
	for i := range sec.Surface {
		if sec.Surface[i].Category == "authz" || sec.Surface[i].Category == "idor" {
			target = &sec.Surface[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("probe broken: the sample fixture has no security-dimension surface item: %+v", sec.Surface)
	}
	rv, err := mcp.HandleBaselineRecordVerdict(mcp.BaselineRecordVerdictRequest{
		Root: root, Language: "typescript",
		Verdicts: []surface.Confirmation{{
			SurfaceID: target.ID, Category: target.Category, File: target.File, Line: target.Line,
			Verdict: surface.VerdictVulnerable, Reasoning: "synthetic: no ownership check before the record is returned",
			Confidence: 0.9, Severity: findings.SeverityCritical,
		}},
	})
	if err != nil || len(rv.Persisted) != 1 {
		t.Fatalf("record-verdict: err=%v resp=%+v", err, rv)
	}

	resp, top := scanAllWire(t, mcp.ScanAllRequest{Root: root, Language: "typescript"})
	if resp.Score.Global >= before {
		t.Fatalf("probe broken: the critical vulnerable verdict did not reach the score (%d -> %d)",
			before, resp.Score.Global)
	}
	got := wireBlocked(t, top)
	if got == nil || *got {
		t.Errorf("scan-all `blocked` = %s after an agent's critical `vulnerable` verdict; want false — "+
			"an agent's judgment scores, it never blocks", top["blocked"])
	}
}
