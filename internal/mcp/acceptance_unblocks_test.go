package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/mcp"
)

// These tests lock S2 of the false-all-clears feature (ADR 0100): a security
// finding accepted with codefit-baseline-accept stops blocking and stops
// lowering the security score, in codefit-scan-security AND codefit-scan-all,
// and both answers name what was accepted.
//
// The defect they close, measured on main fc2f36b: after an accept, both tools
// still answered `blocked: true` and score 80, while scan-all reported
// `"acknowledged": 1` in the same answer and listed the accepted finding
// nowhere. Nothing in production set Finding.Baselined, so scoring.IsBlocked
// and scoring.DimensionScore never saw the acceptance.
//
// Every assertion reads the MARSHALLED answers of BOTH tools — the bytes the
// agent receives — over real files, through the real handlers. The accepted
// block is decoded into wire shapes declared HERE, not into the Go types, so a
// renamed JSON key fails these tests instead of following the rename.

// otherCredentialLine is a second, DIFFERENT credential-shaped line: its own
// fingerprint, its own acceptance. Split for the same self-audit reason as
// syntheticKey.
const otherCredentialLine = `export const backupToken = "sk-ant-` + `api03-ZyXwVu0987654321";` + "\n"

// acceptedItemWire is one entry of the `accepted` block as it crosses the wire.
type acceptedItemWire struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule"`
	Severity    string `json:"severity"`
	File        string `json:"file"`
	Lines       []int  `json:"lines"`
	Reason      string `json:"reason"`
	At          string `json:"at"`
}

// acceptedWire is the `accepted` block as it crosses the wire.
type acceptedWire struct {
	Count        int                `json:"count"`
	Items        []acceptedItemWire `json:"items"`
	Withheld     int                `json:"withheld"`
	WithheldNote string             `json:"withheld_note"`
	Note         string             `json:"note"`
}

// answers holds the two tools' answers over the same files, both as the Go
// value and as the top-level keys on the wire.
type answers struct {
	sec    mcp.ScanResponse
	secTop map[string]json.RawMessage
	all    mcp.ScanAllResponse
	allTop map[string]json.RawMessage
}

func topKeys(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return top
}

// runBoth runs scan-security, then scan-all (which also writes the baseline),
// over the same root and changed_files.
func runBoth(t *testing.T, root string, changed []string) answers {
	t.Helper()
	sec, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript", ChangedFiles: changed})
	if err != nil {
		t.Fatalf("HandleScanSecurity: %v", err)
	}
	all, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript", ChangedFiles: changed})
	if err != nil {
		t.Fatalf("HandleScanAll: %v", err)
	}
	return answers{sec: sec, secTop: topKeys(t, sec), all: all, allTop: topKeys(t, all)}
}

// blocked reads `blocked` off both wires. scan-all's must be a boolean here:
// every fixture in this file has a measured security dimension.
func (a answers) blocked(t *testing.T) (sec, all bool) {
	t.Helper()
	if err := json.Unmarshal(a.secTop["blocked"], &sec); err != nil {
		t.Fatalf("scan-security `blocked` is not a boolean on the wire: %s", a.secTop["blocked"])
	}
	if err := json.Unmarshal(a.allTop["blocked"], &all); err != nil {
		t.Fatalf("scan-all `blocked` is not a boolean on the wire: %s", a.allTop["blocked"])
	}
	return sec, all
}

// securityScores reads scan-security's `score` and scan-all's
// `score.by_dimension.security` off the wire.
func (a answers) securityScores(t *testing.T) (sec, all int) {
	t.Helper()
	if err := json.Unmarshal(a.secTop["score"], &sec); err != nil {
		t.Fatalf("scan-security `score`: %s", a.secTop["score"])
	}
	var score struct {
		ByDimension map[string]*int `json:"by_dimension"`
	}
	if err := json.Unmarshal(a.allTop["score"], &score); err != nil || score.ByDimension["security"] == nil {
		t.Fatalf("scan-all `score.by_dimension.security`: %s", a.allTop["score"])
	}
	return sec, *score.ByDimension["security"]
}

