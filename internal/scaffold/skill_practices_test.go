package scaffold_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// TestSkillTeachesPracticesPerLanguage: the skill names codefit-check-practices
// for every registered language and says only what is true for it. A language
// the tool runs (its registry entry sets PracticesCheck and its provider
// declares rules — Go today) gets its declared rule ids, the fact that
// codefit-scan-all does not run them, the budget and changed_files; its
// description triggers on best-practice work. Any other language (TypeScript
// today) is told the tool answers measured: false for it, is shown no rule id,
// and its description does not promise best-practice checks it cannot run.
// Every language is told measured: false is not a clean result.
//
// The rule ids are read from the provider's Capability, never typed here, so the
// test cannot pass over a list the provider does not declare.
func TestSkillTeachesPracticesPerLanguage(t *testing.T) {
	runs := 0
	for _, e := range registry.All() {
		t.Run(e.Canonical, func(t *testing.T) {
			front, body := renderSkill(t, scaffold.ProjectInfo{Name: "x", Language: e.Canonical})
			desc, _ := front["description"].(string)
			declared := e.New(nil).Capability().Practices.Declared
			for _, must := range []string{"codefit-check-practices", "`measured: false`", "not a clean result"} {
				if !strings.Contains(body, must) {
					t.Errorf("%s: the skill must say %q about practices", e.Canonical, must)
				}
			}
			if e.Exposure.PracticesCheck && len(declared) > 0 {
				runs++
				for _, id := range declared {
					if !strings.Contains(body, id) {
						t.Errorf("%s: the skill must name practices rule %s", e.Canonical, id)
					}
				}
				for _, must := range []string{"`codefit-scan-all` does NOT run them", "`changed_files`", "`budget.withheld`"} {
					if !strings.Contains(body, must) {
						t.Errorf("%s: the skill must say %q about practices", e.Canonical, must)
					}
				}
				if !strings.Contains(desc, "best-practice") {
					t.Errorf("%s: the description must trigger on best-practice work, got %q", e.Canonical, desc)
				}
				return
			}
			if !strings.Contains(body, "codefit has no practice rules for `"+e.Canonical+"` yet") {
				t.Errorf("%s: the skill must say codefit has no practice rules for it yet", e.Canonical)
			}
			if strings.Contains(body, "PRAC-") {
				t.Errorf("%s: the skill names a practices rule id for a language the tool does not run", e.Canonical)
			}
			if strings.Contains(desc, "best-practice") {
				t.Errorf("%s: the description promises best-practice checks the tool cannot run for it: %q", e.Canonical, desc)
			}
		})
	}
	if runs == 0 {
		t.Fatal("vacuum: no registered language has practice rules the tool runs, so the measured branch checked nothing")
	}
}
