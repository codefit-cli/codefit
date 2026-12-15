package providers

import "github.com/codefit-cli/codefit/internal/core/findings"

// The optional practices capabilities (docs/specs/practices-dimension.md R7
// points 6, 7 and 12). None of them is part of LanguageProvider: the practices
// sensor and codefit-check-practices resolve each by type assertion, exactly as
// FileAnalyzer, QueryExtractor and SchemaParser are resolved, and a provider
// that does not implement one keeps the behaviour the slice that introduced the
// sensor gave it (Go today, for the first two).

// PracticesFileAnalyzer is implemented by a provider whose parser RECOVERS from
// errors: it never fails on a form its grammar does not accept, it returns a
// tree with the damage marked in it (TypeScript, ADR 0089). For such a provider
// an error from AnalyzePractices cannot say that a file was read only in part,
// so the practices sensor would count a damaged file as analysed and clean.
//
// The contract is FileAnalyzer's (ADR 0089 D1, "one parse, one truth"), for the
// practices findings instead of the security ones:
//
//   - Findings are exactly what AnalyzePractices returns for the same
//     SourceFile, in the same order, computed from the ONE tree whose status
//     Parse reports.
//   - Parse is reported for every file the call returns without error.
//   - An ERROR means the provider could not analyse the file at all — it is
//     never a parse failure, because damage is reported through Parse. The
//     practices sensor fails the run with it (a tool error), and never lists the
//     file as "failed to parse".
//
// FileAnalyzer itself is not reused: its Findings are the security findings, and
// calling it would run the security rules.
type PracticesFileAnalyzer interface {
	AnalyzePracticesFile(src SourceFile) (PracticesAnalysis, error)
}

// PracticesAnalysis is one file's practices analysis from a single parse.
type PracticesAnalysis struct {
	// Findings are the practices findings (what AnalyzePractices returns).
	Findings []findings.Finding
	// Parse is the status of the tree the findings were computed from.
	Parse findings.ParseStatus
}

// PracticesWalkPolicyProvider is implemented by a provider that declares which
// files of its ecosystem are not the developer's source and must not be
// audited for practices (R7 point 7). The sensor keeps the shared set of
// directories it never walks (.git, vendor, node_modules, dist, bin, .codefit);
// everything a policy adds is counted in the response, by kind.
type PracticesWalkPolicyProvider interface {
	PracticesWalkPolicy() PracticesWalkPolicy
}

// PracticesWalkPolicy is the declaration itself. Every kind is optional; a kind
// a provider does not declare is absent from its response, never shown as zero.
// The texts are the provider's because they must be true for its language: the
// response never shows one language's wording for another.
type PracticesWalkPolicy struct {
	// TestdataDirs are directory names, matched at any depth below the root,
	// whose files the language's own tooling ignores as test data (Go:
	// "testdata", `go help packages`). Their files with the provider's
	// extensions are counted in `skipped.testdata` and never opened.
	TestdataDirs []string
	// BuildDirs are directory names, matched at any depth below the root, that
	// hold a build's output (TypeScript: Next.js's ".next"). Their files with the
	// provider's extensions are counted in `skipped.build_directory` and never
	// opened.
	BuildDirs []string
	// DeclarationSuffixes are file-name suffixes of files that hold only type
	// declarations (TypeScript: ".d.ts"). Such files are counted in
	// `skipped.declaration_files` and never opened.
	DeclarationSuffixes []string
	// RelatedExtensions are extensions of the language's family the provider
	// does NOT read (TypeScript: the JavaScript ones). Each is counted on its own
	// in `skipped.unread_related_extensions`, apart from other extensions.
	RelatedExtensions []string
	// GeneratedDescription says, in the response's words, what made a file count
	// as generated ("carry the generated-code header"). It completes the
	// sentence "N <GeneratedDescription>". Used only when the provider also
	// implements the generated-file detector.
	GeneratedDescription string
	// SkippedNote is the language's own sentences for `skipped.note`: what each
	// kind above means for this language and why it is not checked.
	SkippedNote string
	// NoFileHint completes the note of a run that found no file with the
	// provider's extensions: what this language's walk does not count as
	// auditable (a parenthetical, e.g. "(files under `testdata` directories are
	// not audited and are counted in `skipped`)").
	NoFileHint string
	// DefaultTestPathsLimit is the declared limit of the provider's
	// DefaultPathCriticality test globs, shown in the response whenever those
	// defaults classify paths (R2 point 4). Empty when there is nothing to
	// declare.
	DefaultTestPathsLimit string
}

// PracticeCheckLister is implemented by a provider whose practices checks are
// held in a table it can enumerate (TypeScript's hand-written checks, R7 point
// 12). PracticeCheckIDs returns the ids of the checks AnalyzePractices will run,
// sorted. codefit-check-practices compares them with
// Capability().Practices.Declared before it walks: an empty set or any
// difference is a tool error, never an answer, because a run whose checks
// drifted from the declaration would report "clean" for rules that never ran.
type PracticeCheckLister interface {
	PracticeCheckIDs() []string
}