// accepted decodes each tool's `accepted` block; nil when the key is absent.
func (a answers) accepted(t *testing.T) (sec, all *acceptedWire) {
	t.Helper()
	decode := func(tool string, top map[string]json.RawMessage) *acceptedWire {
		raw, ok := top["accepted"]
		if !ok {
			return nil
		}
		var w acceptedWire
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("%s `accepted` does not decode: %s", tool, raw)
		}
		return &w
	}
	return decode("scan-security", a.secTop), decode("scan-all", a.allTop)
}

// acknowledged reads scan-all's baseline.acknowledged counter off the wire.
func (a answers) acknowledged(t *testing.T) int {
	t.Helper()
	var b struct {
		Acknowledged *int `json:"acknowledged"`
	}
	if err := json.Unmarshal(a.allTop["baseline"], &b); err != nil || b.Acknowledged == nil {
		t.Fatalf("scan-all `baseline.acknowledged`: %s", a.allTop["baseline"])
	}
	return *b.Acknowledged
}

// markedFingerprints is the set of fingerprints scan-security's findings carry
// `"baselined": true` for, read off the wire.
func (a answers) markedFingerprints(t *testing.T) map[string]int {
	t.Helper()
	var fs []struct {
		Fingerprint string `json:"fingerprint"`
		Baselined   bool   `json:"baselined"`
	}
	if err := json.Unmarshal(a.secTop["findings"], &fs); err != nil {
		t.Fatalf("scan-security `findings`: %v", err)
	}
	out := map[string]int{}
	for _, f := range fs {
		if f.Baselined {
			out[f.Fingerprint]++
		}
	}
	return out
}

// assertNoSilentCritical is T13's invariant, applied to every answer this file
// produces: an answer that says `blocked: false` must name every critical
// security finding of the run in its `accepted` block. The criticals are read
// off scan-security's findings — scan-all does not list raw findings — over the
// same files.
func assertNoSilentCritical(t *testing.T, a answers) {
	t.Helper()
	secBlocked, allBlocked := a.blocked(t)
	secAcc, allAcc := a.accepted(t)
	check := func(tool string, blocked bool, acc *acceptedWire) {
		if blocked {
			return
		}
		named := map[string]bool{}
		if acc != nil {
			for _, it := range acc.Items {
				named[it.Fingerprint] = true
			}
		}
		for _, f := range a.sec.Findings {
			if f.Dimension != findings.DimensionSecurity || f.Severity != findings.SeverityCritical {
				continue
			}
			if !named[f.Fingerprint] {
				t.Errorf("%s answers `blocked: false` beside a critical (%s %s:%d, fingerprint %s) that "+
					"neither blocks nor appears in its `accepted` block", tool, f.ID, f.File, f.Line, f.Fingerprint)
			}
		}
	}
	check("scan-security", secBlocked, secAcc)
	check("scan-all", allBlocked, allAcc)
}

// trackAndAccept runs the first scan-all (which records every finding in the
// baseline), then accepts, through the real accept handler, every tracked item
// in the given files. It returns the accepted entries as codefit-baseline-list
// reports them (fingerprint, reason, date).
func trackAndAccept(t *testing.T, root, reason string, files ...string) []baseline.Entry {
	t.Helper()
	if _, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"}); err != nil {
		t.Fatalf("first scan-all: %v", err)
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root})
	if err != nil {
		t.Fatalf("HandleBaselineList: %v", err)
	}
	var fps []string
	for _, e := range list.Items {
		if want[e.File] {
			fps = append(fps, e.Fingerprint)
		}
	}
	if len(fps) == 0 {
		t.Fatalf("probe broken: the first scan-all tracked nothing in %v: %+v", files, list.Items)
	}
	if _, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{Root: root, Fingerprints: fps, Reason: reason}); err != nil {
		t.Fatalf("HandleBaselineAccept: %v", err)
	}
	acked, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root, Filter: "acknowledged"})
	if err != nil {
		t.Fatalf("HandleBaselineList: %v", err)
	}
	return acked.Items
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertBlocked asserts both tools' `blocked` and their security scores.
func assertBlockedAndScore(t *testing.T, a answers, wantBlocked bool, wantScore int) {
	t.Helper()
	secB, allB := a.blocked(t)
	if secB != wantBlocked || allB != wantBlocked {
		t.Errorf("`blocked`: scan-security %v, scan-all %v; want %v in both", secB, allB, wantBlocked)
	}
	secS, allS := a.securityScores(t)
	if secS != wantScore || allS != wantScore {
		t.Errorf("security score: scan-security %d, scan-all %d; want %d in both", secS, allS, wantScore)
	}
}

