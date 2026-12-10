package release

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The names the workflows use for their single copy of the release build path.
// Every workflow step passes build tags only as tagsFlagUse, so the env value is
// the one place a tag list can drift, and this lock compares that place.
const (
	tagsEnv     = "RELEASE_TAGS"
	targetsEnv  = "RELEASE_TARGETS"
	tagsFlagUse = `-tags "$RELEASE_TAGS"`

	goreleaserPath = ".goreleaser.yaml"
	makefilePath   = "Makefile"
	goModPath      = "go.mod"
	ciPath         = ".github/workflows/ci.yml"
	releasePath    = ".github/workflows/release.yml"

	// ciTestJob is the key of the ci.yml job whose check is "test & build".
	ciTestJob = "test"

	goreleaserAction = "goreleaser/goreleaser-action"
	setupGoAction    = "actions/setup-go"

	// The two commands release.yml must run, exactly, before goreleaser.
	releaseVetLine  = "go vet " + tagsFlagUse + " ./..."
	releaseTestLine = "go test -count=1 " + tagsFlagUse + " ./..."
)

// untaggedTargets are built without build tags, the way `go install …@latest`
// builds, one command per target written out (a loop over an empty variable
// builds nothing and passes).
var untaggedTargets = []string{"linux/arm64", "windows/amd64"}

// lockSourcePaths is every file the lock reads. The lock parses them from text
// (parseLockInputs), so the table tests can feed it the real text with one edit.
var lockSourcePaths = []string{goreleaserPath, makefilePath, goModPath, ciPath, releasePath}

// workflowPaths are the workflows the lock guards.
var workflowPaths = []string{ciPath, releasePath}

// lockChecks is the whole lock. Each check reads parsed content and reports
// under its own rule name, which every red message carries as "[rule NAME]".
// One entry per line, so a mutation run can disable exactly one check.
var lockChecks = []lockCheck{
	{"tags-drift", checkTagsMatchTheReleaseBuild},
	{"targets-drift", checkCIBuildsEveryReleaseTarget},
	{"tags-only-via-env", checkTagsOnlyThroughTheEnv},
	{"gated-command", checkGatedCommands},
	{"cgo-off", checkGatedStepsBuildWithoutCGO},
	{"publish-after-tests", checkPublishOnlyAfterTests},
	{"release-env-scope", checkReleaseEnvOnlyAtWorkflowLevel},
	{"goflags", checkNoGOFLAGS},
	{"go-env", checkNoGoEnvFile},
	{"continue-on-error", checkNoContinueOnError},
	{"if", checkNoIf},
	{"trigger", checkCITriggers},
	{"go-version", checkGoVersion},
}

// allowedIf admits an `if:` by its location ("<path> job <job>" for a job,
// "<path> job <job> step <name>" for a step), with the reason as the value.
// Neither workflow uses `if:` today, so the ban is blanket and fails closed.
var allowedIf = map[string]string{}

// TestWorkflowTagsMatchTheReleaseBuild: the tags CI and the release workflow test
// with are the tags goreleaser publishes with, and the tags `make build` uses
// (the .goreleaser.yaml comment says "Keep in sync with the Makefile TAGS").
func TestWorkflowTagsMatchTheReleaseBuild(t *testing.T) { expectRuleHolds(t, "tags-drift") }

// TestCIBuildsEveryReleaseTarget: CI builds the same GOOS/GOARCH set goreleaser
// publishes, darwin/arm64 included.
func TestCIBuildsEveryReleaseTarget(t *testing.T) { expectRuleHolds(t, "targets-drift") }

// TestWorkflowsPassTagsOnlyThroughTheEnv: a literal tag list in a step is a
// second copy the lock above does not compare, so every `-tags` in a run step
// must be exactly tagsFlagUse.
func TestWorkflowsPassTagsOnlyThroughTheEnv(t *testing.T) { expectRuleHolds(t, "tags-only-via-env") }

// TestCIRunsTheReleaseBuildPath: on every PR and push to main, CI vets, tests
// (-count=1) and builds the release entry point for every release target, all
// under the release tags and with CGO off, the way goreleaser builds; builds
// linux/arm64 and windows/amd64 with no tags, the way `go install` builds; and
// runs the self-audit uncached. Each gated command is matched as the whole run
// block, never as a substring.
func TestCIRunsTheReleaseBuildPath(t *testing.T) {
	expectRuleHolds(t, "gated-command")
	expectRuleHolds(t, "cgo-off")
}

