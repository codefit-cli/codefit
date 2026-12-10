package config_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/codefit-cli/codefit/internal/config"
)

// These tests lock S8 of the false-all-clears feature (ADR 0101): .codefit.yaml
// is a strict format. A key the format does not declare stops the load with a
// located error, and a top-level `ignore` stops it with its own message.
//
// The defect they close, measured on main 3c78534 through `codefit mcp serve`:
// every unknown or misspelled key loaded with a nil error, and one misspelling
// produced a false all-clear — `project.path_criticality.test: ["src/**"]` with
// `sensors.security.test_severty: keep` answered `blocked: false`, score 100,
// where the correctly spelled `test_severity: keep` blocks.
//
// Every test drives the REAL loader (config.Load) over YAML text on disk.

// strictHead is a valid config occupying lines 1-4; every case below appends to
// it, so the line numbers in the expectations count from line 5.
const strictHead = "version: \"1\"\nproject:\n  name: t\n  language: typescript\n"

// located is one key the error must name: its YAML path and its line.
type located struct {
	path string
	line int
}

// goLeaks are fragments that would mean the error shows Go types or fields
// instead of the YAML the developer wrote.
var goLeaks = []string{"config.", "not found in type", "SecuritySensor", "SensorToggle", "PathCriticality", "struct"}

// loadErr writes body to a temp .codefit.yaml, loads it and returns the config
// path and the error text, failing the test when the load succeeds.
func loadErr(t *testing.T, body string) (string, string) {
	t.Helper()
	path := writeConfig(t, body)
	cfg, err := config.Load(path)
	if err == nil {
		t.Fatalf("Load accepted the config, want an error; loaded %+v\n--- yaml ---\n%s", cfg, body)
	}
	if cfg != nil {
		t.Errorf("a rejected config must not return a usable cfg, got %+v", cfg)
	}
	return path, err.Error()
}

// assertUnknownKeys checks the generic unknown-key error: every expected key
// named by YAML path at its line, nothing else reported as unknown, the reason
// and the remedy stated, no Go type or field name.
func assertUnknownKeys(t *testing.T, path, msg string, want []located) {
	t.Helper()
	for _, w := range want {
		line := fmt.Sprintf("%s:%d: unknown key %q: it is not part of the .codefit.yaml format", path, w.line, w.path)
		if !strings.Contains(msg, line) {
			t.Errorf("the error does not name %s at line %d; want the line\n  %s\ngot:\n%s", w.path, w.line, line, msg)
		}
	}
	if got := strings.Count(msg, "unknown key "); got != len(want) {
		t.Errorf("the error names %d unknown key(s), want exactly %d:\n%s", got, len(want), msg)
	}
	for _, phrase := range []string{
		"codefit stops instead of ignoring",
		"Remove each one, or fix its spelling or nesting.",
	} {
		if !strings.Contains(msg, phrase) {
			t.Errorf("the error does not say %q:\n%s", phrase, msg)
		}
	}
	for _, leak := range goLeaks {
		if strings.Contains(msg, leak) {
			t.Errorf("the error shows the Go side (%q) instead of the YAML key:\n%s", leak, msg)
		}
	}
}

