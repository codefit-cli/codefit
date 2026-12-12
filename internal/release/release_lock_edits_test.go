package release

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

// editsTestFile is named in every "the real text changed" failure, so whoever
// edits a workflow knows which case to update.
const editsTestFile = "internal/release/release_lock_edits_test.go"

// textEdit is one named edit of the REAL text of a file the lock reads.
//
// A plain edit replaces `old` with `new`; the anchor must occur exactly `count`
// times (1 when zero), so an edit whose anchor moved fails instead of measuring
// an unedited file. With `through` set, the edit replaces the span from `old` to
// the end of the first `through` after it (count must then be 1). With `apply`
// set, the edit is that function (old, new, through and count are unused); it
// returns an error when the text does not have the shape it edits.
type textEdit struct {
	path     string
	old, new string
	through  string
	count    int
	apply    func(src string) (string, error)
}

// staleCase fails a case whose edit no longer fits the real text. The table
// runs only after realSourcesGreen, so the lock's checks on the real files are
// green whenever this fires: the case went stale, the lock did not.
func staleCase(t *testing.T, format string, args ...any) {
	t.Helper()
	t.Fatalf("the real text changed under this case's edit: %s\n"+
		"    the lock's checks on the real files are green (realSourcesGreen passed before the table ran),\n"+
		"    so this is the case going stale, not the lock: update case %q in %s",
		fmt.Sprintf(format, args...), t.Name(), editsTestFile)
}

// applyEdits returns the sources with the edits applied, failing the test when
// an edit does not fit the real text or changes nothing.
func applyEdits(t *testing.T, base map[string]string, edits ...textEdit) map[string]string {
	t.Helper()
	out := maps.Clone(base)
	for _, e := range edits {
		src, ok := out[e.path]
		if !ok {
			t.Fatalf("edit targets %s, which the lock does not read; fix case %q in %s", e.path, t.Name(), editsTestFile)
		}
		var edited string
		switch {
		case e.apply != nil:
			var err error
			if edited, err = e.apply(src); err != nil {
				staleCase(t, "%s: %v", e.path, err)
			}
		default:
			n := e.count
			if n == 0 {
				n = 1
			}
			if got := strings.Count(src, e.old); got != n {
				staleCase(t, "%s: anchor %q occurs %d time(s), the edit expects %d", e.path, e.old, got, n)
			}
			edited = strings.Replace(src, e.old, e.new, n)
			if e.through != "" {
				start := strings.Index(src, e.old)
				end := strings.Index(src[start:], e.through)
				if n != 1 || end < 0 {
					staleCase(t, "%s: span from %q through %q not found once", e.path, e.old, e.through)
				}
				edited = src[:start] + e.new + src[start+end+len(e.through):]
			}
		}
		if edited == src {
			staleCase(t, "%s: the edit did not change the text", e.path)
		}
		out[e.path] = edited
	}
	return out
}

// jobHeader is the line that opens a job in a workflow, unique by construction.
func jobHeader(job string) string { return "\n  " + job + ":\n" }

// jobBody returns where the job's body starts and ends: from the line after its
// header to the first non-blank, non-comment line indented two spaces or less.
func jobBody(src, job string) (int, int, error) {
	header := jobHeader(job)
	if n := strings.Count(src, header); n != 1 {
		return 0, 0, fmt.Errorf("job header %q occurs %d time(s), the edit expects 1", header, n)
	}
	start := strings.Index(src, header) + len(header)
	end := start
	for _, line := range strings.SplitAfter(src[start:], "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(line, "   ") {
			break
		}
		end += len(line)
	}
	return start, end, nil
}

// jobKeyEdit inserts `text` (whole lines, indented four spaces) right after the
// job's header line.
func jobKeyEdit(path, job, text string) textEdit {
	return textEdit{path: path, apply: func(src string) (string, error) {
		start, _, err := jobBody(src, job)
		if err != nil {
			return "", err
		}
		return src[:start] + text + src[start:], nil
	}}
}

// jobEnvEdit sets KEY: value in the job's env block, adding the block when the
// job has none, so the case fits whether or not the job already has an env.
func jobEnvEdit(path, job, key, value string) textEdit {
	entry := "      " + key + ": " + value + "\n"
	return textEdit{path: path, apply: func(src string) (string, error) {
		start, end, err := jobBody(src, job)
		if err != nil {
			return "", err
		}
		at := start
		for _, line := range strings.SplitAfter(src[start:end], "\n") {
			at += len(line)
			if line == "    env:\n" {
				return src[:at] + entry + src[at:], nil
			}
		}
		return src[:start] + "    env:\n" + entry + src[start:], nil
	}}
}

