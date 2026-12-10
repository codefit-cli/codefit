package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/baseline"
	"github.com/codefit-cli/codefit/internal/core/scope"
)

// T12 of S2 (false-all-clears, ADR 0100): scan-all's `accepted` block is not
// subject to the truncation that withholds endpoints. The byte budget narrows
// the endpoint buckets and never the block; the block has its own fixed cap,
// its count stays complete, and a cut is declared with a withheld count.
//
// The block is decoded from the marshalled answer into a shape declared here,
// so the JSON contract is what is locked.

type budgetAcceptedWire struct {
	Count int `json:"count"`
	Items []struct {
		Fingerprint string `json:"fingerprint"`
	} `json:"items"`
	Withheld     int    `json:"withheld"`
	WithheldNote string `json:"withheld_note"`
}

func acceptedOnWire(t *testing.T, v any) (*budgetAcceptedWire, string) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	blocked := string(top["blocked"])
	acc, ok := top["accepted"]
	if !ok {
		return nil, blocked
	}
	var w budgetAcceptedWire
	if err := json.Unmarshal(acc, &w); err != nil {
		t.Fatalf("`accepted` does not decode: %s", acc)
	}
	return &w, blocked
}

func writeT12(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// acceptAllTracked runs the first scan-all over root (recording every finding),
// then accepts every tracked item in files through the real accept handler.
func acceptAllTracked(t *testing.T, root string, files ...string) int {
	t.Helper()
	if _, err := HandleScanAll(ScanAllRequest{Root: root, Language: "typescript"}); err != nil {
		t.Fatalf("first scan-all: %v", err)
	}
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	list, err := HandleBaselineList(BaselineListRequest{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	var fps []string
	for _, e := range list.Items {
		if want[e.File] {
			fps = append(fps, e.Fingerprint)
		}
	}
	if _, err := HandleBaselineAccept(BaselineAcceptRequest{Root: root, Fingerprints: fps, Reason: "synthetic: accepted in the test"}); err != nil {
		t.Fatalf("accept: %v", err)
	}
	return len(fps)
}

const t12IDORRoute = `
export async function GET(req: Request, { params }: { params: { id: string } }) {
  return Response.json(await prisma.order.findUnique({ where: { id: params.id } }));
}`

func TestAcceptance_T12_BlockIsNotCutByTheBudget(t *testing.T) {
	root := t.TempDir()
	writeT12(t, root, map[string]string{
		".codefit.yaml":    "version: \"1\"\nproject:\n  name: t\n  language: typescript\n  framework: next\n",
		"src/lib/keys.ts":  `export const vendorToken = "sk-ant-` + `api03-AbCdEf1234567890";` + "\n",
		"src/lib/other.ts": `export const backupToken = "sk-ant-` + `api03-ZyXwVu0987654321";` + "\n",
	})
	if n := acceptAllTracked(t, root, "src/lib/keys.ts", "src/lib/other.ts"); n != 2 {
		t.Fatalf("probe broken: want two tracked criticals accepted, got %d", n)
	}
	// Endpoints added AFTER the first scan are new surface, shown on the next
	// one: something the budget can withhold.
	writeT12(t, root, map[string]string{
		"app/orders/[id]/route.ts":  t12IDORRoute,
		"app/users/[id]/route.ts":   strings.ReplaceAll(t12IDORRoute, "order", "user"),
		"app/invoice/[id]/route.ts": strings.ReplaceAll(t12IDORRoute, "order", "invoice"),
	})
	path := filepath.Join(root, baseline.Name)

	// The starved run first: still over budget, it saves nothing, so the full
	// run after it sees the same new endpoints (a saved run would make them
	// known and leave nothing to withhold).
	starved, err := handleScanAllBudgeted(ScanAllRequest{Root: root, Language: "typescript"}, scope.Full(), path, 1)
	if err != nil {
		t.Fatal(err)
	}
	full, err := handleScanAllBudgeted(ScanAllRequest{Root: root, Language: "typescript"}, scope.Full(), path, ResponseBudgetBytes)
	if err != nil {
		t.Fatal(err)
	}
	if starved.Budget.Withheld == 0 {
		t.Fatalf("probe broken: a 1-byte budget withheld no endpoint (%+v)", starved.Budget)
	}
	fullAcc, fullBlocked := acceptedOnWire(t, full)
	acc, blocked := acceptedOnWire(t, starved)
	if blocked != "false" || blocked != fullBlocked {
		t.Errorf("`blocked` under the starved budget = %s, under the full budget = %s; want false in both", blocked, fullBlocked)
	}
	if acc == nil || acc.Count != 2 || len(acc.Items) != 2 || acc.Withheld != 0 {
		t.Errorf("the budget withheld %d endpoint(s) and must leave the accepted block whole: got %+v", starved.Budget.Withheld, acc)
	}
	if fullAcc == nil || fullAcc.Count != 2 || len(fullAcc.Items) != 2 {
		t.Errorf("full-budget accepted block: %+v", fullAcc)
	}
}

func TestAcceptance_T12_BlockDeclaresItsOwnCap(t *testing.T) {
	const n = 25 // more acceptances than any cap a 40 000-byte budget can afford to print
	var src strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&src, "export const token%02d = \"sk-ant-"+"api03-AbCdEf12345678%02d\";\n", i, i)
	}
	root := t.TempDir()
	writeT12(t, root, map[string]string{
		".codefit.yaml":   "version: \"1\"\nproject:\n  name: t\n  language: typescript\n  framework: next\n",
		"app/x/route.ts":  "export async function GET() { return Response.json({}); }\n",
		"src/lib/keys.ts": src.String(),
	})
	if got := acceptAllTracked(t, root, "src/lib/keys.ts"); got != n {
		t.Fatalf("probe broken: want %d distinct accepted criticals, got %d", n, got)
	}
	all, err := HandleScanAll(ScanAllRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatal(err)
	}
	acc, blocked := acceptedOnWire(t, all)
	if blocked != "false" {
		t.Errorf("scan-all `blocked` = %s over %d accepted criticals, want false", blocked, n)
	}
	if acc == nil {
		t.Fatal("scan-all carries no `accepted` block")
	}
	if acc.Count != n || len(acc.Items) == 0 || len(acc.Items) >= n || acc.Withheld != n-len(acc.Items) || acc.WithheldNote == "" {
		t.Errorf("scan-all `accepted`: count %d (want %d, complete), %d printed, withheld %d (want %d declared), note %q",
			acc.Count, n, len(acc.Items), acc.Withheld, n-len(acc.Items), acc.WithheldNote)
	}
	sec, err := HandleScanSecurity(ScanRequest{Root: root, Language: "typescript"})
	if err != nil {
		t.Fatal(err)
	}
	secAcc, secBlocked := acceptedOnWire(t, sec)
	if secBlocked != "false" || secAcc == nil || secAcc.Count != n || len(secAcc.Items) != n || secAcc.Withheld != 0 {
		t.Errorf("scan-security has no byte budget and lists every acceptance: blocked %s, %+v", secBlocked, secAcc)
	}
}
