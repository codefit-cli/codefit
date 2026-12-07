package db

import (
	"fmt"
	"sort"
	"strings"

	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/sourcetext"
)

// THE FLOOR THIS FILE IS.
//
// ADR 0034 made the neutral model honest about a statement it could not
// reduce, and ADR 0043 gave the CREATE TABLE family a floor so that a
// declaration no branch models is DECLARED rather than dropped. Both of them
// reason about the inside of a file codefit successfully READ.
//
// One level up there was no floor at all. A schema source whose bytes the
// tokenizer never recognized as a statement — a UTF-16 dump from a PowerShell
// pg_dump, a truncated file, a format nobody has written a branch for — landed
// nowhere: no drop, no abstention, no note, because nothing was ever dropped.
// It produced Measured=true, score 100, an empty note and zero of everything,
// which is INDISTINGUISHABLE from a clean bill of health.
//
// The rule here is deliberately written against the OUTCOME rather than
// against a list of encodings, for the reason ADR 0043 §2.1 gives for its own
// shape-not-list regex: an enumeration closes the cases that are already known
// and leaves the class open, and the class is the defect. A configured source
// that contributed NOTHING to the neutral model is declared, whatever the
// reason turns out to be.

// unreadReason is the CLOSED vocabulary of why a configured schema INPUT
// contributed nothing (ADR 0034 §2.8's measurement/diagnostics boundary: the
// note states the FACT and what it cost, never which regex missed). The values
// answer different questions and must not be collapsed: reasonNotText,
// reasonNothingRecognized and reasonResolvedNoFiles are the DEFECT (codefit was
// blind over content that exists); reasonNoDeclarations, reasonAlreadySatisfied
// and reasonDeclaresNoSchema are LEGITIMATE (there was nothing to read, or
// reading it correctly produced nothing), and are recorded anyway only so that
// "0 tables" is never ambiguous.
//
// The unit widened from "configured source FILE" to "configured schema INPUT"
// with ADR 0072, and deliberately inside this vocabulary rather than beside it.
// A parallel path-level vocabulary would force the floor to compute over the
// union of two lists — which is the exact failure class ADR 0072 removes: a list
// the predicate forgets to count.
type unreadReason string

