package mcp_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/mcp"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// T9 — the accept answer states the consequence and that the caller is
// unverified, and no longer claims a human decided; the tool description and
// the generated skill both carry the "only when the developer asked" rule and
// the consequence.
func TestAcceptance_T9_AcceptAnswerAndTextsStateTheConsequence(t *testing.T) {
	root := scenarioTrackedNotAccepted(t)
	list, err := mcp.HandleBaselineList(mcp.BaselineListRequest{Root: root})
	if err != nil || len(list.Items) == 0 {
		t.Fatalf("probe broken: %v %+v", err, list)
	}
	resp, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{
		Root: root, Fingerprints: []string{list.Items[0].Fingerprint}, Reason: reasonText,
	})
	if err != nil {
		t.Fatalf("HandleBaselineAccept: %v", err)
	}
	for _, want := range []string{"stops blocking", "stops lowering the score", "cannot verify who called", ".codefit-baseline"} {
		if !strings.Contains(resp.Note, want) {
			t.Errorf("the accept answer does not say %q: %q", want, resp.Note)
		}
	}
	if strings.Contains(resp.Note, "human decision") {
		t.Errorf("the accept answer still asserts a human decision codefit cannot verify: %q", resp.Note)
	}

	desc := toolDescription(t, string(mcp.ToolBaselineAccept))
	skill, err := scaffold.RenderSkill(scaffold.ProjectInfo{Name: "x", Language: "typescript"})
	if err != nil {
		t.Fatalf("RenderSkill: %v", err)
	}
	for source, text := range map[string]string{"codefit-baseline-accept's description": desc, "the generated skill": string(skill)} {
		for _, want := range []string{"the developer explicitly asked", "stops blocking", "stops lowering the score", "cannot verify who called"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", source, want)
			}
		}
	}
	for _, stale := range []string{"does NOT clear", "acceptance does not unblock yet", "STILL blocks today"} {
		if strings.Contains(string(skill), stale) || strings.Contains(toolDescription(t, string(mcp.ToolScanAll)), stale) {
			t.Errorf("an agent-facing text still says %q", stale)
		}
	}
}
