package sqlddl

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// This file is the reducer's answer to ALTER TABLE … DROP COLUMN (ADR 0096).
// The property it delivers, the same one ADR 0094 holds for a DROP of an index
// or a constraint: for every table that ends the replay with its structure
// proven, the indexes, primary key, uniques and foreign keys in the model are
// the ones the database would have after the up parts — including after a
// column was dropped. Wrongly removing an object is as bad as wrongly keeping
// one, so the reducer reproduces exactly what the dialect documents
// (Dialect.ColumnDrop) and, for every object it cannot decide about, marks the
// tables involved under db.ReasonColumnDropNotReproduced.
//
// Every place the model names a column is a holder this file reads:
//
//	db.Index.Columns         an index or a unique            (and indexRecord.unkept)
//	db.Table.PrimaryKey      the primary key                 (and tableNames.pkUnkept)
//	db.ForeignKey.Columns    a foreign key's own columns
//	fkRecord.ref             another table's foreign key that references the table
//	                         (db.ForeignKey.RefColumns is only its spelling)
//	db.Partitioning          the partitioning key and its verbatim declaration
//	tableNames.cols          the column itself, removed with it
//
// The model holds no CHECK, EXCLUDE or DEFAULT object, no view, trigger,
// generated column or statistics; what a DROP COLUMN does to those is not read
// (their recorded names, if any, stay).

// applyDropColumn reduces one ALTER TABLE `DROP [COLUMN] [IF EXISTS] <name>
// [CASCADE | RESTRICT]` action; act is the whole action, the text a mark
// carries. The words are read as tokens, so a bare column whose name only
// starts with the letters COLUMN is that column.
func (b *builder) applyDropColumn(t *db.Table, act string, pos db.Pos) partOutcome {
	rest := afterLeadingKeyword(act) // past DROP
	if leadingKeyword(rest) == "COLUMN" && afterLeadingKeyword(rest) != "" {
		rest = afterLeadingKeyword(rest)
	}
	if leadingKeyword(rest) == "IF" {
		if after := afterLeadingKeyword(rest); leadingKeyword(after) == "EXISTS" && afterLeadingKeyword(after) != "" {
			rest = afterLeadingKeyword(after)
		}
	}
	raw := rawTokenAt(rest, 0)
	cascade := containsWord(strings.ToUpper(rest[len(raw):]), "CASCADE")
	return b.dropColumn(t, parseIdent(raw), cascade, act, pos)
}

// droppedColumn is the column a DROP COLUMN names, as the holders are compared
// with it.
type droppedColumn struct {
	// id is the column's declared identifier when the table holds it, or the
	// statement's spelling when it does not.
	id ident
	// shown is the declared spelling the model stores for the column in every
	// holder that resolved to it (ADR 0095); empty when the table does not
	// hold the column.
	shown string
	// current is every column name the table holds before the drop: an entry
	// that is one of them names that column, never the dropped one.
	current map[string]bool
	rule    CaseRule
}

// entries reports whether a column list names the dropped column (hit) or may
// name it (doubt): an entry that is no column of the table — a spelling the
// reader could not resolve, or a key part it keeps verbatim such as MySQL's
// `name(10)` — and mentions the column's name.
func (d droppedColumn) entries(list []string) (hit, doubt bool) {
	for _, s := range list {
		switch {
		case d.shown != "" && s == d.shown:
			hit = true
		case d.current[s]:
		case mentionsName(s, d.id, d.rule):
			doubt = true
		}
	}
	return hit, doubt
}

// mentions reports whether text the reader did not keep may name the column.
// Only a column the table holds is looked for there: a DROP of a name the
// table does not hold changes nothing the database has.
func (d droppedColumn) mentions(text string) bool {
	return d.shown != "" && mentionsName(text, d.id, d.rule)
}

// fkAt points at one foreign key of one table.
type fkAt struct {
	t *db.Table
	i int
}