const (
	// reasonNotText: the bytes are not text codefit can read. Stated as the
	// POSITIVE observation that produced it (a NUL byte survived byte-order-mark
	// decoding) rather than as a guess about which encoding it was —
	// sourcetext.Decode deliberately refuses to sniff a BOM-less file, and this
	// note is what keeps that refusal from becoming silence.
	reasonNotText unreadReason = "codefit could not read it as text: NUL bytes survived byte-order-mark decoding, " +
		"which is what a UTF-16 or UTF-32 file saved WITHOUT a byte-order mark looks like. " +
		"Re-saving it as UTF-8 (or with a byte-order mark) makes it readable"
	// reasonNothingRecognized: the file decoded to perfectly ordinary text and
	// not one statement in it reached the model — not a table, view, routine or
	// trigger, and not even a statement recorded as unreducible.
	reasonNothingRecognized unreadReason = "codefit read it as text and recognized nothing in it at all — " +
		"no table, view, routine or trigger, and not one statement it could even record as unreducible"
	// reasonNoDeclarations: benign. Outside whitespace and comments the file is
	// empty, so there was nothing to recognize.
	reasonNoDeclarations unreadReason = "it declares nothing outside whitespace and comments"
	// reasonAlreadySatisfied: benign, and the reason this whole classification
	// exists. Every statement in the file was READ and reduced correctly, and
	// the correct reduction of each was to add nothing, because the schema they
	// declare is already in the model from another source. A file like this
	// cannot leave a position BY DEFINITION, which is why its absence from the
	// model was never evidence of blindness.
	reasonAlreadySatisfied unreadReason = "they declare only schema another source already declares — " +
		"every statement in them was read and correctly contributed nothing (an `ADD COLUMN IF NOT EXISTS` " +
		"on a column that already exists, a repeated `CREATE TABLE IF NOT EXISTS`), so they are fully " +
		"accounted for and nothing in them is unseen"
	// reasonDeclaresNoSchema: benign. Every statement was recognized as
	// declaring no schema at all. codefit read the file; there was no structure
	// in it to read.
	reasonDeclaresNoSchema unreadReason = "they declare no schema at all — every statement in them is " +
		"data or permissions (INSERT/UPDATE/DELETE/MERGE/TRUNCATE/GRANT/REVOKE), so there was no " +
		"structure to read"
	// reasonResolvedNoFiles: the DEFECT one level up from all the others. The
	// five above describe a file codefit opened; this one describes a configured
	// PATH that produced no file to open. It is stated as the OUTCOME ("resolved
	// to no readable schema file") and never as a diagnosis of which extension or
	// which ordering rule declined it: the outcome is what the developer must
	// act on, and it stays true as the resolver grows, while a diagnosis ages
	// into a lie the moment it does.
	reasonResolvedNoFiles unreadReason = "they resolved to no readable schema file at all"
	// reasonDropsResolved: benign (ADR 0094). Every statement in the file is
	// accounted for, and at least one is a DROP of an index or a constraint the
	// reducer resolved: the object it named left the model, so nothing of the
	// file survives in it — or the drop provably named nothing. Checked before
	// the down-part and re-declaration reasons, whose sentences would call the
	// drop data, permissions or a re-declaration; this one names what they can
	// hold too.
	reasonDropsResolved unreadReason = "every statement in them is accounted for and none of them adds schema: " +
		"they remove an index or a constraint codefit resolved by name (that object already left the model) " +
		"or provably name nothing, and the rest, if any, is data, permissions, a re-declaration of schema " +
		"another source already declares, or a migration down part codefit deliberately did not apply"
	// reasonColumnDropsApplied: benign (ADR 0096). Every statement in the file
	// is accounted for, and at least one is an ALTER TABLE … DROP COLUMN whose
	// effect on the indexes, keys and foreign keys holding the column the
	// reducer reproduced under the dialect's documented rule: the column and
	// those objects left the model, so nothing of the file survives in it.
	// Checked first among the benign reasons, because its sentence is the only
	// one that names a column drop, and it names what the others can hold too.
	reasonColumnDropsApplied unreadReason = "every statement in them is accounted for and none of them adds schema: " +
		"they drop a column together with the indexes, keys or foreign keys that held it, as the configured " +
		"dialect documents (the column and those objects already left the model), and the rest, if any, " +
		"removes an index or a constraint codefit resolved by name, or is data, permissions, a re-declaration " +
		"of schema another source already declares, or a migration down part codefit deliberately did not apply"
	// reasonUpAddsNothing: benign (ADR 0093). Every statement in the file is
	// accounted for and none of them adds schema, and part of it is a migration
	// DOWN section codefit deliberately did not apply. The two benign reasons
	// above would each misdescribe it: the down part is neither data nor an
	// idempotent re-declaration, it was recognized and skipped — so it gets its
	// own words, and the down-part sentence of the same note names the section.
	reasonUpAddsNothing unreadReason = "every statement in them is accounted for and none of them adds schema: " +
		"part of each is a migration down part codefit deliberately did not apply (named in the down-part " +
		"sentence of this note), and the rest, if any, is data, permissions or a re-declaration of schema " +
		"another source already declares"
)

// defect reports whether this reason means codefit was BLIND over content that
// exists — the reasons that make "audited, 0 findings" a lie.
//
// It is an ENUMERATION OF THE DEFECT, not of the benign cases, and the direction
// is load-bearing: a reason nobody added to this list is treated as a defect, so
// forgetting to classify something produces noise, never a false all-clear.
func (r unreadReason) defect() bool {
	return r == reasonNotText || r == reasonNothingRecognized || r == reasonResolvedNoFiles
}

