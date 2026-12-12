package mcp

import "github.com/codefit-cli/codefit/internal/providers/registry"

// SetToolEntryProbe installs f at the entry of every tool call — inside the
// recovery point, before the handler — and returns the function that removes
// it. Tests that use it must not run in parallel with other tool calls.
func SetToolEntryProbe(f func(tool string)) (restore func()) {
	prev := toolEntryProbe
	toolEntryProbe = f
	return func() { toolEntryProbe = prev }
}

// SetPracticesLanguage puts lookup in front of the registry for
// codefit-check-practices and returns the function that restores it. It is how a
// test reaches the handler with a SYNTHETIC entry — a language with no practice
// rules, or a provider whose checks drifted from its declaration — without ever
// adding a fake language to the real table. Tests that use it must not run in
// parallel with other practices calls.
func SetPracticesLanguage(lookup func(name string) (registry.Entry, bool)) (restore func()) {
	prev := practicesLanguage
	practicesLanguage = lookup
	return func() { practicesLanguage = prev }
}

// PracticesFixedPartCeiling exposes practicesFixedPartCeiling to the lock test.
const PracticesFixedPartCeiling = practicesFixedPartCeiling

// MaxRenderedPracticesList exposes the cap every growing practices list shares.
const MaxRenderedPracticesList = maxRenderedList

// CheckPracticesBudgeted is HandleCheckPractices with the budget as a parameter.
func CheckPracticesBudgeted(req CheckPracticesRequest, budget int) (CheckPracticesResponse, error) {
	return handleCheckPracticesBudgeted(req, budget)
}
