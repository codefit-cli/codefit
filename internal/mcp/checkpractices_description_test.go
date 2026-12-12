package mcp_test

import (
	"regexp"
	"slices"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers/registry"
)

// The codefit-check-practices description is the first thing an agent reads
// about the tool, and it names rule ids by hand. This lock keeps it honest
// against the declarations: every PRAC id it names is declared by a language the
// tool runs (or is an excluded id it names as excluded), and every declared id
// of every such language is named — read through the REAL server's tool list.
func TestCheckPracticesDescription_NamesExactlyTheDeclaredRules(t *testing.T) {
	ctx, session := connect(t)
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	for _, tool := range tools.Tools {
		if tool.Name == practicesTool {
			desc = tool.Description
		}
	}
	if desc == "" {
		t.Fatalf("%s is not listed", practicesTool)
	}
	named := regexp.MustCompile(`PRAC-\d{3}`).FindAllString(desc, -1)
	if len(named) == 0 {
		t.Fatal("positive control failed: the description names no PRAC id, so the lock checks nothing")
	}
	var declared, excluded []string
	for _, e := range registry.ExposedForPractices() {
		rs := e.New(nil).Capability().Practices
		declared = append(declared, rs.Declared...)
		for _, ex := range rs.Excluded {
			excluded = append(excluded, ex.ID)
		}
	}
	for _, id := range named {
		if !slices.Contains(declared, id) && !slices.Contains(excluded, id) {
			t.Errorf("the description names %s, which no language the tool runs declares or excludes", id)
		}
	}
	for _, id := range declared {
		if !slices.Contains(named, id) {
			t.Errorf("%s is declared but the description does not name it", id)
		}
	}
}
