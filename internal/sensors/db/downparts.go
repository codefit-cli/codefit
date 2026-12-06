package db

import (
	"fmt"
	"strings"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
)

// downPartNote is the per-scan declaration of every migration DOWN part the
// parser recognized and deliberately did not apply (ADR 0093) — a file that is
// a down part by name, or the down section of a file from its marker on.
//
// It is a SEPARATE trace from the unread floor, and deliberately so: the floor
// reports what codefit could not read, this reports a decision about what it
// read. Folding a down file into the floor would tell an agent codefit was blind
// over a file it parsed — the false sentence this declaration replaces — and
// leaving it out of every trace would make the skip silent, which the developer
// autonomy rule forbids: the consequence is stated, not implied.
//
// Same disciplines as the sibling traces: the FACT and its consequence, names
// drawn only from the core's closed DownForm vocabulary and the user's own file
// paths, lists capped by completenessInventoryTableCap with the remainder
// counted, and EMPTY when nothing was skipped — so a project with no down part
// gets a byte-identical note.
func downPartNote(s *coredb.Schema) string {
	if s == nil || len(s.DownParts) == 0 {
		return ""
	}
	var files, sections []string
	sectionFiles := map[string]bool{}
	sectionStatements := 0
	for _, d := range s.DownParts {
		if d.WholeFile {
			files = append(files, fmt.Sprintf("%s (%s)", d.Pos.File, d.Form))
			continue
		}
		sections = append(sections, fmt.Sprintf("%s:%d (%s)", d.Pos.File, d.Pos.Line, d.Form))
		sectionFiles[d.Pos.File] = true
		sectionStatements += d.Statements
	}

	var parts []string
	if len(files) > 0 {
		shown, suffix := capList(files)
		parts = append(parts, fmt.Sprintf(
			"codefit did NOT apply %d migration file(s) that are down parts by name: %s%s.",
			len(files), strings.Join(shown, ", "), suffix,
		))
	}
	if len(sections) > 0 {
		shown, suffix := capList(sections)
		parts = append(parts, fmt.Sprintf(
			"codefit did NOT apply the down section of %d migration file(s) — %d statement(s), from the down "+
				"marker on: %s%s.",
			len(sectionFiles), sectionStatements, strings.Join(shown, ", "), suffix,
		))
	}
	parts = append(parts, "The schema it audits is reconstructed from the up parts only: a down part reverses "+
		"its up part, and applying it would drop from the audit the very schema the up part creates. These "+
		"statements were read and counted, not lost, and none of them reached any rule.")
	return strings.Join(parts, " ")
}

// capList bounds a list the way every benign list in the note is bounded.
func capList(items []string) ([]string, string) {
	if len(items) <= completenessInventoryTableCap {
		return items, ""
	}
	return items[:completenessInventoryTableCap], fmt.Sprintf(" (+%d more)", len(items)-completenessInventoryTableCap)
}