// acceptedNote is checked for the three facts rule 5 requires the fixed
// sentence to state.
func assertAcceptedNote(t *testing.T, tool, note string) {
	t.Helper()
	for _, want := range []string{"do not block", "do not lower the score", "cannot verify who called", ".codefit-baseline"} {
		if !strings.Contains(note, want) {
			t.Errorf("%s `accepted.note` does not say %q: %q", tool, want, note)
		}
	}
}

// --- scenarios, shared by the per-rule tests and by T13 ---------------------

const reasonText = "synthetic fixture: the developer asked to accept this in the test"

func scenarioAcceptedCritical(t *testing.T) (string, []baseline.Entry) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLNoDB,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})
	return root, trackAndAccept(t, root, reasonText, "src/lib/keys.ts")
}

// T1 — one critical, accepted: not blocked, security score 100, the block names
// it in full, scan-all still counts it acknowledged, scan-security marks it.
func TestAcceptance_T1_AcceptedCriticalUnblocksBothTools(t *testing.T) {
	root, acked := scenarioAcceptedCritical(t)
	if len(acked) != 1 {
		t.Fatalf("probe broken: want exactly one accepted item, got %+v", acked)
	}
	a := runBoth(t, root, nil)
	assertBlockedAndScore(t, a, false, 100)
	assertNoSilentCritical(t, a)
	if got := a.acknowledged(t); got != 1 {
		t.Errorf("scan-all baseline.acknowledged = %d, want 1 (its meaning does not change)", got)
	}
	if m := a.markedFingerprints(t); m[acked[0].Fingerprint] != 1 || len(m) != 1 {
		t.Errorf("scan-security must mark exactly the accepted finding `baselined: true`, got %v", m)
	}
	secAcc, allAcc := a.accepted(t)
	want := acceptedItemWire{
		Fingerprint: acked[0].Fingerprint, Rule: "SEC-001", Severity: "critical", File: "src/lib/keys.ts",
		Lines: []int{1}, Reason: reasonText, At: acked[0].At,
	}
	for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
		if acc == nil {
			t.Errorf("%s carries no `accepted` block over an accepted critical", tool)
			continue
		}
		if acc.Count != 1 || len(acc.Items) != 1 || acc.Withheld != 0 {
			t.Errorf("%s `accepted`: count %d, %d item(s), withheld %d; want 1, 1, 0", tool, acc.Count, len(acc.Items), acc.Withheld)
			continue
		}
		got := acc.Items[0]
		if got.Fingerprint != want.Fingerprint || got.Rule != want.Rule || got.Severity != want.Severity ||
			got.File != want.File || len(got.Lines) != 1 || got.Lines[0] != 1 || got.Reason != want.Reason ||
			got.At != want.At || got.At == "" {
			t.Errorf("%s `accepted.items[0]` = %+v, want %+v", tool, got, want)
		}
		assertAcceptedNote(t, tool, acc.Note)
	}
	if secAcc != nil && allAcc != nil && secAcc.Note != allAcc.Note {
		t.Errorf("the two tools word the accepted note differently:\n%q\n%q", secAcc.Note, allAcc.Note)
	}
}

func scenarioOneOfTwo(t *testing.T) (string, []baseline.Entry) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":    tsYAMLNoDB,
		"app/x/route.ts":   cleanRoute,
		"src/lib/keys.ts":  credentialLine,
		"src/lib/other.ts": otherCredentialLine,
	})
	return root, trackAndAccept(t, root, reasonText, "src/lib/keys.ts")
}

// T2 — two different credentials, one accepted: still blocked by the other,
// score 80 (one critical counted), the block lists exactly the accepted one.
func TestAcceptance_T2_OneOfTwoAcceptedStillBlocks(t *testing.T) {
	root, acked := scenarioOneOfTwo(t)
	a := runBoth(t, root, nil)
	if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/other.ts") {
		t.Fatalf("probe broken: the second credential is not a critical SEC-001: %+v", a.sec.Findings)
	}
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
	secAcc, allAcc := a.accepted(t)
	for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
		if acc == nil || acc.Count != 1 || len(acc.Items) != 1 || acc.Items[0].Fingerprint != acked[0].Fingerprint {
			t.Errorf("%s `accepted` must list exactly the one accepted finding (%s), got %+v", tool, acked[0].Fingerprint, acc)
		}
	}
}

