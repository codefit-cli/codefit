package sqlddl

import (
	"regexp"
	"sort"
	"strings"

	"github.com/codefit-cli/codefit/internal/core/db"
)

// This file is the reducer's answer to a DROP of an index or a constraint
// (ADR 0094). The property it delivers: for every table that ends the replay
// with its structure proven, the indexes, primary key, uniques and foreign keys
// in the model are the ones the database would have after running the up parts.
// An ALTER TABLE ... DROP CONSTRAINT or a standalone DROP INDEX whose name
// resolves to exactly one recorded object removes exactly that object; any
// other such DROP it does not resolve (MySQL's ALTER TABLE forms always) marks
// the table or tables it can affect under db.ReasonUnresolvedDrop.
// Wrongly removing an object is as bad as wrongly keeping one, so nothing here
// ever removes on a guess.
//
// The neutral model stores no names for indexes, keys or foreign keys, and this
// task deliberately does not add any (the JSON every existing project produces
// stays byte-identical). The names live HERE, reducer-internally, in tableNames:
// parallel to the model's own slices, tied to the table object rather than to
// its name, and touched by exactly the sites that append to or remove from
// those slices.

// indexOrigin is how an entry of db.Table.Indexes was declared. It decides which
// DROP can name it: in PostgreSQL and T-SQL a CREATE INDEX is not a constraint
// (DROP CONSTRAINT cannot name it) and the index behind a UNIQUE constraint
// cannot be removed by DROP INDEX; in MySQL a unique index and a UNIQUE
// constraint are one object (Dialect.UniqueIndexIsConstraint).
type indexOrigin int

const (
	// originUnknown is an entry no recording site described — the safety net
	// of namesOf's padding. It is treated as BOTH kinds wherever that is the
	// cautious reading.
	originUnknown indexOrigin = iota
	// originIndex: CREATE [UNIQUE] INDEX, the MySQL KEY/INDEX/FULLTEXT/SPATIAL
	// body shorthand, a T-SQL columnstore index.
	originIndex
	// originConstraint: a UNIQUE constraint — inline, table-level, or added by
	// ALTER TABLE … ADD — including MySQL's UNIQUE KEY/INDEX body form.
	originConstraint
)

type indexRecord struct {
	name   ident // the zero ident when the source wrote none
	origin indexOrigin
	// unkept is the text of the declaration the model does not keep — what
	// follows the column list: a predicate, an INCLUDE list, storage options
	// (ADR 0096). A DROP COLUMN tests it for the column's name, so an index
	// whose discarded part names the dropped column never stays proven.
	unkept string
}

// fkRecord is the bookkeeping of one foreign key: its constraint name and,
// when the reader saw it, the reference as the source spelled it, which is
// mapped onto the declared table and columns once the replay is over (ADR
// 0095, attachReferences) — a foreign key may reference a table created later.
type fkRecord struct {
	name ident
	ref  *fkReference
}

// fkReference is a REFERENCES clause as written, with the text and position a
// mark carries.
type fkReference struct {
	table ident
	cols  []ident
	text  string
	pos   db.Pos
}

// tableNames is the name bookkeeping for one table. indexes and fks are
// PARALLEL to db.Table.Indexes and db.Table.ForeignKeys: entry i names object i.
// Every site that appends to those slices records the entry right after
// (recordIndex, recordFK); the only sites that remove from them are in this
// file and remove from both. namesOf re-checks the lengths on every read, so a
// future append site that forgets to record yields an unnamed entry — which can
// only make a later DROP fail to resolve and mark the table, never remove the
// wrong object.
type tableNames struct {
	indexes []indexRecord
	fks     []fkRecord
	// pk is the declared name of the primary-key constraint; unnamed when the
	// key was written without one (or there is none — len(t.PrimaryKey) tells).
	pk ident
	// pkUnkept is the primary key's declaration text the model does not keep
	// (an INCLUDE list, index options), like indexRecord.unkept.
	pkUnkept string
	// others are named constraints the model carries no object for: CHECK,
	// EXCLUDE, a named NOT NULL or DEFAULT. Dropping one changes nothing the
	// model holds, but it must RESOLVE, or a drop of a named CHECK would mark
	// its table for nothing.
	others []ident
	// cols is parallel to db.Table.Columns: each column as its declaration
	// spelled it, quoting included, so a later reference written in another
	// case is resolved under the dialect's rule (ADR 0095).
	cols []ident
	// decl is the statement that put the table in the model, the text a mark
	// on the table as a whole carries.
	decl string
}

// namesOf returns t's bookkeeping, aligned with t's current slices.
func (b *builder) namesOf(t *db.Table) *tableNames {
	n := b.names[t]
	if n == nil {
		n = &tableNames{}
		b.names[t] = n
	}
	if len(n.indexes) > len(t.Indexes) {
		// Cannot happen through this file; if it ever does, no entry can be
		// trusted to name the object at its position. Forget them all: a
		// forgotten name makes a later DROP unresolved, which marks.
		n.indexes = nil
	}
	for len(n.indexes) < len(t.Indexes) {
		n.indexes = append(n.indexes, indexRecord{origin: originUnknown})
	}
	if len(n.fks) > len(t.ForeignKeys) {
		n.fks = nil
	}
	for len(n.fks) < len(t.ForeignKeys) {
		n.fks = append(n.fks, fkRecord{})
	}
	if len(n.cols) > len(t.Columns) {
		n.cols = nil
	}
	for len(n.cols) < len(t.Columns) {
		// A column no recording site described is read as its shown name,
		// unquoted — the spelling the model holds for it.
		name := t.Columns[len(n.cols)].Name
		n.cols = append(n.cols, ident{text: name, shown: name})
	}
	return n
}

