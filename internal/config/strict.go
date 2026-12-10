package config

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// The strict pass (ADR 0101): .codefit.yaml accepts only the keys Config
// declares.
//
// WHAT IT DOES. It walks the parsed YAML tree against the Config type and
// reports every mapping key the type does not declare, at any depth — top
// level, nested, inside the inline sensor toggle, inside a list item, a known
// key at the wrong nesting level — by its YAML path and line. All of them go
// into one error. It also rejects a key outside a closed vocabulary that the
// format holds as a map (report.score_weights), and gives a top-level `ignore`
// its own message.
//
// WHY. yaml.v3 decoding drops an undeclared key without a word, and
// yaml.Node.Decode has no strict option. Measured on main 3c78534, one
// misspelling was a false all-clear: `test_severty: keep` was dropped, the
// default test_severity applied, and a critical under a test path answered
// `blocked: false`.
//
// HOW THE DECLARED KEYS ARE KNOWN. From Config's own yaml tags, by reflection:
// there is no second, hand-copied list of keys to drift from the struct. Only
// the closed map vocabularies are listed, in closedKeyVocabularies, and a test
// proves the one list there equals scoring's dimensions.
//
// WHY NOT yaml.v3's KnownFields. Its errors name Go types ("field x not found
// in type config.SecuritySensor") and lines but not the YAML path, and their
// text is yaml.v3's to change. TestStrictPassRejectsEverythingKnownFieldsRejects
// cross-checks this walk against KnownFields on a fixed corpus: on every body
// there, a key KnownFields rejects is rejected here too. It is a cross-check
// on the forms the corpus holds, not a proof for every YAML file; an alias
// used as a mapping key was one form outside it until it was added.
//
// WHAT IT DOES NOT CATCH (declared in ADR 0101, pinned in
// TestStrictLoadDeclaredNonCoverage): a declared key no code reads still loads
// and still does nothing; a second YAML document in the file is never read; a
// misspelled VALUE is caught only where validate checks that value.

// ignoreKey is the PRD's `ignore` section. Nothing ever read it; it is rejected
// with its own message rather than as an anonymous unknown key, because a
// developer who wrote it believes it hides findings.
const ignoreKey = "ignore"

// ignoreMessage is the text a top-level `ignore` gets. It says what is wrong,
// what to do, and what to use instead.
const ignoreMessage = "ignore has no effect in this version of codefit: nothing reads it, " +
	"so it hides no finding and unblocks nothing. Remove it from .codefit.yaml. " +
	"To stop a finding from blocking, accept it with codefit-baseline-accept."

// unknownKeyGuidance closes an error that names at least one unknown key.
const unknownKeyGuidance = "codefit stops instead of ignoring these keys: an ignored key is a " +
	"setting you believe applies and does not. Remove each one, or fix its spelling or nesting."

// scoreWeightDimensions is the closed vocabulary of report.score_weights: the
// scoring dimensions. config is a leaf package and cannot import them, so they
// are listed here; TestScoreWeightVocabularyIsTheScoringDimensions proves the
// list equals scoring.DefaultWeights()'s keys.
var scoreWeightDimensions = []string{"security", "review", "db", "complexity", "tests", "practices"}

// closedKeyVocabularies maps the YAML path of a map whose keys are a closed
// vocabulary to that vocabulary. A struct's keys are closed by the struct
// itself; this table is only for maps.
var closedKeyVocabularies = map[string][]string{
	"report.score_weights": scoreWeightDimensions,
}

// undeclaredKey is one key the format does not accept.
type undeclaredKey struct {
	path string // YAML path, e.g. sensors.security.test_severty
	line int
	msg  string // the located message, without the src:line prefix
}

// undeclaredKeysErr returns one error naming every key of root that the format
// does not declare, or nil. src prefixes each line, as validate's errors do.
func undeclaredKeysErr(root *yaml.Node, src string) error {
	keys := undeclaredKeys(root, reflect.TypeFor[Config]())
	if len(keys) == 0 {
		return nil
	}
	var errs []error
	anyUnknown := false
	for _, k := range keys {
		errs = append(errs, fmt.Errorf("%s:%d: %s", src, k.line, k.msg))
		if k.path != ignoreKey {
			anyUnknown = true
		}
	}
	if anyUnknown {
		errs = append(errs, fmt.Errorf("%s: %s", src, unknownKeyGuidance))
	}
	return errors.Join(errs...)
}

// undeclaredKeys walks root against t and returns the keys t does not declare,
// ordered by line, then path.
func undeclaredKeys(root *yaml.Node, t reflect.Type) []undeclaredKey {
	node := root
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil
		}
		node = node.Content[0]
	}
	w := &keyWalker{active: map[*yaml.Node]bool{}}
	w.walk(node, t, "")
	slices.SortStableFunc(w.found, func(a, b undeclaredKey) int {
		return cmp.Or(cmp.Compare(a.line, b.line), cmp.Compare(a.path, b.path))
	})
	return w.found
}