func scenarioTrackedNotAccepted(t *testing.T) string {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLNoDB,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})
	if _, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"}); err != nil {
		t.Fatalf("first scan-all: %v", err)
	}
	return root
}

// T3 (negative) — an item the baseline TRACKS but nobody accepted unblocks
// nothing: tracked is not accepted.
func TestAcceptance_T3_TrackedButNotAcceptedStillBlocks(t *testing.T) {
	root := scenarioTrackedNotAccepted(t)
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root, Filter: "known"})
	if err != nil || len(list.Items) == 0 {
		t.Fatalf("probe broken: the credential is not tracked as known: %v %+v", err, list)
	}
	a := runBoth(t, root, nil)
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
	if secAcc, allAcc := a.accepted(t); secAcc != nil || allAcc != nil {
		t.Errorf("no acceptance recorded, yet an `accepted` block is present: %+v / %+v", secAcc, allAcc)
	}
}

// T4 (negative) — editing the accepted line's credential changes its
// fingerprint: the acceptance does not follow the edit, it blocks again.
func TestAcceptance_T4_EditedLineBlocksAgain(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	writeFile(t, root, "src/lib/keys.ts", `export const vendorToken = "sk-ant-`+`api03-QqWwEeRr11223344";`+"\n")
	a := runBoth(t, root, nil)
	if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/keys.ts") {
		t.Fatalf("probe broken: the edited credential is not a critical SEC-001: %+v", a.sec.Findings)
	}
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
}

// T5 (negative) — moving the accepted file changes its fingerprint (the path is
// part of it): it blocks again.
func TestAcceptance_T5_RenamedFileBlocksAgain(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	if err := os.Rename(filepath.Join(root, "src/lib/keys.ts"), filepath.Join(root, "src/lib/secrets.ts")); err != nil {
		t.Fatal(err)
	}
	a := runBoth(t, root, nil)
	if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/secrets.ts") {
		t.Fatalf("probe broken: the moved credential is not a critical SEC-001: %+v", a.sec.Findings)
	}
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
}

func scenarioIdenticalCopy(t *testing.T) (string, []baseline.Entry) {
	root, acked := scenarioAcceptedCritical(t)
	// Two identical copies added AFTER the acceptance, on lines 3 and 5.
	writeFile(t, root, "src/lib/keys.ts", credentialLine+"// one\n"+credentialLine+"// two\n"+credentialLine)
	return root, acked
}

// T6 — identical lines in one file share one fingerprint and therefore one
// acceptance, including copies added after it (declared behaviour); the block
// names every line it covers, and counts each covered finding.
func TestAcceptance_T6_IdenticalCopySharesTheAcceptance(t *testing.T) {
	root, acked := scenarioIdenticalCopy(t)
	a := runBoth(t, root, nil)
	n := 0
	for _, f := range a.sec.Findings {
		if f.ID == "SEC-001" && f.Fingerprint == acked[0].Fingerprint {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("probe broken: want three SEC-001 findings sharing fingerprint %s, got %d: %+v", acked[0].Fingerprint, n, a.sec.Findings)
	}
	assertBlockedAndScore(t, a, false, 100)
	assertNoSilentCritical(t, a)
	if m := a.markedFingerprints(t); m[acked[0].Fingerprint] != 3 {
		t.Errorf("scan-security must mark all three covered findings, marked %v", m)
	}
	secAcc, allAcc := a.accepted(t)
	for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
		if acc == nil || acc.Count != 3 || len(acc.Items) != 1 {
			t.Errorf("%s `accepted`: want count 3 over one acceptance, got %+v", tool, acc)
			continue
		}
		if got := acc.Items[0].Lines; len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 5 {
			t.Errorf("%s `accepted.items[0].lines` = %v, want [1 3 5]: one acceptance covers every identical line", tool, got)
		}
	}
}