// realSourcesGreen reads the real files and fails the test unless the lock is
// green on them: a table run against an already-red tree would pass by vacuum.
func realSourcesGreen(t *testing.T) (map[string]string, lockInputs) {
	t.Helper()
	src := readLockSources(t, repoRoot(t))
	in, err := parseLockInputs(src)
	if err != nil {
		t.Fatal(err)
	}
	if problems := runLock(in); len(problems) > 0 {
		t.Fatalf("the lock is already red on the real files; the table would measure nothing:\n%s", strings.Join(problems, "\n"))
	}
	return src, in
}

// stepNames are the two names of a gated step: the one in the lock's spec, which
// gated-command messages carry, and the one the step has in the real workflow,
// which messages located at the step carry. Both are looked up by command, so a
// rename of the step alone does not break a case.
type stepNames struct{ spec, real string }

// lookupGated finds the lock's gated step whose first command line is firstLine,
// and the real step that runs it.
func lookupGated(t *testing.T, in lockInputs, path, firstLine string) stepNames {
	t.Helper()
	for _, g := range gatedSteps(in) {
		if g.path != path || len(g.lines) == 0 || g.lines[0] != firstLine {
			continue
		}
		wf := in.workflows[path]
		if _, _, step, ok := wf.findExact(g.jobs(wf), g.lines); ok {
			return stepNames{spec: g.name, real: step.Name}
		}
	}
	t.Fatalf("%s: no gated step of the lock starts with %q and runs in the real workflow; update %s",
		path, firstLine, editsTestFile)
	return stepNames{}
}

// realStepName is the real name of the step whose whole run block is `lines`.
func realStepName(t *testing.T, in lockInputs, path string, lines ...string) string {
	t.Helper()
	wf := in.workflows[path]
	if _, _, step, ok := wf.findExact(wf.jobNames(), lines); ok {
		return step.Name
	}
	t.Fatalf("%s: no step runs exactly %q; update %s", path, lines, editsTestFile)
	return ""
}

// The text anchors the edits below reuse. Each is unique in its file; none
// depends on a step's name.
const (
	ciTaggedTestRun      = `run: go test -count=1 -tags "$RELEASE_TAGS" ./...`
	taggedTestRunLine    = "        " + ciTaggedTestRun + "\n" // the same line in ci.yml and release.yml
	ciTaggedTestEnv      = "        env:\n          CGO_ENABLED: \"0\"\n        run: go test -count=1 -tags"
	ciCrossCompileRun    = "        run: |\n          for target"
	ciCrossCompileEnv    = "        env:\n          CGO_ENABLED: \"0\"\n" + ciCrossCompileRun
	ciSelfAuditRun       = "run: go test -count=1 -run TestSelfAudit ./internal/sensors/security/"
	ciSelfAuditEnv       = "        env:\n          CGO_ENABLED: \"0\"\n        " + ciSelfAuditRun
	ciUntaggedLinux      = "          GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/codefit\n"
	ciUntaggedWindows    = "          GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/codefit\n"
	ciUntaggedEnv        = "        env:\n          CGO_ENABLED: \"0\"\n        run: |\n          GOOS=linux"
	ciBuildNoCGORun      = "        run: go build ./...\n"
	ciGuardLastLine      = "          echo \"OK: no 'name.*' catch-all patterns in .gitignore\"\n"
	ciPullRequest        = "  pull_request:\n    branches: [main]\n"
	ciSetupGoTest        = "      - uses: actions/setup-go@v5\n        with:\n          go-version: \"1.26.12\"\n          cache: true\n"
	relVetRunLine        = "        run: go vet -tags \"$RELEASE_TAGS\" ./...\n"
	relTestEnv           = "        env:\n          CGO_ENABLED: \"0\"\n        run: go test -count=1 -tags"
	selfAuditCommandLine = "go test -count=1 -run TestSelfAudit ./internal/sensors/security/"
)

// afterGuard appends run lines to the guard step, an early step of job test.
func afterGuard(lines string) textEdit {
	return textEdit{path: ciPath, old: ciGuardLastLine, new: ciGuardLastLine + lines}
}