// unknownKeyCases is R1 (and the path_criticality half of R2): every form of a
// key the format does not declare. It doubles as part of the corpus the
// KnownFields cross-check reads.
var unknownKeyCases = []struct {
	name string
	body string
	want []located
}{
	{
		name: "unknown top-level key",
		body: strictHead + "knowledge:\n  auto_update: false\n",
		want: []located{{"knowledge", 5}},
	},
	{
		name: "unknown nested key",
		body: strictHead + "cache:\n  enabled: true\n  ttl: 3600\n",
		want: []located{{"cache.ttl", 7}},
	},
	{
		name: "unknown key inside the inline security toggle",
		body: strictHead + "sensors:\n  security:\n    enabled: true\n    scan_dependencies: true\n",
		want: []located{{"sensors.security.scan_dependencies", 8}},
	},
	{
		name: "unknown key inside a shared sensor toggle",
		body: strictHead + "sensors:\n  db:\n    check_indexes: true\n",
		want: []located{{"sensors.db.check_indexes", 7}},
	},
	{
		name: "misspelled test_severity",
		body: strictHead + "sensors:\n  security:\n    test_severty: keep\n",
		want: []located{{"sensors.security.test_severty", 7}},
	},
	{
		name: "misspelled project key",
		body: strictHead + "  path_critcality:\n    test: [\"src/**\"]\n",
		want: []located{{"project.path_critcality", 5}},
	},
	{
		name: "known key at the wrong nesting level",
		body: strictHead + "path_criticality:\n  test: [\"src/**\"]\n",
		want: []located{{"path_criticality", 5}},
	},
	{
		// R2: the levels of path_criticality are a closed vocabulary. They are
		// struct fields, so an unknown level is an unknown key like any other.
		name: "unknown path_criticality level",
		body: strictHead + "  path_criticality:\n    tests: [\"src/**\"]\n",
		want: []located{{"project.path_criticality.tests", 6}},
	},
	{
		name: "key spelled in another case",
		body: strictHead + "Cache:\n  enabled: true\n",
		want: []located{{"Cache", 5}},
	},
	{
		name: "unknown key brought in by a merge key is reported where it lands",
		body: strictHead + "sensors:\n  review: &base\n    enabled: true\n    depth: 2\n  security:\n    <<: *base\n",
		want: []located{{"sensors.review.depth", 8}, {"sensors.security.depth", 8}},
	},
	{
		name: "anchor hosted on an undeclared top-level key",
		body: "defaults: &on\n  enabled: true\n" + strictHead + "sensors:\n  db: *on\n",
		want: []located{{"defaults", 1}},
	},
	{
		// An alias used as a mapping KEY decodes as the value it stands for
		// ("foo"), not as the anchor's name. The key is reported resolved, at
		// the line of the key.
		name: "alias used as a mapping key",
		body: strictHead + "  description: &test_severity foo\nsensors:\n  security:\n    *test_severity : keep\n",
		want: []located{{"sensors.security.foo", 8}},
	},
	{
		// An alias as a VALUE lands the anchored mapping under another type:
		// test_severity is declared under security, not under review.
		name: "alias lands a key under a type that does not declare it",
		body: strictHead + "sensors:\n  security: &s\n    test_severity: keep\n  review: *s\n",
		want: []located{{"sensors.review.test_severity", 7}},
	},
	{
		name: "several unknown keys are all reported in one error",
		body: strictHead +
			"knowledge: {}\n" + // 5
			"sensors:\n" + // 6
			"  security:\n" + // 7
			"    test_severty: keep\n" + // 8
			"  db:\n" + // 9
			"    check_indexes: true\n" + // 10
			"cache:\n" + // 11
			"  ttl: 1\n", // 12
		want: []located{
			{"knowledge", 5},
			{"sensors.security.test_severty", 8},
			{"sensors.db.check_indexes", 10},
			{"cache.ttl", 12},
		},
	},
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	for _, tc := range unknownKeyCases {
		t.Run(tc.name, func(t *testing.T) {
			path, msg := loadErr(t, tc.body)
			assertUnknownKeys(t, path, msg, tc.want)
		})
	}
}

