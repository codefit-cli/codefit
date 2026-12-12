package golang_test

import (
	"strings"
	"testing"
)

// PRAC-007 (HTTP request through http.DefaultClient) and PRAC-008
// (package-level ListenAndServe) — docs/specs/practices-dimension.md, "The Go
// rule set". Every case drives the real provider on source text.

const httpImport = "package x\nimport \"net/http\"\n"

// PRAC-007 ---------------------------------------------------------------------

func TestPracticeDefaultClientRequestFires(t *testing.T) {
	for name, body := range map[string]string{
		"http.Get":                    `func f(u string) { _, _ = http.Get(u) }`,
		"http.Head":                   `func f(u string) { _, _ = http.Head(u) }`,
		"http.Post":                   `func f(u string) { _, _ = http.Post(u, "text/plain", nil) }`,
		"http.PostForm":               `func f(u string) { _, _ = http.PostForm(u, nil) }`,
		"http.DefaultClient.Get":      `func f(u string) { _, _ = http.DefaultClient.Get(u) }`,
		"http.DefaultClient.Head":     `func f(u string) { _, _ = http.DefaultClient.Head(u) }`,
		"http.DefaultClient.Post":     `func f(u string) { _, _ = http.DefaultClient.Post(u, "text/plain", nil) }`,
		"http.DefaultClient.PostForm": `func f(u string) { _, _ = http.DefaultClient.PostForm(u, nil) }`,
		"bare call statement":         `func f(u string) { http.Get(u) }`,
		"inside a goroutine literal":  `func f(u string) { go func() { _, _ = http.Get(u) }() }`,
	} {
		if n := countID(analyzePractices(t, "x.go", httpImport+body+"\n"), "PRAC-007"); n != 1 {
			t.Errorf("%s: want one PRAC-007, got %d", name, n)
		}
	}
	aliased := "package x\nimport nethttp \"net/http\"\nfunc f(u string) { _, _ = nethttp.Get(u) }\n"
	if countID(analyzePractices(t, "x.go", aliased), "PRAC-007") != 1 {
		t.Error("an aliased net/http import must resolve: want one PRAC-007")
	}
}

// The forms PRAC-007 does not fire on, each with its reason.
func TestPracticeDefaultClientRequestNegativeForms(t *testing.T) {
	for name, src := range map[string]string{
		// Decision (d), owner 2026-12-12: the request passed to Do may carry a
		// context deadline the rule cannot see, so Do is not flagged.
		"http.DefaultClient.Do (decision d)": httpImport +
			"func f(r *http.Request) { _, _ = http.DefaultClient.Do(r) }\n",
		// A custom client: whether its Timeout is set needs dataflow.
		"Get on a local client with a Timeout": httpImport +
			"func f(u string) { c := &http.Client{Timeout: 5}; _, _ = c.Get(u) }\n",
		"NewRequestWithContext and a custom client's Do": "package x\nimport (\n\t\"context\"\n\t\"net/http\"\n)\n" +
			"func f(ctx context.Context, c *http.Client, u string) {\n" +
			"\tr, _ := http.NewRequestWithContext(ctx, \"GET\", u, nil)\n\t_, _ = c.Do(r)\n}\n",
		// A local function named Get is not net/http.
		"local function named Get": "package x\nfunc Get(string) {}\nfunc f(u string) { Get(u) }\n",
		// A package whose local name is http but whose path is not net/http.
		"another module named http": "package x\nimport http \"example.com/http\"\nfunc f(u string) { _, _ = http.Get(u) }\n",
		// A field named DefaultClient on a local value is not http.DefaultClient.
		"a local value's DefaultClient": "package x\ntype c struct{}\nfunc (c) Get(string) {}\n" +
			"type s struct{ DefaultClient c }\nfunc f(v s, u string) { v.DefaultClient.Get(u) }\n",
		// Assigning the field is not a request.
		"setting http.DefaultClient.Timeout": httpImport + "func f() { http.DefaultClient.Timeout = 5 }\n",
		// Declared not seen: a dot import is not resolved.
		"dot-imported Get (declared not seen)": "package x\nimport . \"net/http\"\nfunc f(u string) { _, _ = Get(u) }\n",
		// Declared not seen: the function taken as a value is not a call.
		"http.Get as a value (declared not seen)": httpImport + "var get = http.Get\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-007"); n != 0 {
			t.Errorf("%s: PRAC-007 must not fire, got %d", name, n)
		}
	}
}

