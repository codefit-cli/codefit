package scaffold_test

import (
	"strings"
	"testing"

	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/registry"
	"github.com/codefit-cli/codefit/internal/scaffold"
)

// TestSkillTeachesPracticesPerLanguage: the skill names codefit-check-practices
// for every registered language and says only what is true for it. A language
// the tool runs (its registry entry sets PracticesCheck and its provider
// declares rules — Go and TypeScript since slice S4) gets its declared rule
// ids, the fact that codefit-scan-all does not run them, the budget and
// changed_files; its description triggers on best-practice work. Any other
// language is told the tool answers measured: false for it, is shown no rule
// id, and its description does not promise best-practice checks it cannot run
// (no registered language is in that state now; the branch is kept by
// TestSkillPracticesNoRulesBranch with a synthetic entry). Every language is
// told measured: false is not a clean result.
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

// noPracticesRules is a real provider whose practices declaration is emptied.
type noPracticesRules struct {
	providers.LanguageProvider
}

func (n noPracticesRules) Capability() providers.Capability {
	c := n.LanguageProvider.Capability()
	c.Practices = providers.RuleSet{}
	return c
}

// TestSkillPracticesNoRulesBranch is TC42's skill half: the "no practice rules"
// branch, reached through a SYNTHETIC entry (the real TypeScript provider with
// its practices declaration emptied, under a name no language takes) added to
// the table practicesFacts reads, for this test only. The skill says codefit has
// no practice rules for it, names no rule id, keeps best-practice out of the
// description, and lists only the real languages as having practice rules.
func TestSkillPracticesNoRulesBranch(t *testing.T) {
	ts, ok := registry.ByName("typescript")
	if !ok {
		t.Fatal("typescript is not registered")
	}
	const synth = "synthlang"
	if _, taken := registry.ByName(synth); taken {
		t.Fatalf("%q is a registered language", synth)
	}
	synthetic := registry.Entry{
		Canonical: synth,
		New:       func(h []string) providers.LanguageProvider { return noPracticesRules{LanguageProvider: ts.New(h)} },
		Exposure:  registry.Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true},
	}
	scaffold.SetPracticesEntriesForTest(t, append(registry.All(), synthetic))
	front, body := renderSkill(t, scaffold.ProjectInfo{Name: "x", Language: synth})
	desc, _ := front["description"].(string)
	if !strings.Contains(body, "codefit has no practice rules for `"+synth+"` yet") {
		t.Errorf("the skill must say codefit has no practice rules for %s yet", synth)
	}
	if strings.Contains(body, "PRAC-") {
		t.Error("the skill names a practices rule id for a language the tool does not run")
	}
	if strings.Contains(desc, "best-practice") {
		t.Errorf("the description promises best-practice checks the tool cannot run: %q", desc)
	}
	if !strings.Contains(body, "Languages with practice rules today: `go`, `typescript`.") {
		t.Error("the synthetic entry with no rules must not be listed among the languages with practice rules")
	}

	// Positive control: the table the skill reads is the one the test set. The
	// same provider WITH its rules, exposed, under another synthetic name, is
	// named with its rules and listed — so the silence above comes from the
	// entry having no rules, not from the entry never being read.
	const withRules = "synthrules"
	scaffold.SetPracticesEntriesForTest(t, append(registry.All(), registry.Entry{
		Canonical: withRules,
		New:       ts.New,
		Exposure:  registry.Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true, PracticesCheck: true},
	}))
	_, ctl := renderSkill(t, scaffold.ProjectInfo{Name: "x", Language: withRules})
	if !strings.Contains(ctl, "PRAC-003") || !strings.Contains(ctl, "`go`, `typescript`, `"+withRules+"`.") {
		t.Error("positive control failed: a synthetic entry with rules must be named with its rules and listed")
	}
}
