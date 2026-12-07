package sqlddl

import (
	"strings"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// This file is where the reader decides which object a name refers to (ADR
// 0095). Every site that compares a table, column, index or constraint name
// goes through it, so a reference written in another letter case is attached
// to the object the database would attach it to under the configured dialect
// (Dialect.IdentifierCase), and nowhere else is a name compared as a bare
// string.
//
// The property: for every table that ends the replay with its structure
// proven, each reference is attached to the object the database would attach
// it to. A case-only spelling never creates a second table; two objects the
// database keeps apart are never merged; when codefit cannot tell, every table
// that could be involved is marked under db.ReasonAmbiguousName.
//
// The model keeps every object under the spelling of its declaration — what a
// finding shows is what the developer wrote — and what it stores for a
// reference is the declared spelling of the object the reference resolved to,
// so the rules, which compare names as exact strings, keep working unchanged.

// ident is one identifier as a statement spells it. split() has already
// canonicalized every dialect's quoting to "...", doubling an embedded quote,
// so one quote style is enough here.
type ident struct {
	// text is the name's own characters: the last dotted segment (a dot inside
	// quotes belongs to the name), quotes removed, a doubled quote undoubled.
	text string
	// quoted reports that the last segment was written between quotes.
	quoted bool
	// shown is normalizeName of the same spelling — what the model has always
	// stored for it, kept byte-identical so nothing a project that spells
	// every name one way produces changes.
	shown string
}

// parseIdent reads one identifier in its source spelling (schema qualifiers
// and quotes included).
func parseIdent(raw string) ident {
	shown := normalizeName(raw)
	seg := lastIdentSegment(strings.TrimSpace(raw))
	if strings.HasPrefix(seg, `"`) {
		inner := strings.TrimSuffix(strings.TrimPrefix(seg, `"`), `"`)
		return ident{text: strings.ReplaceAll(inner, `""`, `"`), quoted: true, shown: shown}
	}
	return ident{text: strings.TrimSpace(seg), shown: shown}
}

// named reports whether the identifier names anything; the zero ident is "no
// name", exactly as the empty string was before.
func (id ident) named() bool { return id.shown != "" }

// lastIdentSegment returns the part of s after its last dot that is not inside
// a quoted identifier.
func lastIdentSegment(s string) string {
	start, inQuote := 0, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case '.':
			if !inQuote {
				start = i + 1
			}
		}
	}
	return s[start:]
}

// identsShown is the spelling the model has always stored for a list.
func identsShown(ids []ident) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.shown
	}
	return out
}

// asciiLower folds the ASCII letters of s to lower case and leaves every other
// byte as it is.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// asciiEqualFold reports whether a and b are equal when only ASCII letter case
// is ignored. strings.EqualFold is not used: it folds every Unicode letter,
// and no dialect here is known to do that for a name.
func asciiEqualFold(a, b string) bool {
	return len(a) == len(b) && asciiLower(a) == asciiLower(b)
}

// key is the form under which the rule makes two spellings one name, for the
// maps the reader keys by name. Under CaseBySetting it is the exact text: two
// declarations differing only in case are two objects (the database may keep
// them apart), and a reference that is not exact is resolved by lookup.
func (r CaseRule) key(id ident) string {
	switch r {
	case CaseFoldsUnquoted:
		if id.quoted {
			return id.text
		}
		return asciiLower(id.text)
	case CaseInsensitive:
		return asciiLower(id.text)
	}
	return id.text
}

// nameMatch is how one spelling relates to one recorded name.
type nameMatch int

const (
	// noMatch: the spelling cannot name the object.
	noMatch nameMatch = iota
	// sameName: under the dialect's rule the two spellings are one name.
	sameName
	// caseOnlyName: the spellings differ only in case and the rule leaves
	// that to a setting codefit does not read; the spelling may name it.
	caseOnlyName
)

// match compares a reference with a recorded name. An unnamed side never
// matches.
func (r CaseRule) match(ref, recorded ident) nameMatch {
	if !ref.named() || !recorded.named() {
		return noMatch
	}
	if r.key(ref) == r.key(recorded) {
		return sameName
	}
	if r == CaseBySetting && asciiEqualFold(ref.text, recorded.text) {
		return caseOnlyName
	}
	return noMatch
}