// beforeTaggedTest inserts step-level lines before the tagged test's run line.
func beforeTaggedTest(path, lines string) textEdit {
	return textEdit{path: path, old: taggedTestRunLine, new: lines + taggedTestRunLine}
}

// TestLockCatchesNeutralisingEdits: each case is the real workflow text with
// one named edit that would let CI or a release pass without running what the
// lock guards (M01-M19 from the census on main 11246c8, the shell forms tried
// for R5 that the whole-block match catches, Go env writes, and the earlier
// controls C01-C04). The edited text goes through the same parser as the lock,
// and the case wants a red message carrying the expected rule and naming where.
func TestLockCatchesNeutralisingEdits(t *testing.T) {
	base, in := realSourcesGreen(t)
	tagged := lookupGated(t, in, ciPath, releaseTestLine)
	cross := lookupGated(t, in, ciPath, "for target in $"+targetsEnv+"; do")
	untagged := lookupGated(t, in, ciPath, untaggedBuildLines(in.build.main)[0])
	selfAudit := lookupGated(t, in, ciPath, selfAuditCommandLine)
	relTest := lookupGated(t, in, releasePath, releaseTestLine)
	buildNoCGO := realStepName(t, in, ciPath, "go build ./...")
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	spec := func(names stepNames) string { return "step " + q(names.spec) }

	cases := []struct {
		id    string
		edits []textEdit
		rule  string
		where []string // fragments the red message must name: file, job, step or key
	}{
		{"M01 RELEASE_TAGS redefined at job level, empty",
			[]textEdit{jobEnvEdit(ciPath, ciTestJob, tagsEnv, `""`)},
			"release-env-scope", []string{ciPath, `job "test"`, "env RELEASE_TAGS"}},
		{"M02 RELEASE_TAGS redefined at step level",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, "        run:", "          RELEASE_TAGS: nothing\n        run:", 1)}},
			"release-env-scope", []string{ciPath, `job "test"`, q(tagged.real)}},
		{"M03 continue-on-error on the tagged test step",
			[]textEdit{beforeTaggedTest(ciPath, "        continue-on-error: true\n")},
			"continue-on-error", []string{ciPath, `job "test"`, q(tagged.real)}},
		{"M04 if: false on the tagged cross-compile step",
			[]textEdit{{path: ciPath, old: ciCrossCompileRun, new: "        if: false\n" + ciCrossCompileRun}},
			"if", []string{ciPath, `job "test"`, q(cross.real)}},
		{"M05 -run NONE on the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: `run: go test -count=1 -run NONE -tags "$RELEASE_TAGS" ./...`}},
			"gated-command", []string{ciPath, `job "test"`, spec(tagged), "required command missing"}},
		{"M06 || true after the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: ciTaggedTestRun + " || true"}},
			"gated-command", []string{ciPath, `job "test"`, spec(tagged), "required command missing"}},
		{"M07 the loop echoes the targets and builds only the host",
			[]textEdit{{path: ciPath,
				old: `GOOS="${target%/*}" GOARCH="${target#*/}" go build -tags "$RELEASE_TAGS" -o /dev/null ./cmd/codefit` + "\n          done",
				new: `echo "$target"` + "\n          done\n          go build -tags \"$RELEASE_TAGS\" -o /dev/null ./cmd/codefit"}},
			"gated-command", []string{ciPath, `job "test"`, spec(cross)}},
		{"M08 pull_request trigger removed",
			[]textEdit{{path: ciPath, old: ciPullRequest, new: ""}},
			"trigger", []string{ciPath, "on.pull_request"}},
		{"M09 paths filter on the pull_request trigger",
			[]textEdit{{path: ciPath, old: ciPullRequest, new: ciPullRequest + "    paths: ['docs/**']\n"}},
			"trigger", []string{ciPath, "on.pull_request.paths"}},
		{"M10 if: on the test job, push only",
			[]textEdit{jobKeyEdit(ciPath, ciTestJob, "    if: github.event_name == 'push'\n")},
			"if", []string{ciPath, `job "test"`}},
		{"M11 if: always() on the goreleaser job",
			[]textEdit{jobKeyEdit(releasePath, "goreleaser", "    if: always()\n")},
			"if", []string{releasePath, `job "goreleaser"`}},
		{"M12 continue-on-error on the release test step",
			[]textEdit{beforeTaggedTest(releasePath, "        continue-on-error: true\n")},
			"continue-on-error", []string{releasePath, `job "test"`, q(relTest.real)}},
		{"M13 go-version-file instead of go-version in both release jobs",
			[]textEdit{{path: releasePath, old: `go-version: "1.26.12"`, new: "go-version-file: go.mod", count: 2}},
			"go-version", []string{releasePath, `job "test"`, "go-version-file"}},
		{"M14 if: false on the release test job",
			[]textEdit{jobKeyEdit(releasePath, "test", "    if: false\n")},
			"if", []string{releasePath, `job "test"`}},
		{"M15 GOFLAGS on the tagged test step",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, "        run:", "          GOFLAGS: -tags=other\n        run:", 1)}},
			"goflags", []string{ciPath, `job "test"`, q(tagged.real)}},
		{"M16c the tagged test only echoed inside a block scalar",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          echo go test -count=1 -tags \"$RELEASE_TAGS\" ./..."}},
			"gated-command", []string{ciPath, `job "test"`, spec(tagged), "required command missing"}},
		{"M17 self-audit step no longer runs the self-audit",
			[]textEdit{{path: ciPath, old: ciSelfAuditRun, new: "run: echo no self-audit"}},
			"gated-command", []string{ciPath, `job "test"`, spec(selfAudit), "required command missing"}},
		{"M18 GOFLAGS at workflow level",
			[]textEdit{{path: ciPath, old: "  RELEASE_TARGETS: linux/amd64", new: "  GOFLAGS: \"-run=NONE\"\n  RELEASE_TARGETS: linux/amd64"}},
			"goflags", []string{ciPath, "env GOFLAGS"}},
		{"M19 GOFLAGS on the goreleaser step",
			[]textEdit{{path: releasePath, old: "        env:\n          GITHUB_TOKEN:", new: "        env:\n          GOFLAGS: -tags=other\n          GITHUB_TOKEN:"}},
			"goflags", []string{releasePath, `job "goreleaser"`, "goreleaser/goreleaser-action"}},

		// The Go env file: `go env -w` and GOENV set GOFLAGS (or any go variable)
		// for every later go command without a YAML GOFLAGS key.
		{"go env -w GOFLAGS in an earlier step of ci.yml",
			[]textEdit{{path: ciPath, old: ciGuardLastLine, new: ciGuardLastLine + "          go env -w GOFLAGS=-run=NONE\n"}},
			"go-env", []string{ciPath, `job "test"`, "go env -w GOFLAGS=-run=NONE"}},
		{"go env -w GOFLAGS in an earlier step of release.yml",
			[]textEdit{{path: releasePath, old: relVetRunLine, new: relVetRunLine + "\n      - name: configure go\n        run: go env -w GOFLAGS=-run=NONE\n"}},
			"go-env", []string{releasePath, `job "test"`, `"configure go"`}},
		{"GOENV at job level",
			[]textEdit{jobEnvEdit(ciPath, ciTestJob, "GOENV", ".github/goenv")},
			"go-env", []string{ciPath, `job "test"`, "env GOENV"}},

		// Shell forms tried for R5: the whole-block match catches each of them.
		{"shell: set +e on an earlier line",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          set +e\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./...\n          echo done"}},
			"gated-command", []string{ciPath, spec(tagged)}},
		{"shell: exit 0 before the command",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          exit 0\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./..."}},
			"gated-command", []string{ciPath, spec(tagged)}},
		{"shell: ; true after the command",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: ciTaggedTestRun + "; true"}},
			"gated-command", []string{ciPath, spec(tagged)}},
		{"shell: || : after the command (in a block scalar: a plain one does not parse)",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: "run: |\n          go test -count=1 -tags \"$RELEASE_TAGS\" ./... || :"}},
			"gated-command", []string{ciPath, spec(tagged)}},
		{"continue-on-error written as an expression",
			[]textEdit{beforeTaggedTest(ciPath, "        continue-on-error: ${{ true }}\n")},
			"continue-on-error", []string{ciPath, q(tagged.real)}},
		{"if: with an empty value (a YAML null is still present)",
			[]textEdit{beforeTaggedTest(ciPath, "        if:\n")},
			"if", []string{ciPath, `job "test"`, q(tagged.real)}},

		// Positive controls of rule f and rule g: a lock that decodes nothing, or
		// finds no Go version to compare, is red, not green.
		{"trigger map decodes to nothing",
			[]textEdit{{path: ciPath, old: "\non:\n  push:", new: "\n\"on-renamed\":\n  push:"}},
			"trigger", []string{ciPath, "key on"}},
		{"push trigger widened to every branch",
			[]textEdit{{path: ciPath, old: "  push:\n    branches: [main]\n", new: "  push:\n"}},
			"trigger", []string{ciPath, "on.push"}},
		{"setup-go with no go-version",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "          go-version: \"1.26.12\"\n", "", 1)}},
			"go-version", []string{ciPath, `job "test"`, "actions/setup-go"}},
		{"setup-go on another Go version",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "1.26.12", "1.26.11", 1)}},
			"go-version", []string{ciPath, `job "test"`, "1.26.11"}},
		{"setup-go swapped for another action",
			[]textEdit{{path: ciPath, old: ciSetupGoTest, new: strings.Replace(ciSetupGoTest, "actions/setup-go@v5", "example/setup-go@v5", 1)}},
			"go-version", []string{ciPath, `job "test"`, "no actions/setup-go step"}},

		// R1 and R2: the self-audit runs uncached; the untagged cross-compile
		// builds both targets, with no tags and CGO off.
		{"R1 the self-audit without -count=1",
			[]textEdit{{path: ciPath, old: ciSelfAuditRun, new: "run: go test -run TestSelfAudit ./internal/sensors/security/"}},
			"gated-command", []string{ciPath, `job "test"`, spec(selfAudit), "required command missing"}},
		{"R2 the untagged cross-compile step removed",
			[]textEdit{{path: ciPath, old: "      - name: " + untagged.real + "\n", through: ciUntaggedWindows + "\n", new: ""}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged), "required command missing"}},
		{"R2 the untagged cross-compile drops windows/amd64",
			[]textEdit{{path: ciPath, old: ciUntaggedWindows, new: ""}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged)}},
		{"R2 the untagged cross-compile drops linux/arm64",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux, new: ""}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged)}},
		{"R2 the untagged cross-compile carries the release tags",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux, new: strings.Replace(ciUntaggedLinux, "go build", `go build -tags "$RELEASE_TAGS"`, 1)}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged)}},
		{"R2 the untagged cross-compile carries an empty -tags",
			[]textEdit{{path: ciPath, old: ciUntaggedWindows, new: strings.Replace(ciUntaggedWindows, "go build", `go build -tags ""`, 1)}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged)}},
		{"R2 the untagged cross-compile loops over a variable",
			[]textEdit{{path: ciPath, old: ciUntaggedLinux + ciUntaggedWindows,
				new: "          for target in $UNTAGGED_TARGETS; do\n            GOOS=\"${target%/*}\" GOARCH=\"${target#*/}\" go build -o /dev/null ./cmd/codefit\n          done\n"}},
			"gated-command", []string{ciPath, `job "test"`, spec(untagged)}},
		{"R2 the untagged cross-compile without CGO_ENABLED=0",
			[]textEdit{{path: ciPath, old: ciUntaggedEnv, new: "        run: |\n          GOOS=linux"}},
			"cgo-off", []string{ciPath, `job "test"`, q(untagged.real), "CGO_ENABLED"}},

		// Controls that were already red before this change, kept red.
		{"C01 RELEASE_TAGS value drifts from .goreleaser.yaml",
			[]textEdit{{path: ciPath, old: "  RELEASE_TAGS: grammar_subset,grammar_subset_typescript,grammar_subset_tsx\n  RELEASE_TARGETS", new: "  RELEASE_TAGS: grammar_subset\n  RELEASE_TARGETS"}},
			"tags-drift", []string{ciPath, "env RELEASE_TAGS"}},
		{"C02 a release target dropped from RELEASE_TARGETS",
			[]textEdit{{path: ciPath, old: "RELEASE_TARGETS: linux/amd64 linux/arm64 windows/amd64 darwin/arm64", new: "RELEASE_TARGETS: linux/amd64 linux/arm64 windows/amd64"}},
			"targets-drift", []string{ciPath, "env RELEASE_TARGETS"}},
		{"C03 -count=1 dropped from the tagged test",
			[]textEdit{{path: ciPath, old: ciTaggedTestRun, new: `run: go test -tags "$RELEASE_TAGS" ./...`}},
			"gated-command", []string{ciPath, spec(tagged)}},
		{"C04 goreleaser no longer needs the test job",
			[]textEdit{{path: releasePath, old: "    needs: test\n", new: ""}},
			"publish-after-tests", []string{releasePath, `job "goreleaser"`}},
		{"C05 the tagged test runs with CGO on",
			[]textEdit{{path: ciPath, old: ciTaggedTestEnv, new: strings.Replace(ciTaggedTestEnv, `"0"`, `"1"`, 1)}},
			"cgo-off", []string{ciPath, `job "test"`, q(tagged.real)}},
		{"C06 the tagged cross-compile runs with CGO on",
			[]textEdit{{path: ciPath, old: ciCrossCompileEnv, new: strings.Replace(ciCrossCompileEnv, `"0"`, `"1"`, 1)}},
			"cgo-off", []string{ciPath, `job "test"`, q(cross.real)}},
		{"C07 the release test runs with CGO on",
			[]textEdit{{path: releasePath, old: relTestEnv, new: strings.Replace(relTestEnv, `"0"`, `"1"`, 1)}},
			"publish-after-tests", []string{releasePath, `job "goreleaser"`, "CGO_ENABLED"}},
		{"C08 a literal tag list on a step that is not gated",
			[]textEdit{{path: ciPath, old: ciBuildNoCGORun, new: "        run: go build -tags grammar_subset ./...\n"}},
			"tags-only-via-env", []string{ciPath, `job "test"`, q(buildNoCGO)}},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			in, err := parseLockInputs(applyEdits(t, base, c.edits...))
			if err != nil {
				staleCase(t, "the edited text does not parse (%v); the edit no longer fits the real text's shape, "+
					"for example a key it inserts already exists there", err)
			}
			problems := runLock(in)
			if len(problems) == 0 {
				t.Fatalf("the lock let this edit through: it reported no violation at all (expected [rule %s])", c.rule)
			}
			tag := "[rule " + c.rule + "]"
			for _, p := range problems {
				if strings.Contains(p, tag) && containsAll(p, c.where) {
					return
				}
			}
			t.Errorf("the lock reported %d violation(s), but none carries %s and names all of %q;\n"+
				"    either the expected fragments of case %q in %s are stale or the lock reports under another rule.\n"+
				"    It reported:\n%s",
				len(problems), tag, c.where, t.Name(), editsTestFile, strings.Join(problems, "\n"))
		})
	}
}