// R1: the message states what the rule established — the request goes through
// http.DefaultClient, whose Timeout is zero unless the program changes it, and
// the call takes no context — and does not claim the request can never time
// out: the default transport still bounds dialing and the TLS handshake.
func TestPracticeDefaultClientRequestStatesTheFactOnly(t *testing.T) {
	for callee, src := range map[string]string{
		"http.Get":                "package x\nimport h \"net/http\"\nfunc f(u string) { _, _ = h.Get(u) }\n",
		"http.DefaultClient.Post": httpImport + "func f(u string) { _, _ = http.DefaultClient.Post(u, \"\", nil) }\n",
	} {
		f := firstWithID(t, analyzePractices(t, "x.go", src), "PRAC-007")
		for _, want := range []string{callee, "http.DefaultClient", "Timeout is zero", "unless the program",
			"dialing and the TLS handshake", "no context", "per-request deadline"} {
			if !strings.Contains(f.Description, want) {
				t.Errorf("%s: Description must say %q: %q", callee, want, f.Description)
			}
		}
		for _, field := range []string{f.Title, f.Description} {
			low := strings.ToLower(field)
			for _, claim := range []string{"should", "never times out", "hang forever", "possibly", "defect"} {
				if strings.Contains(low, claim) {
					t.Errorf("%s: %q asserts more than the fact it checked (%q)", callee, field, claim)
				}
			}
		}
		if f.Confidence != 1.0 || f.Line != 3 {
			t.Errorf("%s: Confidence %v Line %d, want 1.0 and 3", callee, f.Confidence, f.Line)
		}
	}
}

// PRAC-008 ---------------------------------------------------------------------

func TestPracticeListenAndServeFires(t *testing.T) {
	for name, src := range map[string]string{
		"http.ListenAndServe":    httpImport + "func f() { _ = http.ListenAndServe(\":8080\", nil) }\n",
		"http.ListenAndServeTLS": httpImport + "func f() { _ = http.ListenAndServeTLS(\":443\", \"c\", \"k\", nil) }\n",
		"aliased import":         "package x\nimport h \"net/http\"\nfunc f() { _ = h.ListenAndServe(\":8080\", nil) }\n",
		"as a goroutine":         httpImport + "func f() { go http.ListenAndServe(\":8080\", nil) }\n",
		// The common form: PRAC-008 fires inside func main; PRAC-006 does not.
		"log.Fatal(http.ListenAndServe(…)) in main": "package main\nimport (\n\t\"log\"\n\t\"net/http\"\n)\n" +
			"func main() { log.Fatal(http.ListenAndServe(\":8080\", nil)) }\n",
	} {
		fs := analyzePractices(t, "x.go", src)
		if n := countID(fs, "PRAC-008"); n != 1 {
			t.Errorf("%s: want one PRAC-008, got %d", name, n)
		}
		if n := countID(fs, "PRAC-006"); n != 0 {
			t.Errorf("%s: no process exit outside main here, got %d PRAC-006", name, n)
		}
	}
}

