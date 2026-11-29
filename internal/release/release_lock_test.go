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
	ciPath         = ".github/workflows/ci.yml"
	releasePath    = ".github/workflows/release.yml"

	goreleaserAction = "goreleaser/goreleaser-action"
	setupGoAction    = "actions/setup-go"
)

// TestWorkflowTagsMatchTheReleaseBuild: the tags CI and the release workflow test
// with are the tags goreleaser publishes with, and the tags `make build` uses
// (the .goreleaser.yaml comment says "Keep in sync with the Makefile TAGS").
func TestWorkflowTagsMatchTheReleaseBuild(t *testing.T) {
	root := repoRoot(t)
	build := readReleaseBuild(t, root)

	sources := map[string][]string{
		makefilePath: readMakefileTags(t, root),
		ciPath:       envList(t, readWorkflow(t, root, ciPath), ciPath, tagsEnv, ","),
		releasePath:  envList(t, readWorkflow(t, root, releasePath), releasePath, tagsEnv, ","),
	}
	for _, path := range sortedKeys(sources) {
		if got := sources[path]; !slices.Equal(got, build.tags) {
			t.Errorf("%s build tags = %v, %s publishes with %v\n"+
				"    a test run under different tags is not a test of the published binary",
				path, got, goreleaserPath, build.tags)
		}
	}
}

// TestCIBuildsEveryReleaseTarget: CI builds the same GOOS/GOARCH set goreleaser
// publishes, darwin/arm64 included.
func TestCIBuildsEveryReleaseTarget(t *testing.T) {
	root := repoRoot(t)
	build := readReleaseBuild(t, root)
	got := envList(t, readWorkflow(t, root, ciPath), ciPath, targetsEnv, " ")
	if !slices.Equal(got, build.targets) {
		t.Errorf("%s %s = %v, %s publishes %v\n"+
			"    a target CI never builds is first compiled by the release that ships it",
			ciPath, targetsEnv, got, goreleaserPath, build.targets)
	}
}

// TestWorkflowsPassTagsOnlyThroughTheEnv: a literal tag list in a step is a
// second copy the lock above does not compare, so every `-tags` in a run step
// must be exactly tagsFlagUse.
func TestWorkflowsPassTagsOnlyThroughTheEnv(t *testing.T) {
	root := repoRoot(t)
	anyTags := regexp.MustCompile(`-tags\b`)
	for _, path := range []string{ciPath, releasePath} {
		wf := readWorkflow(t, root, path)
		for _, name := range sortedKeys(wf.Jobs) {
			for i, step := range wf.Jobs[name].Steps {
				all := len(anyTags.FindAllStringIndex(step.Run, -1))
				viaEnv := strings.Count(step.Run, tagsFlagUse)
				if all != viaEnv {
					t.Errorf("%s job %q step %d (%q) passes -tags %d time(s), only %d as %s",
						path, name, i, step.Name, all, viaEnv, tagsFlagUse)
				}
			}
		}
	}
}

// TestCIRunsTheReleaseBuildPath: on every PR and push to main, CI vets, tests
// (-count=1) and builds the release entry point for every release target, all
// under the release tags and with CGO off, the way goreleaser builds.
func TestCIRunsTheReleaseBuildPath(t *testing.T) {
	root := repoRoot(t)
	build := readReleaseBuild(t, root)
	wf := readWorkflow(t, root, ciPath)

	for _, problem := range missingTestSteps(wf, wf.jobNames()) {
		t.Errorf("%s: %s", ciPath, problem)
	}
	buildStep := func(s workflowStep) bool {
		return strings.Contains(s.Run, "go build") && strings.Contains(s.Run, tagsFlagUse) &&
			strings.Contains(s.Run, "$"+targetsEnv) && strings.Contains(s.Run, build.main)
	}
	job, step, ok := wf.find(wf.jobNames(), buildStep)
	if !ok {
		t.Errorf("%s: no step builds %s with %s for every target in $%s", ciPath, build.main, tagsFlagUse, targetsEnv)
	} else if cgo := wf.effectiveEnv(job, step, "CGO_ENABLED"); cgo != "0" {
		t.Errorf("%s: the release-target build step runs with CGO_ENABLED=%q; goreleaser builds with CGO_ENABLED=0", ciPath, cgo)
	}
}

// TestReleasePublishesOnlyAfterTests: every job that runs goreleaser `needs` a
// job that vets and tests under the release tags on the same Go version, so a
// red suite publishes nothing.
func TestReleasePublishesOnlyAfterTests(t *testing.T) {
	root := repoRoot(t)
	wf := readWorkflow(t, root, releasePath)

	publishers := 0
	for _, name := range sortedKeys(wf.Jobs) {
		publish := wf.Jobs[name]
		if !slices.ContainsFunc(publish.Steps, func(s workflowStep) bool { return strings.HasPrefix(s.Uses, goreleaserAction) }) {
			continue
		}
		publishers++
		needs := publish.needs()
		if problems := missingTestSteps(wf, needs); len(problems) > 0 {
			t.Errorf("%s job %q (goreleaser) needs %v, and those jobs do not test the release build:\n    %s",
				releasePath, name, needs, strings.Join(problems, "\n    "))
			continue
		}
		want := goVersion(publish)
		for _, dep := range needs {
			if got := goVersion(wf.Jobs[dep]); got != "" && got != want {
				t.Errorf("%s job %q tests on Go %q, job %q publishes with Go %q", releasePath, dep, got, name, want)
			}
		}
	}
	if publishers == 0 {
		t.Fatalf("%s: no job uses %s; the lock found nothing to guard", releasePath, goreleaserAction)
	}
}