// unreadSource is one configured schema INPUT that reached no rule.
//
// DECLARED COST (ADR 0072): Path is HETEROGENEOUS. For every file-level
// reasons it is a resolved file path, relative to the project root. For
// reasonResolvedNoFiles it is the database.schema_paths entry EXACTLY as written
// in .codefit.yaml, because there is no file to name — the entry itself is what
// the developer has to go and fix.
//
// This is a real cost and it was taken knowingly: the alternative was a second
// path-level list, and a second list is a second thing the floor's predicate can
// forget to count. Nothing keys off Path (it is rendered into a note and nothing
// else), so the heterogeneity is confined to the sentence a human reads, and the
// note gives each unit its own sentence so the two are never mixed in one count.
type unreadSource struct {
	Path   string
	Reason unreadReason
}

// unreadSources returns, IN CONFIG ORDER, every configured schema input that
// contributed nothing to the parsed schema, together with the number of
// CONFIGURED PATHS of which not one resolved file contributed anything.
//
// The count is returned from the SAME pass rather than recomputed by the caller,
// and that is deliberate: it is the floor's numerator, and a numerator derived
// somewhere else is a numerator that can drift away from the list the note
// renders. Here they cannot disagree.
//
// A configured path that resolved to NO file is unproductive by construction and
// is reported as such, at its config position. That case is the whole of ADR
// 0072: on a flat source list it was subtracted from both the list and the total,
// so it left no trace anywhere and a directory codefit never opened a byte of
// scored 100.
//
// "Contributed" is measured against the neutral model's own positions —
// including its HONEST-FAILURE carriers (Schema.Unreduced, Schema.Withheld,
// Table.Unreduced). A file whose only trace is "codefit could not reduce this
// statement" is emphatically NOT unread: it was read, and the reader was told.
// Reading the model rather than asking the parser is what makes this floor
// provider-agnostic and fail-closed in the sense of ADR 0034 §2.3 — a new
// SchemaParser cannot forget to implement it, because there is nothing for it
// to implement.
func unreadSources(resolution schemaResolution, schema *coredb.Schema) ([]unreadSource, int) {
	contributed := contributingFiles(schema)
	downFiles := wholeDownFiles(schema)
	var out []unreadSource
	unproductive := 0
	for _, p := range resolution.Paths {
		if len(p.Files) == 0 {
			out = append(out, unreadSource{Path: p.Configured, Reason: reasonResolvedNoFiles})
			unproductive++
			continue
		}
		pathContributed := false
		for _, src := range p.Files {
			if contributed[src.Path] {
				pathContributed = true
				continue
			}
			// A file that is a down part by name was read, recognized and
			// deliberately not applied (ADR 0093). It is DECLARED by the
			// down-part sentence, never listed here as unread — and it does NOT
			// count as a contribution: a path whose only files are down parts
			// still reached no rule, so it stays unproductive.
			if downFiles[src.Path] {
				continue
			}
			out = append(out, unreadSource{Path: src.Path, Reason: reasonFor(src.Content, censusOf(schema, src.Path))})
		}
		if !pathContributed {
			unproductive++
		}
	}
	return out, unproductive
}

// censusOf returns the parser's statement census for path, or the zero census
// when the parser filled none. The zero value is NOT "nothing to account for" —
// it is "nothing was accounted", which reasonFor treats as blindness.
func censusOf(s *coredb.Schema, path string) coredb.SourceStatements {
	if s == nil {
		return coredb.SourceStatements{}
	}
	return s.Sources[path]
}