// T7 (negative) — a malformed baseline fails closed: scan-all errors as it
// always did, scan-security keeps answering, applies NO acceptance and says so.
// The file held a valid acceptance before it was broken; nothing of it may be
// read.
func TestAcceptance_T7_MalformedBaselineFailsClosed(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	path := filepath.Join(root, baseline.Name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A tab-indented line is not YAML: the parse fails after the acceptance.
	if err := os.WriteFile(path, append(raw, []byte("\n\tnot: [yaml\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"}); err == nil {
		t.Errorf("scan-all over a malformed baseline must error, as it does on main")
	}
	sec, err := mcp.HandleScanSecurity(mcp.ScanRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("scan-security must keep answering over a malformed baseline: %v", err)
	}
	top := topKeys(t, sec)
	if string(top["blocked"]) != "true" || string(top["score"]) != "80" {
		t.Errorf("scan-security over a malformed baseline: blocked %s, score %s; want true, 80 (no acceptance applied)",
			top["blocked"], top["score"])
	}
	if _, ok := top["accepted"]; ok {
		t.Errorf("scan-security carries an `accepted` block from a baseline it could not read: %s", top["accepted"])
	}
	var msg string
	if err := json.Unmarshal(top["baseline_error"], &msg); err != nil ||
		!strings.Contains(msg, "could not be read") || !strings.Contains(msg, "no acceptance was applied") {
		t.Errorf("scan-security must say the baseline could not be read and no acceptance was applied, got `baseline_error` = %s",
			top["baseline_error"])
	}
}

// handWritten writes a baseline by hand holding the given items for the
// credential's fingerprint (taken from a real first scan, so it matches).
func handWritten(t *testing.T, items string) string {
	t.Helper()
	root := scenarioTrackedNotAccepted(t)
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("probe broken: want one tracked item, got %v %+v", err, list.Items)
	}
	body := "version: \"1\"\nitems:\n" + strings.ReplaceAll(items, "FP", list.Items[0].Fingerprint)
	writeFile(t, root, baseline.Name, body)
	return root
}

// T8 (negative) — an acceptance codefit did not write is not valid: a reason
// blank after trimming, or `by` other than `human`, accepts nothing.
func TestAcceptance_T8_InvalidHandWrittenAcceptanceDoesNotUnblock(t *testing.T) {
	cases := map[string]string{
		"blank reason": "  - fp: FP\n    category: security\n    file: src/lib/keys.ts\n" +
			"    acknowledged:\n      reason: \"   \"\n      at: \"2026-12-10\"\n      by: human\n",
		"by agent": "  - fp: FP\n    category: security\n    file: src/lib/keys.ts\n" +
			"    acknowledged:\n      reason: \"an agent decided\"\n      at: \"2026-12-10\"\n      by: agent\n",
	}
	for name, items := range cases {
		t.Run(name, func(t *testing.T) {
			root := handWritten(t, items)
			a := runBoth(t, root, nil)
			assertBlockedAndScore(t, a, true, 80)
			assertNoSilentCritical(t, a)
			if secAcc, allAcc := a.accepted(t); secAcc != nil || allAcc != nil {
				t.Errorf("an invalid acceptance produced an `accepted` block: %+v / %+v", secAcc, allAcc)
			}
		})
	}
}

// T14 (negative) — two entries for one fingerprint, one without an acceptance:
// contradictory, so not accepted, in either order of the entries.
func TestAcceptance_T14_ContradictoryDuplicatesDoNotUnblock(t *testing.T) {
	accepted := "  - fp: FP\n    category: security\n    file: src/lib/keys.ts\n" +
		"    acknowledged:\n      reason: \"accepted\"\n      at: \"2026-12-10\"\n      by: human\n"
	tracked := "  - fp: FP\n    category: security\n    file: src/lib/keys.ts\n"
	for name, items := range map[string]string{
		"accepted entry first": accepted + tracked,
		"accepted entry last":  tracked + accepted,
	} {
		t.Run(name, func(t *testing.T) {
			root := handWritten(t, items)
			a := runBoth(t, root, nil)
			assertBlockedAndScore(t, a, true, 80)
			assertNoSilentCritical(t, a)
		})
	}
}

const tsYAMLWithCache = `version: "1"
project:
  name: t
  language: typescript
  framework: next
cache:
  enabled: true
`

// T10 — the opt-in cache stores the sensor's findings, never the mark: with the
// cache warm, an acceptance unblocks, and removing it from the file blocks
// again on the next warm run.
func TestAcceptance_T10_WarmCacheFollowsTheBaseline(t *testing.T) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":   tsYAMLWithCache,
		"app/x/route.ts":  cleanRoute,
		"src/lib/keys.ts": credentialLine,
	})
	trackAndAccept(t, root, reasonText, "src/lib/keys.ts")
	entries, err := os.ReadDir(filepath.Join(root, ".codefit", "cache"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("probe broken: the first scan left no cache entry (err=%v): this would not be a warm run", err)
	}
	a := runBoth(t, root, nil)
	assertBlockedAndScore(t, a, false, 100)
	assertNoSilentCritical(t, a)

	path := filepath.Join(root, baseline.Name)
	b, err := baseline.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range b.Items {
		b.Items[i].Ack = nil
	}
	if err := b.Save(path); err != nil {
		t.Fatal(err)
	}
	a = runBoth(t, root, nil)
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
}