// dropColumn removes the column a DROP COLUMN names and does to the objects
// that hold it exactly what the dialect documents, or marks the tables
// involved. Everything is decided against the state just before the action,
// then applied. A name that may be one of several columns differing only in
// case removes none of them: the table is marked (ADR 0095).
//
// It returns partColumnDropApplied only when the drop changed an object besides
// the column and marked nothing; a drop of a column nothing holds returns
// partChanges, exactly as before ADR 0096, so a project that drops only such
// columns is reduced and traced as it always was.
func (b *builder) dropColumn(t *db.Table, name ident, cascade bool, act string, pos db.Pos) partOutcome {
	at, ambiguous := b.findColumn(t, name)
	if ambiguous {
		t.MarkUnproven(db.ReasonAmbiguousName, act, pos)
		return partChanges
	}
	n := b.namesOf(t)
	d := droppedColumn{id: name, current: map[string]bool{}, rule: b.dialect.IdentifierCase.Columns}
	if at >= 0 {
		d.id, d.shown = n.cols[at], n.cols[at].shown
	}
	for _, c := range t.Columns {
		d.current[c.Name] = true
	}
	rule := b.dialect.ColumnDrop

	var (
		markT     bool
		markAlso  []*db.Table
		removeIdx []int
		shorten   []int
		removePK  bool
		removeFKs []fkAt
	)

	// The table's indexes and uniques.
	for i, ix := range t.Indexes {
		hit, doubt := d.entries(ix.Columns)
		doubt = doubt || d.mentions(n.indexes[i].unkept)
		switch rule {
		case ColumnDropTakesDependents:
			if hit {
				removeIdx = append(removeIdx, i)
			} else if doubt {
				markT = true
			}
		case ColumnDropShortensPlainIndexes:
			plain := !ix.Unique && n.indexes[i].origin == originIndex
			if hit && plain {
				shorten = append(shorten, i)
			}
			if doubt || (hit && !plain) {
				markT = true
			}
		default:
			markT = markT || hit || doubt
		}
	}

	// The primary key.
	if len(t.PrimaryKey) > 0 {
		hit, doubt := d.entries(t.PrimaryKey)
		doubt = doubt || d.mentions(n.pkUnkept)
		if rule == ColumnDropTakesDependents && hit {
			removePK = true
		} else if hit || doubt {
			markT = true
		}
	}

	// The table's own foreign keys, by their local columns.
	takenWithTable := map[int]bool{}
	for i, fk := range t.ForeignKeys {
		hit, doubt := d.entries(fk.Columns)
		if rule == ColumnDropTakesDependents && hit {
			removeFKs = append(removeFKs, fkAt{t, i})
			takenWithTable[i] = true
		} else if hit || doubt {
			markT = true
		}
	}

	// Foreign keys anywhere — the table's own included — that reference the
	// column. PostgreSQL removes them only with CASCADE and refuses the
	// statement otherwise; MySQL and SQL Server refuse it.
	for _, key := range b.order {
		other := b.tables[key]
		if other == nil {
			continue
		}
		for i := range other.ForeignKeys {
			if other == t && takenWithTable[i] {
				continue
			}
			refers, doubt := b.referencesColumn(other, i, t, d)
			switch {
			case !refers && !doubt:
			case rule == ColumnDropTakesDependents && refers && !doubt && cascade:
				removeFKs = append(removeFKs, fkAt{other, i})
			default:
				markT = true
				if other != t && !containsTable(markAlso, other) {
					markAlso = append(markAlso, other)
				}
			}
		}
	}

	// The partitioning: every dialect refuses to drop a column of the
	// partitioning key, and a key the reader did not decompose is tested in
	// its verbatim declaration.
	if p := t.Partitioning; p.Declaration != "" || len(p.Key) > 0 {
		hit, doubt := d.entries(p.Key)
		markT = markT || hit || doubt || d.mentions(p.Declaration)
	}

	// Apply: the column first, then the objects, each through the removal path
	// a DROP of that object takes (drop.go), so its recorded name goes with it.
	if at >= 0 {
		b.removeColumn(t, n, d.shown)
	}
	changed := len(removeIdx) > 0 || len(shorten) > 0 || removePK || len(removeFKs) > 0
	b.shortenIndexes(t, n, shorten, d.shown, removeIdx)
	if removePK {
		b.removeConstraint(t, n, constraintRef{kind: 'p'})
	}
	sort.Slice(removeFKs, func(a, c int) bool { return removeFKs[a].i > removeFKs[c].i })
	for _, f := range removeFKs {
		b.removeConstraint(f.t, b.namesOf(f.t), constraintRef{kind: 'f', index: f.i})
	}

	if !markT {
		if changed {
			return partColumnDropApplied
		}
		return partChanges
	}
	t.MarkUnproven(db.ReasonColumnDropNotReproduced, act, pos)
	for _, o := range markAlso {
		o.MarkUnproven(db.ReasonColumnDropNotReproduced, act, pos)
	}
	return partChanges
}

// removeColumn removes the column the model shows as shown, every exact repeat
// of its declaration with it (as before ADR 0096).
func (b *builder) removeColumn(t *db.Table, n *tableNames, shown string) {
	keptCols, keptNames := t.Columns[:0], n.cols[:0]
	for i, c := range t.Columns {
		if n.cols[i].shown != shown {
			keptCols, keptNames = append(keptCols, c), append(keptNames, n.cols[i])
		}
	}
	t.Columns, n.cols = keptCols, keptNames
}

// shortenIndexes takes the dropped column out of each plain index in shorten
// (MySQL), removes an index left with no column, and removes every index in
// remove whole (PostgreSQL). Positions are taken from the highest down, so each
// removal leaves the others' positions valid.
func (b *builder) shortenIndexes(t *db.Table, n *tableNames, shorten []int, shown string, remove []int) {
	gone := map[int]bool{}
	for _, i := range remove {
		gone[i] = true
	}
	for _, i := range shorten {
		var kept []string
		for _, c := range t.Indexes[i].Columns {
			if c != shown {
				kept = append(kept, c)
			}
		}
		t.Indexes[i].Columns = kept
		if len(kept) == 0 {
			gone[i] = true
		}
	}
	for i := len(t.Indexes) - 1; i >= 0; i-- {
		if gone[i] {
			b.removeIndexAt(t, n, i)
		}
	}
}

