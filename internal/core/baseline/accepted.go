package baseline

import (
	"sort"
	"strings"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// Acceptance is one accepted fingerprint as a scan saw it (S2 of
// false-all-clears, ADR 0100): the acceptance recorded in the baseline and
// every finding of this scan it covers. One fingerprint can cover several
// findings — identical lines in one file share it (the fingerprint has no line
// number) — so Lines lists every covered line, ascending, and Findings counts
// them.
type Acceptance struct {
	Fingerprint string
	RuleID      string
	// Severity is the covered findings' CURRENT severity, as this scan's
	// configuration weighted them: the acceptance follows the line, not the
	// severity it had when it was accepted.
	Severity findings.Severity
	File     string
	Lines    []int
	Findings int
	// Reason is the recorded reason, cut at the same 200 runes codefit-baseline-
	// list shows; the full text stays in .codefit-baseline.
	Reason string
	At     string
}

// MarkAccepted is the ONE place that decides which security findings of a scan
// are accepted, and marks them (ADR 0100). Both scan tools call it on the
// security sensor's findings after the sensor returns; neither re-implements
// the match.
//
// A finding is accepted when all of these hold:
//
//   - it is a deterministic SECURITY finding (database, code×schema and agent
//     verdict findings are never marked here);
//   - its fingerprint is not empty;
//   - the baseline holds at least one item with that fingerprint, and EVERY
//     item with it carries a valid acceptance: a reason that is not blank
//     after trimming, and `by: human` — the only value codefit-baseline-accept
//     writes. A file with two entries for one fingerprint where one is not
//     accepted is contradictory, and contradiction fails closed.
//
// An item that is tracked but not accepted accepts nothing. A nil baseline
// accepts nothing: the caller passes nil when the file could not be read, and
// an unreadable baseline must never read as "everything accepted".
//
// For each accepted finding it sets Baselined = true — which scoring.IsBlocked
// and scoring.DimensionScore already honour — and never Suppressed. It returns
// one Acceptance per accepted fingerprint, ordered by file, first line and
// fingerprint, or nil when nothing was accepted.
func MarkAccepted(b *Baseline, fs []findings.Finding) []Acceptance {
	if b == nil || len(fs) == 0 {
		return nil
	}
	valid := validAcceptances(b)
	if len(valid) == 0 {
		return nil
	}
	byFP := map[string]*Acceptance{}
	var order []string
	for i := range fs {
		f := &fs[i]
		if f.Dimension != findings.DimensionSecurity || f.Probabilistic || f.Fingerprint == "" {
			continue
		}
		ack, ok := valid[f.Fingerprint]
		if !ok {
			continue
		}
		f.Baselined = true
		a, seen := byFP[f.Fingerprint]
		if !seen {
			a = &Acceptance{
				Fingerprint: f.Fingerprint, RuleID: f.ID, Severity: f.Severity, File: f.File,
				Reason: truncateReason(ack.Reason), At: ack.At,
			}
			byFP[f.Fingerprint] = a
			order = append(order, f.Fingerprint)
		}
		a.Lines = append(a.Lines, f.Line)
		a.Findings++
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]Acceptance, 0, len(order))
	for _, fp := range order {
		a := byFP[fp]
		sort.Ints(a.Lines)
		out = append(out, *a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Lines[0] != out[j].Lines[0] {
			return out[i].Lines[0] < out[j].Lines[0]
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

// validAcceptances maps each fingerprint whose EVERY baseline entry carries a
// valid acceptance to the first such acceptance. A fingerprint with any entry
// that is not validly accepted is absent.
func validAcceptances(b *Baseline) map[string]Ack {
	first := map[string]Ack{}
	invalid := map[string]bool{}
	for _, it := range b.Items {
		if it.FP == "" {
			continue
		}
		if it.Ack == nil || strings.TrimSpace(it.Ack.Reason) == "" || it.Ack.By != ActorHuman {
			invalid[it.FP] = true
			continue
		}
		if _, ok := first[it.FP]; !ok {
			first[it.FP] = *it.Ack
		}
	}
	for fp := range invalid {
		delete(first, fp)
	}
	return first
}
