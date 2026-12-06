package db_test

import (
	"sort"
	"testing"

	"github.com/codefit-cli/codefit/internal/core/crossrules"
	coredb "github.com/codefit-cli/codefit/internal/core/db"
	"github.com/codefit-cli/codefit/internal/core/dbrules"
	"github.com/codefit-cli/codefit/internal/core/dwrules"
	"github.com/codefit-cli/codefit/internal/core/query"
)

// THE TABLE OF RULES (S5 point 8, ADR 0094).
//
// A table an unresolved DROP marked is the one unproven table whose model may
// hold MORE than the database: an index, a key or a foreign key the DROP may
// have removed. A rule that reads those objects must not opine on it. This
// table enumerates every rule of the three DB rule packages with what it reads
// and what it does on such a table, and the tests below hold each row to the
// behaviour of the real rule over a real parsed schema.
//
// Verdicts:
const (
	// The rule already abstained on every unproven table (it consults
	// StructureProven), and a table an unresolved DROP marks is unproven.
	verdictAbstainsOnUnproven = "abstains on every unproven table"
	// DB-050: the one absence-based rule that affirms; on an unproven table
	// it routes to the unproven-table surface item instead of affirming.
	verdictRoutesUnproven = "routes the table to the unproven-table surface item"
	// New in ADR 0094: the rule reads indexes, keys or foreign keys as
	// PRESENT, so it abstains on a table an unresolved DROP marked
	// (MayHoldDroppedStructure) and keeps opining on every other table.
	verdictAbstainsOnDropMark = "abstains on a table an unresolved DROP marked"
	// The rule reads nothing a DROP of an index or a constraint changes
	// (columns, views, routine or trigger bodies) and keeps opining.
	verdictUnaffected = "reads nothing such a DROP changes; keeps opining"
)

var dropRuleTable = []struct {
	id      string
	reads   string
	verdict string
}{
	{"DB-050", "primary key", verdictRoutesUnproven},
	{"DB-001", "foreign keys, indexes, uniques, primary key", verdictAbstainsOnUnproven},
	{"DB-011a", "indexes", verdictAbstainsOnDropMark},
	{"DB-011b", "indexes, primary key", verdictAbstainsOnDropMark},
	{"DB-002", "column types", verdictUnaffected},
	{"DB-051", "foreign keys, column types", verdictAbstainsOnDropMark},
	{"DB-052", "column names", verdictAbstainsOnUnproven},
	{"DB-053", "column names and types", verdictUnaffected},
	{"DB-003", "column names and types", verdictUnaffected},
	{"DB-020", "view bodies", verdictUnaffected},
	{"DB-031", "routine bodies", verdictUnaffected},
	{"DB-040", "trigger bodies", verdictUnaffected},
	{"DB-041", "trigger bodies", verdictUnaffected},
	{"DB-030", "routine bodies", verdictUnaffected},
	{"DW-001", "foreign keys between fact and dimension tables", verdictAbstainsOnUnproven},
	{"DW-002", "primary key of dimension tables", verdictAbstainsOnUnproven},
	{"DW-005", "census of fact and dimension tables (whole rule)", verdictAbstainsOnUnproven},
	{"DW-010", "indexes of SCD-2 dimension tables", verdictAbstainsOnUnproven},
	{"DW-011", "census of dimension tables (whole rule)", verdictAbstainsOnUnproven},
	{"DW-020", "census of fact table partitioning (whole rule)", verdictAbstainsOnUnproven},
	{"DW-021", "indexes of fact tables", verdictAbstainsOnUnproven},
	{"DB-010", "indexes, uniques, primary key crossed with code filters", verdictAbstainsOnDropMark},
	{"DB-013", "indexes, uniques, primary key crossed with code filters", verdictAbstainsOnDropMark},
}

// TestDropRuleTable_NamesEveryRule: the table is the census, so a rule added to
// any of the three packages without a row here fails until someone decides what
// it does on a table an unresolved DROP marked.
func TestDropRuleTable_NamesEveryRule(t *testing.T) {
	var registered []string
	for _, r := range dbrules.All() {
		registered = append(registered, r.ID())
	}
	for _, r := range dwrules.All() {
		registered = append(registered, r.ID())
	}
	for _, r := range crossrules.All() {
		registered = append(registered, r.ID())
	}
	var inTable []string
	for _, row := range dropRuleTable {
		inTable = append(inTable, row.id)
	}
	sort.Strings(registered)
	sort.Strings(inTable)
	if len(registered) != len(inTable) {
		t.Fatalf("rule table rows = %v, registered rules = %v", inTable, registered)
	}
	for i := range registered {
		if registered[i] != inTable[i] {
			t.Fatalf("rule table rows = %v, registered rules = %v", inTable, registered)
		}
	}
}