// T11 — a scoped run covering the accepted file answers what the full run
// answers.
func TestAcceptance_T11_ScopedRunMatchesFullRun(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	full := runBoth(t, root, nil)
	scoped := runBoth(t, root, []string{"src/lib/keys.ts"})
	if scoped.all.Scope.Mode != "partial" {
		t.Fatalf("probe broken: the scoped run is not partial: %+v", scoped.all.Scope)
	}
	fsB, faB := full.blocked(t)
	ssB, saB := scoped.blocked(t)
	fsS, faS := full.securityScores(t)
	ssS, saS := scoped.securityScores(t)
	if fsB != ssB || faB != saB || fsS != ssS || faS != saS {
		t.Errorf("scoped vs full: blocked %v/%v vs %v/%v, score %d/%d vs %d/%d", ssB, saB, fsB, faB, ssS, saS, fsS, faS)
	}
	assertBlockedAndScore(t, scoped, false, 100)
	assertNoSilentCritical(t, scoped)
}

func scenarioAcceptedHigh(t *testing.T) (string, []baseline.Entry) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":  tsYAMLNoDB,
		"app/x/route.ts": cleanRoute,
		"src/lib/run.ts": "export function run(code: string) { return eval(code); }\n",
	})
	return root, trackAndAccept(t, root, reasonText, "src/lib/run.ts")
}

func scenarioReclassified(t *testing.T) (string, []baseline.Entry) {
	root := writeProj(t, map[string]string{
		".codefit.yaml":        tsYAMLWithPathClasses,
		"app/x/route.ts":       cleanRoute,
		"src/lib/keys.test.ts": credentialLine,
	})
	acked := trackAndAccept(t, root, reasonText, "src/lib/keys.test.ts")
	// The configuration changes after the acceptance: the test path class is
	// gone, so the same line is a critical now.
	writeFile(t, root, ".codefit.yaml", tsYAMLNoDB)
	return root, acked
}

// T15 — the acceptance covers any severity and follows the line, not the
// severity: an accepted high stops lowering the score; a finding accepted as
// info in a test file that configuration then makes critical does not block,
// and the block shows its CURRENT severity.
func TestAcceptance_T15_AcceptanceFollowsTheLineNotTheSeverity(t *testing.T) {
	t.Run("accepted high", func(t *testing.T) {
		root, acked := scenarioAcceptedHigh(t)
		a := runBoth(t, root, nil)
		if !hasFinding(a.sec.Findings, "SEC-014", findings.SeverityHigh, "src/lib/run.ts") {
			t.Fatalf("probe broken: no high SEC-014: %+v", a.sec.Findings)
		}
		assertBlockedAndScore(t, a, false, 100)
		secAcc, allAcc := a.accepted(t)
		for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
			if acc == nil || len(acc.Items) != 1 || acc.Items[0].Severity != "high" || acc.Items[0].Fingerprint != acked[0].Fingerprint {
				t.Errorf("%s `accepted` must list the accepted high finding, got %+v", tool, acc)
			}
		}
	})
	t.Run("accepted as info, critical now", func(t *testing.T) {
		root, _ := scenarioReclassified(t)
		a := runBoth(t, root, nil)
		if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/keys.test.ts") {
			t.Fatalf("probe broken: the reclassified credential is not critical now: %+v", a.sec.Findings)
		}
		assertBlockedAndScore(t, a, false, 100)
		assertNoSilentCritical(t, a)
		secAcc, allAcc := a.accepted(t)
		for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
			if acc == nil || len(acc.Items) != 1 || acc.Items[0].Severity != "critical" {
				t.Errorf("%s `accepted` must show the CURRENT severity (critical), got %+v", tool, acc)
			}
		}
	})
}

