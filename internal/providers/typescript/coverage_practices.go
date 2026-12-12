package typescript

import (
	"github.com/codefit-cli/codefit/internal/core/coverage"
)

// The practices entries of TypeScript's hand-written coverage manifest
// (docs/specs/practices-dimension.md R7 point 9). codefit-coverage serves this
// manifest unchanged and never the derived floor, so the practices rules are
// written here — appended after every existing entry of their bucket, so no
// existing entry moves. Each declared rule's entry has the rule id itself as its
// ID (as Go's derived entries do), a claim that says who runs it, and the rule's
// limit const as its detail, cited by reference, never retyped. The ids come
// from Capability().Practices.Declared; only the one-line summaries are written
// here.

// practicesRunBy is what every practices entry says about who runs it — the
// same words the derived floor uses for Go (internal/mcp's checkOnlyEntry).
const practicesRunBy = " — run by codefit-check-practices only; codefit-scan-all does NOT run it yet, so a clean " +
	"scan-all says nothing about it"

// practicesSummary is each declared rule's one-line claim: the fact it states
// and its severity.
var practicesSummary = map[string]string{
	"PRAC-003": "`any` written in a type position (info)",
	"PRAC-009": "`useEffect` from \"react\" called with no dependency array: the Effect re-runs after every commit (info)",
	"PRAC-010": "an `async` function passed to a method named `forEach`, which does not wait for its promises (medium)",
	"PRAC-011": "`fetch` that passes no `signal` in its options (low)",
	"PRAC-012": "`.catch` whose handler has an empty body: the rejection is discarded (low)",
	"PRAC-013": "a JSX `key` that is the `.map` callback's index parameter, in .tsx (low)",
	"PRAC-014": "`process.env.X!`: an environment read asserted non-null (low)",
}

// practicesCoverageEntries returns one deterministic entry per declared
// practices rule, in declared order.
func practicesCoverageEntries() []coverage.Entry {
	rs := (*Provider)(nil).Capability().Practices
	limits := map[string]string{}
	for _, l := range rs.Limits {
		limits[l.ID] = l.Limit
	}
	out := make([]coverage.Entry, 0, len(rs.Declared))
	for _, id := range rs.Declared {
		e := coverage.Entry{ID: id, Claim: id + " (practices rule, declared): " + practicesSummary[id]}
		if limit, ok := limits[id]; ok {
			e.Claim += " — carries a DECLARED LIMIT; read this entry's detail before reading it as complete"
			e.Detail = limit + practicesRunBy
		}
		e.Claim += practicesRunBy
		out = append(out, e)
	}
	return out
}

// practicesNotCovered returns the practices entries of what TypeScript's
// practices rules do not cover: the default test globs' limit (R2 point 4), the
// candidates left out with their reason, and what stays with the agent.
func practicesNotCovered() []coverage.Entry {
	return []coverage.Entry{
		{
			ID: "ts.practices-default-test-paths",
			Claim: "Practices findings on a test path are reported at info, but without `project.path_criticality` only " +
				"*.test.ts(x) and *.spec.ts(x) are test paths: files under __tests__/, cypress/ or __mocks__/, and " +
				"*-spec.ts, *.stories.tsx and *.cy.ts files, keep their natural severity.",
			Detail: limitDefaultTestPaths,
		},
		{
			ID: "ts.practices-candidates-left-out",
			Claim: "Not TypeScript practices rules, each with its reason: `console.*`, `await` inside a loop, a " +
				"`catch` that only logs, the Next.js environment-variable rules, `as unknown as T`, `useLayoutEffect` " +
				"and `useInsertionEffect` with no dependency array, and `.catch(() => null)`-style handlers.",
			Detail: limitCandidatesLeftOut,
		},
		{
			ID: "ts.practices-left-to-the-agent",
			Claim: "Left to the agent, not checked by any TypeScript practices rule: floating promises, `.map(async …)` " +
				"without `Promise.all`, `fetch` without a `response.ok` check, races and missing cleanups in Effects, " +
				"validation of environment variables, and whether an `any` is a deliberate boundary.",
			Detail: limitLeftToTheAgent,
		},
	}
}

// limitCandidatesLeftOut is the spec's "Candidates left out, with their
// reason", served as non-coverage.
const limitCandidatesLeftOut = "These were considered for TypeScript's practices rules and left out; codefit does " +
	"not check them. `console.*`: ESLint's `no-console` (not in `eslint:recommended`) says that in Node.js " +
	"`console` is used to output information to the user, and whether a file runs in a browser or a server is " +
	"not visible from its syntax in a mixed Next.js app. `await` inside a loop: ESLint's `no-await-in-loop` (not " +
	"in `eslint:recommended`) says that in many cases awaiting in the loop is correct; whether the iterations " +
	"are independent is intent. A `catch` that only logs: no primary source was found that calls it a defect. " +
	"The two Next.js environment rules (a client module reading a non-public variable; a dynamic " +
	"`process.env[name]` lookup): telling a client module from a server one needs the module graph, not one " +
	"file. `as unknown as T`: the TypeScript handbook presents the double assertion as the sanctioned escape. " +
	"Also recorded as candidates, not decided: `useLayoutEffect` and `useInsertionEffect` with no dependency " +
	"array (PRAC-009's semantics), and `.catch(() => null)`, `.catch(() => undefined)` and `.catch(() => void 0)` " +
	"(PRAC-012's fact, through an expression body)."

// limitLeftToTheAgent is the spec's "What stays with the agent (TypeScript)".
const limitLeftToTheAgent = "These need types, dataflow or intent, which a deterministic syntax check cannot " +
	"establish, so no TypeScript practices rule checks them and the agent reasoning over the code does: " +
	"floating promises (a promise neither awaited nor handled); `.map(async …)` without `Promise.all`; `fetch` " +
	"without a `response.ok` check; races and missing cleanups in Effects; validation of environment " +
	"variables; whether a `Request` passed by name carries a signal; whether an `any` is a deliberate boundary. " +
	"Files with a JavaScript-family extension (.js, .jsx, .mjs, .cjs, .mts, .cts) are not read by the " +
	"TypeScript provider, so no practices rule runs on them; codefit-check-practices counts them in " +
	"`skipped.unread_related_extensions`."