// TestReleasePublishesOnlyAfterTests: every job that runs goreleaser `needs` a
// job that vets and tests under the release tags on the same Go version, so a
// red suite publishes nothing.
func TestReleasePublishesOnlyAfterTests(t *testing.T) { expectRuleHolds(t, "publish-after-tests") }

// TestWorkflowsCannotBeNeutralised runs every check of the lock over the real
// files: the lock is green on what is committed. The table tests in
// release_lock_edits_test.go prove each check red on the real text with one edit.
func TestWorkflowsCannotBeNeutralised(t *testing.T) {
	in := loadLockInputs(t)
	// Positive control: yaml.v3 decodes the `on:` key into the trigger map. A
	// lock that decoded nothing there would compare nothing and pass.
	on, ok := in.workflows[ciPath].On.(map[string]any)
	if _, pr := on["pull_request"]; !ok || !pr {
		t.Fatalf("%s: the trigger map decoded to %v; the trigger check would read nothing", ciPath, in.workflows[ciPath].On)
	}
	for _, path := range workflowPaths {
		steps := 0
		in.workflows[path].eachStep(func(string, int, workflowStep) { steps++ })
		if steps == 0 {
			t.Fatalf("%s: no step decoded; every step check would pass by vacuum", path)
		}
	}
	seen := map[string]bool{}
	for _, c := range lockChecks {
		if seen[c.rule] {
			t.Fatalf("two lock checks share the rule name %q; a red message would not say which failed", c.rule)
		}
		seen[c.rule] = true
		t.Run(c.rule, func(t *testing.T) {
			for _, p := range runCheck(in, c) {
				t.Error(p)
			}
		})
	}
}

// lockInputs is everything the lock reads, parsed.
type lockInputs struct {
	build        releaseBuild
	makefileTags []string
	goVersion    string
	workflows    map[string]workflowFile
}

type lockCheck struct {
	rule string
	run  func(in lockInputs, r *lockReport)
}

// lockReport collects one check's problems, each prefixed with where it is and
// the check's rule, so no message can leave out which rule failed.
type lockReport struct {
	rule     string
	problems []string
}

func (r *lockReport) add(where, format string, args ...any) {
	r.problems = append(r.problems, fmt.Sprintf("%s [rule %s]: %s", where, r.rule, fmt.Sprintf(format, args...)))
}

func runCheck(in lockInputs, c lockCheck) []string {
	r := &lockReport{rule: c.rule}
	c.run(in, r)
	return r.problems
}

// runLock runs every check and returns every problem.
func runLock(in lockInputs) []string {
	var out []string
	for _, c := range lockChecks {
		out = append(out, runCheck(in, c)...)
	}
	return out
}

func expectRuleHolds(t *testing.T, rule string) {
	t.Helper()
	in := loadLockInputs(t)
	i := slices.IndexFunc(lockChecks, func(c lockCheck) bool { return c.rule == rule })
	if i < 0 {
		t.Fatalf("no lock check named %q", rule)
	}
	for _, p := range runCheck(in, lockChecks[i]) {
		t.Error(p)
	}
}