// reasonFor classifies a source that contributed nothing, from the file's own
// bytes and from the parser's statement census for it.
//
// THE RULE THIS FUNCTION OBEYS: a negative claim — "codefit did not see what
// this file declares" — may only be made from evidence that ESTABLISHES it,
// never from a proxy that also has innocent causes. "No position names this
// file" is exactly such a proxy: it is equally true of a file codefit could not
// read, of a correct no-op, and of a file of pure data. The census is what tells
// those apart, because it counts statements the reducer POSITIVELY explained.
//
// Order matters throughout:
//
//  1. Not text at all must never be described by what its "comments" look like —
//     in a UTF-16 file they are not comments.
//  2. Nothing outside whitespace and comments: there was nothing to recognize.
//  3. NO CENSUS AT ALL is BLINDNESS, and this guard is the fail-closed hinge of
//     the whole change. A parser that does not fill db.Schema.Sources (the
//     Prisma parser today) leaves every census zero, and a zero census must
//     degrade to exactly what codefit reported before the census existed —
//     noisy, never a false all-clear. Removing this case would make every
//     traceless file under such a parser fall through to "declares no schema".
//  4. At least one statement neither in the schema NOR explained: BLINDNESS,
//     with wording unchanged from before this classification existed.
//  5. Everything explained, and part of it was a DROP COLUMN whose effect on
//     the objects holding the column the reducer reproduced (ADR 0096). First
//     of the benign outcomes: its sentence names a column drop and every
//     outcome the later sentences name.
//  6. Everything explained, and part of it was a DROP of an index or a
//     constraint the reducer resolved (ADR 0094). Before the rest, because
//     its sentence is the only other one that names a removal.
//  7. Everything explained, and part of it was a migration down section that
//     was deliberately not applied (ADR 0093). Before 8 and 9, because each of
//     their sentences would describe the down statements falsely.
//  8. Everything explained, and something was an idempotent re-declaration.
//  9. Everything explained, and it was all data or permissions.
func reasonFor(content []byte, census coredb.SourceStatements) unreadReason {
	switch {
	case sourcetext.ContainsNUL(content):
		return reasonNotText
	case !declaresSomething(content):
		return reasonNoDeclarations
	case census.Total == 0:
		return reasonNothingRecognized
	case census.Unaccounted() > 0:
		return reasonNothingRecognized
	case census.Accounted[coredb.OutcomeColumnDropApplied] > 0:
		return reasonColumnDropsApplied
	case census.Accounted[coredb.OutcomeDropResolved] > 0:
		return reasonDropsResolved
	case census.Accounted[coredb.OutcomeNotAppliedDownPart] > 0:
		return reasonUpAddsNothing
	case census.Accounted[coredb.OutcomeAlreadySatisfied] > 0:
		return reasonAlreadySatisfied
	default:
		return reasonDeclaresNoSchema
	}
}

// contributingFiles is the set of source paths the schema carries a position
// from — every element and every honest-failure record, so that a file is
// counted as read the moment ANY trace of it survives into the model.
func contributingFiles(s *coredb.Schema) map[string]bool {
	seen := map[string]bool{}
	if s == nil {
		return seen
	}
	mark := func(p coredb.Pos) {
		if p.File != "" {
			seen[p.File] = true
		}
	}
	for _, t := range s.Tables {
		mark(t.Pos)
		for _, c := range t.Columns {
			mark(c.Pos)
		}
		for _, fk := range t.ForeignKeys {
			mark(fk.Pos)
		}
		for _, idx := range t.Indexes {
			mark(idx.Pos)
		}
		for _, u := range t.Unreduced {
			mark(u.Pos)
		}
	}
	for _, v := range s.Views {
		mark(v.Pos)
	}
	for _, p := range s.Procedures {
		mark(p.Pos)
	}
	for _, tr := range s.Triggers {
		mark(tr.Pos)
	}
	for _, u := range s.Unreduced {
		mark(u.Pos)
	}
	for _, w := range s.Withheld {
		mark(w.Pos)
	}
	return seen
}

// wholeDownFiles is the set of source paths the parser recognized as a down
// part by NAME and did not apply at all (ADR 0093).
func wholeDownFiles(s *coredb.Schema) map[string]bool {
	out := map[string]bool{}
	if s == nil {
		return out
	}
	for _, d := range s.DownParts {
		if d.WholeFile {
			out[d.Pos.File] = true
		}
	}
	return out
}