type keyWalker struct {
	found []undeclaredKey
	// active guards alias resolution against a cycle. yaml.v3 refuses a
	// self-containing anchor when it parses, so this is a backstop.
	active map[*yaml.Node]bool
}

// walk checks node against the Go type it decodes into. A node whose shape does
// not fit the type (a scalar where a mapping belongs) is left alone: the decode
// already ran and rejected every such mismatch before this pass.
func (w *keyWalker) walk(node *yaml.Node, t reflect.Type, path string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if node.Kind == yaml.AliasNode {
		if node.Alias == nil || w.active[node] {
			return
		}
		w.active[node] = true
		defer delete(w.active, node)
		w.walk(node.Alias, t, path)
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		if node.Kind != yaml.MappingNode {
			return
		}
		fields := declaredFields(t)
		w.pairs(node, func(key, value *yaml.Node) {
			name := keyName(key)
			p := joinPath(path, name)
			ft, ok := fields[name]
			if !ok {
				w.report(p, key.Line, path == "")
				return
			}
			w.walk(value, ft, p)
		})
	case reflect.Map:
		if node.Kind != yaml.MappingNode {
			return
		}
		vocab, closed := closedKeyVocabularies[path]
		w.pairs(node, func(key, value *yaml.Node) {
			name := keyName(key)
			p := joinPath(path, name)
			if closed && !slices.Contains(vocab, name) {
				w.found = append(w.found, undeclaredKey{path: p, line: key.Line, msg: fmt.Sprintf(
					"unknown key %q: it is not part of the .codefit.yaml format; %s takes only codefit's dimensions: %s",
					p, lastSegment(path), strings.Join(vocab, ", "))})
				return
			}
			w.walk(value, t.Elem(), p)
		})
	case reflect.Slice, reflect.Array:
		if node.Kind != yaml.SequenceNode {
			return
		}
		for i, item := range node.Content {
			w.walk(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

// report records an undeclared key. A top-level `ignore` gets its own message.
func (w *keyWalker) report(path string, line int, topLevel bool) {
	msg := fmt.Sprintf("unknown key %q: it is not part of the .codefit.yaml format", path)
	if topLevel && path == ignoreKey {
		msg = ignoreMessage
	}
	w.found = append(w.found, undeclaredKey{path: path, line: line, msg: msg})
}

// pairs calls fn for every key/value of a mapping node, expanding merge keys
// (`<<: *anchor`, `<<: [*a, *b]`) the way the decode does: the merged mapping's
// keys are checked as keys of THIS mapping, at this path.
func (w *keyWalker) pairs(node *yaml.Node, fn func(key, value *yaml.Node)) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if isMergeKey(key) {
			for _, src := range mergeSources(value) {
				if w.active[src] {
					continue
				}
				w.active[src] = true
				w.pairs(src, fn)
				delete(w.active, src)
			}
			continue
		}
		fn(key, value)
	}
}

// keyName is the key a mapping key node decodes to. An alias used as a key
// (`*a : v`) decodes as the value its anchor stands for, not as the anchor's
// name, so it is resolved first; the caller keeps the line of the key itself.
func keyName(key *yaml.Node) string {
	for i := 0; key.Kind == yaml.AliasNode && key.Alias != nil && i < 64; i++ {
		key = key.Alias
	}
	return key.Value
}

// isMergeKey reports whether key is YAML's merge key, as yaml.v3 resolves it:
// a plain `<<`, never a quoted one.
func isMergeKey(key *yaml.Node) bool {
	return key.Kind == yaml.ScalarNode && key.Value == "<<" && key.ShortTag() == "!!merge"
}

// mergeSources resolves a merge key's value to the mappings it merges.
func mergeSources(value *yaml.Node) []*yaml.Node {
	switch value.Kind {
	case yaml.AliasNode:
		if value.Alias != nil {
			return mergeSources(value.Alias)
		}
	case yaml.MappingNode:
		return []*yaml.Node{value}
	case yaml.SequenceNode:
		var out []*yaml.Node
		for _, item := range value.Content {
			out = append(out, mergeSources(item)...)
		}
		return out
	}
	return nil
}

// declaredFields returns the YAML keys a struct type declares, with the type
// each decodes into. It follows yaml.v3's own rules: the tag's name, or the
// lowercased field name when the tag has none; `-` is skipped; an `,inline`
// struct contributes its keys at this level.
func declaredFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() && !f.Anonymous {
			continue
		}
		tag := f.Tag.Get("yaml")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if slices.Contains(strings.Split(opts, ","), "inline") {
			for k, v := range declaredFields(f.Type) {
				out[k] = v
			}
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		out[name] = f.Type
	}
	return out
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func lastSegment(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 {
		return path[i+1:]
	}
	return path
}