// R2, measured on main 3c78534: an unknown dimension under report.score_weights
// loaded with a nil error. When the map still weighted every measured dimension
// (`security: 50, bogus: 50`) codefit-scan-all answered normally, listed `bogus`
// as a dimension that was "not measured" and dropped its weight without a word;
// when it did not (a misspelled `security` as the only key, weight 100) scan-all
// failed saying security had no weight, which blames the wrong key;
// scan-security never read the map. Half silent, so it is rejected like any
// other unknown key.
func TestLoadRejectsUnknownScoreWeightDimension(t *testing.T) {
	const vocab = "score_weights takes only codefit's dimensions: security, review, db, complexity, tests, practices"
	cases := []struct {
		name string
		body string
		want located
	}{
		{"unknown dimension next to a valid one", strictHead + "report:\n  score_weights:\n    security: 50\n    bogus: 50\n", located{"report.score_weights.bogus", 8}},
		{"misspelled dimension", strictHead + "report:\n  score_weights:\n    secutiry: 100\n", located{"report.score_weights.secutiry", 7}},
		{"dimension in another case", strictHead + "report:\n  score_weights:\n    Security: 100\n", located{"report.score_weights.Security", 7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, msg := loadErr(t, tc.body)
			assertUnknownKeys(t, path, msg, []located{tc.want})
			if !strings.Contains(msg, vocab) {
				t.Errorf("the error does not name the dimensions score_weights takes (%q):\n%s", vocab, msg)
			}
		})
	}
}

// R3: a top-level `ignore` is rejected with its OWN message, whatever it holds.
// Measured on main 3c78534 through the handlers: ignore.paths and
// ignore.findings changed no finding, no score and no `blocked`.
//
// These assertions read the ignore-specific wording on purpose: the generic
// unknown-key path would reject the key too, so a test that only checked for an
// error could not tell the two apart.
func TestLoadRejectsIgnoreWithItsOwnMessage(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		ignoreLine int
		others     []located
	}{
		{"paths", strictHead + "ignore:\n  paths: [\"src/keys.ts\"]\n", 5, nil},
		{"findings with consent fields", strictHead + "ignore:\n  findings:\n    - id: SEC-001\n      reason: \"test key\"\n      accepted_by: \"dev@example.com\"\n      accepted_at: \"2026-12-10\"\n", 5, nil},
		{"paths and findings", strictHead + "ignore:\n  paths: [\"src/**\"]\n  findings:\n    - id: SEC-001\n      reason: r\n", 5, nil},
		{"empty mapping", strictHead + "ignore: {}\n", 5, nil},
		{"null", strictHead + "ignore:\n", 5, nil},
		// On main 3c78534 these three failed with a decode error naming the old
		// type ("cannot unmarshal !!bool `true` into config.Ignore"); they now
		// get the ignore message. The one exception to "existing errors keep
		// their text", declared in ADR 0101.
		{"a value the old type could not hold", strictHead + "ignore:\n  paths: \"src/keys.ts\"\n", 5, nil},
		{"a scalar", strictHead + "ignore: true\n", 5, nil},
		{"a list", strictHead + "ignore: [\"src/**\"]\n", 5, nil},
		{"with another unknown key", strictHead + "knowledge: true\nignore:\n  paths: [\"src/**\"]\n", 6, []located{{"knowledge", 5}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, msg := loadErr(t, tc.body)
			want := fmt.Sprintf("%s:%d: ignore has no effect in this version of codefit: nothing reads it, "+
				"so it hides no finding and unblocks nothing. Remove it from .codefit.yaml. "+
				"To stop a finding from blocking, accept it with codefit-baseline-accept.", path, tc.ignoreLine)
			if !strings.Contains(msg, want) {
				t.Errorf("the error does not carry the ignore message at line %d; want\n  %s\ngot:\n%s", tc.ignoreLine, want, msg)
			}
			if strings.Contains(msg, `unknown key "ignore"`) {
				t.Errorf("ignore is reported as a generic unknown key; its own message must win:\n%s", msg)
			}
			if len(tc.others) > 0 {
				assertUnknownKeys(t, path, msg, tc.others)
			} else if strings.Contains(msg, "unknown key ") {
				t.Errorf("only ignore is wrong here, but the error reports an unknown key:\n%s", msg)
			}
			for _, leak := range goLeaks {
				if strings.Contains(msg, leak) {
					t.Errorf("the error shows the Go side (%q):\n%s", leak, msg)
				}
			}
		})
	}
}