// declaresSomething reports whether anything survives once whitespace and
// comments are removed.
//
// DECLARED LIMIT — the comment syntaxes are a UNION over the schema languages
// codefit reads (SQL's "--" and "/* */", MySQL's "#", Prisma's "//"), not a
// per-dialect tokenizer. Getting a dialect wrong here cannot hide anything: a
// misclassified file is still REPORTED, it merely lands under
// reasonNoDeclarations instead of reasonNothingRecognized. That is the whole
// reason the benign case is reported at all rather than skipped — skipping it
// would turn every imprecision in this function back into the silence the file
// exists to end.
//
// It is not a tokenizer and must not become one: a "--" inside a string
// literal reads as a comment opener here. That mislabels; it never silences.
func declaresSomething(content []byte) bool {
	s := string(content)
	var out strings.Builder
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				i = len(s)
				continue
			}
			i += 2 + end + 2
		case strings.HasPrefix(s[i:], "--"), strings.HasPrefix(s[i:], "//"), s[i] == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		default:
			out.WriteByte(s[i])
			i++
		}
	}
	return strings.TrimSpace(out.String()) != ""
}

// unreadNote is the per-scan trace of the schema files codefit read NOTHING
// from — the fourth independent producer on Result.Note's shared channel, and
// the one that must be read FIRST, because it changes what every trace after it
// means: an inventory of unproven tables says nothing useful about a file that
// never reached the parser at all.
//
// It obeys the same three disciplines as the measurement inventory and the
// withholding trace (design SS7a, ADR 0034 §2.8, ADR 0043 §2.6): aggregate by
// REASON so a migration directory of 200 unreadable files is one line and not
// 200, state the FACT and its CONSEQUENCE rather than a parser diagnosis, and
// stay EMPTY when there is nothing to say.
//
// The consequence sentence is the point of the whole change. Without it a
// reader sees "0 tables, 0 findings" and cannot tell whether codefit read the
// schema and found it clean, or never read it at all.
//
// TWO DENOMINATORS, and they are not interchangeable (ADR 0072). totalFiles
// counts the schema files the configured paths resolved to; totalPaths counts the
// entries in database.schema_paths. Each sentence states the one its own numerator
// is drawn from, because "1 of the 0 configured schema file(s)" is not a rounding
// error — it is a lie about what codefit was pointed at.
func unreadNote(unread []unreadSource, totalFiles, totalPaths int) string {
	if len(unread) == 0 {
		return ""
	}
	byReason := map[unreadReason][]string{}
	var reasonOrder []unreadReason
	for _, u := range unread {
		if _, seen := byReason[u.Reason]; !seen {
			reasonOrder = append(reasonOrder, u.Reason)
		}
		byReason[u.Reason] = append(byReason[u.Reason], u.Path)
	}
	// Defect reasons first: a reader who stops after one sentence must get the
	// one that matters.
	sort.SliceStable(reasonOrder, func(i, j int) bool {
		return reasonOrder[i].defect() && !reasonOrder[j].defect()
	})

	var parts []string
	for i, reason := range reasonOrder {
		if i >= completenessInventoryReasonCap {
			parts = append(parts, fmt.Sprintf("(+%d more reasons)", len(reasonOrder)-i))
			break
		}
		paths := byReason[reason]
		shown, suffix := paths, ""
		// The BLIND list is enumerated in FULL; the benign lists keep the cap.
		//
		// The two are bounded by different things. A benign list can be a
		// 200-file seed directory, and naming all 200 would bury the sentence
		// that matters under information nobody can act on. The blind list is
		// bounded by the CONFIGURED source list (ADR 0044 §2.3) and every entry
		// in it is a file the agent must go and check — a truncated blind list
		// is a instruction the agent cannot follow.
		//
		// The interlock with the response budget is deliberate rather than
		// incidental: uncapping this list is only safe because a response pushed
		// over its budget by a long note now SAYS it is over instead of claiming
		// the complete list fit.
		if !reason.defect() && len(paths) > completenessInventoryTableCap {
			shown = paths[:completenessInventoryTableCap]
			suffix = fmt.Sprintf(" (+%d more)", len(paths)-completenessInventoryTableCap)
		}
		if !reason.defect() {
			parts = append(parts, fmt.Sprintf(
				"%d of the %d configured schema file(s) %s: %s%s. That is not an error — it is recorded "+
					"so that a schema with no tables is never ambiguous.",
				len(paths), totalFiles, reason, strings.Join(shown, ", "), suffix,
			))
			continue
		}
		// The zero-resolution reason gets its OWN sentence, for two reasons that
		// are both load-bearing. Its denominator is PATHS, so borrowing the file
		// sentence would print a count against a total it was never drawn from.
		// And it is the one reason whose subject the developer can fix by editing
		// one line, so it is the one that states an ACTION — which is also why
		// that action names no extension and no ordering rule: what to do stays
		// true as the resolver changes, a diagnosis of why does not.
		if reason == reasonResolvedNoFiles {
			parts = append(parts, fmt.Sprintf(
				"codefit read NOTHING from %d of the %d configured schema path(s) — %s: %s%s. "+
					"Nothing under them reached any rule, so this scan is not a clean bill of health for them: "+
					"whatever they hold, codefit did not see it. ACTION: point the entry at the schema files it "+
					"should audit, or remove it from database.schema_paths so the scan stops claiming to cover it.",
				len(paths), totalPaths, reason, strings.Join(shown, ", "), suffix,
			))
			continue
		}
		parts = append(parts, fmt.Sprintf(
			"codefit read NOTHING from %d of the %d configured schema file(s) — %s: %s%s. "+
				"Not one statement in them reached any rule, so this scan is not a clean bill of health for them: "+
				"whatever they declare, codefit did not see it.",
			len(paths), totalFiles, reason, strings.Join(shown, ", "), suffix,
		))
	}
	return strings.Join(parts, " ")
}

