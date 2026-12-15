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

const limitPRAC009 = "PRAC-009 (typescript) fires on a call with exactly one argument, not a spread, whose callee " +
	"is `useEffect` imported from \"react\" by a named import (an alias included) or `X.useEffect` where `X` is " +
	"the default or namespace import of \"react\". Not seen: `useLayoutEffect` and `useInsertionEffect` (same " +
	"dependency semantics, not in the decided list); `useEffect(fn, undefined)` (a second argument is present); " +
	"`useEffect(...args)`; a custom hook that wraps `useEffect`; a global `React` with no import; `preact/hooks` " +
	"or any module other than \"react\"." + limitNameResolution

const limitPRAC010 = "PRAC-010 (typescript) fires on a call of a method named `forEach` (optional chaining " +
	"included) whose first argument is an `async` arrow function or a non-generator `async function` expression. " +
	"The receiver's type is not checked, so it also fires on a user-defined `forEach` that does await its " +
	"callback. Not seen: an async function passed by name (`arr.forEach(handler)`); an async callback wrapped in " +
	"another call (`arr.forEach(wrap(async …))`); computed access (`arr[\"forEach\"](…)`); " +
	"`Array.prototype.forEach.call(arr, async …)`; library iterators (`_.forEach`, `_.each`, `$.each`); " +
	"`async function*` callbacks; `.map(async …)` without `Promise.all` and floating promises in general."

const limitPRAC011 = "PRAC-011 (typescript) fires on a call of `fetch`, `globalThis.fetch` or `window.fetch` — in " +
	"a file that neither imports nor declares a top-level binding of that callee's first name — with one " +
	"argument that is neither a spread nor a `new Request(…)` expression, or with two arguments whose second is " +
	"an object literal with no spread element, no computed key and no property named `signal` (identifier, " +
	"string or shorthand key, or a method). Not seen, so not flagged: options passed through a variable, a call, " +
	"a conditional or a spread (`fetch(u, opts)`, `fetch(u, { ...base })`), a computed key " +
	"(`{ [k]: v }`), spread arguments (`fetch(...args)`), `fetch` rebound (`const f = fetch`) or called through " +
	"`.call`/`.apply`, wrappers and clients (`axios`, `ky`, `ofetch`, a project's own wrapper), and whether a " +
	"passed signal is ever aborted. Known noise: a `Request` built elsewhere and passed by name is flagged (its " +
	"own signal is not checked, and the message says so); `signal: undefined` and `signal: null` are not " +
	"flagged (a `signal` property is present). Runtime default timeouts are not considered." + limitNameResolution

const limitPRAC012 = "PRAC-012 (typescript) fires on a call of a method named `catch` (optional chaining " +
	"included) whose only argument is an arrow function or function expression, with any parameters, `async` " +
	"included, whose body is a block holding no statement — a block holding only a comment included. The " +
	"receiver's type is not checked, so it also fires on a `catch` method of something that is not a promise. " +
	"Not seen: expression bodies that also discard (`() => null`, `() => undefined`, `() => void 0`); a named " +
	"no-op (`.catch(noop)`); the second argument of `.then(ok, () => {})`; an empty `catch {}` clause of a `try` " +
	"statement (ESLint's `no-empty`)."

const limitPRAC013 = "PRAC-013 (typescript) fires, in a `.tsx` file, on a JSX `key` attribute whose value is " +
	"exactly one identifier that is the second parameter of the nearest enclosing arrow function or function " +
	"expression, that function being the first argument of a call of a method named `map` (optional chaining " +
	"included); the element may be nested anywhere in the callback's body, Fragments included, with no inner " +
	"function between. The receiver's type is not checked, so it also fires on a `map` method of something " +
	"that is not an array. Known noise: a variable declared inside the callback that shadows the index " +
	"parameter is not seen, so the rule still fires. Not seen: keys derived from the index (`` key={`row-${i}`} " +
	"``, `key={String(i)}`, `key={i + 1}`); `Array.from(a, (x, i) => …)`, `.flatMap`, " +
	"`React.Children.map(children, (c, i) => …)`; elements built in a loop or `forEach` and pushed to an array; " +
	"a callback passed by name; `.ts` files (no JSX); `.jsx` files (not read by the provider)."

// --- shared shapes ---

// methodCall returns the property node of a call whose callee is a plain
// member access `x.name` or `x?.name` with that property name, else nil.
func (f *practicesFile) methodCall(call *ts.Node, name string) *ts.Node {
	callee := f.field(call, "function")
	if f.typeOf(callee) != "member_expression" {
		return nil
	}
	prop := f.field(callee, "property")
	if f.typeOf(prop) != "property_identifier" || f.text(prop) != name {
		return nil
	}
	return prop
}