// R5: a cross-check of the strict pass against yaml.v3's own strict decoding
// (KnownFields) on a fixed corpus. Each body is decoded both ways; when
// KnownFields reports a field it does not know, Load must fail. It covers the
// forms the corpus holds, not every YAML file: a form outside it can still
// disagree (an alias used as a mapping key did, until it was added below
// through unknownKeyCases).
//
// The other direction is narrower on purpose: Load also rejects an unknown
// score_weights dimension (a map, which KnownFields does not judge) and every
// R1 case, which KnownFields must reject too — so the two agree on the set of
// undeclared keys and differ only by the closed vocabulary.
func TestStrictPassRejectsEverythingKnownFieldsRejects(t *testing.T) {
	corpus := map[string]string{
		"valid head":                strictHead,
		"anchors and merge keys":    anchorBody,
		"every declared key":        everyDeclaredKeyBody,
		"ignore":                    strictHead + "ignore:\n  paths: [\"src/**\"]\n",
		"merge from a declared key": strictHead + "sensors:\n  review: &r\n    enabled: true\n  tests:\n    <<: *r\n",
	}
	for _, tc := range unknownKeyCases {
		corpus[tc.name] = tc.body
	}
	sawRejection := false
	for name, body := range corpus {
		var cfg config.Config
		dec := yaml.NewDecoder(bytes.NewReader([]byte(body)))
		dec.KnownFields(true)
		kfErr := dec.Decode(&cfg)
		if errors.Is(kfErr, io.EOF) {
			kfErr = nil
		}
		kfRejects := kfErr != nil && strings.Contains(kfErr.Error(), "not found in type")
		_, lerr := config.Load(writeConfig(t, body))
		if kfRejects {
			sawRejection = true
			if lerr == nil {
				t.Errorf("%s: yaml.v3 strict decoding rejects it (%v) but Load accepts it", name, kfErr)
			}
		}
		if !kfRejects && lerr != nil && strings.Contains(lerr.Error(), "unknown key ") &&
			!strings.Contains(lerr.Error(), "score_weights takes only") {
			t.Errorf("%s: Load reports an unknown key yaml.v3 strict decoding accepts:\n%v", name, lerr)
		}
	}
	// Positive probe: a cross-check that never saw a rejection proves nothing.
	if !sawRejection {
		t.Fatal("KnownFields rejected no body of the corpus; the cross-check is not running")
	}
	for _, tc := range unknownKeyCases {
		var cfg config.Config
		dec := yaml.NewDecoder(bytes.NewReader([]byte(tc.body)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err == nil || !strings.Contains(err.Error(), "not found in type") {
			t.Errorf("%s: yaml.v3 strict decoding accepts a case R1 rejects (err=%v); the two passes disagree", tc.name, err)
		}
	}
}

// anchorBody uses anchors, aliases and a merge key, all hosted on declared keys.
const anchorBody = "version: \"1\"\n" +
	"project:\n" +
	"  name: t\n" +
	"  language: typescript\n" +
	"  path_criticality:\n" +
	"    production: &prod [\"src/**\", \"lib/**\"]\n" +
	"    example: *prod\n" +
	"sensors:\n" +
	"  review: &on\n" +
	"    enabled: true\n" +
	"  db: *on\n" +
	"  security:\n" +
	"    <<: *on\n" +
	"    test_severity: keep\n"

// R6: anchors, aliases and merge keys on declared keys keep loading, to the
// same values.
func TestLoadKeepsAnchorsAliasesAndMergeKeys(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, anchorBody))
	if err != nil {
		t.Fatalf("Load rejected anchors, aliases and a merge key on declared keys: %v", err)
	}
	want := []string{"src/**", "lib/**"}
	if !reflect.DeepEqual(cfg.Project.PathCriticality.Example, want) {
		t.Errorf("example = %v, want the aliased %v", cfg.Project.PathCriticality.Example, want)
	}
	if cfg.Sensors.DB.Enabled == nil || !*cfg.Sensors.DB.Enabled {
		t.Errorf("sensors.db.enabled = %v, want the aliased true", cfg.Sensors.DB.Enabled)
	}
	if cfg.Sensors.Security.Enabled == nil || !*cfg.Sensors.Security.Enabled {
		t.Errorf("sensors.security.enabled = %v, want true from the merge key", cfg.Sensors.Security.Enabled)
	}
	if cfg.Sensors.Security.TestSeverity != config.TestSeverityKeep {
		t.Errorf("sensors.security.test_severity = %q, want keep", cfg.Sensors.Security.TestSeverity)
	}
}

