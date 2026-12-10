package scheduling

import "strings"

type ErrorKind string

const (
	InvalidInput ErrorKind = "invalid input"
	NotFound     ErrorKind = "not found"
	Forbidden    ErrorKind = "forbidden"
	InvalidState ErrorKind = "invalid state"
	Conflict     ErrorKind = "conflict"
	Internal     ErrorKind = "internal"
)

type Error struct {
	Kind    ErrorKind
	Op      string
	Message string
	Cause   error
}

func (e *Error) Error() string {
	var parts []string

	if e.Op != "" {
		parts = append(parts, e.Op)
	}

	if e.Kind != "" {
		parts = append(parts, string(e.Kind))
	}

	if e.Message != "" {
		parts = append(parts, e.Message)
	}

	if e.Cause != nil {
		parts = append(parts, e.Cause.Error())
	}

	return strings.Join(parts, ": ")
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func newError(kind ErrorKind, op, message string) *Error {
	return &Error{
		Kind:    kind,
		Op:      op,
		Message: message,
	}
}

func wrapError(kind ErrorKind, op, message string, cause error) *Error {
	return &Error{
		Kind:    kind,
		Op:      op,
		Message: message,
		Cause:   cause,
	}
}