func scenarioReAdded(t *testing.T) (string, []baseline.Entry) {
	root, acked := scenarioAcceptedCritical(t)
	writeFile(t, root, "src/lib/keys.ts", "export const nothing = 1;\n")
	gone, err := mcp.HandleScanAll(mcp.ScanAllRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatalf("scan-all with the line deleted: %v", err)
	}
	if gone.Baseline.Gone != 1 {
		t.Fatalf("probe broken: the deleted accepted line is not reported gone: %+v", gone.Baseline)
	}
	writeFile(t, root, "src/lib/keys.ts", credentialLine)
	return root, acked
}

// T16 — an accepted line deleted and later written again identically is still
// accepted, until the item is pruned (declared behaviour).
func TestAcceptance_T16_DeletedAndReAddedLineStaysAccepted(t *testing.T) {
	root, acked := scenarioReAdded(t)
	a := runBoth(t, root, nil)
	assertBlockedAndScore(t, a, false, 100)
	assertNoSilentCritical(t, a)
	secAcc, allAcc := a.accepted(t)
	for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
		if acc == nil || len(acc.Items) != 1 || acc.Items[0].Fingerprint != acked[0].Fingerprint {
			t.Errorf("%s `accepted` must still list the re-added line, got %+v", tool, acc)
		}
	}
}

// T13 — over every scenario of this file, no answer says `blocked: false`
// beside a critical that neither blocks nor appears in the accepted block. The
// scenarios include both outcomes, so the invariant is exercised where it can
// fail (an unblocked answer) and where it must hold trivially (a blocked one).
func TestAcceptance_T13_NoUnblockedAnswerHidesACritical(t *testing.T) {
	scenarios := map[string]func(t *testing.T) string{
		"accepted critical":     func(t *testing.T) string { r, _ := scenarioAcceptedCritical(t); return r },
		"one of two accepted":   func(t *testing.T) string { r, _ := scenarioOneOfTwo(t); return r },
		"tracked, not accepted": scenarioTrackedNotAccepted,
		"identical copy":        func(t *testing.T) string { r, _ := scenarioIdenticalCopy(t); return r },
		"accepted high":         func(t *testing.T) string { r, _ := scenarioAcceptedHigh(t); return r },
		"reclassified critical": func(t *testing.T) string { r, _ := scenarioReclassified(t); return r },
		"re-added line":         func(t *testing.T) string { r, _ := scenarioReAdded(t); return r },
	}
	// unblockedBesideCritical counts the answers where the invariant can fail:
	// `blocked: false` in both tools over a run that HOLDS a critical.
	unblockedBesideCritical := 0
	for name, build := range scenarios {
		t.Run(name, func(t *testing.T) {
			a := runBoth(t, build(t), nil)
			assertNoSilentCritical(t, a)
			critical := false
			for _, f := range a.sec.Findings {
				critical = critical || (f.Dimension == findings.DimensionSecurity && f.Severity == findings.SeverityCritical)
			}
			if secB, allB := a.blocked(t); critical && !secB && !allB {
				unblockedBesideCritical++
			}
		})
	}
	if unblockedBesideCritical == 0 {
		t.Errorf("no scenario answered `blocked: false` beside a critical, so the invariant was never exercised " +
			"where it can fail (an accepted critical must unblock)")
	}
}

// Declared behaviour stated in the docs — moving the accepted line inside its
// file keeps the acceptance, because the fingerprint carries no line number.
// The block then names the line it moved to.
func TestAcceptance_MovedLineKeepsTheAcceptance(t *testing.T) {
	root, acked := scenarioAcceptedCritical(t)
	writeFile(t, root, "src/lib/keys.ts", "// moved down\n\n"+credentialLine)
	a := runBoth(t, root, nil)
	assertBlockedAndScore(t, a, false, 100)
	assertNoSilentCritical(t, a)
	secAcc, allAcc := a.accepted(t)
	for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
		if acc == nil || len(acc.Items) != 1 || acc.Items[0].Fingerprint != acked[0].Fingerprint ||
			len(acc.Items[0].Lines) != 1 || acc.Items[0].Lines[0] != 3 {
			t.Errorf("%s `accepted` must name the moved line (3) under the same acceptance, got %+v", tool, acc)
		}
	}
}