// dropRuleFixture is one schema built so that every DB-* rule that reads table
// structure or columns has something to say about the two tables V2 touches
// (ledger, ledger_line). In the marked variant V2 drops constraint names no
// statement created, so both tables end marked by an unresolved DROP; in the
// control variant V2 drops a CHECK constraint that resolves, so nothing is
// marked and every rule opines.
const dropRuleFixtureV1 = `CREATE TABLE ledger_head (id INT PRIMARY KEY, created_at TIMESTAMP);
CREATE TABLE ledger (
  id INT PRIMARY KEY,
  head_id TEXT REFERENCES ledger_head(id),
  status TEXT,
  region TEXT,
  amount INT,
  password TEXT,
  CONSTRAINT ledger_amount_ck CHECK (amount > 0)
);
CREATE INDEX ix_ledger_status ON ledger (status);
CREATE INDEX ix_ledger_status_again ON ledger (status);
CREATE INDEX ix_ledger_region ON ledger (region);
CREATE INDEX ix_ledger_region_amount ON ledger (region, amount);
CREATE TABLE ledger_line (ledger_id INT, memo TEXT);
`

const (
	dropRuleMarkedV2 = `ALTER TABLE ledger DROP CONSTRAINT ledger_gone_fk;
ALTER TABLE ledger_line DROP CONSTRAINT ledger_line_gone_pk;
`
	dropRuleControlV2 = `ALTER TABLE ledger DROP CONSTRAINT ledger_amount_ck;
`
)

// dropRuleFilters are the code filters the cross rules receive: a single
// column no index leads (DB-010) and a two-column set no composite covers
// (DB-013), both on the table V2 touches.
var dropRuleFilters = []query.QueryFilter{
	{Model: "ledger", Columns: []string{"amount"}},
	{Model: "ledger", Columns: []string{"status", "amount"}, Composite: true},
}

func dropRuleSchema(t *testing.T, v2 string) coredb.Schema {
	t.Helper()
	r := pgDropAudit(t, map[string]string{
		"V1__init.sql":   dropRuleFixtureV1,
		"V2__change.sql": v2,
	})
	return *r.Schema
}

// ruleCounts runs every DB-* and cross rule by itself over s and counts what it
// emitted. DB-050 counts its findings only (its routed surface item is the
// unproven-table category, asserted separately).
func ruleCounts(s coredb.Schema) map[string]int {
	out := map[string]int{}
	for _, r := range dbrules.All() {
		f, it := r.Check(&s)
		if r.ID() == "DB-050" {
			out[r.ID()] = len(f)
			continue
		}
		out[r.ID()] = len(f) + len(it)
	}
	for _, r := range crossrules.All() {
		f, it := r.Check(&s, dropRuleFilters)
		out[r.ID()] = len(f) + len(it)
	}
	return out
}

// TestDropRuleTable_EachRuleDoesWhatItsRowSays holds every row whose rule the
// fixture exercises to the real rule's behaviour: the control schema proves the
// rule has something to say about the tables V2 touches; the marked schema
// proves it then says nothing (abstains / routes) or says the same (unaffected).
func TestDropRuleTable_EachRuleDoesWhatItsRowSays(t *testing.T) {
	marked := dropRuleSchema(t, dropRuleMarkedV2)
	control := dropRuleSchema(t, dropRuleControlV2)

	// The variants differ exactly in the mark: the marked one carries it on the
	// two tables V2 touches, the control one on none.
	for _, tb := range marked.Tables {
		want := tb.Name == "ledger" || tb.Name == "ledger_line"
		if tb.MayHoldDroppedStructure() != want {
			t.Fatalf("marked variant: %s MayHoldDroppedStructure=%v, want %v (note=%q)",
				tb.Name, tb.MayHoldDroppedStructure(), want, tb.Note)
		}
		if want && tb.StructureProven() {
			t.Fatalf("marked variant: %s is drop-marked yet StructureProven — every rule gating on it would opine", tb.Name)
		}
	}
	for _, tb := range control.Tables {
		if !tb.StructureProven() {
			t.Fatalf("control variant: %s not proven (note=%q) — the control must mark nothing", tb.Name, tb.Note)
		}
	}

	mc, cc := ruleCounts(marked), ruleCounts(control)
	exercised := 0
	for _, row := range dropRuleTable {
		c, ran := cc[row.id]
		if !ran {
			continue // a DW-* rule: it gates on StructureProven, which the marked tables fail (asserted above)
		}
		m := mc[row.id]
		switch row.verdict {
		case verdictAbstainsOnUnproven, verdictAbstainsOnDropMark, verdictRoutesUnproven:
			if c == 0 {
				// Nothing to abstain from in the fixture (a body/view rule
				// cannot be here by its verdict) — the row is not exercised.
				continue
			}
			exercised++
			if m != 0 {
				t.Errorf("%s (%s): %d item(s) on the marked schema, want 0 — it opined over a table an unresolved DROP marked (control: %d)",
					row.id, row.verdict, m, c)
			}
		case verdictUnaffected:
			if c == 0 {
				continue
			}
			exercised++
			if m != c {
				t.Errorf("%s (%s): %d item(s) on the marked schema, %d on the control — a rule that reads nothing a DROP changes must keep opining",
					row.id, row.verdict, m, c)
			}
		}
	}
	// The rows the fixture must exercise, named so a fixture edit that stops
	// exercising one is a visible failure rather than a skipped row.
	for _, id := range []string{"DB-050", "DB-001", "DB-011a", "DB-011b", "DB-051", "DB-052", "DB-053", "DB-010", "DB-013"} {
		if cc[id] == 0 {
			t.Errorf("fixture does not exercise %s: the control schema gives it nothing to say", id)
		}
	}
	if exercised < 9 {
		t.Errorf("rows exercised = %d, want at least 9", exercised)
	}
}
