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
// The lock also fails when a workflow edit would let a gate pass without running.
// The census on main 11246c8 measured twenty such edits that left the earlier lock
// green: nineteen to ci.yml and release.yml, all red now, and one to the Makefile
// cross-compile list, still not caught (declared below). Each check reports under
// a rule name carried by every red message:
//
//   - release-env-scope: RELEASE_TAGS or RELEASE_TARGETS redefined at job or step level.
//   - goflags: GOFLAGS set at workflow, job or step level.
//   - go-env: GOENV set at workflow, job or step level is red, and so is
//     `go env -w` written literally on one run line; both make the go command
//     read a Go env file that can set GOFLAGS for every later go command. Other
//     spellings of the same write are declared below as not caught. Reading with
//     `go env NAME` stays allowed.
//   - continue-on-error: present on any job or step, whatever its value or expression.
//   - if: present on any job or step, unless admitted in allowedIf with its reason.
//   - gated-command: a gated step whose whole run block is not exactly the expected
//     lines (each line trimmed, blank lines dropped). Anything added, removed or
//     changed on any line, such as `|| true`, `; true`, `|| :`, `set +e`, `exit 0`
//     or `-run NONE`, is "required command missing".
//   - cgo-off: CGO_ENABLED resolves (step, then job, then workflow env) to
//     something other than "0" on one of four steps: in ci.yml the release-tag
//     test, the release-tag cross-compile and the untagged cross-compile; in
//     release.yml the release-tag test. No other step is checked: the vets, the
//     race test and the self-audit may run with CGO_ENABLED unset.
//   - trigger: ci.yml must run on every pull request to main (no paths,
//     paths-ignore, branches-ignore, types or other filter) and on push to main
//     exactly; a trigger map that decodes to nothing is red.
//   - go-version: every job installs Go with actions/setup-go and an explicit
//     go-version equal to the go.mod go directive; go-version-file, a missing
//     go-version or a job with no setup-go step is red.
//
// What the lock does NOT catch. This is the list of forms measured as not caught,
// each on the real text with one edit, not an exhaustive one: anything that
// changes the runner outside the YAML keys and run blocks the lock reads is out
// of its reach, and an earlier step's shell can still change what later go
// commands do in ways the lock does not read. TestLockDeclaredBlindSpots keeps
// the list honest: a form that turns red fails that test until it moves to the
// caught table.
//
//   - the Makefile cross-compile target list: the lock reads only the Makefile TAGS;
//   - the body of a make target or script a step calls: the lock matches the
//     step's command line, not what that command runs;
//   - an action reference swapped for another, such as actions/checkout: only
//     setup-go and goreleaser are recognised, and no reference is pinned;
//   - a `shell:` override on a step, or `defaults.run.shell` at workflow or job
//     level: the lock reads the run block, not the shell that runs it;
//   - a `working-directory:` on a gated step, or a workflow-level
//     `defaults.run.working-directory`, which narrows ./... to a subtree;
//   - a variable such as GOFLAGS exported at run time through $GITHUB_ENV by an
//     earlier step: the lock reads env keys written in YAML only;
//   - a fake `go` put first on the PATH through $GITHUB_PATH by an earlier step;
//   - an earlier step that deletes every *_test.go before the tests run;
//   - GOARCH or GOTOOLCHAIN set at job level: the lock reads no env key but the
//     release lists, GOFLAGS, GOENV and CGO_ENABLED on the four cgo-off steps;
//   - CGO_ENABLED removed from the self-audit step, which cgo-off does not check;
//   - the Go env write spelled other than `go env -w` literally on one run line:
//     split by a line continuation, with the command name quoted (`"go" env -w`),
//     reached indirectly (`GO=go; $GO env -w`, `$(command -v go) env -w`), or the
//     Go env file written directly (`echo GOFLAGS=… > "$HOME/.config/go/env"`):
//     the lock matches the literal command on one run line and does not
//     interpret shell.
//
// What the parsers do not read is declared on each parser in the test file: they
// fail loudly on those shapes instead of comparing nothing.
//
// Status: BUILT.
package release
