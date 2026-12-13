package golang

import "github.com/codefit-cli/codefit/internal/providers"

// compile-time check that Provider declares its practices walk policy.
var _ providers.PracticesWalkPolicyProvider = (*Provider)(nil)

// PracticesWalkPolicy declares what the practices walk does not audit in a Go
// project (docs/specs/practices-dimension.md R7 point 7): `testdata`
// directories, which the Go tool ignores (`go help packages`), and generated
// files, recognised by IsGenerated. It is the policy the sensor applied to Go
// before slice S4 moved it out of the sensor; the texts are the ones the
// response showed. The note ends in ";" because the shared sentence about
// `generated_files` follows it, as it did before S4.
func (*Provider) PracticesWalkPolicy() providers.PracticesWalkPolicy {
	return providers.PracticesWalkPolicy{
		TestdataDirs:         []string{"testdata"},
		GeneratedDescription: "carry the generated-code header",
		SkippedNote: "Files the language's own tooling does not build are not checked, and are counted here. " +
			"`testdata`: files with the provider's extensions under `testdata` directories, never opened and not in " +
			"`scope`. `generated`: in-scope files carrying the generated-code header, opened and counted as audited " +
			"in `scope`, but no practices rule ran on them;",
		NoFileHint: "(files under `testdata` directories are not audited and are counted in `skipped`)",
	}
}