// referencesColumn reports whether the foreign key i of other references the
// dropped column of t (refers), or may (doubt): its reference names t among
// tables it cannot be told from, or names a column codefit cannot attach to one
// of t's. A reference with no column list references t's primary key. The
// reference is resolved as it is at the end of the replay (ADR 0095), against
// the state just before the drop.
func (b *builder) referencesColumn(other *db.Table, i int, t *db.Table, d droppedColumn) (refers, doubt bool) {
	ref := b.namesOf(other).fks[i].ref
	if ref == nil {
		fk := other.ForeignKeys[i]
		if !asciiEqualFold(fk.RefTable, t.Name) {
			return false, false
		}
		list := fk.RefColumns
		if len(list) == 0 {
			list = t.PrimaryKey
		}
		hit, maybe := d.entries(list)
		if fk.RefTable != t.Name {
			return false, hit || maybe
		}
		return hit, maybe
	}
	l := b.lookupTable(ref.table)
	if l.t != t && !containsTable(l.ambiguous, t) {
		return false, false
	}
	if len(ref.cols) == 0 {
		refers, doubt = d.entries(t.PrimaryKey)
	} else {
		n := b.namesOf(t)
		for _, rc := range ref.cols {
			at, ambiguous := b.findColumn(t, rc)
			switch {
			case ambiguous:
				doubt = true
			case at >= 0:
				refers = refers || (d.shown != "" && n.cols[at].shown == d.shown)
			case mentionsName(rc.text, d.id, d.rule):
				doubt = true
			}
		}
	}
	if l.t != t {
		return false, refers || doubt
	}
	return refers, doubt
}

// mentionsName reports whether text — SQL the reader did not decompose — holds
// an identifier that names id under the dialect's column rule, a spelling that
// differs only in case where the rule leaves case to a setting included. A
// string literal is skipped (it names no column); a quoted identifier is read
// whole; a qualified name is read segment by segment.
func mentionsName(text string, id ident, rule CaseRule) bool {
	if !id.named() {
		return false
	}
	for i := 0; i < len(text); {
		switch text[i] {
		case '\'':
			i++
			for i < len(text) {
				if text[i] == '\'' {
					if i+1 < len(text) && text[i+1] == '\'' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			i++
		case '"':
			j := i + 1
			var sb strings.Builder
			for j < len(text) {
				if text[j] == '"' {
					if j+1 < len(text) && text[j+1] == '"' {
						sb.WriteByte('"')
						j += 2
						continue
					}
					break
				}
				sb.WriteByte(text[j])
				j++
			}
			tok := sb.String()
			if rule.match(ident{text: tok, quoted: true, shown: tok}, id) != noMatch {
				return true
			}
			i = j + 1
		default:
			r, size := utf8.DecodeRuneInString(text[i:])
			if !isIdentStart(r) {
				i += size
				continue
			}
			j := i + size
			for j < len(text) {
				r, size := utf8.DecodeRuneInString(text[j:])
				if !isIdentPart(r) {
					break
				}
				j += size
			}
			tok := text[i:j]
			if rule.match(ident{text: tok, shown: tok}, id) != noMatch {
				return true
			}
			i = j
		}
	}
	return false
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }

func isIdentPart(r rune) bool {
	return r == '_' || r == '$' || r == '#' || r == '@' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// afterColumnList returns the text of a key or index declaration after its
// column list — the part the model does not keep (an INCLUDE list, a predicate,
// index options) — or "" when the list cannot be read.
func afterColumnList(c string) string {
	i := strings.IndexByte(c, '(')
	if i < 0 {
		return ""
	}
	inner, innerStart, ok := balancedParen(c, i)
	if !ok || innerStart+len(inner)+1 > len(c) {
		return ""
	}
	return c[innerStart+len(inner)+1:]
}

// includeLists returns the column lists of the top-level `INCLUDE (…)` clauses
// of an inline column constraint's modifier tail — the one part of an inline
// PRIMARY KEY or UNIQUE the model does not keep that can name another column.
// The rest of the tail (a type, a default, a CHECK, a REFERENCES clause) is not
// part of the key's index, so it is not tested: the words PRIMARY KEY there
// would otherwise read as a mention of a column called key.
func includeLists(mods string) string {
	toks := topLevelTokens(mods)
	var out []string
	for i := 0; i+1 < len(toks); i++ {
		if !toks[i].word || toks[i].text != "INCLUDE" || toks[i+1].text != "(" {
			continue
		}
		if inner, _, ok := balancedParen(mods, toks[i+1].off); ok {
			out = append(out, inner)
		}
	}
	return strings.Join(out, ",")
}