// everyDeclaredKeyBody sets every key the format declares (ignore aside, which
// is no longer part of it).
const everyDeclaredKeyBody = `version: "1"
project:
  name: demo
  language: typescript
  framework: next
  description: a demo
  path_criticality:
    production: ["src/**"]
    test: ["**/*.test.ts"]
    example: ["examples/**"]
database:
  paradigm: oltp
  type: postgresql
  schema_paths: ["prisma/schema.prisma"]
  orm: prisma
sensors:
  security:
    enabled: true
    test_severity: downgrade
  review:
    enabled: false
  db:
    enabled: true
  complexity:
    enabled: false
  practices:
    enabled: false
  tests:
    enabled: false
report:
  output: json
  out_file: report.json
  include_info: true
  score_weights:
    security: 35
    review: 20
    db: 20
    complexity: 10
    tests: 10
    practices: 5
cache:
  enabled: true
  dir: .codefit-cache
baseline:
  enabled: true
  file: .codefit-baseline
mcp:
  enabled: true
  expose_tools: ["codefit-scan-all"]
`

// R6: a config made only of declared keys loads to exactly the values it held
// before the format became strict.
func TestLoadValidConfigToTheSameValues(t *testing.T) {
	cfg, err := config.Load(writeConfig(t, everyDeclaredKeyBody))
	if err != nil {
		t.Fatalf("Load rejected a config made only of declared keys: %v", err)
	}
	on, off := true, false
	want := config.Config{
		Version: "1",
		Project: config.Project{
			Name: "demo", Language: "typescript", Framework: "next", Description: "a demo",
			PathCriticality: config.PathCriticality{
				Production: []string{"src/**"}, Test: []string{"**/*.test.ts"}, Example: []string{"examples/**"},
			},
		},
		Database: config.Database{Paradigm: "oltp", Type: "postgresql", SchemaPaths: []string{"prisma/schema.prisma"}, ORM: "prisma"},
		Sensors: config.Sensors{
			Security:   config.SecuritySensor{SensorToggle: config.SensorToggle{Enabled: &on}, TestSeverity: "downgrade"},
			Review:     config.SensorToggle{Enabled: &off},
			DB:         config.SensorToggle{Enabled: &on},
			Complexity: config.SensorToggle{Enabled: &off},
			Practices:  config.SensorToggle{Enabled: &off},
			Tests:      config.SensorToggle{Enabled: &off},
		},
		Report: config.Report{
			Output: "json", OutFile: "report.json", IncludeInfo: true,
			ScoreWeights: map[string]int{"security": 35, "review": 20, "db": 20, "complexity": 10, "tests": 10, "practices": 5},
		},
		Cache:    config.Cache{Enabled: true, Dir: ".codefit-cache"},
		Baseline: config.Baseline{Enabled: true, File: ".codefit-baseline"},
		MCP:      config.MCP{Enabled: true, ExposeTools: []string{"codefit-scan-all"}},
	}
	if !reflect.DeepEqual(*cfg, want) {
		t.Errorf("loaded config differs from the declared values:\n got  %+v\n want %+v", *cfg, want)
	}
}

