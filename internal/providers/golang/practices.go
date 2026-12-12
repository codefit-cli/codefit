package golang

import (
	"go/ast"
	"go/token"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/codefit-cli/codefit/internal/core/findings"
)

// The practices rules are deterministic affirmations: every finding is emitted
// at Confidence 1.0 with no Probabilistic flag. That sets a hard bar — a rule's
// message may state only what its code established. A rule that cannot check
// what it claims is taught to check it or dropped; softening the wording to
// match a weaker check is not an option, because a finding nobody can act on is
// noise, and noise in an affirmation channel is worse than silence.
//
// No rule here decides what a test file is. The path belongs to config's
// PathCriticality, which the sensor applies on the way out, exactly as the
// security sensor does.

// The declared limits of the practices rules: the forms each rule does NOT see
// and the known noise it does fire on (docs/specs/practices-dimension.md, "The
// Go rule set"). They live beside the code that causes them and are cited BY
// REFERENCE from Capability, so the coverage answer cannot drift from the
// behaviour; each form named here is a negative fixture in the rule's tests.

// limitImportResolution is shared by every rule that resolves a selector
// through the file's imports (PRAC-001's table, PRAC-006, PRAC-007, PRAC-008).
const limitImportResolution = "Imports are resolved from the file's own import list: an aliased import " +
	"resolves; a dot import and a blank import do not, and a local variable that shadows a package name is " +
	"not detected, so a selector on it is read as the package."

const limitPRAC001 = "PRAC-001 (go) fires on `v, _ := f()` and `v, _ = f()`: two or more names on the left, " +
	"one call on the right, `_` last. It does not see `_ = f()` (one name on the left), a bare call statement " +
	"`f()`, or a package-level `var v, _ = f()`, and it does not flag comma-ok forms on a non-call " +
	"(`v, _ := m[k]`, `v, _ := x.(T)`, `v, _ := <-ch`). Without go/types it cannot tell what the dropped value " +
	"is: it stays silent only for 13 standard-library functions whose last result is a bool (strings.Cut, " +
	"strings.CutPrefix, strings.CutSuffix, bytes.Cut, bytes.CutPrefix, bytes.CutSuffix, os.LookupEnv, " +
	"slices.BinarySearch, slices.BinarySearchFunc, sort.Find, runtime.Caller, runtime/debug.ReadBuildInfo, " +
	"net/netip.AddrFromSlice) and keeps firing on a method or any other function whose last result is a bool " +
	"or another non-error value. A dot-imported table function is not resolved and fires. " + limitImportResolution

const limitPRAC002 = "PRAC-002 (go) fires on a `defer` whose nearest enclosing `for` or `range` loop comes " +
	"before the nearest function literal. It does not see a loop built with `goto` and a label, and it does " +
	"not flag a function called from a loop body that defers (that defer runs once per call)."

const limitPRAC003 = "PRAC-003 (go) fires on `interface{}` and on the predeclared `any` in a type position, " +
	"except a generic constraint and a variadic element type. It does not see `any` in a generic " +
	"instantiation (`F[any]`), a conversion (`any(x)`) or a type-switch case (`case any:`), and it reports a " +
	"named alias such as `type Any = interface{}` once, at its declaration, never at its uses. A file that " +
	"declares its own top-level `any` gets no hit on that spelling; a declaration in another file of the " +
	"package is not seen."

const limitPRAC005 = "PRAC-005 (go) fires on a call to `panic` in a file whose package is not `main`. It is " +
	"silent inside `func init()` and inside a function or method named `Must`, or `Must`/`must` followed by an " +
	"upper-case letter (`MustParse`, `mustLoad`), including a function literal written there even when it " +
	"runs later; `Mustard` and a bare `must` are not exempt. It still fires on a panic recovered in the same " +
	"package and on one in a package-level variable initializer. A file that declares its own top-level " +
	"`panic` (function, type, variable or constant) gets no hit; a declaration in another file of the " +
	"package, or a local `panic := …` inside a function, is not seen, so that call still reads as the builtin."