// missingTestSteps reports what the given jobs lack to count as a test of the
// release build: a vet step and a `go test -count=1` step, both with
// tagsFlagUse, the test step with CGO off.
func missingTestSteps(wf workflowFile, jobs []string) []string {
	var problems []string
	vet := func(s workflowStep) bool {
		return strings.Contains(s.Run, "go vet") && strings.Contains(s.Run, tagsFlagUse)
	}
	if _, _, ok := wf.find(jobs, vet); !ok {
		problems = append(problems, fmt.Sprintf("no step runs go vet with %s", tagsFlagUse))
	}
	test := func(s workflowStep) bool {
		return strings.Contains(s.Run, "go test") && strings.Contains(s.Run, "-count=1") && strings.Contains(s.Run, tagsFlagUse)
	}
	job, step, ok := wf.find(jobs, test)
	if !ok {
		problems = append(problems, fmt.Sprintf("no step runs go test -count=1 with %s", tagsFlagUse))
	} else if cgo := wf.effectiveEnv(job, step, "CGO_ENABLED"); cgo != "0" {
		problems = append(problems, fmt.Sprintf("the release-tag test step runs with CGO_ENABLED=%q, goreleaser builds with CGO_ENABLED=0", cgo))
	}
	return problems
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

// readReleaseBuild reads build tags from `flags` (-tags=a,b or "-tags" "a,b")
// and from the `tags` key, and targets as goos x goarch minus `ignore`.
//
// Not read, and refused with a failure rather than compared as empty: more than
// one build; GOFLAGS in the build env; an explicit `targets` list; a build with
// no tags at all. goarm/goamd64 variants are not read: they do not change the
// GOOS/GOARCH pair CI builds.
func readReleaseBuild(t *testing.T, root string) releaseBuild {
	t.Helper()
	var cfg goreleaserFile
	readYAML(t, root, goreleaserPath, &cfg)
	if len(cfg.Builds) != 1 {
		t.Fatalf("%s has %d builds; this lock reads exactly one", goreleaserPath, len(cfg.Builds))
	}
	b := cfg.Builds[0]
	for _, kv := range b.Env {
		if strings.HasPrefix(kv, "GOFLAGS=") {
			t.Fatalf("%s sets %q; this lock does not read build flags from GOFLAGS", goreleaserPath, kv)
		}
	}
	if len(b.Targets) > 0 {
		t.Fatalf("%s lists explicit targets %v; this lock reads only goos x goarch minus ignore", goreleaserPath, b.Targets)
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
		t.Fatalf("%s builds with no build tags; this lock would compare nothing", goreleaserPath)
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
		t.Fatalf("%s publishes no targets; this lock would compare nothing", goreleaserPath)
	}
	if b.Main == "" {
		t.Fatalf("%s names no main package", goreleaserPath)
	}
	return releaseBuild{main: b.Main, tags: sortedUnique(tags), targets: sortedUnique(targets)}
}

// readMakefileTags reads the one `TAGS :=` assignment (space-separated).
func readMakefileTags(t *testing.T, root string) []string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(root, makefilePath))
	if err != nil {
		t.Fatalf("reading %s: %v", makefilePath, err)
	}
	matches := regexp.MustCompile(`(?m)^TAGS\s*:?=\s*(.*?)\s*$`).FindAllSubmatch(src, -1)
	if len(matches) != 1 {
		t.Fatalf("%s has %d TAGS assignments; this lock reads exactly one", makefilePath, len(matches))
	}
	return sortedUnique(splitList(string(matches[0][1]), " "))
}

type workflowFile struct {
	Env  map[string]any         `yaml:"env"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Needs any            `yaml:"needs"`
	Env   map[string]any `yaml:"env"`
	Steps []workflowStep `yaml:"steps"`
}

type workflowStep struct {
	Name string         `yaml:"name"`
	Uses string         `yaml:"uses"`
	Run  string         `yaml:"run"`
	With map[string]any `yaml:"with"`
	Env  map[string]any `yaml:"env"`
}

func readWorkflow(t *testing.T, root, path string) workflowFile {
	t.Helper()
	var wf workflowFile
	readYAML(t, root, path, &wf)
	if len(wf.Jobs) == 0 {
		t.Fatalf("%s has no jobs; it did not parse as a workflow", path)
	}
	return wf
}

func (wf workflowFile) jobNames() []string { return sortedKeys(wf.Jobs) }

// find returns the first step, in job-name then step order, that matches.
func (wf workflowFile) find(jobs []string, match func(workflowStep) bool) (string, workflowStep, bool) {
	for _, name := range jobs {
		for _, step := range wf.Jobs[name].Steps {
			if match(step) {
				return name, step, true
			}
		}
	}
	return "", workflowStep{}, false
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

// needs normalizes `needs:` (a string or a list) to a list.
func (j workflowJob) needs() []string {
	switch v := j.Needs.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return nil
}

// goVersion is the go-version the job's setup-go step installs, "" if none.
func goVersion(j workflowJob) string {
	for _, step := range j.Steps {
		if strings.HasPrefix(step.Uses, setupGoAction) {
			return fmt.Sprint(step.With["go-version"])
		}
	}
	return ""
}

// envList reads a workflow-level env variable as a sorted list. A missing or
// empty variable is a failure, never an empty list that compares equal to
// nothing.
func envList(t *testing.T, wf workflowFile, path, key, sep string) []string {
	t.Helper()
	raw, ok := wf.Env[key].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		t.Fatalf("%s has no workflow-level env %s (got %v); the workflow does not name the release build path", path, key, wf.Env[key])
	}
	return sortedUnique(splitList(raw, sep))
}

func readYAML(t *testing.T, root, path string, out any) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if err := yaml.Unmarshal(src, out); err != nil {
		t.Fatalf("parsing %s as YAML: %v", path, err)
	}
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