// recordIndex names the index just appended to t.Indexes. Where the dialect's
// rule makes two index names one regardless of a setting (PostgreSQL, MySQL),
// a name that is one already held on t spelled in another case is an index the
// database would have refused: the model holds one index too many, so t is
// marked (ADR 0095).
func (b *builder) recordIndex(t *db.Table, name ident, origin indexOrigin, unkept, text string, pos db.Pos) {
	n := b.namesOf(t)
	if rule := b.dialect.IdentifierCase.Indexes; rule != CaseBySetting {
		for _, r := range n.indexes[:len(n.indexes)-1] {
			if rule.collides(name, r.name) && rule.key(name) == rule.key(r.name) {
				t.MarkUnproven(db.ReasonAmbiguousName, text, pos)
				break
			}
		}
	}
	n.indexes[len(n.indexes)-1] = indexRecord{name: name, origin: origin, unkept: unkept}
}

// recordFK names the foreign key just appended to t.ForeignKeys and keeps its
// reference as written (nil when there is none to resolve).
func (b *builder) recordFK(t *db.Table, name ident, ref *fkReference) {
	n := b.namesOf(t)
	n.fks[len(n.fks)-1] = fkRecord{name: name, ref: ref}
}

// recordPK names the primary key t was just given (unnamed for an unnamed one)
// and keeps the part of its declaration the model does not keep.
func (b *builder) recordPK(t *db.Table, name ident, unkept string) {
	n := b.namesOf(t)
	n.pk, n.pkUnkept = name, unkept
}

// recordOther names a constraint the model carries no object for.
func (b *builder) recordOther(t *db.Table, name ident) {
	if !name.named() {
		return
	}
	n := b.namesOf(t)
	n.others = append(n.others, name)
}

// forgetAllNames turns every recorded name into "no recorded name". It is the
// sound answer to a rename codefit does not decompose (T-SQL's sp_rename): an
// object whose name may have changed can no longer be resolved by name, so a
// later DROP of it marks its table instead of removing something on a guess.
func (b *builder) forgetAllNames() {
	for _, n := range b.names {
		b.forgetTableNames(n)
	}
}

// constraintKindKeywords are the words that open a table constraint body. Right
// after CONSTRAINT, UNQUOTED, one of them is not a name: MySQL and MariaDB let
// the symbol be omitted (`ADD CONSTRAINT UNIQUE KEY (c)`, `CONSTRAINT CHECK
// (…)`), and each of them is a reserved word in PostgreSQL, MySQL and SQL
// Server, so unquoted it cannot be a name in any of them. A quoted identifier
// spelled like one is a real name; a name that only starts with one
// (unique_email, check1) is a name (ADR 0098).
var constraintKindKeywords = map[string]bool{"PRIMARY": true, "UNIQUE": true, "FOREIGN": true, "CHECK": true}

// columnConstraintKindKeywords are the words that may open a COLUMN constraint
// after a bare CONSTRAINT in the grammars the column reader handles: the table
// kinds above, plus PostgreSQL's and SQL Server's REFERENCES, NOT NULL, NULL
// and DEFAULT. All of them are reserved words in the three dialects, so
// unquoted right after CONSTRAINT none of them is a name. GENERATED is left
// out on purpose: it is not reserved in PostgreSQL, so `CONSTRAINT generated
// CHECK (…)` names a constraint there.
var columnConstraintKindKeywords = func() map[string]bool {
	out := map[string]bool{"REFERENCES": true, "NOT": true, "NULL": true, "DEFAULT": true}
	for kw := range constraintKindKeywords {
		out[kw] = true
	}
	return out
}()

// afterConstraintWord reports whether s, past leading whitespace, starts with
// the word CONSTRAINT followed by whitespace of any kind, a carriage return
// included, and returns what follows it, trimmed. The leading-keyword scans of
// this package (leadingKeyword, firstToken) break on a space, a tab, a line
// feed or '(' but not on a carriage return: in a file with CRLF or CR line
// endings, `CONSTRAINT\r\n  PRIMARY KEY (id)` leads with the word
// "CONSTRAINT\r" for them, which nothing matches. The nameless form is
// recognized through this check instead, so its line break does not decide
// how it is read (ADR 0098).
func afterConstraintWord(s string) (string, bool) {
	s = strings.TrimSpace(s)
	const word = "CONSTRAINT"
	if len(s) <= len(word) || !strings.EqualFold(s[:len(word)], word) {
		return "", false
	}
	switch s[len(word)] {
	case ' ', '\t', '\n', '\r':
		return strings.TrimSpace(s[len(word):]), true
	}
	return "", false
}

// leadingNamelessConstraint reports whether item is the table-level nameless
// form `CONSTRAINT <kind> …`, whatever whitespace separates the two words, and
// returns its bare twin: the item from the kind keyword on, the same text
// without the word CONSTRAINT. The callers reduce the bare twin as they reduce
// it when it is written that way, so the nameless form gets the bare form's
// model, marks, census and recorded names by construction (ADR 0098). The one
// exception is a malformed CREATE TABLE body item, PRIMARY or FOREIGN with no
// KEY after it, which marks instead of becoming a column (see applyTableItem).
//
// The dispatchers call it BEFORE they switch on leadingKeyword (see
// afterConstraintWord). Only the nameless form is recognized here; every other
// item, a named constraint after a carriage return included, still goes
// through the dispatch it went through before.
func leadingNamelessConstraint(item string) (string, bool) {
	rest, ok := afterConstraintWord(item)
	if !ok || !constraintKindKeywords[strings.ToUpper(rawTokenAt(rest, 0))] {
		return "", false
	}
	return rest, true
}