const limitPRAC006 = "PRAC-006 (go) fires on a call to `os.Exit`, `log.Fatal`, `log.Fatalf` or `log.Fatalln` " +
	"anywhere but `func main` of package `main` — `init`, a helper of package `main` and a package-level " +
	"function literal included — and is silent in a function literal written inside `func main` and in " +
	"`func TestMain(m *testing.M)`, recognised by its signature, not by the file name. It does not see an " +
	"exiting helper's call sites (the hit lands inside the helper), the Fatal methods of a `*log.Logger` value " +
	"(needs types), third-party loggers' fatal calls, `syscall.Exit`, or `os.Exit` taken as a value. " +
	limitImportResolution

const limitPRAC007 = "PRAC-007 (go) fires on the package functions `http.Get`, `http.Head`, `http.Post` and " +
	"`http.PostForm`, and on the same four methods called on `http.DefaultClient`. By decision (owner, " +
	"2026-12-12) it does not flag `http.DefaultClient.Do`: the request passed to it may carry a context " +
	"deadline the rule cannot see. It does not see custom clients, including `&http.Client{}` with no " +
	"`Timeout` (needs dataflow); it cannot see a program that sets `http.DefaultClient.Timeout` or replaces " +
	"`http.DefaultClient` elsewhere, which is why the message is conditioned on it; it does not see " +
	"transport-level timeouts, third-party HTTP clients, or these functions taken as a value. " +
	limitImportResolution

const limitPRAC008 = "PRAC-008 (go) fires on the package functions `http.ListenAndServe` and " +
	"`http.ListenAndServeTLS`. It does not see an `http.Server` literal whose timeout fields are set later, or " +
	"never (needs dataflow), third-party routers that start their own server, or these functions taken as a " +
	"value. The package-level `http.Serve` and `http.ServeTLS`, which also build a Server with no timeouts, " +
	"are not flagged: they are not in the decided list and are recorded as candidates. " + limitImportResolution

// practiceChecks runs every Go best-practice detector over a parsed file.
func practiceChecks(p *parsed) []findings.Finding {
	var out []findings.Finding
	add := func(f findings.Finding) { out = append(out, f) }

	// `package main` is a command, not library code — the only distinction the
	// AST can make between the two, and the one PRAC-005's message rests on.
	isLibrary := p.file.Name == nil || p.file.Name.Name != "main"
	idiomatic := idiomaticEmptyInterfaces(p.file)
	anyIsPredeclared := !fileDeclaresTopLevel(p.file, "any")
	panicIsBuiltin := !fileDeclaresTopLevel(p.file, "panic")

	var ancestors []ast.Node
	ast.Inspect(p.file, func(n ast.Node) bool {
		if n == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		switch node := n.(type) {
		case *ast.AssignStmt:
			checkDiscardedReturnValue(p, node, add)
		case *ast.InterfaceType:
			if isEmptyInterface(node) && !idiomatic[node] {
				add(emptyInterfaceFinding(p, node.Pos()))
			}
		case *ast.Ident:
			// `any` is a predeclared identifier, not a keyword, so it parses as
			// an Ident rather than an InterfaceType. It only names the empty
			// interface when the file has not redeclared it and it sits in a
			// type position.
			if anyIsPredeclared && node.Name == "any" && !idiomatic[node] &&
				isTypePosition(parentOf(ancestors), node) {
				add(emptyInterfaceFinding(p, node.Pos()))
			}
		case *ast.CallExpr:
			if isLibrary && panicIsBuiltin && isBuiltinPanic(node) &&
				!panicIsAcceptedIn(enclosingFuncDecl(ancestors)) {
				add(pracFinding(p, "PRAC-005", findings.SeverityMedium, node.Pos(),
					"panic in library code",
					"panic aborts the program; library code should return errors instead.",
					"Return a wrapped error and let the caller decide."))
			}
			checkProcessExit(p, node, enclosingFuncDecl(ancestors), !isLibrary, add)
			checkDefaultClientRequest(p, node, add)
			checkListenAndServe(p, node, add)
		}
		ancestors = append(ancestors, n)
		return true
	})

	checkDeferInLoop(p, add)
	return out
}

