package release

import (
	"maps"
	"strings"
	"testing"
)

// textEdit is one named edit of the REAL text of a file the lock reads. The
// anchor must occur exactly `count` times (1 when zero), so an edit whose
// anchor moved fails instead of measuring an unedited file. With `through`
// set, the edit replaces the span from `old` to the end of the first `through`
// after it (count must then be 1).
type textEdit struct {
	path     string
	old, new string
	through  string
	count    int
}

// applyEdits returns the sources with the edits applied, failing the test when
// an anchor is not where the edit expects it or the edit changes nothing.
func applyEdits(t *testing.T, base map[string]string, edits ...textEdit) map[string]string {
	t.Helper()
	out := maps.Clone(base)
	for _, e := range edits {
		src, ok := out[e.path]
		if !ok {
			t.Fatalf("edit targets %s, which the lock does not read", e.path)
		}
		n := e.count
		if n == 0 {
			n = 1
		}
		if got := strings.Count(src, e.old); got != n {
			t.Fatalf("%s: anchor %q occurs %d time(s), the edit expects %d; the real text moved and this case would measure nothing",
				e.path, e.old, got, n)
		}
		edited := strings.Replace(src, e.old, e.new, n)
		if e.through != "" {
			start := strings.Index(src, e.old)
			end := strings.Index(src[start:], e.through)
			if n != 1 || end < 0 {
				t.Fatalf("%s: span from %q through %q not found once; this case would measure nothing", e.path, e.old, e.through)
			}
			edited = src[:start] + e.new + src[start+end+len(e.through):]
		}
		if edited == src {
			t.Fatalf("%s: the edit did not change the text; this case would measure nothing", e.path)
		}
		out[e.path] = edited
	}
	return out
}

// realSourcesGreen reads the real files and fails the test unless the lock is
// green on them: a table run against an already-red tree would pass by vacuum.
func realSourcesGreen(t *testing.T) map[string]string {
	t.Helper()
	src := readLockSources(t, repoRoot(t))
	in, err := parseLockInputs(src)
	if err != nil {
		t.Fatal(err)
	}
	if problems := runLock(in); len(problems) > 0 {
		t.Fatalf("the lock is already red on the real files; the table would measure nothing:\n%s", strings.Join(problems, "\n"))
	}
	return src
}

// The step anchors the edits below reuse. Each is unique in its file.
const (
	ciTaggedTestName   = "      - name: go test (release build tags)\n"
	ciTaggedTestRun    = `run: go test -count=1 -tags "$RELEASE_TAGS" ./...`
	ciTaggedTestEnv    = "        env:\n          CGO_ENABLED: \"0\"\n        run: go test -count=1 -tags"
	ciCrossCompileName = "      - name: cross-compile (release build tags, every release target)\n"
	ciCrossCompileEnv  = "        env:\n          CGO_ENABLED: \"0\"\n        run: |\n          for target"
	ciTestJobName      = "    name: test & build\n"
	ciSelfAuditRun     = "run: go test -count=1 -run TestSelfAudit ./internal/sensors/security/"
	ciUntaggedName     = "      - name: cross-compile (no build tags, as go install builds)\n"
	ciUntaggedLinux    = "          GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/codefit\n"
	ciUntaggedWindows  = "          GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/codefit\n"
	ciUntaggedEnv      = "        env:\n          CGO_ENABLED: \"0\"\n        run: |\n          GOOS=linux"
	ciPullRequest      = "  pull_request:\n    branches: [main]\n"
	ciSetupGoTest      = "      - uses: actions/setup-go@v5\n        with:\n          go-version: \"1.26.11\"\n          cache: true\n"
	relTestName        = "      - name: go test (release build tags)\n"
	relTestEnv         = "        env:\n          CGO_ENABLED: \"0\"\n        run: go test -count=1 -tags"
)

