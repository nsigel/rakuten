// Package errkind defines shared internal error categories mapped to public
// sentinel errors at the root rakuten package boundary.
package errkind

import "fmt"

type Kind uint8

const (
	Unknown Kind = iota
	LoginRequired
	BadCredentials
	NotFound
	OutOfStock
	QuantityLimit
	CartEmpty
	CartChanged
	RateLimited
	InvalidInput
)

type Error struct {
	Kind Kind
	Msg  string
	Err  error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

func New(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

func Wrap(kind Kind, err error, format string, args ...any) *Error {
	return &Error{Kind: kind, Msg: fmt.Sprintf(format, args...), Err: err}
}

type StepUpError struct {
	URL string
}

func (e *StepUpError) Error() string { return "additional sign-in verification required" }

type VerificationError struct {
	Kind string
}

func (e *VerificationError) Error() string {
	return fmt.Sprintf("interactive %s verification required", e.Kind)
}