// arguments returns a call's arguments, comments left out.
func (f *practicesFile) arguments(call *ts.Node) []*ts.Node {
	return f.namedChildren(f.field(call, "arguments"))
}

// isFunctionValue reports whether n is an arrow function or a (non-generator)
// function expression.
func (f *practicesFile) isFunctionValue(n *ts.Node) bool {
	switch f.typeOf(n) {
	case "arrow_function", "function_expression", "function":
		return true
	}
	return false
}

// --- PRAC-009 ---

// checkUseEffectNoDeps is PRAC-009.
func checkUseEffectNoDeps(f *practicesFile, call *ts.Node) {
	if !f.isReactUseEffect(f.field(call, "function")) {
		return
	}
	args := f.arguments(call)
	if len(args) != 1 || f.typeOf(args[0]) == "spread_element" {
		return
	}
	f.add("PRAC-009", findings.SeverityInfo, call, "`useEffect` with no dependency array",
		"This `useEffect` call passes no dependency array, so React re-runs the Effect after every commit of the "+
			"component (react.dev, useEffect). React documents this form as a choice; whether it is intended here "+
			"is not something the rule can see.",
		"If the Effect should re-run only when some values change, pass them as the dependency array.")
}

// isReactUseEffect reports whether callee is React's useEffect: a named import
// of it from "react" (aliased or not), or `X.useEffect` with X the default or
// namespace import of "react".
func (f *practicesFile) isReactUseEffect(callee *ts.Node) bool {
	switch f.typeOf(callee) {
	case "identifier":
		imp, ok := f.bindings.imports[f.text(callee)]
		return ok && imp.source == "react" && imp.kind == "named" && imp.imported == "useEffect"
	case "member_expression":
		obj, prop := f.field(callee, "object"), f.field(callee, "property")
		if f.typeOf(obj) != "identifier" || f.text(prop) != "useEffect" {
			return false
		}
		imp, ok := f.bindings.imports[f.text(obj)]
		return ok && imp.source == "react" && (imp.kind == "default" || imp.kind == "namespace")
	}
	return false
}

// --- PRAC-010 ---

// checkAsyncForEach is PRAC-010.
func checkAsyncForEach(f *practicesFile, call *ts.Node) {
	prop := f.methodCall(call, "forEach")
	if prop == nil {
		return
	}
	args := f.arguments(call)
	if len(args) == 0 || !f.isFunctionValue(args[0]) || !f.hasToken(args[0], "async") {
		return
	}
	f.add("PRAC-010", findings.SeverityMedium, prop, "async callback passed to `forEach`",
		"An `async` function is passed to a method named `forEach`. `Array.prototype.forEach` does not wait for the "+
			"promises its callback returns (MDN, Array.prototype.forEach()), so the code after the call runs before "+
			"those promises settle and their rejections are not handled here. The receiver's type was not checked: "+
			"a `forEach` that awaits its callback is not affected.",
		"If the iterations must finish first, use `for … of` with `await`, or `await Promise.all(items.map(…))`.")
}

// --- PRAC-011 ---

// checkFetchNoSignal is PRAC-011.
func checkFetchNoSignal(f *practicesFile, call *ts.Node) {
	if !f.isGlobalFetch(f.field(call, "function")) {
		return
	}
	switch args := f.arguments(call); len(args) {
	case 1:
		if f.typeOf(args[0]) == "spread_element" || f.isNewRequest(args[0]) {
			return
		}
	case 2:
		if f.typeOf(args[0]) == "spread_element" || !f.optionsWithoutSignal(args[1]) {
			return
		}
	default:
		return
	}
	f.add("PRAC-011", findings.SeverityLow, call, "`fetch` with no AbortSignal",
		"This `fetch` call passes no `signal` in its options (there is no options argument, or the options object "+
			"literal has no `signal` property), so no AbortSignal is given to this request (MDN, RequestInit: signal). "+
			"A signal carried by a `Request` passed as the first argument was not checked.",
		"If the request should be cancellable or bounded in time, pass `signal` — for example "+
			"`AbortSignal.timeout(ms)` or an `AbortController`'s signal.")
}

// isGlobalFetch reports whether callee is `fetch`, `globalThis.fetch` or
// `window.fetch`, its first name not bound at the file's top level.
func (f *practicesFile) isGlobalFetch(callee *ts.Node) bool {
	switch f.typeOf(callee) {
	case "identifier":
		return f.text(callee) == "fetch" && !f.bindings.bound("fetch")
	case "member_expression":
		obj, prop := f.field(callee, "object"), f.field(callee, "property")
		if f.typeOf(obj) != "identifier" || f.typeOf(prop) != "property_identifier" || f.text(prop) != "fetch" {
			return false
		}
		name := f.text(obj)
		return (name == "globalThis" || name == "window") && !f.bindings.bound(name)
	}
	return false
}