// startsNamelessColumnConstraint reports whether s is the column-level
// nameless form `CONSTRAINT <keyword> …`, whatever whitespace separates the
// two words. splitTypeAndMods ends a column's type there, as it ends the bare
// twin's type at the keyword; without it the word "CONSTRAINT\r" was read
// into the type.
func startsNamelessColumnConstraint(s string) bool {
	rest, ok := afterConstraintWord(s)
	return ok && columnConstraintKindKeywords[strings.ToUpper(rawTokenAt(rest, 0))]
}

// constraintName splits a named "CONSTRAINT <name> <body>" item into its
// normalized name and its body. The body is exactly what stripConstraintName
// returns. The symbol-less form never reaches it: its callers route that form
// to its bare twin first (leadingNamelessConstraint).
func constraintName(item string) (name ident, body string) {
	rest := strings.TrimSpace(strings.TrimSpace(item)[len("CONSTRAINT"):])
	return parseIdent(rawTokenAt(rest, 0)), stripConstraintName(item)
}

// applyConstraintItem reduces a named "CONSTRAINT <name> <body>" item of a
// CREATE TABLE body or of an ALTER TABLE … ADD: the body as any constraint
// body, recorded under the name (ADR 0094).
func (b *builder) applyConstraintItem(t *db.Table, item string, pos db.Pos) {
	name, body := constraintName(item)
	b.applyTableConstraint(t, body, name, pos)
}

// rawTokenAt returns the identifier that starts at s[off] in its source
// spelling, every dotted segment included: each segment is a whole "..."-quoted
// identifier (split() canonicalizes every dialect's quoting to that form,
// doubling an embedded quote) or a bare word up to the next table-item token
// break.
func rawTokenAt(s string, off int) string {
	j := off
	for j < len(s) {
		if s[j] == '"' {
			k := j + 1
			for k < len(s) {
				if s[k] == '"' {
					if k+1 < len(s) && s[k+1] == '"' {
						k += 2
						continue
					}
					break
				}
				k++
			}
			if k >= len(s) {
				return s[off:]
			}
			j = k + 1
		} else {
			for j < len(s) && s[j] != '.' && !isTableItemTokenBreak(s[j]) {
				j++
			}
		}
		if j < len(s) && s[j] == '.' {
			j++
			continue
		}
		break
	}
	return s[off:j]
}

// identTokens splits s into whitespace-separated tokens, keeping a quoted
// identifier whole even when it contains a space.
func identTokens(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			i++
			continue
		}
		tok := rawTokenAt(s, i)
		if tok == "" {
			// A token break that is not whitespace (a comma, a parenthesis):
			// keep it as its own token so the caller sees the shape.
			tok = s[i : i+1]
		}
		out = append(out, tok)
		i += len(tok)
	}
	return out
}

// afterLeadingKeyword returns s past its leading keyword (the token
// leadingKeyword reads), trimmed — measured on the SOURCE bytes, so the cut is
// right even where upper-casing would change a token's byte length.
func afterLeadingKeyword(s string) string {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '(' {
		i++
	}
	return strings.TrimSpace(s[i:])
}

// shorthandIndexName reads the index name of a MySQL/T-SQL body shorthand —
// `KEY <name> (…)`, `INDEX <name> …`, `UNIQUE [KEY|INDEX] <name> (…)`,
// `FULLTEXT|SPATIAL [KEY|INDEX] <name> (…)` — or "" when the form writes none.
// A word the grammar puts there instead of a name (USING, CLUSTERED, …) is not
// a name.
func shorthandIndexName(c string) ident {
	toks := topLevelTokens(c)
	i := 0
	for i < len(toks) && toks[i].word {
		switch toks[i].text {
		case "UNIQUE", "FULLTEXT", "SPATIAL", "KEY", "INDEX":
			i++
			continue
		}
		break
	}
	if i == 0 || i >= len(toks) || toks[i].text == "(" {
		return ident{}
	}
	if toks[i].word && (reservedHeadContinuation[toks[i].text] || toks[i].text == "USING") {
		return ident{}
	}
	return parseIdent(rawTokenAt(c, toks[i].off))
}

// bodyIndexName is the name an index-shaped constraint body records: the
// CONSTRAINT name, the shorthand's own index name, or — when the source writes
// both and they differ, where MySQL's choice between them is not one codefit
// models — no name at all, so a later DROP of either marks instead of guessing.
// Two spellings the dialect makes one index name do not differ.
func (b *builder) bodyIndexName(constraint ident, body string) ident {
	short := shorthandIndexName(body)
	switch {
	case !constraint.named():
		return short
	case !short.named() || b.dialect.IdentifierCase.Indexes.match(short, constraint) == sameName:
		return constraint
	}
	return ident{}
}

// inlineConstraintNames reads the `CONSTRAINT <name> <kind>` clauses of a
// column definition's modifier tail, at top level only (a CONSTRAINT keyword
// inside a string, a quoted identifier or a parenthesized expression is data).
// Each name is attributed to the object the keyword after it declares. A
// `CONSTRAINT <kind>` clause with no name (MySQL's `c INT CONSTRAINT CHECK
// (…)`) records nothing, exactly as its bare twin `c INT CHECK (…)`: the kind
// keyword is never a name (ADR 0098).
type inlineNames struct {
	pk, unique, fk ident
	others         []ident
}

func inlineConstraintNames(mods string) inlineNames {
	var out inlineNames
	toks := topLevelTokens(mods)
	for i := 0; i+2 < len(toks); i++ {
		if !toks[i].word || toks[i].text != "CONSTRAINT" {
			continue
		}
		if toks[i+1].word && columnConstraintKindKeywords[toks[i+1].text] {
			continue
		}
		name := parseIdent(rawTokenAt(mods, toks[i+1].off))
		switch toks[i+2].text {
		case "PRIMARY":
			if !out.pk.named() {
				out.pk = name
			}
		case "UNIQUE":
			if !out.unique.named() {
				out.unique = name
			}
		case "REFERENCES", "FOREIGN":
			if !out.fk.named() {
				out.fk = name
			}
		default:
			out.others = append(out.others, name)
		}
	}
	return out
}

