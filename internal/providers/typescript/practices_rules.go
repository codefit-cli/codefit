package typescript

import (
	ts "github.com/odvcencio/gotreesitter"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// The declared limits of the TypeScript practices rules: the forms each rule
// does NOT see and the known noise it does fire on (docs/specs/
// practices-dimension.md, "The TypeScript rule set"). They live beside the code
// that causes them and are cited BY REFERENCE from Capability and from the
// coverage manifest, so the coverage answer cannot drift from the behaviour;
// each form named here is a negative fixture in the rule's tests.

const limitPRAC003 = "PRAC-003 (typescript) fires on every `any` written in a type position: annotations of " +
	"variables, parameters (rest parameters included), returns, properties and index signatures; type arguments; " +
	"array, tuple, union and intersection members; type alias right-hand sides; type-parameter constraints and " +
	"defaults; `catch (e: any)`; and the targets of `as any`, `satisfies any` and `<any>x`. Unlike Go's PRAC-003 " +
	"it exempts no position: TypeScript has `unknown` for each. Not seen: an implicit `any` (an unannotated " +
	"parameter, tsc's `noImplicitAny`); `any` that arrives through types (`JSON.parse`, a library typed `any`), " +
	"which needs the type checker; the uses of an alias (`type Loose = any` fires once, at the declaration); " +
	"`any` in a `.d.ts` file (not walked); `any` in a JSDoc comment or a string; `@ts-ignore`, " +
	"`@ts-expect-error` and `@ts-nocheck`; `Function`, `Object` and `{}`; `as unknown as T`."

const limitPRAC014 = "PRAC-014 (typescript) fires on a non-null assertion whose operand is `process.env.NAME` or " +
	"`process.env[\"NAME\"]`, where `process` is the global or is imported from \"process\" or " +
	"\"node:process\", and the file declares no other top-level `process`. Not seen: a destructured read " +
	"(`const { X } = process.env; X!`); an alias (`const env = process.env; env.X!`); a computed index " +
	"(`process.env[name]!`); a parenthesized operand (`(process.env.X)!`); `import.meta.env.X!`; `Bun.env` and " +
	"`Deno.env.get`; `process.env.X as string`; wrappers (`env(\"X\")!`) and validation libraries. A check made " +
	"elsewhere that guarantees the variable is set is not examined, so the rule fires on an assertion that such " +
	"a check makes safe." + limitNameResolution

// checkExplicitAny is PRAC-003: the parser's `predefined_type` node only ever
// stands in a type position, so its text `any` is the whole condition.
func checkExplicitAny(f *practicesFile, n *ts.Node) {
	if f.text(n) != "any" {
		return
	}
	f.add("PRAC-003", findings.SeverityInfo, n, "`any` in a type position",
		"A type position here is written `any`: values of this type are not type-checked (TypeScript handbook, "+
			"Everyday Types). Whether this `any` is a deliberate boundary is not something the rule can see.",
		"Where the type is not known, `unknown` keeps the value type-checked until it is narrowed.")
}

// checkEnvNonNull is PRAC-014: a non-null assertion on a `process.env` entry.
func checkEnvNonNull(f *practicesFile, n *ts.Node) {
	operands := f.namedChildren(n)
	if len(operands) != 1 {
		return
	}
	var envObject *ts.Node
	switch op := operands[0]; f.typeOf(op) {
	case "member_expression":
		if f.typeOf(f.field(op, "property")) != "property_identifier" {
			return
		}
		envObject = f.field(op, "object")
	case "subscript_expression":
		if _, ok := f.stringValue(f.field(op, "index")); !ok {
			return
		}
		envObject = f.field(op, "object")
	default:
		return
	}
	if !f.isProcessEnv(envObject) {
		return
	}
	f.add("PRAC-014", findings.SeverityLow, n, "`process.env` read asserted non-null",
		"An environment variable read is asserted non-null with `!`. @types/node types every `process.env` entry "+
			"as possibly `undefined`, and the assertion does not change runtime behaviour (TypeScript handbook, "+
			"Non-null Assertion Operator). A check made elsewhere that guarantees the variable is set was not examined.",
		"If the variable can be missing at run time, check it, or give it a default, where it is read.")
}

// isProcessEnv reports whether n is `process.env` with `process` the Node.js
// process object: the global (no top-level binding of that name) or an import
// of the "process" / "node:process" module.
func (f *practicesFile) isProcessEnv(n *ts.Node) bool {
	if f.typeOf(n) != "member_expression" || f.text(f.field(n, "property")) != "env" {
		return false
	}
	obj := f.field(n, "object")
	if f.typeOf(obj) != "identifier" || f.text(obj) != "process" {
		return false
	}
	if imp, ok := f.bindings.imports["process"]; ok {
		return (imp.source == "process" || imp.source == "node:process") && imp.kind != "named"
	}
	return !f.bindings.declared["process"]
}