// wholeScanUnproductive reports whether EVERY configured schema PATH contributed
// nothing to the model — WHATEVER the reason — the case where Measured must be
// false.
//
// THE UNIT IS THE CONFIGURED PATH, and the whole of ADR 0072 is in that choice.
// The resolved-FILE count was a denominator the resolver itself decides, so a
// configured path that resolved to no file at all was subtracted from both sides
// and the predicate never saw it: a directory holding no schema file produced
// total=0, the old zero-guard short-circuited, the floor never engaged, and the
// scan reported Measured=true with score 100 over content codefit never opened.
//
// THE ZERO-GUARD IS DELETED, NOT COMMENTED, and deleting it is the SAFER of the
// two options rather than the bolder one. db.go's early return on
// len(SchemaPaths) == 0 means this function is unreachable with total == 0, so
// `total > 0` is dead code — but dead code that would keep RE-CREATING the bug
// it used to hide if that early return ever moved. Deleted, a hypothetical
// total == 0 evaluates 0 == 0 → true → NOT MEASURED. Unreachable by
// construction, and fail-closed if the construction ever changes. Keeping it
// "defensively" would defend the false all-clear, not against it.
//
// Result.Measured already carries exactly this doctrine ("Measured=false with a
// Note is the honest 'not audited' state ... distinct from 'audited, 0
// findings'"); it had simply never been reachable from a file codefit failed to
// read. A PARTIAL failure keeps Measured=true, because codefit did audit the
// sources it could read and the note names the ones it could not — reporting
// the whole scan as unmeasured there would throw away real findings.
//
// IT DOES NOT CONSULT defect(), and that is the whole point of the rename. Its
// predecessor did, which was sound only while every traceless file was a defect.
// The moment a resolved no-op or a pure-data file stopped being one, a
// `schema_paths` glob matching only seed files would have reported Measured=true,
// score 100 and zero tables — byte-for-byte the shape of a clean audit, the
// single failure this whole floor exists to make impossible (invariant I2: not
// measured is never clean). So the widening is not a bonus; it is what keeps the
// classification from introducing the defect it was written to remove. It also
// closes the same pre-existing hole for a comment-only source set.
//
// DECLARED COST, of the same class as ADR 0044's, one level up (ADR 0072): a
// project whose configured schema_paths genuinely resolve to nothing structural
// — including a migrations directory that is genuinely empty of schema files —
// loses its db score instead of scoring 100. Losing a score for a schema nobody
// read is the correct direction; the note says exactly which paths and files,
// why, and what to do about it.
func wholeScanUnproductive(unproductivePaths, totalPaths int) bool {
	return unproductivePaths == totalPaths
}
