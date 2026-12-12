package golang

import (
	"errors"
	"go/scanner"
)

// parseError is the error AnalyzePractices answers when a file does not parse.
// Its text is the parser's own, unchanged; what it adds is ErrorLine, the line
// of the parser's first error, so the practices sensor can list the file with
// that line without importing anything that knows Go (the sensor asks for the
// method, not for this type).
//
// Only AnalyzePractices wraps its error. AnalyzeSecurity and AnalyzeSurface
// still return the parser's error as it was: the security scan aborts on it,
// and that behaviour is not changed by the practices dimension (spec R7 point 6).
type parseError struct{ err error }

func (e *parseError) Error() string { return e.err.Error() }
func (e *parseError) Unwrap() error { return e.err }

// ErrorLine is the 1-based line of the parser's first error, or 0 when the
// error carries no position.
func (e *parseError) ErrorLine() int {
	var list scanner.ErrorList
	if errors.As(e.err, &list) && len(list) > 0 {
		return list[0].Pos.Line
	}
	return 0
}