// partOutcome is what one comma-separated part of an ALTER TABLE did, for the
// statement census (ADR 0068): applyAlterTable accounts the statement only when
// every part is explained, and names the outcome after the parts.
type partOutcome int

const (
	// partChanges: the part contributed to the model, or could not be
	// explained — either way it is not a positive no-op.
	partChanges partOutcome = iota
	// partAlreadySatisfied: an idempotent re-declaration.
	partAlreadySatisfied
	// partDropResolved: a DROP of an index or a constraint resolved exactly
	// (or proved to refer to nothing).
	partDropResolved
	// partColumnDropApplied: a DROP COLUMN whose effect on the indexes, keys
	// and foreign keys holding the column was reproduced exactly (ADR 0096).
	partColumnDropApplied
)

// isIndexOrConstraintDrop reports whether rest — the text after an ALTER TABLE
// action's DROP verb — is routed by keyword to this file rather than to the
// column drop. A keyword is only a keyword when the grammar's next token is
// there: PostgreSQL accepts a bare column named index or key (`DROP key`), so
// INDEX/KEY need a following name, and PRIMARY/FOREIGN need KEY. A quoted
// identifier never matches, because leadingKeyword keeps its quote.
func (b *builder) isIndexOrConstraintDrop(rest string) bool {
	kw := leadingKeyword(rest)
	next, _ := firstToken(afterLeadingKeyword(rest))
	nextUp := strings.ToUpper(next)
	switch kw {
	case "CONSTRAINT":
		return true
	case "PRIMARY", "FOREIGN":
		return nextUp == "KEY" || strings.HasPrefix(nextUp, "KEY(")
	case "INDEX", "KEY", "CHECK":
		return next != "" && nextUp != "CASCADE" && nextUp != "RESTRICT"
	case "COLUMN":
		return false
	case "PERIOD":
		// T-SQL's third DROP alternative, PERIOD FOR SYSTEM_TIME, removes a
		// system-time period: no index, no constraint. A bare `DROP period`
		// with nothing after it is still a constraint of that name.
		if nextUp == "FOR" {
			return false
		}
	}
	// T-SQL: `DROP <name>` with no COLUMN keyword names a CONSTRAINT.
	return b.dialect.BareAlterDropIsConstraint && kw != ""
}

// isPeriodForSystemTime reports whether an ALTER TABLE part (after its DROP
// verb, if any) is T-SQL's `PERIOD FOR SYSTEM_TIME` — an item of a DROP list
// that names no index and no constraint.
func isPeriodForSystemTime(part string) bool {
	toks := identTokens(strings.TrimRight(strings.TrimSpace(part), ";"))
	return len(toks) == 3 && strings.EqualFold(toks[0], "PERIOD") &&
		strings.EqualFold(toks[1], "FOR") && strings.EqualFold(toks[2], "SYSTEM_TIME")
}

// applyAlterDrop reduces one ALTER TABLE `DROP …` action already known to name
// an index or a constraint (isIndexOrConstraintDrop). rest is the text after
// DROP; act is the whole action, the text a mark carries.
func (b *builder) applyAlterDrop(t *db.Table, rest, act string, pos db.Pos) partOutcome {
	b.markRenamedAway(b.identOf(t), act, pos)
	kw := leadingKeyword(rest)
	switch kw {
	case "CONSTRAINT":
		return b.dropConstraint(t, afterLeadingKeyword(rest), act, pos)
	case "PRIMARY", "FOREIGN", "INDEX", "KEY":
		// MySQL's own ALTER TABLE forms. No project in the census uses them,
		// so they get the simple, safe treatment: the table is marked and
		// the statement declared. Resolving them by name is not in scope.
		t.MarkUnproven(db.ReasonUnresolvedDrop, act, pos)
		return partChanges
	case "CHECK":
		// MySQL's DROP CHECK removes a CHECK constraint and refuses anything
		// else. The model carries no CHECK, so nothing it holds can change.
		b.removeOther(t, parseIdent(rawTokenAt(afterLeadingKeyword(rest), 0)))
		return partDropResolved
	}
	// T-SQL bare `DROP [IF EXISTS] <name>`: a constraint (BareAlterDropIsConstraint).
	return b.dropConstraint(t, rest, act, pos)
}

// isDropConstraintListContinuation reports whether an ALTER TABLE part is a
// further name of a T-SQL DROP [CONSTRAINT] list: a bare name, optionally after
// IF EXISTS. Anything else — a verb, COLUMN, a WITH option — is not.
func isDropConstraintListContinuation(act string) bool {
	toks := identTokens(strings.TrimRight(strings.TrimSpace(act), ";"))
	switch {
	case len(toks) == 1:
		return reBareName.MatchString(toks[0])
	case len(toks) == 3 && strings.EqualFold(toks[0], "IF") && strings.EqualFold(toks[1], "EXISTS"):
		return reBareName.MatchString(toks[2])
	}
	return false
}

// reBareName is one identifier, possibly quoted and dotted — never a keyword
// followed by more text, which identTokens would have split off.
var reBareName = regexp.MustCompile(`^(?:"(?:[^"]|"")*"|[\pL_#@][\pL\pN_#@$]*)(?:\.(?:"(?:[^"]|"")*"|[\pL_#@][\pL\pN_#@$]*))*$`)

// constraintRef points at one recorded constraint of a table.
type constraintRef struct {
	kind  byte // 'p' primary key, 'i' index-backed unique, 'f' foreign key, 'o' other
	index int
}

