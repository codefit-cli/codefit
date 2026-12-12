package registry

import (
	"os"
	"path/filepath"

	"github.com/codefit-cli/codefit/internal/providers"
	"github.com/codefit-cli/codefit/internal/providers/golang"
	"github.com/codefit-cli/codefit/internal/providers/typescript"
)

// Exposure declares which resolvers currently admit a registered language,
// independent of Capability (what the provider implements). Each field names
// the consumer it gates:
//   - SecurityScan: internal/mcp's providerForLanguage (codefit-scan-security,
//     codefit-scan-endpoint, codefit-scan-all's security bucket, and
//     codefit-coverage, which all resolve through it).
//   - SurfaceTools: internal/mcp/surface.go's providerFor (the
//     codefit-surface-* tools).
//   - InitDetect: internal/scaffold's Detect (codefit init).
//   - PracticesCheck: internal/mcp's practices resolver (codefit-check-practices)
//     and, once the practices dimension is wired into codefit-scan-all (its
//     closing step), scan-all's practices section. Practices never rides on
//     SecurityScan: a language can be scanned for security and still have no
//     practice rule, and resolving it for practices would run a sensor with
//     nothing to run. An entry may set it only while its provider declares at
//     least one practices rule (Capability().Practices.Declared), which
//     practices_exposure_test.go locks (ADR 0102).
type Exposure struct {
	SecurityScan   bool
	SurfaceTools   bool
	InitDetect     bool
	PracticesCheck bool
}

// Entry is one registered language. Deliberately has NO extensions field —
// extensions are read from New(nil).FileExtensions() (ByExtension, below), so
// they can never drift from what the provider itself declares.
type Entry struct {
	Canonical   string   // "typescript"
	Aliases     []string // "ts", "tsx"
	MarkerFiles []string // ordered within the entry: e.g. "package.json", "tsconfig.json"
	New         func(authzHelpers []string) providers.LanguageProvider
	Exposure    Exposure
}

// table is the ONE ordered registry. Order matters for ByMarkerFile: go.mod
// wins over package.json in a polyglot root, matching
// scaffold/detect.go:68-84's documented priority, so "go" is listed first.
var table = []Entry{
	{
		Canonical:   "go",
		MarkerFiles: []string{"go.mod"},
		New: func(authzHelpers []string) providers.LanguageProvider {
			return golang.New(golang.WithAuthzHelpers(authzHelpers))
		},
		// Exposed for security scan and surface tools (roadmap P4-1,
		// docs/specs/declared-partial-language-exposure.md): Go's Capability
		// (6 security rule ids, 1 of 4 surface categories — authz only) is now
		// reachable through providerForLanguage/providerFor, on the condition
		// this change establishes as the replacement guarantee — every response
		// declares what it does not cover (R2, checked by
		// internal/mcp/scan.go's/scanall.go's surface-coverage statement, and by
		// this package's own capability-non-empty lock, see exposure_test.go).
		//
		// PracticesCheck (ADR 0102): Go declares practices rules (the list is
		// its Capability().Practices.Declared, never retyped here), which
		// codefit-check-practices runs.
		Exposure: Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true, PracticesCheck: true},
	},
	{
		Canonical:   "typescript",
		Aliases:     []string{"ts", "tsx"},
		MarkerFiles: []string{"package.json", "tsconfig.json"},
		New: func(authzHelpers []string) providers.LanguageProvider {
			return typescript.New(typescript.WithAuthzHelpers(authzHelpers))
		},
		// PracticesCheck (ADR 0102, ADR 0105): TypeScript declares practices
		// rules — hand-written checks in its provider, listed in its
		// Capability().Practices.Declared — which codefit-check-practices runs.
		Exposure: Exposure{SecurityScan: true, SurfaceTools: true, InitDetect: true, PracticesCheck: true},
	},
}

// All returns every registered entry, in table order. Callers get a copy —
// the table itself is never mutated after init.
func All() []Entry {
	out := make([]Entry, len(table))
	copy(out, table)
	return out
}

// ByName resolves an entry by canonical name or any of its aliases.
func ByName(name string) (Entry, bool) {
	for _, e := range table {
		if e.Canonical == name {
			return e, true
		}
		for _, a := range e.Aliases {
			if a == name {
				return e, true
			}
		}
	}
	return Entry{}, false
}

// ByExtension resolves an entry by file extension, read from each entry's
// real provider (New(nil).FileExtensions()) — never a stored table field, so
// this query cannot drift from what the provider itself declares.
func ByExtension(ext string) (Entry, bool) {
	for _, e := range table {
		for _, x := range e.New(nil).FileExtensions() {
			if x == ext {
				return e, true
			}
		}
	}
	return Entry{}, false
}

// ByMarkerFile resolves the first entry (in table order) with a marker file
// directly under root, restricted to entries whose Exposure.InitDetect is
// true — this query's only production caller is internal/scaffold's Detect
// (codefit init), so an entry with InitDetect: false is skipped exactly as
// Exposure.SecurityScan/SurfaceTools already make an entry unresolvable to
// their own consumers (providerForLanguage, providerFor). Table order remains
// the priority among the entries that stay eligible: in a polyglot root with
// both go.mod and package.json, "go" (listed first) wins when its InitDetect
// is true; skipping an ineligible entry falls through to the next one in
// table order rather than failing the whole resolution.
func ByMarkerFile(root string) (Entry, bool) {
	for _, e := range table {
		if !e.Exposure.InitDetect {
			continue
		}
		for _, m := range e.MarkerFiles {
			if _, err := os.Stat(filepath.Join(root, m)); err == nil {
				return e, true
			}
		}
	}
	return Entry{}, false
}

// InitDetectMarkerFiles returns every marker file that can actually make
// ByMarkerFile resolve — the MarkerFiles of the InitDetect-eligible entries, in
// table order, entry order preserved within each entry.
//
// It exists so that no user-facing text ever spells a marker name by hand.
// `codefit init`'s deleted refusal message was written against
// config.allowedLanguages instead of against this table: it named four
// manifests that resolve nothing (creating one changed nothing) and omitted
// tsconfig.json, which resolves TypeScript. The table's owner owns the query,
// exactly as ExposedForSecurity/ExposedForSurfaceTools already do for their own
// consumers.
func InitDetectMarkerFiles() []string {
	var out []string
	for _, e := range table {
		if !e.Exposure.InitDetect {
			continue
		}
		out = append(out, e.MarkerFiles...)
	}
	return out
}

// ExposedForSecurity returns the entries whose Exposure.SecurityScan is true,
// in table order — the set internal/mcp's providerForLanguage/
// SupportedLanguageNames resolve a security provider for.
func ExposedForSecurity() []Entry {
	return filterExposure(func(e Entry) bool { return e.Exposure.SecurityScan })
}

// ExposedForSurfaceTools returns the entries whose Exposure.SurfaceTools is
// true, in table order — the set internal/mcp/surface.go's providerFor
// resolves for the codefit-surface-* tools.
func ExposedForSurfaceTools() []Entry {
	return filterExposure(func(e Entry) bool { return e.Exposure.SurfaceTools })
}

// ExposedForPractices returns the entries whose Exposure.PracticesCheck is
// true, in table order — the set internal/mcp resolves a provider for in
// codefit-check-practices.
func ExposedForPractices() []Entry {
	return filterExposure(func(e Entry) bool { return e.Exposure.PracticesCheck })
}

func filterExposure(pred func(Entry) bool) []Entry {
	var out []Entry
	for _, e := range table {
		if pred(e) {
			out = append(out, e)
		}
	}
	return out
}