// TestLockDeclaredBlindSpots: forms the lock does NOT catch, each measured on
// the real text with one edit and each with its reason. The list is what was
// measured, not an exhaustive one: anything that changes the runner outside the
// YAML keys and run blocks the lock reads is out of its reach. The lock must
// stay green on every one; a form that turns red has been closed and belongs in
// the table above and out of the declared list in doc.go.
func TestLockDeclaredBlindSpots(t *testing.T) {
	base, _ := realSourcesGreen(t)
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
			[]textEdit{beforeTaggedTest(ciPath, "        shell: \"true {0}\"\n")},
			"the lock reads the run block, not the shell that executes it"},
		{"a workflow-level defaults.run.shell",
			[]textEdit{{path: ciPath, old: "\npermissions:\n", new: "\ndefaults:\n  run:\n    shell: \"true {0}\"\n\npermissions:\n"}},
			"the lock reads the run block, not the shell that executes it"},
		{"a job-level defaults.run.shell",
			[]textEdit{jobKeyEdit(ciPath, ciTestJob, "    defaults:\n      run:\n        shell: \"true {0}\"\n")},
			"the lock reads the run block, not the shell that executes it"},
		{"a working-directory: on a gated step",
			[]textEdit{beforeTaggedTest(ciPath, "        working-directory: internal/version\n")},
			"the lock reads the command, not the directory it runs in, which narrows ./... to that subtree"},
		{"a workflow-level defaults.run.working-directory",
			[]textEdit{{path: ciPath, old: "\npermissions:\n", new: "\ndefaults:\n  run:\n    working-directory: internal/version\n\npermissions:\n"}},
			"the lock reads the command, not the directory it runs in, which narrows ./... to that subtree"},
		{"an earlier step writes GOFLAGS to $GITHUB_ENV",
			[]textEdit{{path: ciPath, old: ciGuardLastLine, new: ciGuardLastLine + "          echo \"GOFLAGS=-run=NONE\" >> \"$GITHUB_ENV\"\n"}},
			"the lock reads env keys written in YAML, not variables a step exports at run time"},
		{"an earlier step puts a fake go first on $GITHUB_PATH",
			[]textEdit{{path: ciPath, old: ciGuardLastLine, new: ciGuardLastLine +
				"          mkdir -p /tmp/fake && printf '#!/bin/sh\\nexit 0\\n' > /tmp/fake/go && chmod +x /tmp/fake/go && echo /tmp/fake >> \"$GITHUB_PATH\"\n"}},
			"the lock reads which command a step runs, not which binary the runner's PATH resolves it to"},
		{"an earlier step deletes every *_test.go",
			[]textEdit{{path: ciPath, old: ciBuildNoCGORun, new: "        run: |\n          go build ./...\n          find . -name '*_test.go' -delete\n"}},
			"the lock reads the gated commands, not what earlier steps do to the checkout they run on"},
		{"go env -w split by a line continuation",
			[]textEdit{afterGuard("          go env \\\n          -w GOFLAGS=-run=NONE\n")},
			"the lock matches the literal command on one run line and does not interpret shell, so `go env \\` and `-w …` on the next line are two lines to it"},
		{"go env -w with the command name quoted",
			[]textEdit{afterGuard("          \"go\" env -w GOFLAGS=-run=NONE\n")},
			"the lock matches the literal command on one run line and does not interpret shell, so `\"go\" env -w` is not `go env -w` to it"},
		{"go env -w through an indirect command name",
			[]textEdit{afterGuard("          GO=go; $GO env -w GOFLAGS=-run=NONE\n")},
			"the lock matches the literal command on one run line and does not interpret shell; `GO=go; $GO env -w` and `$(command -v go) env -w` both reach go indirectly"},
		{"the Go env file written directly",
			[]textEdit{afterGuard("          echo GOFLAGS=-run=NONE > \"$HOME/.config/go/env\"\n")},
			"the lock matches the literal command on one run line and does not interpret shell, so a write to the Go env file by any other command is not seen"},
		{"GOARCH at job level",
			[]textEdit{jobEnvEdit(ciPath, ciTestJob, "GOARCH", `"386"`)},
			"the lock reads no env key but the release lists, GOFLAGS, GOENV and CGO_ENABLED on the four cgo-off steps"},
		{"GOTOOLCHAIN at job level",
			[]textEdit{jobEnvEdit(ciPath, ciTestJob, "GOTOOLCHAIN", "go1.27.0")},
			"the lock compares setup-go's go-version, not a GOTOOLCHAIN that makes the go command switch toolchains"},
		{"CGO_ENABLED removed from the self-audit step",
			[]textEdit{{path: ciPath, old: ciSelfAuditEnv, new: "        " + ciSelfAuditRun}},
			"cgo-off checks only the tagged test, the two cross-compiles and the release test, not the self-audit"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			in, err := parseLockInputs(applyEdits(t, base, c.edits...))
			if err != nil {
				staleCase(t, "the edited text does not parse (%v)", err)
			}
			if problems := runLock(in); len(problems) > 0 {
				t.Errorf("declared blind spot (%s) is now caught; move it to TestLockCatchesNeutralisingEdits and out of doc.go:\n%s",
					c.reason, strings.Join(problems, "\n"))
			}
		})
	}
}

// TestLockAllowsReadingTheGoEnv: the go-env rule forbids writing the Go env
// file, not reading it; `go env NAME` in a step stays green.
func TestLockAllowsReadingTheGoEnv(t *testing.T) {
	base, _ := realSourcesGreen(t)
	in, err := parseLockInputs(applyEdits(t, base,
		textEdit{path: ciPath, old: ciGuardLastLine, new: ciGuardLastLine + "          go env GOFLAGS GOPATH\n          go env -json GOOS\n"}))
	if err != nil {
		staleCase(t, "the edited text does not parse (%v)", err)
	}
	if problems := runLock(in); len(problems) > 0 {
		t.Errorf("reading the Go env is red; only go env -w should be:\n%s", strings.Join(problems, "\n"))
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