// constraintsNamed returns the recorded constraints of t a DROP or a RENAME
// CONSTRAINT of name can mean, under the dialect's case rule (ADR 0095): every
// constraint the spelling names, or — when it names none and the rule leaves
// case to a setting — every one it names only in another case. One resolves;
// more is ambiguous. A CREATE INDEX entry is a constraint only where the
// dialect makes a unique index one (MySQL), and an index-backed entry is
// compared as the index name it is.
func (b *builder) constraintsNamed(t *db.Table, n *tableNames, name ident) []constraintRef {
	ic := b.dialect.IdentifierCase
	var p picks[constraintRef]
	if len(t.PrimaryKey) > 0 {
		p.add(constraintRef{kind: 'p'}, ic.Constraints.match(name, n.pk))
	}
	for i, r := range n.indexes {
		if r.origin == originConstraint || (b.dialect.UniqueIndexIsConstraint && t.Indexes[i].Unique) {
			p.add(constraintRef{kind: 'i', index: i}, ic.Indexes.match(name, r.name))
		}
	}
	for i, fk := range n.fks {
		p.add(constraintRef{kind: 'f', index: i}, ic.Constraints.match(name, fk.name))
	}
	for i, o := range n.others {
		p.add(constraintRef{kind: 'o', index: i}, ic.Constraints.match(name, o))
	}
	return p.result()
}

// unnamedConstraintCouldBe reports whether t holds a constraint written WITHOUT
// a name — so the database generated one codefit does not derive — that a DROP
// CONSTRAINT of name could be naming. Only objects the model carries count: an
// unnamed CHECK or NOT NULL could also carry the name, but removing one changes
// nothing the model holds.
//
// One inference narrows it, and it holds in all three dialects: when an INDEX
// of t already carries name, no index-backed constraint of t (its primary key,
// a unique) can carry it too — the constraint's own index would need the same
// name on the same table. A foreign key is not index-backed, so an unnamed one
// keeps the answer true regardless.
//
// A constraint written with no name after CONSTRAINT is reduced as its bare
// twin (ADR 0098), so it is one of the unnamed objects counted here.
func (b *builder) unnamedConstraintCouldBe(t *db.Table, n *tableNames, name ident) bool {
	for _, fk := range n.fks {
		if !fk.name.named() {
			return true
		}
	}
	for _, r := range n.indexes {
		if b.dialect.IdentifierCase.Indexes.match(name, r.name) == sameName {
			return false
		}
	}
	if len(t.PrimaryKey) > 0 && !n.pk.named() {
		return true
	}
	for i, r := range n.indexes {
		if r.name.named() || !t.Indexes[i].Unique {
			continue
		}
		if r.origin != originIndex || b.dialect.UniqueIndexIsConstraint {
			return true
		}
	}
	return false
}

// dropConstraint resolves `[IF EXISTS] <name> [CASCADE|RESTRICT]` against t's
// recorded constraints in the state just before the statement.
func (b *builder) dropConstraint(t *db.Table, rest, act string, pos db.Pos) partOutcome {
	rest = strings.TrimSpace(rest)
	ifExists := false
	if trimmed := trimPrefixFold(rest, "IF EXISTS"); trimmed != rest {
		ifExists, rest = true, trimmed
	}
	raw := rawTokenAt(rest, 0)
	name := parseIdent(raw)
	cascade := containsWord(strings.ToUpper(rest[len(raw):]), "CASCADE")
	n := b.namesOf(t)
	refs := b.constraintsNamed(t, n, name)
	switch {
	case len(refs) == 1:
		keyBacked := refs[0].kind == 'p' || refs[0].kind == 'i'
		b.removeConstraint(t, n, refs[0])
		if cascade && keyBacked {
			b.markReferencing(t, act, pos)
		}
		return partDropResolved
	case len(refs) == 0 && ifExists && name.named() && !b.unnamedConstraintCouldBe(t, n, name):
		// Provably refers to nothing: no recorded constraint has the name —
		// not under the dialect's case rule, not as a setting-dependent
		// case-only candidate — and nothing unnamed the model carries could
		// have it.
		return partDropResolved
	}
	t.MarkUnproven(db.ReasonUnresolvedDrop, act, pos)
	if cascade {
		b.markReferencing(t, act, pos)
	}
	return partChanges
}

func (b *builder) removeConstraint(t *db.Table, n *tableNames, ref constraintRef) {
	switch ref.kind {
	case 'p':
		t.PrimaryKey = nil
		n.pk, n.pkUnkept = ident{}, ""
	case 'i':
		b.removeIndexAt(t, n, ref.index)
	case 'f':
		t.ForeignKeys = append(append([]db.ForeignKey(nil), t.ForeignKeys[:ref.index]...), t.ForeignKeys[ref.index+1:]...)
		n.fks = append(append([]fkRecord(nil), n.fks[:ref.index]...), n.fks[ref.index+1:]...)
	case 'o':
		n.others = append(append([]ident(nil), n.others[:ref.index]...), n.others[ref.index+1:]...)
	}
}

// removeOther forgets the named CHECK (or other model-less constraint) a MySQL
// DROP CHECK names, when the name picks exactly one.
func (b *builder) removeOther(t *db.Table, name ident) {
	n := b.namesOf(t)
	var p picks[int]
	for i, o := range n.others {
		p.add(i, b.dialect.IdentifierCase.Constraints.match(name, o))
	}
	if r := p.result(); len(r) == 1 {
		b.removeConstraint(t, n, constraintRef{kind: 'o', index: r[0]})
	}
}

// indexKey is the key of b.seenIndex for an index name.
func (b *builder) indexKey(name ident) string { return b.dialect.IdentifierCase.Indexes.key(name) }