func pracFinding(p *parsed, id string, sev findings.Severity, pos token.Pos, title, desc, sugg string) findings.Finding {
	return findings.Finding{
		ID:          id,
		Dimension:   findings.DimensionPractices,
		Severity:    sev,
		File:        p.path,
		Line:        p.line(pos),
		Title:       title,
		Description: desc,
		Suggestion:  sugg,
		Confidence:  1.0,
	}
}

// checkDiscardedReturnValue flags `v, _ := f()` style assignments where a call's
// trailing result is dropped into the blank identifier.
//
// The provider has no go/types information, so the rule cannot know the
// discarded value is an error — it names only the syntactic fact it decided.
func checkDiscardedReturnValue(p *parsed, a *ast.AssignStmt, add func(findings.Finding)) {
	if len(a.Lhs) < 2 || len(a.Rhs) != 1 {
		return
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok {
		return
	}
	last, ok := a.Lhs[len(a.Lhs)-1].(*ast.Ident)
	if !ok || last.Name != "_" {
		return
	}
	if path, name, ok := p.calledPackageFunc(call); ok && boolResultFuncs[path][name] {
		return
	}
	add(pracFinding(p, "PRAC-001", findings.SeverityLow, a.Pos(),
		"Discarded return value",
		"A call's last return value is discarded with the blank identifier.",
		"Confirm the discarded value is safe to drop — in Go the trailing return is commonly an error."))
}

// boolResultFuncs are the standard-library package functions whose LAST result
// is a bool, keyed by import path. Each signature was confirmed with `go doc` on
// Go 1.26.12 (docs/specs/practices-dimension.md, PRAC-001). Discarding that bool
// with `_` is the documented way to ignore "found"/"ok", so PRAC-001 does not
// fire on these calls. Methods and functions of other packages are not here:
// without go/types their results are unknown.
var boolResultFuncs = map[string]map[string]bool{
	"strings":       {"Cut": true, "CutPrefix": true, "CutSuffix": true},
	"bytes":         {"Cut": true, "CutPrefix": true, "CutSuffix": true},
	"os":            {"LookupEnv": true},
	"slices":        {"BinarySearch": true, "BinarySearchFunc": true},
	"sort":          {"Find": true},
	"runtime":       {"Caller": true},
	"runtime/debug": {"ReadBuildInfo": true},
	"net/netip":     {"AddrFromSlice": true},
}

// calledPackageFunc resolves a call's function to (import path, name) through
// the file's imports: `strings.Cut(…)`, `str.Cut(…)` under an aliased import,
// and an explicit instantiation `slices.BinarySearch[[]int](…)`. A dot or blank
// import, a local function and a method do not resolve. A local variable that
// shadows the package name is not detected (the provider parses without
// scopes), so the selector is resolved to the import — a declared limit.
func (p *parsed) calledPackageFunc(call *ast.CallExpr) (path, name string, ok bool) {
	fun := ast.Unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = ast.Unparen(f.X)
	case *ast.IndexListExpr:
		fun = ast.Unparen(f.X)
	}
	sel, isSel := fun.(*ast.SelectorExpr)
	if !isSel {
		return "", "", false
	}
	path = p.selectorPackagePath(sel)
	if path == "" {
		return "", "", false
	}
	return path, sel.Sel.Name, true
}

// PRAC-003 -------------------------------------------------------------------

func emptyInterfaceFinding(p *parsed, pos token.Pos) findings.Finding {
	return pracFinding(p, "PRAC-003", findings.SeverityInfo, pos,
		"Empty interface used",
		"interface{}/any discards type information.",
		"Prefer a concrete type or a small, named interface.")
}

func isEmptyInterface(it *ast.InterfaceType) bool {
	return it.Methods == nil || len(it.Methods.List) == 0
}