// Declared behaviour stated in the docs — the fingerprint collapses each run of
// whitespace to one space and trims the line's ends (strings.Fields). So
// changing HOW MUCH whitespace sits where the accepted line already had a gap
// keeps the acceptance: indentation, a trailing space, a tab instead of a
// space, a wider gap. Adding a gap where there was none, or removing one, does
// NOT keep it (TestAcceptance_GapRemovedEndsTheAcceptance,
// TestAcceptance_GapAddedEndsTheAcceptance); any other edit to the text ends it
// too (T4).
func TestAcceptance_MoreOrLessWhitespaceInAnExistingGapKeepsTheAcceptance(t *testing.T) {
	// credentialLine is `export const vendorToken = "<key>";`.
	kept := map[string]string{
		"indentation":    "    " + credentialLine,
		"trailing space": strings.TrimSuffix(credentialLine, "\n") + "   \n",
		"tab for space":  "export\tconst vendorToken\t= \"" + syntheticKey + "\";\n",
		"wider gaps":     "export   const vendorToken =   \"" + syntheticKey + "\";\n",
	}
	for name, line := range kept {
		t.Run(name, func(t *testing.T) {
			root, acked := scenarioAcceptedCritical(t)
			writeFile(t, root, "src/lib/keys.ts", line)
			a := runBoth(t, root, nil)
			if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/keys.ts") {
				t.Fatalf("probe broken: the rewritten credential is not a critical SEC-001: %+v", a.sec.Findings)
			}
			assertBlockedAndScore(t, a, false, 100)
			assertNoSilentCritical(t, a)
			secAcc, allAcc := a.accepted(t)
			for tool, acc := range map[string]*acceptedWire{"scan-security": secAcc, "scan-all": allAcc} {
				if acc == nil || len(acc.Items) != 1 || acc.Items[0].Fingerprint != acked[0].Fingerprint {
					t.Errorf("%s: %s must keep the acceptance, got %+v", tool, name, acc)
				}
			}
		})
	}
}

// assertAcceptanceEnded asserts that the rewritten accepted line counts and
// blocks again in BOTH tools, and that neither answer carries an `accepted`
// block.
func assertAcceptanceEnded(t *testing.T, root string) {
	t.Helper()
	a := runBoth(t, root, nil)
	if !hasFinding(a.sec.Findings, "SEC-001", findings.SeverityCritical, "src/lib/keys.ts") {
		t.Fatalf("probe broken: the rewritten credential is not a critical SEC-001: %+v", a.sec.Findings)
	}
	assertBlockedAndScore(t, a, true, 80)
	assertNoSilentCritical(t, a)
	if secAcc, allAcc := a.accepted(t); secAcc != nil || allAcc != nil {
		t.Errorf("the acceptance must end, yet an `accepted` block is present: scan-security %+v / scan-all %+v", secAcc, allAcc)
	}
}

// Declared behaviour stated in the docs — REMOVING a gap between two tokens
// (as a formatter may do) changes the fingerprint: the acceptance ends and the
// critical blocks again until it is accepted again.
func TestAcceptance_GapRemovedEndsTheAcceptance(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	// `vendorToken = "…"` becomes `vendorToken="…"`.
	writeFile(t, root, "src/lib/keys.ts", "export const vendorToken=\""+syntheticKey+"\";\n")
	assertAcceptanceEnded(t, root)
}

// Declared behaviour stated in the docs — ADDING a gap where the accepted line
// had none changes the fingerprint: the acceptance ends and the critical blocks
// again until it is accepted again.
func TestAcceptance_GapAddedEndsTheAcceptance(t *testing.T) {
	root, _ := scenarioAcceptedCritical(t)
	// `"…";` becomes `"…" ;`.
	writeFile(t, root, "src/lib/keys.ts", "export const vendorToken = \""+syntheticKey+"\" ;\n")
	assertAcceptanceEnded(t, root)
}
