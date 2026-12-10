package config

import (
	"reflect"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/codefit-cli/codefit/internal/core/scoring"
)

// The format no longer holds a list of mappings (ignore.findings was the only
// one), so Load cannot exercise the walker's list branch. This drives the REAL
// walker over a type that has one, so a list of mappings added to Config later
// is already checked item by item, with the index in the path.
func TestUndeclaredKeysInsideAListItem(t *testing.T) {
	type item struct {
		ID     string `yaml:"id"`
		Reason string `yaml:"reason"`
	}
	type withList struct {
		Items []item `yaml:"items"`
	}
	var root yaml.Node
	body := "items:\n  - id: a\n    reason: r\n  - id: b\n    reasn: typo\n"
	if err := yaml.Unmarshal([]byte(body), &root); err != nil {
		t.Fatal(err)
	}
	got := undeclaredKeys(&root, reflect.TypeFor[withList]())
	if len(got) != 1 || got[0].path != "items[1].reasn" || got[0].line != 5 {
		t.Fatalf("undeclaredKeys = %+v, want exactly items[1].reasn at line 5", got)
	}
}

// R2: score_weights' closed vocabulary is the scoring dimensions. config cannot
// import scoring (it is a leaf), so the list is held here; this proves it equals
// the dimensions scoring weighs, so a dimension added there cannot be rejected
// here, nor a removed one still accepted.
func TestScoreWeightVocabularyIsTheScoringDimensions(t *testing.T) {
	var want []string
	for dim := range scoring.DefaultWeights() {
		want = append(want, string(dim))
	}
	got := slices.Clone(scoreWeightDimensions)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("score_weights vocabulary = %v, scoring dimensions = %v", got, want)
	}
	if !slices.Equal(closedKeyVocabularies["report.score_weights"], scoreWeightDimensions) {
		t.Error("report.score_weights is not checked against scoreWeightDimensions")
	}
}

// The declared keys are derived from Config's yaml tags, never hand-copied. This
// pins the derivation on the shapes the format uses: plain tags, the `,inline`
// embedding of the sensor toggle, and an `,omitempty` option.
func TestDeclaredFieldsFollowsTheYAMLTags(t *testing.T) {
	keys := func(t reflect.Type) []string {
		var out []string
		for k := range declaredFields(t) {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	if got, want := keys(reflect.TypeFor[SecuritySensor]()), []string{"enabled", "test_severity"}; !slices.Equal(got, want) {
		t.Errorf("security sensor keys = %v, want %v", got, want)
	}
	if got, want := keys(reflect.TypeFor[Config]()), []string{"baseline", "cache", "database", "mcp", "project", "report", "sensors", "version"}; !slices.Equal(got, want) {
		t.Errorf("top-level keys = %v, want %v", got, want)
	}
}