// idiomaticEmptyInterfaces collects the type expressions where an empty
// interface is unavoidable, so PRAC-003 cannot claim the author discarded type
// information they could have kept:
//
//   - a generic type-parameter constraint — `func F[T any]`, `type S[T any]`;
//   - a variadic parameter's element type — `...any` / `...interface{}`.
func idiomaticEmptyInterfaces(f *ast.File) map[ast.Expr]bool {
	skip := make(map[ast.Expr]bool)
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncType:
			markConstraints(node.TypeParams, skip)
		case *ast.TypeSpec:
			markConstraints(node.TypeParams, skip)
		case *ast.Ellipsis:
			// A variadic parameter. `[...]T{}` also parses to an Ellipsis, but
			// as ArrayType.Len with a nil Elt.
			if node.Elt != nil {
				skip[node.Elt] = true
			}
		}
		return true
	})
	return skip
}

func markConstraints(list *ast.FieldList, skip map[ast.Expr]bool) {
	if list == nil {
		return
	}
	for _, f := range list.List {
		if f.Type != nil {
			skip[f.Type] = true
		}
	}
}

// isTypePosition reports whether ident is used as a type by its parent node.
// Without go/types this is the only way to tell the type `any` from an ordinary
// identifier that happens to be spelled the same.
func isTypePosition(parent ast.Node, ident *ast.Ident) bool {
	switch p := parent.(type) {
	case *ast.Field: // struct field, func parameter, func result, method
		return p.Type == ast.Expr(ident)
	case *ast.ValueSpec: // var / const declaration
		return p.Type == ast.Expr(ident)
	case *ast.TypeSpec: // type definition or alias
		return p.Type == ast.Expr(ident)
	case *ast.Ellipsis:
		return p.Elt == ast.Expr(ident)
	case *ast.ArrayType:
		return p.Elt == ast.Expr(ident)
	case *ast.MapType:
		return p.Key == ast.Expr(ident) || p.Value == ast.Expr(ident)
	case *ast.ChanType:
		return p.Value == ast.Expr(ident)
	case *ast.StarExpr:
		return p.X == ast.Expr(ident)
	case *ast.TypeAssertExpr:
		return p.Type == ast.Expr(ident)
	default:
		return false
	}
}

// fileDeclaresTopLevel reports whether the file declares its own top-level name
// — a function, type, variable or constant — which would make the identifier
// name something other than the predeclared one (`any` for PRAC-003, the
// builtin `panic` for PRAC-005). Known limit: the check is file-scoped, so a
// redeclaration in another file of the same package is not seen, and neither is
// a local declaration inside a function; the `interface{}` spelling, which
// cannot be redeclared, is unaffected either way.
func fileDeclaresTopLevel(f *ast.File, name string) bool {
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			if decl.Recv == nil && decl.Name != nil && decl.Name.Name == name {
				return true
			}
		case *ast.GenDecl:
			for _, s := range decl.Specs {
				if genSpecDeclares(s, name) {
					return true
				}
			}
		}
	}
	return false
}

func genSpecDeclares(s ast.Spec, name string) bool {
	switch spec := s.(type) {
	case *ast.TypeSpec:
		return spec.Name != nil && spec.Name.Name == name
	case *ast.ValueSpec:
		for _, n := range spec.Names {
			if n.Name == name {
				return true
			}
		}
	}
	return false
}

func parentOf(ancestors []ast.Node) ast.Node {
	if len(ancestors) == 0 {
		return nil
	}
	return ancestors[len(ancestors)-1]
}

// PRAC-005 -------------------------------------------------------------------

func isBuiltinPanic(call *ast.CallExpr) bool {
	ident, ok := call.Fun.(*ast.Ident)
	return ok && ident.Name == "panic"
}

// panicIsAcceptedIn reports whether a panic inside fn is one the sources accept
// in library code: in the package initializer `func init()` (Effective Go,
// "Panic": a library that "truly cannot set itself up"), and in a setup helper
// named by the `MustXYZ` / `mustXYZ` convention (Google Go Style Guide,
// Decisions, "Must functions"). A function literal is judged by the declaration
// it is written in. A nil fn — a panic outside any function declaration, such as
// a package-level variable initializer — is not accepted.
func panicIsAcceptedIn(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Name == nil {
		return false
	}
	name := fn.Name.Name
	if fn.Recv == nil && name == "init" {
		return true
	}
	return isMustName(name)
}