// isNewRequest reports whether n is `new Request(…)`.
func (f *practicesFile) isNewRequest(n *ts.Node) bool {
	if f.typeOf(n) != "new_expression" {
		return false
	}
	ctor := f.field(n, "constructor")
	return f.typeOf(ctor) == "identifier" && f.text(ctor) == "Request"
}

// optionsWithoutSignal reports whether n is an object literal that establishes
// the absence of a `signal` property: no spread element, no computed key (either
// could carry one), and no property, shorthand or method named `signal`.
func (f *practicesFile) optionsWithoutSignal(n *ts.Node) bool {
	if f.typeOf(n) != "object" {
		return false
	}
	for _, member := range f.namedChildren(n) {
		var key *ts.Node
		switch f.typeOf(member) {
		case "spread_element":
			return false
		case "shorthand_property_identifier":
			key = member
		case "pair", "method_definition":
			key = f.field(member, "key")
			if key == nil {
				key = f.field(member, "name")
			}
		default:
			continue
		}
		switch f.typeOf(key) {
		case "computed_property_name":
			return false
		case "string":
			if v, _ := f.stringValue(key); v == "signal" {
				return false
			}
		default:
			if f.text(key) == "signal" {
				return false
			}
		}
	}
	return true
}

// --- PRAC-012 ---

// checkEmptyCatchHandler is PRAC-012.
func checkEmptyCatchHandler(f *practicesFile, call *ts.Node) {
	prop := f.methodCall(call, "catch")
	if prop == nil {
		return
	}
	args := f.arguments(call)
	if len(args) != 1 || !f.isFunctionValue(args[0]) {
		return
	}
	body := f.field(args[0], "body")
	if f.typeOf(body) != "statement_block" || len(f.namedChildren(body)) != 0 {
		return
	}
	f.add("PRAC-012", findings.SeverityLow, prop, "`.catch` with an empty handler",
		"The handler passed to `.catch` has an empty body: the rejection is caught and discarded, and the promise "+
			"`catch` returns fulfils with `undefined` (MDN, Promise.prototype.catch()). A comment in the handler, "+
			"if any, is the author's note; the receiver's type was not checked.",
		"If the rejection should not be discarded, handle it or let it propagate.")
}

// --- PRAC-013 ---

// checkKeyIsMapIndex is PRAC-013.
func checkKeyIsMapIndex(f *practicesFile, attr *ts.Node) {
	if !f.tsx {
		return
	}
	parts := f.namedChildren(attr)
	if len(parts) != 2 || f.typeOf(parts[0]) != "property_identifier" || f.text(parts[0]) != "key" ||
		f.typeOf(parts[1]) != "jsx_expression" {
		return
	}
	inner := f.namedChildren(parts[1])
	if len(inner) != 1 || f.typeOf(inner[0]) != "identifier" {
		return
	}
	callback := f.enclosingFunction(attr)
	if !f.isFunctionValue(callback) || !f.isMapCallback(callback) {
		return
	}
	params := f.namedChildren(f.field(callback, "parameters"))
	if len(params) < 2 {
		return
	}
	pattern := f.field(params[1], "pattern")
	if f.typeOf(pattern) != "identifier" || f.text(pattern) != f.text(inner[0]) {
		return
	}
	f.add("PRAC-013", findings.SeverityLow, attr, "JSX `key` is the `.map` index",
		"The `key` is the second parameter of a `.map` callback, which for `Array.prototype.map` is the element's "+
			"index. React matches list items between renders by key; react.dev (Rendering Lists) says an index key "+
			"\"often leads to subtle and confusing bugs\" when items are inserted, deleted or reordered, and names "+
			"lists that never reorder as the exception. The receiver's type was not checked.",
		"If the list can change order or length, use a stable id from the item as the key.")
}

// enclosingFunction returns the nearest function-like ancestor of n, or nil.
func (f *practicesFile) enclosingFunction(n *ts.Node) *ts.Node {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch f.typeOf(p) {
		case "arrow_function", "function_expression", "function", "function_declaration", "generator_function",
			"generator_function_declaration", "method_definition", "class_static_block":
			return p
		}
	}
	return nil
}

// isMapCallback reports whether fn is the first argument of a `.map` call.
func (f *practicesFile) isMapCallback(fn *ts.Node) bool {
	args := fn.Parent()
	if f.typeOf(args) != "arguments" {
		return false
	}
	call := args.Parent()
	if f.typeOf(call) != "call_expression" || f.methodCall(call, "map") == nil {
		return false
	}
	list := f.namedChildren(args)
	return len(list) > 0 && list[0] == fn
}