// The forms PRAC-008 does not fire on, each with its reason.
func TestPracticeListenAndServeNegativeForms(t *testing.T) {
	for name, src := range map[string]string{
		// A server built by the program: its ListenAndServe is a method.
		"a configured http.Server": httpImport +
			"func f() { srv := &http.Server{ReadHeaderTimeout: 5}; _ = srv.ListenAndServe() }\n",
		"a configured http.Server over TLS": httpImport +
			"func f() { srv := &http.Server{ReadHeaderTimeout: 5}; _ = srv.ListenAndServeTLS(\"c\", \"k\") }\n",
		// Declared not seen: whether a literal's timeout fields are set later, or never, needs dataflow.
		"an http.Server with no timeouts (declared not seen)": httpImport +
			"func f() { srv := &http.Server{Addr: \":8080\"}; _ = srv.ListenAndServe() }\n",
		// A local function named ListenAndServe is not net/http.
		"local function named ListenAndServe": "package x\nfunc ListenAndServe(string) error { return nil }\n" +
			"func f() { _ = ListenAndServe(\":8080\") }\n",
		"another module named http": "package x\nimport http \"example.com/http\"\n" +
			"func f() { _ = http.ListenAndServe(\":8080\", nil) }\n",
		// Declared not seen: http.Serve and http.ServeTLS also build a Server with
		// no timeouts but are not in the decided list (recorded as candidates).
		"http.Serve (declared not seen)": "package x\nimport (\n\t\"net\"\n\t\"net/http\"\n)\n" +
			"func f(l net.Listener) { _ = http.Serve(l, nil) }\n",
		"http.ServeTLS (declared not seen)": "package x\nimport (\n\t\"net\"\n\t\"net/http\"\n)\n" +
			"func f(l net.Listener) { _ = http.ServeTLS(l, nil, \"c\", \"k\") }\n",
		// Declared not seen: a dot import, and the function taken as a value.
		"dot-imported ListenAndServe (declared not seen)": "package x\nimport . \"net/http\"\n" +
			"func f() { _ = ListenAndServe(\":8080\", nil) }\n",
		"http.ListenAndServe as a value (declared not seen)": httpImport + "var serve = http.ListenAndServe\n",
	} {
		if n := countID(analyzePractices(t, "x.go", src), "PRAC-008"); n != 0 {
			t.Errorf("%s: PRAC-008 must not fire, got %d", name, n)
		}
	}
}

// R1: the message states what net/http's source establishes — the package
// function builds its Server with only Addr and Handler, so the four timeout
// fields are zero, which net/http documents as no timeout.
func TestPracticeListenAndServeStatesTheFactOnly(t *testing.T) {
	src := httpImport + "func f() { _ = http.ListenAndServeTLS(\":443\", \"c\", \"k\", nil) }\n"
	f := firstWithID(t, analyzePractices(t, "x.go", src), "PRAC-008")
	for _, want := range []string{"http.ListenAndServeTLS", "only Addr and Handler", "ReadTimeout", "ReadHeaderTimeout",
		"WriteTimeout", "IdleTimeout", "zero", "no timeout"} {
		if !strings.Contains(f.Description, want) {
			t.Errorf("Description must say %q: %q", want, f.Description)
		}
	}
	for _, field := range []string{f.Title, f.Description} {
		low := strings.ToLower(field)
		for _, claim := range []string{"should", "possibly", "defect", "vulnerab"} {
			if strings.Contains(low, claim) {
				t.Errorf("%q asserts more than the fact it checked (%q)", field, claim)
			}
		}
	}
	if f.Confidence != 1.0 || f.Line != 3 {
		t.Errorf("Confidence %v Line %d, want 1.0 and 3", f.Confidence, f.Line)
	}
}

// R2: neither rule decides test-ness from the path.
func TestPracticeHTTPRulesDoNotConsultTheFilename(t *testing.T) {
	src := httpImport + "func f(u string) { _, _ = http.Get(u); _ = http.ListenAndServe(u, nil) }\n"
	for _, path := range []string{"x.go", "x_test.go"} {
		fs := analyzePractices(t, path, src)
		if countID(fs, "PRAC-007") != 1 || countID(fs, "PRAC-008") != 1 {
			t.Errorf("%s: want one PRAC-007 and one PRAC-008 whatever the file name, got %+v", path, fs)
		}
	}
}