// isMustName reports whether name is `Must`, or `Must`/`must` followed by an
// upper-case letter (`MustParse`, `mustLoad`) — never `Mustard`, and never a
// bare `must`.
func isMustName(name string) bool {
	if name == "Must" {
		return true
	}
	for _, prefix := range []string{"Must", "must"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok && rest != "" {
			r, _ := utf8.DecodeRuneInString(rest)
			return unicode.IsUpper(r)
		}
	}
	return false
}

// enclosingFuncDecl returns the nearest function declaration among ancestors,
// or nil when the node sits outside any.
func enclosingFuncDecl(ancestors []ast.Node) *ast.FuncDecl {
	for i := len(ancestors) - 1; i >= 0; i-- {
		if fd, ok := ancestors[i].(*ast.FuncDecl); ok {
			return fd
		}
	}
	return nil
}

// PRAC-006 -------------------------------------------------------------------

// severityPRAC006 is PRAC-006's natural severity — the spec's proposal, pending
// the owner's decision. It is named here once and nowhere else in the code.
const severityPRAC006 = findings.SeverityLow

// processExitFuncs are the standard-library calls that end the process: os.Exit,
// and log.Fatal/Fatalf/Fatalln, each documented as "equivalent to Print…
// followed by a call to os.Exit(1)" (go doc, Go 1.26.12).
var processExitFuncs = map[string]map[string]bool{
	"os":  {"Exit": true},
	"log": {"Fatal": true, "Fatalf": true, "Fatalln": true},
}

// checkProcessExit flags a call that ends the process from anywhere but func
// main of package main (Uber Go Style Guide, "Exit in Main"). The sources
// disagree on log.Fatal — Google's best practices call it the reliable way to
// stop on an invariant violation — so the message states the fact the rule
// checked and never calls it a defect. fn is the nearest enclosing function
// declaration: a function literal is judged by the declaration it is written
// in. TestMain(m *testing.M) is exempt by its signature, never by the file
// name: testing documents m.Run's result as an exit code to pass to os.Exit.
func checkProcessExit(p *parsed, call *ast.CallExpr, fn *ast.FuncDecl, packageMain bool, add func(findings.Finding)) {
	path, name, ok := p.calledPackageFunc(call)
	if !ok || !processExitFuncs[path][name] {
		return
	}
	if fn != nil && fn.Recv == nil && fn.Name != nil &&
		((packageMain && fn.Name.Name == "main") || p.isTestMain(fn)) {
		return
	}
	callee := path + "." + name
	desc := callee + " is called outside func main of package main: the process ends here and deferred functions do not run."
	if path == "log" {
		desc = callee + " is called outside func main of package main: it logs, then calls os.Exit(1), so the " +
			"process ends here and deferred functions do not run."
	}
	add(pracFinding(p, "PRAC-006", severityPRAC006, call.Pos(),
		"Process exit outside main",
		desc,
		"If ending the program here is not intended, return an error to the caller and exit from main."))
}

// isTestMain reports whether fn is `func TestMain(m *testing.M)`, with testing
// resolved through the file's imports.
func (p *parsed) isTestMain(fn *ast.FuncDecl) bool {
	if fn.Name.Name != "TestMain" || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	field := fn.Type.Params.List[0]
	if len(field.Names) > 1 {
		return false
	}
	star, ok := field.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "M" && p.selectorPackagePath(sel) == "testing"
}

// PRAC-007 -------------------------------------------------------------------

// severityPRAC007 is PRAC-007's natural severity — the spec's proposal, pending
// the owner's decision. It is named here once and nowhere else in the code.
const severityPRAC007 = findings.SeverityMedium

// defaultClientRequests are the net/http calls that send a request through
// http.DefaultClient with no context: the package functions Get, Head, Post and
// PostForm, each documented as "a wrapper around DefaultClient", and the same
// four methods on http.DefaultClient, which build the request with NewRequest
// (go doc -src, Go 1.26.12). Do is NOT here (decision (d), owner 2026-12-12): the
// request passed to it may carry a context deadline the rule cannot see.
var defaultClientRequests = map[string]bool{"Get": true, "Head": true, "Post": true, "PostForm": true}

