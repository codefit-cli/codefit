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

// Every agent-facing text that says what ends an acceptance must say that a
// space ADDED or REMOVED between two tokens ends it (measured:
// TestAcceptance_GapRemovedEndsTheAcceptance, TestAcceptance_GapAddedEndsTheAcceptance),
// and none may imply that every whitespace-only edit keeps it.
func TestAcceptance_TextsSayAGapAddedOrRemovedEndsTheAcceptance(t *testing.T) {
	root, acked := scenarioAcceptedCritical(t)
	resp, err := mcp.HandleBaselineAccept(mcp.BaselineAcceptRequest{
		Root: root, Fingerprints: []string{acked[0].Fingerprint}, Reason: reasonText,
	})
	if err != nil {
		t.Fatalf("HandleBaselineAccept: %v", err)
	}
	secAcc, allAcc := runBoth(t, root, nil).accepted(t)
	if secAcc == nil || allAcc == nil {
		t.Fatalf("probe broken: no `accepted` block over an accepted critical: %+v / %+v", secAcc, allAcc)
	}
	skill, err := scaffold.RenderSkill(scaffold.ProjectInfo{Name: "x", Language: "typescript"})
	if err != nil {
		t.Fatalf("RenderSkill: %v", err)
	}
	texts := map[string]string{
		"the accept answer":                   resp.Note,
		"scan-security's `accepted.note`":     secAcc.Note,
		"scan-all's `accepted.note`":          allAcc.Note,
		"codefit-scan-security's description": toolDescription(t, string(mcp.ToolScanSecurity)),
		"codefit-scan-all's description":      toolDescription(t, string(mcp.ToolScanAll)),
		"the generated skill":                 string(skill),
	}
	for source, text := range texts {
		if !strings.Contains(text, "adding or removing one space between two tokens") {
			t.Errorf("%s does not say that adding or removing one space between two tokens ends the acceptance", source)
		}
		for _, misleading := range []string{"not only its whitespace", "beyond its whitespace"} {
			if strings.Contains(text, misleading) {
				t.Errorf("%s still says %q, which implies every whitespace-only edit keeps the acceptance", source, misleading)
			}
		}
		assertEveryEditRuleIsQualified(t, source, text)
	}
}

// keptWhitespaceQualifier is the qualifier every restatement of "an edit ends
// the acceptance" must carry in the same sentence: without it the sentence says
// that ANY edit ends it, which is false (TestAcceptance_MoreOrLessWhitespaceInAnExistingGapKeepsTheAcceptance).
const keptWhitespaceQualifier = "indentation, trailing whitespace and the whitespace inside an existing gap"

// editRuleMarkers are the phrasings a text uses to restate what ends an
// acceptance. Matched lower-case, on whitespace-collapsed text, so a line wrap
// in the rendered skill neither hides a restatement nor splits the qualifier.
var editRuleMarkers = []string{"line is edited", "editing the line", "edit to the line", "between two tokens"}

// assertEveryEditRuleIsQualified fails for every sentence of text that restates
// the edit rule without keptWhitespaceQualifier — every restatement, not only
// the first one.
func assertEveryEditRuleIsQualified(t *testing.T, source, text string) {
	t.Helper()
	flat := strings.Join(strings.Fields(text), " ")
	restatements := 0
	for _, sentence := range strings.Split(flat, ". ") {
		lower := strings.ToLower(sentence)
		for _, marker := range editRuleMarkers {
			if !strings.Contains(lower, marker) {
				continue
			}
			restatements++
			if !strings.Contains(sentence, keptWhitespaceQualifier) {
				t.Errorf("%s restates what ends an acceptance without %q: %q", source, keptWhitespaceQualifier, sentence)
			}
			break
		}
	}
	if restatements == 0 {
		t.Errorf("probe broken: %s has no sentence matching %q", source, editRuleMarkers)
	}
}