func loadLockInputs(t *testing.T) lockInputs {
	t.Helper()
	in, err := parseLockInputs(readLockSources(t, repoRoot(t)))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func readLockSources(t *testing.T, root string) map[string]string {
	t.Helper()
	src := map[string]string{}
	for _, path := range lockSourcePaths {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		src[path] = string(b)
	}
	return src
}

// parseLockInputs is the one parser of the lock: the green test and the table
// tests both go through it.
func parseLockInputs(src map[string]string) (lockInputs, error) {
	for _, path := range lockSourcePaths {
		if _, ok := src[path]; !ok {
			return lockInputs{}, fmt.Errorf("lock input %s was not read", path)
		}
	}
	var in lockInputs
	var err error
	if in.build, err = parseReleaseBuild(src[goreleaserPath]); err != nil {
		return in, err
	}
	if in.makefileTags, err = parseMakefileTags(src[makefilePath]); err != nil {
		return in, err
	}
	if in.goVersion, err = parseGoModVersion(src[goModPath]); err != nil {
		return in, err
	}
	in.workflows = map[string]workflowFile{}
	for _, path := range workflowPaths {
		wf, err := parseWorkflow(path, src[path])
		if err != nil {
			return in, err
		}
		in.workflows[path] = wf
	}
	return in, nil
}

func checkTagsMatchTheReleaseBuild(in lockInputs, r *lockReport) {
	if !slices.Equal(in.makefileTags, in.build.tags) {
		r.add(makefilePath+" TAGS", "build tags = %v, %s publishes with %v\n"+
			"    a test run under different tags is not a test of the published binary",
			in.makefileTags, goreleaserPath, in.build.tags)
	}
	for _, path := range workflowPaths {
		got, err := in.workflows[path].envList(tagsEnv, ",")
		if err != nil {
			r.add(path+" env "+tagsEnv, "%v", err)
			continue
		}
		if !slices.Equal(got, in.build.tags) {
			r.add(path+" env "+tagsEnv, "build tags = %v, %s publishes with %v\n"+
				"    a test run under different tags is not a test of the published binary",
				got, goreleaserPath, in.build.tags)
		}
	}
}

func checkCIBuildsEveryReleaseTarget(in lockInputs, r *lockReport) {
	got, err := in.workflows[ciPath].envList(targetsEnv, " ")
	if err != nil {
		r.add(ciPath+" env "+targetsEnv, "%v", err)
		return
	}
	if !slices.Equal(got, in.build.targets) {
		r.add(ciPath+" env "+targetsEnv, "%v, %s publishes %v\n"+
			"    a target CI never builds is first compiled by the release that ships it",
			got, goreleaserPath, in.build.targets)
	}
}

func checkTagsOnlyThroughTheEnv(in lockInputs, r *lockReport) {
	anyTags := regexp.MustCompile(`-tags\b`)
	for _, path := range workflowPaths {
		in.workflows[path].eachStep(func(job string, i int, step workflowStep) {
			all := len(anyTags.FindAllStringIndex(step.Run, -1))
			viaEnv := strings.Count(step.Run, tagsFlagUse)
			if all != viaEnv {
				r.add(stepWhere(path, job, i, step), "passes -tags %d time(s), only %d as %s", all, viaEnv, tagsFlagUse)
			}
		})
	}
}

// gatedStep is a step whose command is a gate: it must run exactly `lines`
// (the whole run block, each line trimmed, blank lines dropped) in one of the
// jobs `jobs` returns. The name labels red messages; the match is by command.
type gatedStep struct {
	path   string
	jobs   func(workflowFile) []string
	name   string
	lines  []string
	cgoOff bool
}

func gatedSteps(in lockInputs) []gatedStep {
	ci := func(workflowFile) []string { return []string{ciTestJob} }
	main := in.build.main
	return []gatedStep{
		{ciPath, ci, "go vet", []string{"go vet ./..."}, false},
		{ciPath, ci, "go test", []string{"go test -race -count=1 ./..."}, false},
		{ciPath, ci, "go vet (release build tags)", []string{releaseVetLine}, false},
		{ciPath, ci, "go test (release build tags)", []string{releaseTestLine}, true},
		{ciPath, ci, "cross-compile (release build tags, every release target)", []string{
			"for target in $" + targetsEnv + "; do",
			`echo "building ` + main + ` for $target"`,
			`GOOS="${target%/*}" GOARCH="${target#*/}" go build ` + tagsFlagUse + " -o /dev/null " + main,
			"done",
		}, true},
		{ciPath, ci, "cross-compile (no build tags, as go install builds)", untaggedBuildLines(main), true},
		{ciPath, ci, "self-audit (codefit audits its own code)", []string{
			"go test -count=1 -run TestSelfAudit ./internal/sensors/security/",
		}, false},
		{releasePath, publishNeeds, "go vet (release build tags)", []string{releaseVetLine}, false},
		{releasePath, publishNeeds, "go test (release build tags)", []string{releaseTestLine}, true},
	}
}

// untaggedBuildLines is the untagged cross-compile: CGO off from the step env,
// no -tags flag at all, one build per target, output discarded.
func untaggedBuildLines(main string) []string {
	var lines []string
	for _, target := range untaggedTargets {
		goos, goarch, _ := strings.Cut(target, "/")
		lines = append(lines, fmt.Sprintf("GOOS=%s GOARCH=%s go build -o /dev/null %s", goos, goarch, main))
	}
	return lines
}

func checkGatedCommands(in lockInputs, r *lockReport) {
	for _, g := range gatedSteps(in) {
		wf := in.workflows[g.path]
		jobs := g.jobs(wf)
		if _, _, _, ok := wf.findExact(jobs, g.lines); ok {
			continue
		}
		msg := fmt.Sprintf("required command missing: no step runs exactly\n        %s",
			strings.Join(g.lines, "\n        "))
		if job, i, step, ok := wf.findNamed(jobs, g.name); ok {
			msg += fmt.Sprintf("\n    step %d of job %q, named %q, runs instead:\n        %s",
				i, job, step.Name, strings.Join(runLines(step.Run), "\n        "))
		}
		r.add(fmt.Sprintf("%s %s step %q", g.path, jobsLabel(jobs), g.name), "%s", msg)
	}
}

func checkGatedStepsBuildWithoutCGO(in lockInputs, r *lockReport) {
	for _, g := range gatedSteps(in) {
		if !g.cgoOff {
			continue
		}
		wf := in.workflows[g.path]
		job, i, step, ok := wf.findExact(g.jobs(wf), g.lines)
		if !ok {
			continue // gated-command reports the missing step
		}
		if cgo := wf.effectiveEnv(job, step, "CGO_ENABLED"); cgo != "0" {
			r.add(stepWhere(g.path, job, i, step), "runs with CGO_ENABLED=%q; goreleaser builds with CGO_ENABLED=0", cgo)
		}
	}
}

func checkPublishOnlyAfterTests(in lockInputs, r *lockReport) {
	wf := in.workflows[releasePath]
	publishers := 0
	for _, name := range wf.jobNames() {
		publish := wf.Jobs[name]
		if !slices.ContainsFunc(publish.Steps, usesGoreleaser) {
			continue
		}
		publishers++
		needs := publish.needs()
		if problems := missingTestSteps(wf, needs); len(problems) > 0 {
			r.add(jobWhere(releasePath, name), "(goreleaser) needs %v, and those jobs do not test the release build:\n    %s",
				needs, strings.Join(problems, "\n    "))
			continue
		}
		want := goVersion(publish)
		for _, dep := range needs {
			if got := goVersion(wf.Jobs[dep]); got != "" && got != want {
				r.add(jobWhere(releasePath, name), "publishes with Go %q, job %q tests on Go %q", want, dep, got)
			}
		}
	}
	if publishers == 0 {
		r.add(releasePath, "no job uses %s; the lock found nothing to guard", goreleaserAction)
	}
}

// missingTestSteps reports what the given jobs lack to count as a test of the
// release build: a step running exactly releaseVetLine and one running exactly
// releaseTestLine, the test step with CGO off.
func missingTestSteps(wf workflowFile, jobs []string) []string {
	var problems []string
	if _, _, _, ok := wf.findExact(jobs, []string{releaseVetLine}); !ok {
		problems = append(problems, fmt.Sprintf("no step runs exactly %s", releaseVetLine))
	}
	job, _, step, ok := wf.findExact(jobs, []string{releaseTestLine})
	if !ok {
		problems = append(problems, fmt.Sprintf("no step runs exactly %s", releaseTestLine))
	} else if cgo := wf.effectiveEnv(job, step, "CGO_ENABLED"); cgo != "0" {
		problems = append(problems, fmt.Sprintf("the release-tag test step runs with CGO_ENABLED=%q, goreleaser builds with CGO_ENABLED=0", cgo))
	}
	return problems
}

// publishNeeds is every job a goreleaser job needs: where release.yml's gated
// commands must run.
func publishNeeds(wf workflowFile) []string {
	var out []string
	for _, name := range wf.jobNames() {
		if slices.ContainsFunc(wf.Jobs[name].Steps, usesGoreleaser) {
			out = append(out, wf.Jobs[name].needs()...)
		}
	}
	return sortedUnique(out)
}

func usesGoreleaser(s workflowStep) bool { return strings.HasPrefix(s.Uses, goreleaserAction) }

// checkReleaseEnvOnlyAtWorkflowLevel: RELEASE_TAGS and RELEASE_TARGETS live
// once, in the workflow-level env the drift checks compare. A job or step that
// redefines either runs on a copy no check reads.
func checkReleaseEnvOnlyAtWorkflowLevel(in lockInputs, r *lockReport) {
	for _, path := range workflowPaths {
		wf := in.workflows[path]
		for _, job := range wf.jobNames() {
			for _, key := range []string{tagsEnv, targetsEnv} {
				if _, ok := wf.Jobs[job].Env[key]; ok {
					r.add(jobWhere(path, job)+" env "+key, "redefines %s; it lives only in the workflow-level env the lock compares", key)
				}
			}
		}
		wf.eachStep(func(job string, i int, step workflowStep) {
			for _, key := range []string{tagsEnv, targetsEnv} {
				if _, ok := step.Env[key]; ok {
					r.add(stepWhere(path, job, i, step)+" env "+key, "redefines %s; it lives only in the workflow-level env the lock compares", key)
				}
			}
		})
	}
}

// checkNoGOFLAGS: GOFLAGS adds flags to every go command in its scope (tags,
// -run, -count), none of which the gated command lines show.
func checkNoGOFLAGS(in lockInputs, r *lockReport) {
	reportEnvKey(in, r, "GOFLAGS", "GOFLAGS adds flags no gated command line shows (-tags, -run, -count); the lock forbids it at every level")
}

// goEnvWrite matches `go env -w` written literally on one run line (`go env NAME`
// only reads). It does not interpret shell: a line continuation, a quoted or
// indirect command name, or a direct write to the Go env file is not matched,
// and TestLockDeclaredBlindSpots declares those spellings.
var goEnvWrite = regexp.MustCompile(`\bgo\s+env\b.*\s-w\b`)

// checkNoGoEnvFile: `go env -w`, written literally on one run line, writes the
// Go env file, and GOENV points the go
// command at another one; either sets GOFLAGS, or any go variable, for every
// later go command without a YAML key the goflags check reads.
func checkNoGoEnvFile(in lockInputs, r *lockReport) {
	reportEnvKey(in, r, "GOENV", "GOENV points the go command at another Go env file, which can set GOFLAGS for every later go command")
	for _, path := range workflowPaths {
		in.workflows[path].eachStep(func(job string, i int, step workflowStep) {
			for _, line := range runLines(step.Run) {
				if goEnvWrite.MatchString(line) {
					r.add(stepWhere(path, job, i, step), "runs %q; go env -w writes the Go env file, which sets that variable for every later go command", line)
				}
			}
		})
	}
}

// reportEnvKey reports key wherever a workflow sets it: workflow, job or step env.
func reportEnvKey(in lockInputs, r *lockReport, key, why string) {
	for _, path := range workflowPaths {
		wf := in.workflows[path]
		if _, ok := wf.Env[key]; ok {
			r.add(path+" env "+key, "%s", why)
		}
		for _, job := range wf.jobNames() {
			if _, ok := wf.Jobs[job].Env[key]; ok {
				r.add(jobWhere(path, job)+" env "+key, "%s", why)
			}
		}
		wf.eachStep(func(job string, i int, step workflowStep) {
			if _, ok := step.Env[key]; ok {
				r.add(stepWhere(path, job, i, step)+" env "+key, "%s", why)
			}
		})
	}
}

// checkNoContinueOnError: continue-on-error, with any value or expression, lets
// a failing step or job leave the run green.
func checkNoContinueOnError(in lockInputs, r *lockReport) {
	for _, path := range workflowPaths {
		wf := in.workflows[path]
		for _, job := range wf.jobNames() {
			if present(wf.Jobs[job].ContinueOnError) {
				r.add(jobWhere(path, job), "sets continue-on-error (%s); a failing job would leave the run green", nodeText(wf.Jobs[job].ContinueOnError))
			}
		}
		wf.eachStep(func(job string, i int, step workflowStep) {
			if present(step.ContinueOnError) {
				r.add(stepWhere(path, job, i, step), "sets continue-on-error (%s); a failing step would leave the job green", nodeText(step.ContinueOnError))
			}
		})
	}
}

// checkNoIf: an `if:` can skip a job or step, and a skipped gate reports
// success. Allowed only through allowedIf, with its reason written.
func checkNoIf(in lockInputs, r *lockReport) {
	for _, path := range workflowPaths {
		wf := in.workflows[path]
		for _, job := range wf.jobNames() {
			key := fmt.Sprintf("%s job %s", path, job)
			if present(wf.Jobs[job].If) && allowedIf[key] == "" {
				r.add(jobWhere(path, job), "has if: %s; a skipped job reports success (admit it only through allowedIf, with its reason)", nodeText(wf.Jobs[job].If))
			}
		}
		wf.eachStep(func(job string, i int, step workflowStep) {
			key := fmt.Sprintf("%s job %s step %s", path, job, step.Name)
			if present(step.If) && allowedIf[key] == "" {
				r.add(stepWhere(path, job, i, step), "has if: %s; a skipped step reports success (admit it only through allowedIf, with its reason)", nodeText(step.If))
			}
		})
	}
}

// checkCITriggers: ci.yml runs on every pull request and on push to main.
// The trigger map must decode non-empty: a lock that reads nothing fails.
func checkCITriggers(in lockInputs, r *lockReport) {
	on, ok := in.workflows[ciPath].On.(map[string]any)
	if !ok || len(on) == 0 {
		r.add(ciPath+" key on", "decoded to %v; the lock reads the trigger mapping and found nothing to check", in.workflows[ciPath].On)
		return
	}
	pr, ok := on["pull_request"]
	switch filter := pr.(type) {
	case nil:
		if !ok {
			r.add(ciPath+" key on.pull_request", "missing; CI no longer runs on pull requests")
		}
	case map[string]any:
		for _, key := range sortedKeys(filter) {
			if key != "branches" {
				r.add(ciPath+" key on.pull_request."+key, "filters which pull requests run CI; only `branches` is admitted")
			}
		}
		if branches, ok := filter["branches"]; ok && !slices.Contains(stringList(branches), "main") {
			r.add(ciPath+" key on.pull_request.branches", "is %v; pull requests to main would not run CI", branches)
		}
	default:
		r.add(ciPath+" key on.pull_request", "is %v; the lock reads only a mapping or an empty value", pr)
	}
	push, _ := on["push"].(map[string]any)
	if len(push) != 1 || !slices.Equal(stringList(push["branches"]), []string{"main"}) {
		r.add(ciPath+" key on.push", "is %v; CI must run on push to main exactly as `push: {branches: [main]}`", on["push"])
	}
}

// checkGoVersion: every job installs Go with setup-go and an explicit
// go-version equal to the go.mod go directive. A go-version-file, a missing
// go-version or a job with no setup-go step is red, never skipped.
func checkGoVersion(in lockInputs, r *lockReport) {
	for _, path := range workflowPaths {
		wf := in.workflows[path]
		for _, job := range wf.jobNames() {
			found := false
			for i, step := range wf.Jobs[job].Steps {
				if !strings.HasPrefix(step.Uses, setupGoAction+"@") {
					continue
				}
				found = true
				where := stepWhere(path, job, i, step)
				if _, ok := step.With["go-version-file"]; ok {
					r.add(where, "sets go-version-file; the lock admits only an explicit go-version %s", in.goVersion)
				}
				v, ok := step.With["go-version"]
				if !ok {
					r.add(where, "has no go-version; %s requires go %s", goModPath, in.goVersion)
				} else if s, isString := v.(string); !isString || s != in.goVersion {
					r.add(where, "go-version = %v, %s requires go %s", v, goModPath, in.goVersion)
				}
			}
			if !found {
				r.add(jobWhere(path, job), "has no %s step; it would build with whatever Go the runner carries", setupGoAction)
			}
		}
	}
}

// releaseBuild is what .goreleaser.yaml publishes, normalized: tags and targets
// sorted, targets as "goos/goarch".
type releaseBuild struct {
	main    string
	tags    []string
	targets []string
}

type goreleaserFile struct {
	Builds []goreleaserBuild `yaml:"builds"`
}

type goreleaserBuild struct {
	Main    string             `yaml:"main"`
	Env     []string           `yaml:"env"`
	Flags   []string           `yaml:"flags"`
	Tags    []string           `yaml:"tags"`
	Goos    []string           `yaml:"goos"`
	Goarch  []string           `yaml:"goarch"`
	Targets []string           `yaml:"targets"`
	Ignore  []goreleaserIgnore `yaml:"ignore"`
}

type goreleaserIgnore struct {
	Goos   string `yaml:"goos"`
	Goarch string `yaml:"goarch"`
}

// parseReleaseBuild reads build tags from `flags` (-tags=a,b or "-tags" "a,b")
// and from the `tags` key, and targets as goos x goarch minus `ignore`.
//
// Not read, and refused with an error rather than compared as empty: more than
// one build; GOFLAGS in the build env; an explicit `targets` list; a build with
// no tags at all. goarm/goamd64 variants are not read: they do not change the
// GOOS/GOARCH pair CI builds.
func parseReleaseBuild(src string) (releaseBuild, error) {
	var cfg goreleaserFile
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		return releaseBuild{}, fmt.Errorf("parsing %s as YAML: %w", goreleaserPath, err)
	}
	if len(cfg.Builds) != 1 {
		return releaseBuild{}, fmt.Errorf("%s has %d builds; this lock reads exactly one", goreleaserPath, len(cfg.Builds))
	}
	b := cfg.Builds[0]
	for _, kv := range b.Env {
		if strings.HasPrefix(kv, "GOFLAGS=") {
			return releaseBuild{}, fmt.Errorf("%s sets %q; this lock does not read build flags from GOFLAGS", goreleaserPath, kv)
		}
	}
	if len(b.Targets) > 0 {
		return releaseBuild{}, fmt.Errorf("%s lists explicit targets %v; this lock reads only goos x goarch minus ignore", goreleaserPath, b.Targets)
	}

	tags := slices.Clone(b.Tags)
	for i, flag := range b.Flags {
		switch {
		case strings.HasPrefix(flag, "-tags="):
			tags = append(tags, splitList(strings.TrimPrefix(flag, "-tags="), ",")...)
		case flag == "-tags" && i+1 < len(b.Flags):
			tags = append(tags, splitList(b.Flags[i+1], ",")...)
		}
	}
	if len(tags) == 0 {
		return releaseBuild{}, fmt.Errorf("%s builds with no build tags; this lock would compare nothing", goreleaserPath)
	}

	var targets []string
	for _, goos := range b.Goos {
		for _, goarch := range b.Goarch {
			ignored := slices.ContainsFunc(b.Ignore, func(ig goreleaserIgnore) bool {
				return ig.Goos == goos && ig.Goarch == goarch
			})
			if !ignored {
				targets = append(targets, goos+"/"+goarch)
			}
		}
	}
	if len(targets) == 0 {
		return releaseBuild{}, fmt.Errorf("%s publishes no targets; this lock would compare nothing", goreleaserPath)
	}
	if b.Main == "" {
		return releaseBuild{}, fmt.Errorf("%s names no main package", goreleaserPath)
	}
	return releaseBuild{main: b.Main, tags: sortedUnique(tags), targets: sortedUnique(targets)}, nil
}