// checkDefaultClientRequest flags a request sent through http.DefaultClient by a
// call that cannot carry a per-request deadline. What the rule established is
// stated and nothing more: DefaultClient is `&Client{}`, whose Timeout is zero
// unless the program sets it or replaces the client in code the rule cannot see,
// and net/http documents a zero Timeout as no timeout — the default transport
// still bounds dialing and the TLS handshake.
func checkDefaultClientRequest(p *parsed, call *ast.CallExpr, add func(findings.Finding)) {
	var callee string
	if path, name, ok := p.calledPackageFunc(call); ok && path == "net/http" && defaultClientRequests[name] {
		callee = "http." + name
	} else if sel, isSel := ast.Unparen(call.Fun).(*ast.SelectorExpr); isSel && defaultClientRequests[sel.Sel.Name] {
		recv, isRecv := ast.Unparen(sel.X).(*ast.SelectorExpr)
		if !isRecv || recv.Sel.Name != "DefaultClient" || p.selectorPackagePath(recv) != "net/http" {
			return
		}
		callee = "http.DefaultClient." + sel.Sel.Name
	} else {
		return
	}
	add(pracFinding(p, "PRAC-007", severityPRAC007, call.Pos(),
		"HTTP request through http.DefaultClient",
		callee+" sends its request through http.DefaultClient, whose Timeout is zero unless the program sets it "+
			"or replaces the client: net/http documents a zero Timeout as no timeout, and the default transport "+
			"bounds only dialing and the TLS handshake. The call takes no context, so it cannot carry a "+
			"per-request deadline.",
		"Use an http.Client with Timeout set, or build the request with http.NewRequestWithContext and a deadline."))
}

// PRAC-008 -------------------------------------------------------------------

// severityPRAC008 is PRAC-008's natural severity — the spec's proposal, pending
// the owner's decision. It is named here once and nowhere else in the code.
const severityPRAC008 = findings.SeverityMedium

// checkListenAndServe flags the package-level http.ListenAndServe and
// http.ListenAndServeTLS. Both build `&Server{Addr: addr, Handler: handler}`
// (go doc -src, Go 1.26.12), so every timeout field is zero, and the Server
// documentation defines a zero ReadTimeout and WriteTimeout as no timeout, with
// ReadHeaderTimeout and IdleTimeout falling back to ReadTimeout.
func checkListenAndServe(p *parsed, call *ast.CallExpr, add func(findings.Finding)) {
	path, name, ok := p.calledPackageFunc(call)
	if !ok || path != "net/http" || (name != "ListenAndServe" && name != "ListenAndServeTLS") {
		return
	}
	add(pracFinding(p, "PRAC-008", severityPRAC008, call.Pos(),
		"Server started with no timeouts",
		"http."+name+" creates its http.Server with only Addr and Handler set, so ReadTimeout, "+
			"ReadHeaderTimeout, WriteTimeout and IdleTimeout are all zero, which net/http documents as no timeout.",
		"Create an http.Server with ReadHeaderTimeout (and the other timeouts your handlers allow) and call its "+
			"ListenAndServe method."))
}

// PRAC-002 -------------------------------------------------------------------

// checkDeferInLoop flags defer statements governed by a loop (not by a nested
// function literal), which accumulate until the surrounding function returns.
func checkDeferInLoop(p *parsed, add func(findings.Finding)) {
	var stack []ast.Node
	ast.Inspect(p.file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if _, ok := n.(*ast.DeferStmt); ok && enclosingLoopBeforeFunc(stack) {
			add(pracFinding(p, "PRAC-002", findings.SeverityLow, n.Pos(),
				"defer inside a loop",
				"A deferred call inside a loop runs only when the function returns, not each iteration.",
				"Close resources explicitly per iteration, or extract the loop body into a function."))
		}
		stack = append(stack, n)
		return true
	})
}

// enclosingLoopBeforeFunc reports whether the nearest enclosing block-forming
// ancestor is a loop rather than a function literal.
func enclosingLoopBeforeFunc(stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		switch stack[i].(type) {
		case *ast.FuncLit:
			return false
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		}
	}
	return false
}
