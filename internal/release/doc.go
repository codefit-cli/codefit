// Package release holds no production code. It exists for the lock test in
// release_lock_test.go, which keeps the CI workflows exercising exactly the
// build that .goreleaser.yaml publishes.
//
// Why a lock and not a convention: the binary users download is built with the
// grammar_subset build tags and for four targets, darwin/arm64 among them. For
// the whole 0.2 line and v0.3.0-alpha.1, CI tested an untagged build for three
// targets and the release workflow ran no tests at all, so nothing ever compiled
// or tested what was published. The workflows now name the release tags and
// targets once, in a workflow-level env, and the lock fails when that copy drifts
// from .goreleaser.yaml (or from the Makefile TAGS the goreleaser comment says to
// keep in sync), when a workflow step stops using it, or when the release job can
// publish without a passing test job in front of it. CI also builds ./cmd/codefit
// for linux/arm64 and windows/amd64 with no build tags, the way `go install`
// builds it, and runs the self-audit with -count=1; the lock holds both.
//
// The lock also fails when a workflow edit would let a gate pass without running
// (measured on main 11246c8: twenty such edits left the earlier lock green). Each
// check reports under a rule name carried by every red message:
//
//   - release-env-scope: RELEASE_TAGS or RELEASE_TARGETS redefined at job or step level.
//   - goflags: GOFLAGS set at workflow, job or step level.
//   - continue-on-error: present on any job or step, whatever its value or expression.
//   - if: present on any job or step, unless admitted in allowedIf with its reason.
//   - gated-command: a gated step whose whole run block is not exactly the expected
//     lines (each line trimmed, blank lines dropped). Anything added, removed or
//     changed on any line, such as `|| true`, `; true`, `|| :`, `set +e`, `exit 0`
//     or `-run NONE`, is "required command missing".
//   - cgo-off: a gated build or test step that runs with CGO_ENABLED other than "0".
//   - trigger: ci.yml must run on every pull request to main (no paths,
//     paths-ignore, branches-ignore, types or other filter) and on push to main
//     exactly; a trigger map that decodes to nothing is red.
//   - go-version: every job installs Go with actions/setup-go and an explicit
//     go-version equal to the go.mod go directive; go-version-file, a missing
//     go-version or a job with no setup-go step is red.
//
// What the lock does NOT catch, each measured on the real text with one edit
// (TestLockDeclaredBlindSpots keeps the list honest: a form that turns red fails
// that test until it moves to the caught table):
//
//   - the Makefile cross-compile target list: the lock reads only the Makefile TAGS;
//   - the body of a make target or script a step calls: the lock matches the
//     step's command line, not what that command runs;
//   - an action reference swapped for another, such as actions/checkout: only
//     setup-go and goreleaser are recognised, and no reference is pinned;
//   - a `shell:` override on a step, or a workflow-level `defaults.run.shell`:
//     the lock reads the run block, not the shell that runs it;
//   - a `working-directory:` on a gated step, which narrows ./... to a subtree;
//   - a variable such as GOFLAGS exported at run time through $GITHUB_ENV by an
//     earlier step: the lock reads env keys written in YAML only.
//
// What the parsers do not read is declared on each parser in the test file: they
// fail loudly on those shapes instead of comparing nothing.
//
// Status: BUILT.
package release