// parseMakefileTags reads the one `TAGS :=` assignment (space-separated).
func parseMakefileTags(src string) ([]string, error) {
	matches := regexp.MustCompile(`(?m)^TAGS\s*:?=\s*(.*?)\s*$`).FindAllStringSubmatch(src, -1)
	if len(matches) != 1 {
		return nil, fmt.Errorf("%s has %d TAGS assignments; this lock reads exactly one", makefilePath, len(matches))
	}
	return sortedUnique(splitList(matches[0][1], " ")), nil
}

// parseGoModVersion reads the `go` directive, the Go version every setup-go
// step must install. A `toolchain` line is refused: this lock does not read it.
func parseGoModVersion(src string) (string, error) {
	if regexp.MustCompile(`(?m)^toolchain\s`).MatchString(src) {
		return "", fmt.Errorf("%s has a toolchain directive; this lock reads only the go directive", goModPath)
	}
	matches := regexp.MustCompile(`(?m)^go\s+(\S+)\s*$`).FindAllStringSubmatch(src, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("%s has %d go directives; this lock reads exactly one", goModPath, len(matches))
	}
	return matches[0][1], nil
}

// workflowFile is what the lock decodes of a workflow. `if` and
// `continue-on-error` decode as yaml.Node so a key written with no value (a
// YAML null) still counts as present.
type workflowFile struct {
	On   any                    `yaml:"on"`
	Env  map[string]any         `yaml:"env"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Needs           any            `yaml:"needs"`
	If              yaml.Node      `yaml:"if"`
	ContinueOnError yaml.Node      `yaml:"continue-on-error"`
	Env             map[string]any `yaml:"env"`
	Steps           []workflowStep `yaml:"steps"`
}

type workflowStep struct {
	Name            string         `yaml:"name"`
	Uses            string         `yaml:"uses"`
	Run             string         `yaml:"run"`
	If              yaml.Node      `yaml:"if"`
	ContinueOnError yaml.Node      `yaml:"continue-on-error"`
	With            map[string]any `yaml:"with"`
	Env             map[string]any `yaml:"env"`
}

// present reports whether a key decoded into n was written at all, null included.
func present(n yaml.Node) bool { return n.Kind != 0 }

func nodeText(n yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return fmt.Sprintf("%q", n.Value)
	}
	return fmt.Sprintf("a YAML node of kind %d", n.Kind)
}

// stringList reads a YAML list (or a single string) as strings.
func stringList(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return nil
}

func parseWorkflow(path, src string) (workflowFile, error) {
	var wf workflowFile
	if err := yaml.Unmarshal([]byte(src), &wf); err != nil {
		return wf, fmt.Errorf("parsing %s as YAML: %w", path, err)
	}
	if len(wf.Jobs) == 0 {
		return wf, fmt.Errorf("%s has no jobs; it did not parse as a workflow", path)
	}
	return wf, nil
}

func (wf workflowFile) jobNames() []string { return sortedKeys(wf.Jobs) }

// eachStep visits every step, in job-name then step order.
func (wf workflowFile) eachStep(visit func(job string, i int, step workflowStep)) {
	for _, name := range wf.jobNames() {
		for i, step := range wf.Jobs[name].Steps {
			visit(name, i, step)
		}
	}
}

// findExact returns the first step, in the given job order, whose whole run
// block is exactly `lines`: each line trimmed, blank lines dropped. A command
// with anything added, removed or changed on any line does not match.
func (wf workflowFile) findExact(jobs, lines []string) (string, int, workflowStep, bool) {
	for _, name := range jobs {
		for i, step := range wf.Jobs[name].Steps {
			if slices.Equal(runLines(step.Run), lines) {
				return name, i, step, true
			}
		}
	}
	return "", 0, workflowStep{}, false
}

// findNamed returns the first step with the given name, for red messages only.
func (wf workflowFile) findNamed(jobs []string, stepName string) (string, int, workflowStep, bool) {
	for _, name := range jobs {
		for i, step := range wf.Jobs[name].Steps {
			if step.Name == stepName {
				return name, i, step, true
			}
		}
	}
	return "", 0, workflowStep{}, false
}

// effectiveEnv resolves a variable the way Actions does: step, then job, then
// workflow. A non-string value is formatted, so `CGO_ENABLED: 0` reads as "0".
func (wf workflowFile) effectiveEnv(job string, step workflowStep, key string) string {
	for _, env := range []map[string]any{step.Env, wf.Jobs[job].Env, wf.Env} {
		if v, ok := env[key]; ok {
			return fmt.Sprint(v)
		}
	}
	return ""
}

// envList reads a workflow-level env variable as a sorted list. A missing or
// empty variable is an error, never an empty list that compares equal to
// nothing.
func (wf workflowFile) envList(key, sep string) ([]string, error) {
	raw, ok := wf.Env[key].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("no workflow-level env %s (got %v); the workflow does not name the release build path", key, wf.Env[key])
	}
	return sortedUnique(splitList(raw, sep)), nil
}

// needs normalizes `needs:` (a string or a list) to a list.
func (j workflowJob) needs() []string { return stringList(j.Needs) }

// goVersion is the go-version the job's setup-go step installs, "" if none.
func goVersion(j workflowJob) string {
	for _, step := range j.Steps {
		if strings.HasPrefix(step.Uses, setupGoAction+"@") {
			v, _ := step.With["go-version"].(string)
			return v
		}
	}
	return ""
}

// runLines is a run block as the lock compares it: each line trimmed, blank
// lines dropped.
func runLines(run string) []string {
	var out []string
	for _, line := range strings.Split(run, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func jobWhere(path, job string) string { return fmt.Sprintf("%s job %q", path, job) }

func stepWhere(path, job string, i int, step workflowStep) string {
	label := step.Name
	if label == "" && step.Uses != "" {
		label = "uses " + step.Uses
	}
	if label == "" {
		if lines := runLines(step.Run); len(lines) > 0 {
			label = "run " + lines[0]
		}
	}
	return fmt.Sprintf("%s job %q step %d %q", path, job, i, label)
}

func jobsLabel(jobs []string) string {
	if len(jobs) == 1 {
		return fmt.Sprintf("job %q", jobs[0])
	}
	return fmt.Sprintf("jobs %q", jobs)
}

func splitList(s, sep string) []string {
	var out []string
	for _, field := range strings.Split(s, sep) {
		if field = strings.TrimSpace(field); field != "" {
			out = append(out, field)
		}
	}
	return out
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// repoRoot walks up from the test's working directory to the module root, found
// by its go.mod, so a moved package fails loudly instead of reading the wrong
// tree.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("resolving working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod found above the test's working directory")
		}
		dir = parent
	}
}