// TestLockCatchesNeutralisingEdits: each case is the real workflow text with
// one named edit that would let CI or a release pass without running what the
// lock guards (M01-M19 from the census on main 11246c8, the shell forms tried
// for R5 that the whole-block match catches, and the earlier controls C01-C04).
// The edited text goes through the same parser as the lock, and the case wants
// a red message carrying the expected rule and naming where.
func TestLockCatchesNeutralisingEdits(t *testing.T) {
	base := realSourcesGreen(t)
	cases := []struct {
		id    string
		edits []textEdit
		rule  string
		where []string // fragments the red message must name: file, job, step or key
	}{
		{"M01 RELEASE_TAGS redefined at job level, empty",
			[]textEdit{{path: ciPath, old: ciTestJobName, new: ciTestJobName + "    env:\n      RELEASE_TAGS: \"\"\n"}},
			"release-env-scope", []string{ciPath, `job "test"`, "env RELEASE_TAGS"}},
		{"M02 RELEASE_TAGS redefined at step level",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, "        run:", "          RELEASE_TAGS: nothing\n        run:", 1)}},
			"release-env-scope", []string{ciPath, `job "test"`, `"go test (release build tags)"`}},
		{"M03 continue-on-error on the tagged test step",
			[]textEdit{{path: ciPath, old: ciTaggedTestName, new: ciTaggedTestName + "        continue-on-error: true\n"}},
			"continue-on-error", []string{ciPath, `job "test"`, `"go test (release build tags)"`}},
		{"M04 if: false on the tagged cross-compile step",
			[]textEdit{{path: ciPath, old: ciCrossCompileName, new: ciCrossCompileName + "        if: false\n"}},
			"if", []string{ciPath, `job "test"`, `"cross-compile (release build tags, every release target)"`}},
		{"M05 -run NONE on the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: `run: go test -count=1 -run NONE -tags "$RELEASE_TAGS" ./...`}},
			"gated-command", []string{ciPath, `job "test"`, `"go test (release build tags)"`, "required command missing"}},
		{"M06 || true after the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: ciTaggedTestRun + " || true"}},
			"gated-command", []string{ciPath, `job "test"`, `"go test (release build tags)"`, "required command missing"}},
		{"M07 the loop echoes the targets and builds only the host",
			[]textEdit{{path: ciPath,
				old: `GOOS="${target%/*}" GOARCH="${target#*/}" go build -tags "$RELEASE_TAGS" -o /dev/null ./cmd/codefit` + "\n          done",
				new: `echo "$target"` + "\n          done\n          go build -tags \"$RELEASE_TAGS\" -o /dev/null ./cmd/codefit"}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (release build tags, every release target)"`}},
		{"M08 pull_request trigger removed",
			[]textEdit{{path: ciPath, old: ciPullRequest, new: ""}},
			"trigger", []string{ciPath, "on.pull_request"}},
		{"M09 paths filter on the pull_request trigger",
			[]textEdit{{path: ciPath, old: ciPullRequest, new: ciPullRequest + "    paths: ['docs/**']\n"}},
			"trigger", []string{ciPath, "on.pull_request.paths"}},
		{"M10 if: on the test job, push only",
			[]textEdit{{path: ciPath, old: ciTestJobName, new: ciTestJobName + "    if: github.event_name == 'push'\n"}},
			"if", []string{ciPath, `job "test"`}},
		{"M11 if: always() on the goreleaser job",
			[]textEdit{{path: releasePath, old: "    needs: test\n", new: "    needs: test\n    if: always()\n"}},
			"if", []string{releasePath, `job "goreleaser"`}},
		{"M12 continue-on-error on the release test step",
			[]textEdit{{path: releasePath, old: relTestName, new: relTestName + "        continue-on-error: true\n"}},
			"continue-on-error", []string{releasePath, `job "test"`, `"go test (release build tags)"`}},
		{"M13 go-version-file instead of go-version in both release jobs",
			[]textEdit{{path: releasePath, old: `go-version: "1.26.11"`, new: "go-version-file: go.mod", count: 2}},
			"go-version", []string{releasePath, `job "test"`, "go-version-file"}},
		{"M14 if: false on the release test job",
			[]textEdit{{path: releasePath, old: "    name: test under the release build tags\n", new: "    name: test under the release build tags\n    if: false\n"}},
			"if", []string{releasePath, `job "test"`}},
		{"M15 GOFLAGS on the tagged test step",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, "        run:", "          GOFLAGS: -tags=other\n        run:", 1)}},
			"goflags", []string{ciPath, `job "test"`, `"go test (release build tags)"`}},
		{"M16c the tagged test only echoed inside a block scalar",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          echo go test -count=1 -tags \"$RELEASE_TAGS\" ./..."}},
			"gated-command", []string{ciPath, `job "test"`, `"go test (release build tags)"`, "required command missing"}},
		{"M17 self-audit step no longer runs the self-audit",
			[]textEdit{{path: ciPath, old: ciSelfAuditRun, new: "run: echo no self-audit"}},
			"gated-command", []string{ciPath, `job "test"`, `"self-audit (codefit audits its own code)"`, "required command missing"}},
		{"M18 GOFLAGS at workflow level",
			[]textEdit{{path: ciPath, old: "  RELEASE_TARGETS: linux/amd64", new: "  GOFLAGS: \"-run=NONE\"\n  RELEASE_TARGETS: linux/amd64"}},
			"goflags", []string{ciPath, "env GOFLAGS"}},
		{"M19 GOFLAGS on the goreleaser step",
			[]textEdit{{path: releasePath, old: "        env:\n          GITHUB_TOKEN:", new: "        env:\n          GOFLAGS: -tags=other\n          GITHUB_TOKEN:"}},
			"goflags", []string{releasePath, `job "goreleaser"`, "goreleaser/goreleaser-action"}},

		// Shell forms tried for R5: the whole-block match catches each of them.
		{"shell: set +e on an earlier line",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          set +e\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./...\n          echo done"}},
			"gated-command", []string{ciPath, `"go test (release build tags)"`}},
		{"shell: exit 0 before the command",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          exit 0\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./..."}},
			"gated-command", []string{ciPath, `"go test (release build tags)"`}},
		{"shell: ; true after the command",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: ciTaggedTestRun + "; true"}},
			"gated-command", []string{ciPath, `"go test (release build tags)"`}},
		{"shell: || : after the command (in a block scalar: a plain one does not parse)",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./... || :"}},
			"gated-command", []string{ciPath, `"go test (release build tags)"`}},
		{"continue-on-error written as an expression",
			[]textEdit{{path: ciPath, old: ciTaggedTestName, new: ciTaggedTestName + "        continue-on-error: ${{ true }}\n"}},
			"continue-on-error", []string{ciPath, `"go test (release build tags)"`}},

		// Positive controls of rule f and rule g: a lock that decodes nothing, or
		// finds no Go version to compare, is red, not green.
		{"trigger map decodes to nothing",
			[]textEdit{{path: ciPath, old: "\non:\n  push:", new: "\n\"on-renamed\":\n  push:"}},
			"trigger", []string{ciPath, "key on"}},
		{"push trigger widened to every branch",
			[]textEdit{{path: ciPath, old: "  push:\n    branches: [main]\n", new: "  push:\n"}},
			"trigger", []string{ciPath, "on.push"}},
		{"setup-go with no go-version",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "          go-version: \"1.26.11\"\n", "", 1)}},
			"go-version", []string{ciPath, `job "test"`, "actions/setup-go"}},
		{"setup-go on another Go version",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "1.26.11", "1.26.10", 1)}},
			"go-version", []string{ciPath, `job "test"`, "1.26.10"}},
		{"setup-go swapped for another action",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "actions/setup-go@v5", "example/setup-go@v5", 1)}},
			"go-version", []string{ciPath, `job "test"`, "no actions/setup-go step"}},

		// R1 and R2: the self-audit runs uncached; the untagged cross-compile
		// builds both targets, with no tags and CGO off.
		{"R1 the self-audit without -count=1",
			[]textEdit{{path: ciPath, old: ciSelfAuditRun, new: "run: go test -run TestSelfAudit ./internal/sensors/security/"}},
			"gated-command", []string{ciPath, `job "test"`, `"self-audit (codefit audits its own code)"`, "required command missing"}},
		{"R2 the untagged cross-compile step removed",
			[]textEdit{{path: ciPath, old: ciUntaggedName, through: ciUntaggedWindows + "\n", new: ""}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`, "required command missing"}},
		{"R2 the untagged cross-compile drops windows/amd64",
			[]textEdit{{path: ciPath, old: ciUntaggedWindows, new: ""}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`}},
		{"R2 the untagged cross-compile drops linux/arm64",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux, new: ""}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`}},
		{"R2 the untagged cross-compile carries the release tags",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux, new: strings.Replace(ciUntaggedLinux, "go build", `go build -tags "$RELEASE_TAGS"`, 1)}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`}},
		{"R2 the untagged cross-compile carries an empty -tags",
			[]textEdit{{path: ciPath, old: ciUntaggedWindows, new: strings.Replace(ciUntaggedWindows, "go build", `go build -tags ""`, 1)}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`}},
		{"R2 the untagged cross-compile loops over a variable",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux + ciUntaggedWindows,
				new: "          for target in $UNTAGGED_TARGETS; do\n            GOOS=\"${target%/*}\" GOARCH=\"${target#*/}\" go build -o /dev/null ./cmd/codefit\n          done\n"}},
			"gated-command", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`}},
		{"R2 the untagged cross-compile without CGO_ENABLED=0",
			[]textEdit{{path: ciPath, old: ciUntaggedEnv, new: "        run: |\n          GOOS=linux"}},
			"cgo-off", []string{ciPath, `job "test"`, `"cross-compile (no build tags, as go install builds)"`, "CGO_ENABLED"}},

		// Controls that were already red before this change, kept red.
		{"C01 RELEASE_TAGS value drifts from .goreleaser.yaml",
			[]textEdit{{path: ciPath, old: "  RELEASE_TAGS: grammar_subset,grammar_subset_typescript,grammar_subset_tsx\n  RELEASE_TARGETS", new: "  RELEASE_TAGS: grammar_subset\n  RELEASE_TARGETS"}},
			"tags-drift", []string{ciPath, "env RELEASE_TAGS"}},
		{"C02 a release target dropped from RELEASE_TARGETS",
			[]textEdit{{path: ciPath, old: "RELEASE_TARGETS: linux/amd64 linux/arm64 windows/amd64 darwin/arm64", new: "RELEASE_TARGETS: linux/amd64 linux/arm64 windows/amd64"}},
			"targets-drift", []string{ciPath, "env RELEASE_TARGETS"}},
		{"C03 -count=1 dropped from the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: `run: go test -tags "$RELEASE_TAGS" ./...`}},
			"gated-command", []string{ciPath, `"go test (release build tags)"`}},
		{"C04 goreleaser no longer needs the test job",
			[]textEdit{{path: releasePath, old: "    needs: test\n", new: ""}},
			"publish-after-tests", []string{releasePath, `job "goreleaser"`}},
		{"C05 the tagged test runs with CGO on",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, `"0"`, `"1"`, 1)}},
			"cgo-off", []string{ciPath, `job "test"`, `"go test (release build tags)"`}},
		{"C06 the tagged cross-compile runs with CGO on",
			[]textEdit{{path: ciPath, old: ciCrossCompileEnv, new: strings.Replace(ciCrossCompileEnv, `"0"`, `"1"`, 1)}},
			"cgo-off", []string{ciPath, `job "test"`, `"cross-compile (release build tags, every release target)"`}},
		{"C07 the release test runs with CGO on",
			[]textEdit{{path: releasePath, old: relTestEnv, new: strings.Replace(relTestEnv, `"0"`, `"1"`, 1)}},
			"publish-after-tests", []string{releasePath, `job "goreleaser"`, "CGO_ENABLED"}},
		{"C08 a literal tag list on a step that is not gated",
			[]textEdit{{path: ciPath, old: "        run: go build ./...\n", new: "        run: go build -tags grammar_subset ./...\n"}},
			"tags-only-via-env", []string{ciPath, `job "test"`, `"build without CGO"`}},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			in, err := parseLockInputs(applyEdits(t, base, c.edits...))
			if err != nil {
				t.Fatalf("the edited text does not parse, so this case measures the parser, not rule %s: %v", c.rule, err)
			}
			problems := runLock(in)
			tag := "[rule " + c.rule + "]"
			for _, p := range problems {
				if strings.Contains(p, tag) && containsAll(p, c.where) {
					return
				}
			}
			t.Errorf("the lock let this edit through: no red message carries %s and names %q; it reported:\n%s",
				tag, c.where, strings.Join(problems, "\n"))
		})
	}
}