// R5: the errors codefit already returned keep their exact text and line
// numbers. Each was measured on main 3c78534. A file that has one of these AND
// an unknown key still gets this message: the decode error stops the load
// before the strict pass runs, exactly as before.
func TestLoadKeepsExistingErrorsVerbatim(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // %[1]s is the config path
	}{
		{
			name: "wrong type",
			body: strictHead + "cache:\n  enabled: \"true\"\n",
			want: "decoding config %[1]q: yaml: unmarshal errors:\n  line 6: cannot unmarshal !!str `true` into bool",
		},
		{
			name: "wrong type next to an unknown key",
			body: strictHead + "knowledge: 1\ncache:\n  enabled: \"true\"\n",
			want: "decoding config %[1]q: yaml: unmarshal errors:\n  line 7: cannot unmarshal !!str `true` into bool",
		},
		{
			name: "duplicate key",
			body: strictHead + "cache:\n  enabled: true\ncache:\n  enabled: false\n",
			want: "decoding config %[1]q: yaml: unmarshal errors:\n  line 7: mapping key \"cache\" already defined at line 5",
		},
		{
			name: "syntax error",
			body: strictHead + "  path_criticality: [unclosed\n",
			want: "parsing config %[1]q: yaml: line 4: did not find expected ',' or ']'",
		},
		{
			name: "empty file",
			body: "",
			want: "%[1]s: project name is required\n%[1]s: project language is required",
		},
		{
			name: "invalid enum value",
			body: strictHead + "  framework: nextjs\n",
			want: "%[1]s:5: invalid framework \"nextjs\" (allowed: react, next, express, spring, fastapi, django)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, msg := loadErr(t, tc.body)
			if want := fmt.Sprintf(tc.want, path); msg != want {
				t.Errorf("error changed:\n got  %q\n want %q", msg, want)
			}
		})
	}
}

// R9: forms this change does NOT catch, each measured on the head tree. Every
// one of these still loads. A row that starts failing has been caught by a later
// change: move it out of this table and out of ADR 0101's list, do not delete
// the assertion silently.
func TestStrictLoadDeclaredNonCoverage(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		reason string
	}{
		{"sensors.security.enabled: false", strictHead + "sensors:\n  security:\n    enabled: false\n",
			"declared key no code reads: the security sensor still runs (pinned through the handler in internal/mcp)"},
		{"version other than 1", "version: \"9\"\n" + strings.TrimPrefix(strictHead, "version: \"1\"\n"),
			"declared key no code reads; its value is not validated"},
		{"report.output", strictHead + "report:\n  output: sarif\n", "declared key no code reads"},
		{"baseline.file", strictHead + "baseline:\n  file: other-baseline\n", "declared key no code reads: the baseline is always .codefit-baseline"},
		{"mcp.*", strictHead + "mcp:\n  enabled: false\n  expose_tools: [\"codefit-scan-db\"]\n", "declared keys no code reads: every tool is still served"},
		{"database.orm", strictHead + "database:\n  orm: prsma\n", "declared key no code reads; a misspelled value is not validated"},
		{"second YAML document", strictHead + "---\nknowledge: true\nignore:\n  paths: [\"src/**\"]\n",
			"only the first document of the file is read; a later one is never parsed into the config"},
		{"misspelled glob value", strictHead + "  path_criticality:\n    test: [\"scr/**\"]\n",
			"a glob is free text: one that matches nothing classifies nothing (pinned through the handler in internal/mcp)"},
		{"misspelled report.output value", strictHead + "report:\n  output: jsn\n", "values of keys no code reads are not validated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := config.Load(writeConfig(t, tc.body)); err != nil {
				t.Errorf("declared as NOT caught (%s), but Load now rejects it: %v", tc.reason, err)
			}
		})
	}
}