func (b *builder) removeIndexAt(t *db.Table, n *tableNames, i int) {
	if name := n.indexes[i].name; name.named() {
		// A CREATE INDEX IF NOT EXISTS of this name after the drop is a real
		// re-creation, not the idempotent repeat seenIndex exists to skip.
		delete(b.seenIndex, b.indexKey(name))
	}
	t.Indexes = append(append([]db.Index(nil), t.Indexes[:i]...), t.Indexes[i+1:]...)
	n.indexes = append(append([]indexRecord(nil), n.indexes[:i]...), n.indexes[i+1:]...)
}

// markReferencing marks every table holding a foreign key that references t.
// A CASCADE drop of a key removes those foreign keys in the database; the
// reducer does not decide which key each one depends on, so it marks rather
// than guesses (S5 point 3: "removed exactly, or the tables marked").
//
// Whether a foreign key references t is decided by the same lookup a reference
// gets at the end of the replay (ADR 0095): one that may name t among others
// references it as far as a mark is concerned.
func (b *builder) markReferencing(t *db.Table, act string, pos db.Pos) {
	for _, key := range b.order {
		other := b.tables[key]
		if other == nil {
			continue
		}
		n := b.namesOf(other)
		for i, fk := range other.ForeignKeys {
			refers := fk.RefTable == t.Name
			if ref := n.fks[i].ref; ref != nil {
				l := b.lookupTable(ref.table)
				refers = l.t == t || containsTable(l.ambiguous, t)
			}
			if refers {
				other.MarkUnproven(db.ReasonUnresolvedDrop, act, pos)
				break
			}
		}
	}
}

// --- standalone DROP INDEX -------------------------------------------------

// reDropIndex recognizes a standalone DROP INDEX in all three dialects and
// captures everything after the optional CONCURRENTLY (PostgreSQL) and
// IF EXISTS (PostgreSQL, T-SQL):
//
//	PostgreSQL  DROP INDEX [CONCURRENTLY] [IF EXISTS] name [, …] [CASCADE|RESTRICT]
//	MySQL       DROP INDEX name ON tbl [ALGORITHM …] [LOCK …]
//	T-SQL       DROP INDEX [IF EXISTS] name ON tbl [WITH (…)] [, …]  |  tbl.name [, …]
var reDropIndex = regexp.MustCompile(`(?is)^drop\s+index\s+(?:concurrently\s+)?(if\s+exists\s+)?(.*)$`)

// applyDropIndex reduces a standalone DROP INDEX statement, one listed name at
// a time, and accounts the statement only when every name resolved.
func (b *builder) applyDropIndex(file string, st stmt) {
	m := reDropIndex.FindStringSubmatch(st.text)
	pos := db.Pos{File: file, Line: st.line}
	rest := strings.TrimRight(strings.TrimSpace(m[2]), "; \t\r\n")
	cascade := false
	if i := strings.LastIndexAny(rest, " \t\r\n"); i >= 0 {
		if last := strings.ToUpper(rest[i+1:]); last == "CASCADE" || last == "RESTRICT" {
			cascade = last == "CASCADE"
			rest = strings.TrimSpace(rest[:i])
		}
	}
	allResolved := true
	for _, p := range splitTopLevelParts(rest) {
		item := strings.TrimSpace(p.text)
		raw := rawTokenAt(item, 0)
		var table ident
		if tail := strings.TrimSpace(item[len(raw):]); leadingKeyword(tail) == "ON" {
			table = parseIdent(rawTokenAt(afterLeadingKeyword(tail), 0))
		} else if b.dialect.IndexNamesArePerTable {
			// T-SQL's backward-compatible `[owner.]table.index`: the segment
			// before the index name is its TABLE, never its schema.
			table = parseIdent(qualifierOf(raw))
		}
		if !b.dropOneIndex(parseIdent(raw), table, cascade, st.text, pos) {
			allResolved = false
		}
	}
	if allResolved {
		b.account(file, db.OutcomeDropResolved)
	}
}

// qualifierOf returns the spelling before the last dot of a dotted identifier
// (whose own last segment is then the qualifier), or "" when there is none.
func qualifierOf(raw string) string {
	i := strings.LastIndexByte(raw, '.')
	if i <= 0 {
		return ""
	}
	return raw[:i]
}

type indexRef struct {
	t *db.Table
	i int
}

// dropOneIndex resolves one index name and reports whether it was resolved.
// table is the table the statement names, or unnamed when it names none (only
// PostgreSQL's grammar allows that). Both are resolved under the dialect's
// case rule (ADR 0095).
func (b *builder) dropOneIndex(name, table ident, cascade bool, text string, pos db.Pos) bool {
	var scope []*db.Table
	if table.named() {
		b.markRenamedAway(table, text, pos)
		l := b.lookupTable(table)
		switch {
		case len(l.ambiguous) > 0:
			// The table it names cannot be told among tables differing only in
			// case: every one of them may lose the index.
			markAmbiguous(l.ambiguous, text, pos)
			return false
		case l.t == nil:
			// The statement names a table the model does not hold, so no
			// table of the model can hold this index under that name.
			// Declared, never materialized: a DROP declares no table.
			b.unreduced = append(b.unreduced, db.Unreduced{Text: text, Pos: pos})
			return false
		}
		scope = []*db.Table{l.t}
	} else {
		for _, tn := range b.order {
			if t := b.tables[tn]; t != nil {
				scope = append(scope, t)
			}
		}
	}
	var p picks[indexRef]
	for _, t := range scope {
		for i, r := range b.namesOf(t).indexes {
			if b.droppableAsIndex(r) {
				p.add(indexRef{t, i}, b.dialect.IdentifierCase.Indexes.match(name, r.name))
			}
		}
	}
	hits := p.result()
	if len(hits) == 1 {
		h := hits[0]
		unique := h.t.Indexes[h.i].Unique
		b.removeIndexAt(h.t, b.namesOf(h.t), h.i)
		if cascade && unique {
			b.markReferencing(h.t, text, pos)
		}
		return true
	}
	var marked []*db.Table
	switch {
	case len(hits) > 1:
		// Two indexes the name can mean — two tables holding it (schema
		// qualifiers collapse in the model), or two the dialect's case rule
		// cannot tell apart: which one is meant cannot be told.
		for _, h := range hits {
			marked = append(marked, h.t)
		}
	case table.named():
		marked = scope
	default:
		// No table named and no recorded name: it can only be an index the
		// reader holds without a recorded name. Every table holding one is
		// marked; when none does, the model cannot be wrong about it.
		for _, t := range scope {
			if b.holdsUnnamedDroppableIndex(t) {
				marked = append(marked, t)
			}
		}
	}
	if len(marked) == 0 {
		b.unreduced = append(b.unreduced, db.Unreduced{Text: text, Pos: pos})
		return false
	}
	for _, t := range marked {
		t.MarkUnproven(db.ReasonUnresolvedDrop, text, pos)
		if cascade {
			b.markReferencing(t, text, pos)
		}
	}
	return false
}