// collides reports whether two declarations of one kind, on one table, are a
// pair the model cannot hold as written: two spellings the rule makes one name
// (the database would have refused the second), or two distinct names the
// model would show identically (PostgreSQL's Email next to "Email"). An exact
// repeat collides with neither, and is reduced as it always was.
func (r CaseRule) collides(a, b ident) bool {
	if !a.named() || !b.named() {
		return false
	}
	same := r.key(a) == r.key(b)
	return same != (a.shown == b.shown)
}

// picks is what a spelling can name among several recorded objects — the one
// decision every lookup of this reader shares: a same-name match always wins;
// with none, the case-only candidates. One pick resolves; more than one is
// ambiguous, and the caller marks.
type picks[T any] struct {
	same, caseOnly []T
}

func (p *picks[T]) add(v T, m nameMatch) {
	switch m {
	case sameName:
		p.same = append(p.same, v)
	case caseOnlyName:
		p.caseOnly = append(p.caseOnly, v)
	}
}

func (p picks[T]) result() []T {
	if len(p.same) > 0 {
		return p.same
	}
	return p.caseOnly
}

// --- tables ------------------------------------------------------------------

// tableKey is the key of b.tables and b.order for a declared table name.
func (b *builder) tableKey(id ident) string { return b.dialect.IdentifierCase.Tables.key(id) }

// tableLookup is what a table reference names.
type tableLookup struct {
	// t is the one table it names, when there is exactly one.
	t *db.Table
	// ambiguous are the tables it may name when it cannot be told which.
	ambiguous []*db.Table
	// nonTable: it names a sequence or a view this parse read (ADR 0045).
	nonTable bool
}

// lookupTable resolves a table reference among the tables and the non-table
// relations (sequences, views) the replay holds, which share one namespace.
func (b *builder) lookupTable(id ident) tableLookup {
	if !id.named() {
		return tableLookup{}
	}
	rule := b.dialect.IdentifierCase.Tables
	key := rule.key(id)
	if t := b.tables[key]; t != nil {
		return tableLookup{t: t}
	}
	if b.nonTableRelations[key] {
		return tableLookup{nonTable: true}
	}
	if rule != CaseBySetting {
		return tableLookup{}
	}
	var tables []*db.Table
	for _, k := range b.order {
		if t := b.tables[k]; t != nil && asciiEqualFold(k, id.text) {
			tables = append(tables, t)
		}
	}
	nonTables := 0
	for k := range b.nonTableRelations {
		if b.tables[k] == nil && asciiEqualFold(k, id.text) {
			nonTables++
		}
	}
	switch {
	case len(tables) == 1 && nonTables == 0:
		return tableLookup{t: tables[0]}
	case len(tables) == 0 && nonTables > 0:
		return tableLookup{nonTable: true}
	case len(tables)+nonTables > 1 && len(tables) > 0:
		return tableLookup{ambiguous: tables}
	}
	return tableLookup{}
}

// markAmbiguous marks every table a statement may have meant.
func markAmbiguous(tables []*db.Table, text string, pos db.Pos) {
	for _, t := range tables {
		t.MarkUnproven(db.ReasonAmbiguousName, text, pos)
	}
}

// keyOf returns the key t is held under.
func (b *builder) keyOf(t *db.Table) string {
	for _, k := range b.order {
		if b.tables[k] == t {
			return k
		}
	}
	return ""
}

// identOf is the name t is held under, as an identifier whose key under the
// table rule is that same key.
func (b *builder) identOf(t *db.Table) ident {
	return ident{text: b.keyOf(t), quoted: true, shown: t.Name}
}

// --- columns -----------------------------------------------------------------

// findColumn returns the position in t.Columns of the column a spelling names
// (the first, when the table repeats one declaration exactly), or -1;
// ambiguous reports that it may name two or more differently spelled columns.
func (b *builder) findColumn(t *db.Table, id ident) (pos int, ambiguous bool) {
	rule := b.dialect.IdentifierCase.Columns
	cols := b.namesOf(t).cols
	var p picks[int]
	for i, c := range cols {
		p.add(i, rule.match(id, c))
	}
	r := p.result()
	if len(r) == 0 {
		return -1, false
	}
	for _, i := range r[1:] {
		if cols[i].shown != cols[r[0]].shown {
			return -1, true
		}
	}
	return r[0], false
}