// TestLockDeclaredBlindSpots: forms the lock does NOT catch, each measured on
// the real text with one edit and each with its reason. The lock must stay
// green on every one; a form that turns red has been closed and belongs in the
// table above and out of the declared list in doc.go.
func TestLockDeclaredBlindSpots(t *testing.T) {
	base := realSourcesGreen(t)
	cases := []struct {
		id     string
		edits  []textEdit
		reason string
	}{
		{"M20 the Makefile cross-compile drops a target",
			[]textEdit{{path: makefilePath, old: "\tGOOS=darwin  GOARCH=arm64 go build", new: "\t# GOOS=darwin  GOARCH=arm64 go build"}},
			"the lock reads only the Makefile TAGS assignment, not its recipes"},
		{"a make target the workflows could delegate to changes its body",
			[]textEdit{{path: makefilePath, old: "test:\n\tgo test ./...\n", new: "test:\n\ttrue\n"}},
			"the lock matches a step's command line; it never reads the body of a make target or script that line calls"},
		{"an action reference swapped for another",
			[]textEdit{{path: ciPath, old: "      - uses: actions/checkout@v4\n\n      - name: guard", new: "      - uses: example/checkout@v4\n\n      - name: guard"}},
			"the lock recognises setup-go and goreleaser by name and pins no other action reference"},
		{"a shell: override on a gated step",
			[]textEdit{{path: ciPath, old: ciTaggedTestName, new: ciTaggedTestName + "        shell: \"true {0}\"\n"}},
			"the lock reads the run block, not the shell that executes it"},
		{"a workflow-level defaults.run.shell",
			[]textEdit{{path: ciPath, old: "\npermissions:\n", new: "\ndefaults:\n  run:\n    shell: \"true {0}\"\n\npermissions:\n"}},
			"the lock reads the run block, not the shell that executes it"},
		{"a working-directory: on a gated step",
			[]textEdit{{path: ciPath, old: ciTaggedTestName, new: ciTaggedTestName + "        working-directory: internal/version\n"}},
			"the lock reads the command, not the directory it runs in, which narrows ./... to that subtree"},
		{"an earlier step writes GOFLAGS to $GITHUB_ENV",
			[]textEdit{{path: ciPath, old: "          echo \"OK: no 'name.*' catch-all patterns in .gitignore\"\n",
				new: "          echo \"OK: no 'name.*' catch-all patterns in .gitignore\"\n          echo \"GOFLAGS=-run=NONE\" >> \"$GITHUB_ENV\"\n"}},
			"the lock reads env keys written in YAML, not variables a step exports at run time"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			in, err := parseLockInputs(applyEdits(t, base, c.edits...))
			if err != nil {
				t.Fatalf("the edited text does not parse, so this case measures nothing: %v", err)
			}
			if problems := runLock(in); len(problems) > 0 {
				t.Errorf("declared blind spot (%s) is now caught; move it to TestLockCatchesNeutralisingEdits and out of doc.go:\n%s",
					c.reason, strings.Join(problems, "\n"))
			}
		})
	}
}

func containsAll(s string, parts []string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}
