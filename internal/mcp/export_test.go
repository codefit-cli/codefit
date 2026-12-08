package mcp

// SetToolEntryProbe installs f at the entry of every tool call — inside the
// recovery point, before the handler — and returns the function that removes
// it. Tests that use it must not run in parallel with other tool calls.
func SetToolEntryProbe(f func(tool string)) (restore func()) {
	prev := toolEntryProbe
	toolEntryProbe = f
	return func() { toolEntryProbe = prev }
}