// resolveColumns maps a column list onto t's declared columns: each spelling
// that names one column becomes that column's declared spelling, one that
// names none stays as written (as before), and one that may name several
// leaves its spelling and marks t and every table in also.
func (b *builder) resolveColumns(t *db.Table, ids []ident, text string, pos db.Pos, also ...*db.Table) []string {
	out := identsShown(ids)
	for i, id := range ids {
		at, ambiguous := b.findColumn(t, id)
		switch {
		case ambiguous:
			markAmbiguous(append([]*db.Table{t}, also...), text, pos)
		case at >= 0:
			out[i] = t.Columns[at].Name
		}
	}
	return out
}

// attachColumns resolves a column list of t and hands the result to set. Inside
// a CREATE TABLE body the columns a constraint names may be declared after it,
// so there the resolution waits until the body has been read.
func (b *builder) attachColumns(t *db.Table, ids []ident, text string, pos db.Pos, set func([]string)) {
	if len(ids) == 0 {
		return
	}
	resolve := func() { set(b.resolveColumns(t, ids, text, pos)) }
	if b.body == t {
		b.bodyPending = append(b.bodyPending, resolve)
		return
	}
	resolve()
}

// markColumnCollision marks t when the column being declared and one it
// already holds are a pair the model cannot hold as written (CaseRule.collides).
func (b *builder) markColumnCollision(t *db.Table, id ident, text string, pos db.Pos) {
	rule := b.dialect.IdentifierCase.Columns
	for _, c := range b.namesOf(t).cols {
		if rule.collides(id, c) {
			t.MarkUnproven(db.ReasonAmbiguousName, text, pos)
			return
		}
	}
}

// --- references resolved once the replay is over -------------------------------

// attachReferences maps every foreign key's referenced table and columns onto
// the declared objects, at the end of the replay: a foreign key may reference
// a table created later in the migrations.
func (b *builder) attachReferences() {
	for _, key := range b.order {
		t := b.tables[key]
		if t == nil {
			continue
		}
		n := b.namesOf(t)
		for i := range t.ForeignKeys {
			ref := n.fks[i].ref
			if ref == nil {
				continue
			}
			l := b.lookupTable(ref.table)
			switch {
			case len(l.ambiguous) > 0:
				markAmbiguous(append([]*db.Table{t}, l.ambiguous...), ref.text, ref.pos)
			case l.t != nil:
				t.ForeignKeys[i].RefTable = l.t.Name
				if len(ref.cols) > 0 {
					t.ForeignKeys[i].RefColumns = b.resolveColumns(l.t, ref.cols, ref.text, ref.pos, t)
				}
			}
		}
	}
}

// markSharedNames marks the tables the model would show under one name though
// they are distinct objects — PostgreSQL's unquoted Users (really users) next
// to a quoted "Users" — and every table holding a foreign key whose referenced
// name is one of them. They are kept apart, never merged; the rules look tables
// up by name, so none of them can be trusted to find the right one.
func (b *builder) markSharedNames() {
	byName := map[string][]*db.Table{}
	var names []string
	for _, key := range b.order {
		t := b.tables[key]
		if t == nil {
			continue
		}
		if _, seen := byName[t.Name]; !seen {
			names = append(names, t.Name)
		}
		byName[t.Name] = append(byName[t.Name], t)
	}
	shared := map[string]bool{}
	for _, name := range names {
		if ts := byName[name]; len(ts) > 1 {
			shared[name] = true
			for _, t := range ts {
				t.MarkUnproven(db.ReasonAmbiguousName, b.namesOf(t).decl, t.Pos)
			}
		}
	}
	if len(shared) == 0 {
		return
	}
	for _, key := range b.order {
		t := b.tables[key]
		if t == nil {
			continue
		}
		n := b.namesOf(t)
		for i, fk := range t.ForeignKeys {
			if !shared[fk.RefTable] {
				continue
			}
			text := n.decl
			if ref := n.fks[i].ref; ref != nil {
				text = ref.text
			}
			t.MarkUnproven(db.ReasonAmbiguousName, text, fk.Pos)
		}
	}
}
