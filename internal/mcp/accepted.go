package mcp

import (
	"fmt"

	"github.com/codefit-cli/codefit/internal/core/baseline"
)

// AcceptedBlock is the `accepted` key of codefit-scan-security and
// codefit-scan-all (S2 of false-all-clears, ADR 0100): the security findings of
// this run that an acceptance in .codefit-baseline covers, and that therefore
// neither block nor lower the score. It is present only when at least one
// finding is accepted, so an answer over a project with no acceptance is
// byte-identical to the one before it existed.
//
// It exists so that `blocked: false` is never read beside a critical the
// answer does not mention: every accepted finding is either named here or
// counted in Withheld.
type AcceptedBlock struct {
	// Count is the COMPLETE number of accepted findings in this run — every
	// covered line counts once — never read back off Items.
	Count int `json:"count"`
	// Items has one entry per acceptance, with every line it covers. In
	// scan-all it is capped at MaxRenderedAccepted entries; scan-security, which
	// has no byte budget, lists every acceptance.
	Items []AcceptedItem `json:"items"`
	// Withheld is how many acceptances Items does not print, counted at the cut.
	// Absent when nothing is withheld; WithheldNote then is absent too.
	Withheld     int    `json:"withheld,omitempty"`
	WithheldNote string `json:"withheld_note,omitempty"`
	// Note is always acceptedNote: what an acceptance does, and what codefit
	// cannot know about it.
	Note string `json:"note"`
}

// AcceptedItem is one acceptance as this run saw it. Severity is the CURRENT
// severity of the findings it covers: an acceptance follows the line, not the
// severity it had when it was given. Reason is cut at 200 runes, as
// codefit-baseline-list cuts it; the full text is in .codefit-baseline.
type AcceptedItem struct {
	Fingerprint string `json:"fingerprint"`
	Rule        string `json:"rule"`
	Severity    string `json:"severity"`
	File        string `json:"file"`
	Lines       []int  `json:"lines"`
	Reason      string `json:"reason"`
	At          string `json:"at"`
}

// MaxRenderedAccepted caps how many acceptances scan-all's `accepted` block
// PRINTS; its count is never capped. The block sits outside fitToBudget,
// which can withhold endpoints only, so it bounds itself — the same reason
// MaxRenderedReasoned exists.
//
// The number is measured, not chosen: json.Marshal on a worst-case
// AcceptedItem — a reason cut at 200 ASCII runes plus the ellipsis, a
// 150-byte path, one five-digit line — is 478 bytes, so ten of them cost
// 4,780 bytes, 11.9% of the 40,000-byte response budget (ADR 0062), about the
// share the reasoned-items lists take (11.3%). A reason in a multi-byte script, or one acceptance covering many
// identical lines, costs more per entry: the lines are never cut, because
// rule 5 of ADR 0100 names every covered line.
const MaxRenderedAccepted = 10

// acceptedNote is the one fixed sentence every `accepted` block carries.
const acceptedNote = "These security findings do not block and do not lower the score because they were accepted " +
	"with " + string(ToolBaselineAccept) + "; codefit cannot verify who called that tool, and each acceptance is " +
	"recorded in .codefit-baseline. Editing the line ends it, even adding or removing one space between two tokens " +
	"(indentation, trailing whitespace and the whitespace inside an existing gap do not), and so does moving or " +
	"renaming its file."

// acceptedBlockFor renders the accepted block from what baseline.MarkAccepted
// returned. max <= 0 prints every acceptance. nil when nothing was accepted.
func acceptedBlockFor(acc []baseline.Acceptance, max int) *AcceptedBlock {
	if len(acc) == 0 {
		return nil
	}
	b := &AcceptedBlock{Items: []AcceptedItem{}, Note: acceptedNote}
	for _, a := range acc {
		b.Count += a.Findings
		if max > 0 && len(b.Items) >= max {
			b.Withheld++
			continue
		}
		b.Items = append(b.Items, AcceptedItem{
			Fingerprint: a.Fingerprint, Rule: a.RuleID, Severity: string(a.Severity), File: a.File,
			Lines: a.Lines, Reason: a.Reason, At: a.At,
		})
	}
	if b.Withheld > 0 {
		b.WithheldNote = fmt.Sprintf("%d acceptance(s) are not printed: they were cut by a fixed cap of %d, not by "+
			"the response byte budget — this block sits outside the step that withholds endpoints, so it bounds "+
			"itself. `count` is complete; %s with filter \"acknowledged\" lists every acceptance.",
			b.Withheld, max, ToolBaselineList)
	}
	return b
}

// baselineUnreadableNote is scan-security's `baseline_error` (rule 7 of ADR
// 0100): the baseline could not be read, so NO acceptance was applied — fail
// closed, never "everything accepted".
func baselineUnreadableNote(err error) string {
	return "the baseline (.codefit-baseline) could not be read, so no acceptance was applied: every finding counts " +
		"toward `blocked` and `score`, and the project's registered authz helpers were not recognized. Error: " +
		err.Error()
}
