// Package apperr gives a failure a stable error code, so the learner sees a
// short plain message plus the code while the server logs the full detail
// with the same code. Every code is defined in codes.go.
package apperr

import (
	"errors"
	"fmt"
)

// Error is a failure with a stable Code. Its Error() text is the internal
// detail — for logs only, never shown to the learner (see Message).
type Error struct {
	Code Code
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Errorf returns an Error with code whose detail is fmt.Errorf(format, args...),
// so %w keeps the wrapped error reachable through errors.Is / errors.As.
func Errorf(code Code, format string, args ...any) error {
	return &Error{Code: code, Err: fmt.Errorf(format, args...)}
}

// CodeOf returns the code of the first Error in err's chain, or Unknown when
// there is none.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return Unknown
}

// Message is what the learner sees for a failure with code: the summary, the
// code's hint when it has one (what the learner can do), and the code itself,
// e.g. "This answer wasn't saved. (Error SAV-208)". It never includes the
// failure's detail.
func Message(summary string, code Code) string {
	if hint, ok := hints[code]; ok {
		return fmt.Sprintf("%s %s (Error %s)", summary, hint, code)
	}
	return fmt.Sprintf("%s (Error %s)", summary, code)
}