func containsTable(ts []*db.Table, t *db.Table) bool {
	for _, x := range ts {
		if x == t {
			return true
		}
	}
	return false
}

// droppableAsIndex reports whether a DROP INDEX can remove the entry r records.
// Where indexes and constraints are separate (PostgreSQL, T-SQL) the index
// behind a UNIQUE constraint cannot be dropped as an index — both refuse the
// statement — so only a CREATE INDEX entry counts; in MySQL every entry does.
func (b *builder) droppableAsIndex(r indexRecord) bool {
	return r.origin != originConstraint || b.dialect.UniqueIndexIsConstraint
}

// holdsUnnamedDroppableIndex reports whether t holds an index without a
// recorded name that a DROP INDEX could remove.
func (b *builder) holdsUnnamedDroppableIndex(t *db.Table) bool {
	n := b.namesOf(t)
	for _, r := range n.indexes {
		if !r.name.named() && b.droppableAsIndex(r) {
			return true
		}
	}
	return false
}

// --- renames ---------------------------------------------------------------

// reAlterIndexRename recognizes PostgreSQL's ALTER INDEX … RENAME TO.
var reAlterIndexRename = regexp.MustCompile(`(?is)^alter\s+index\s+(?:if\s+exists\s+)?("?[\w".]+"?)\s+rename\s+to\s+("?[\w".]+"?)\s*;?\s*$`)

// reAlterIndexRenameHead is the broader net under reAlterIndexRename: any
// ALTER INDEX that renames something. One the precise form cannot read forgets
// every recorded name instead of leaving one on the wrong object.
var reAlterIndexRenameHead = regexp.MustCompile(`(?is)^alter\s+index\b.*\brename\b`)

// reRenameTable recognizes MySQL's standalone RENAME TABLE a TO b [, c TO d].
var reRenameTable = regexp.MustCompile(`(?is)^rename\s+table\s+(.*)$`)

// reSpRename recognizes T-SQL's sp_rename, optionally EXEC'd and qualified.
var reSpRename = regexp.MustCompile(`(?is)^(?:exec(?:ute)?\s+)?(?:\w+\.)*sp_rename\b(.*)$`)

// reStringLiteral reads one single-quoted SQL string literal (” escapes a quote).
var reStringLiteral = regexp.MustCompile(`N?'((?:[^']|'')*)'`)

// applyAlterIndexRename carries an index's recorded name along a PostgreSQL
// ALTER INDEX … RENAME TO. The index of a PRIMARY KEY or UNIQUE constraint is
// renamed with its constraint, so the primary key's name is a candidate too.
// A name that is not recorded changes nothing: an index codefit holds without
// a name stays without one. The old name is resolved under the dialect's case
// rule (ADR 0095); ambiguity forgets the candidates' names.
func (b *builder) applyAlterIndexRename(st stmt) {
	m := reAlterIndexRename.FindStringSubmatch(st.text)
	from, to := parseIdent(m[1]), parseIdent(m[2])
	rule := b.dialect.IdentifierCase.Indexes
	type hit struct {
		t  *db.Table
		i  int // -1 for the primary key
		nm *tableNames
	}
	var p picks[hit]
	for _, tn := range b.order {
		t := b.tables[tn]
		if t == nil {
			continue
		}
		n := b.namesOf(t)
		if len(t.PrimaryKey) > 0 {
			p.add(hit{t, -1, n}, rule.match(from, n.pk))
		}
		for i, r := range n.indexes {
			p.add(hit{t, i, n}, rule.match(from, r.name))
		}
	}
	hits := p.result()
	newName := to
	if len(hits) > 1 {
		newName = ident{}
	}
	for _, h := range hits {
		if h.i < 0 {
			h.nm.pk = newName
		} else {
			h.nm.indexes[h.i].name = newName
		}
	}
}

// applyAlterRename keeps the drop bookkeeping sound across an ALTER TABLE
// RENAME action (ADR 0094). It recognizes, by shape:
//
//	RENAME CONSTRAINT x TO y      PostgreSQL — carries a constraint's name
//	RENAME INDEX|KEY x TO y       MySQL — carries an index's name
//	RENAME [TO|AS] u, RENAME u    a table rename — remembered, see recordTableRename
//	RENAME [COLUMN] a TO b        a column rename — nothing to carry
//
// A CONSTRAINT/INDEX/KEY rename whose shape it cannot read forgets the
// table's names, and an ambiguous one forgets the candidates': a forgotten name
// makes a later DROP of it mark the table, never remove the wrong object. The
// old name is resolved under the dialect's case rule (ADR 0095).
func (b *builder) applyAlterRename(t *db.Table, act string) {
	toks := identTokens(act)
	if len(toks) < 2 {
		return
	}
	kw := strings.ToUpper(toks[1])
	switch kw {
	case "CONSTRAINT", "INDEX", "KEY":
		n := b.namesOf(t)
		if len(toks) != 5 || !strings.EqualFold(toks[3], "TO") {
			b.forgetTableNames(n)
			return
		}
		from, to := parseIdent(toks[2]), parseIdent(toks[4])
		var refs []constraintRef
		if kw == "CONSTRAINT" {
			refs = b.constraintsNamed(t, n, from)
		} else {
			var p picks[constraintRef]
			for i, r := range n.indexes {
				p.add(constraintRef{kind: 'i', index: i}, b.dialect.IdentifierCase.Indexes.match(from, r.name))
			}
			refs = p.result()
		}
		if len(refs) > 1 {
			to = ident{}
		}
		for _, r := range refs {
			switch r.kind {
			case 'p':
				n.pk = to
			case 'i':
				n.indexes[r.index].name = to
			case 'f':
				n.fks[r.index].name = to
			case 'o':
				n.others[r.index] = to
			}
		}
	case "TO", "AS":
		if len(toks) == 3 {
			b.recordTableRename(b.renameSourcesOfTable(t), parseIdent(toks[2]))
		}
	case "COLUMN":
	default:
		if len(toks) == 2 {
			b.recordTableRename(b.renameSourcesOfTable(t), parseIdent(toks[1])) // MySQL `RENAME new_name`
		}
	}
}

// forgetTableNames forgets every name recorded for one table. A foreign key's
// reference is not a name it was given, so it is kept.
func (b *builder) forgetTableNames(n *tableNames) {
	for i := range n.indexes {
		n.indexes[i].name = ident{}
	}
	for i := range n.fks {
		n.fks[i].name = ident{}
	}
	n.pk = ident{}
	n.others = nil
}

// renameSources returns the tables a rename's old name means: the table the
// model holds under it (or every table it may name, when it cannot tell) and
// the tables an earlier rename gave that name.
func (b *builder) renameSources(from ident) []*db.Table {
	l := b.lookupTable(from)
	var out []*db.Table
	if l.t != nil {
		out = append(out, l.t)
	}
	out = append(out, l.ambiguous...)
	return append(out, b.renamedUnder(from)...)
}

// renameSourcesOfTable is renameSources for a table the statement already
// resolved: the table itself and the tables an earlier rename gave its name.
func (b *builder) renameSourcesOfTable(t *db.Table) []*db.Table {
	return append([]*db.Table{t}, b.renamed[b.keyOf(t)]...)
}

// recordTableRename remembers that the tables the model holds under an older
// name are called to in the database from now on. The model keeps them under
// their old name, as it always has; this map exists only so that a later DROP
// that names the new name marks the object it really affects
// (markRenamedAway) instead of leaving it proven and stale.
func (b *builder) recordTableRename(targets []*db.Table, to ident) {
	if !to.named() || len(targets) == 0 {
		return
	}
	key := b.tableKey(to)
	b.renamed[key] = append(b.renamed[key], targets...)
}

// renamedUnder returns the tables a rename gave a name the spelling names,
// under the dialect's case rule: those of the same name, or — with none, where
// case depends on a setting — those of every name it names only in another
// case (they can only be marked, never resolved, so the union is the cautious
// reading).
func (b *builder) renamedUnder(id ident) []*db.Table {
	if !id.named() {
		return nil
	}
	rule := b.dialect.IdentifierCase.Tables
	if ts := b.renamed[rule.key(id)]; len(ts) > 0 {
		return ts
	}
	if rule != CaseBySetting {
		return nil
	}
	var keys []string
	for k := range b.renamed {
		if asciiEqualFold(k, id.text) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []*db.Table
	for _, k := range keys {
		out = append(out, b.renamed[k]...)
	}
	return out
}

// markRenamedAway marks every table the model holds under an older name that a
// rename gave the name the statement uses. A DROP naming the new name is about
// one of them; the reducer does not move objects between table names, so it
// marks.
func (b *builder) markRenamedAway(table ident, text string, pos db.Pos) {
	direct := b.lookupTable(table).t
	for _, t := range b.renamedUnder(table) {
		if t == direct {
			continue
		}
		t.MarkUnproven(db.ReasonUnresolvedDrop, text, pos)
	}
}

// applyRenameTable reads MySQL's RENAME TABLE a TO b [, c TO d].
func (b *builder) applyRenameTable(st stmt) {
	m := reRenameTable.FindStringSubmatch(st.text)
	for _, p := range splitTopLevelParts(m[1]) {
		toks := identTokens(strings.TrimRight(strings.TrimSpace(p.text), ";"))
		if len(toks) == 3 && strings.EqualFold(toks[1], "TO") {
			b.recordTableRename(b.renameSources(parseIdent(toks[0])), parseIdent(toks[2]))
		}
	}
}

// applySpRename handles T-SQL's sp_rename. It can rename a table, an index, a
// constraint or a column, and which one is written in an optional third
// argument codefit does not need to trust: every recorded name is forgotten,
// so nothing is ever resolved by a name that may have changed. When the
// renamed object is a table the model holds, the rename is remembered too.
func (b *builder) applySpRename(st stmt) {
	args := reStringLiteral.FindAllStringSubmatch(reSpRename.FindStringSubmatch(st.text)[1], -1)
	b.forgetAllNames()
	if len(args) < 2 {
		return
	}
	if len(args) >= 3 && !strings.EqualFold(strings.TrimSpace(args[2][1]), "OBJECT") {
		return
	}
	from := parseIdent(strings.ReplaceAll(args[0][1], "''", "'"))
	b.recordTableRename(b.renameSources(from), parseIdent(strings.ReplaceAll(args[1][1], "''", "'")))
}
