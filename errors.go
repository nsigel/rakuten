package rakuten

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/nsigel/rakuten/internal/errkind"
)

// Sentinel errors returned by Client and Checkout methods.
var (
	ErrLoginRequired  = errors.New("rakuten: sign-in required")
	ErrBadCredentials = errors.New("rakuten: invalid credentials")
	ErrNotFound       = errors.New("rakuten: not found")
	ErrOutOfStock     = errors.New("rakuten: out of stock")
	ErrQuantityLimit  = errors.New("rakuten: quantity limit exceeded")
	ErrCartEmpty      = errors.New("rakuten: cart is empty")
	ErrCartChanged    = errors.New("rakuten: cart changed")
	ErrRateLimited    = errors.New("rakuten: rate limited")
	ErrInvalidInput   = errors.New("rakuten: invalid input")
)

// StepUpError indicates that checkout requires an additional browser sign-in
// step. Open URL in a browser and pass the resulting callback URL to
// Client.CompleteStepUp.
type StepUpError struct {
	URL string
}

func (e *StepUpError) Error() string        { return "rakuten: additional sign-in verification required" }
func (e *StepUpError) Is(target error) bool { return target == ErrLoginRequired }

// VerificationRequiredError indicates that sign-in requires an interactive
// challenge (such as "captcha" or "sms").
type VerificationRequiredError struct {
	Kind string
}

func (e *VerificationRequiredError) Error() string {
	return fmt.Sprintf("rakuten: interactive %s verification required", e.Kind)
}

func (e *VerificationRequiredError) Is(target error) bool { return target == ErrBadCredentials }

type apiError struct {
	kind error
	msg  string
	err  error
}

func (e *apiError) Error() string {
	if e.msg != "" {
		return "rakuten: " + e.msg
	}
	if e.kind != nil {
		return e.kind.Error()
	}
	if e.err != nil {
		return "rakuten: " + e.err.Error()
	}
	return "rakuten: request failed"
}

func (e *apiError) Is(target error) bool { return e.kind != nil && target == e.kind }
func (e *apiError) Unwrap() error        { return e.err }

func errf(kind error, format string, args ...any) error {
	return &apiError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

func wrapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return err
	}
	var stepUp *errkind.StepUpError
	if errors.As(err, &stepUp) {
		return &StepUpError{URL: stepUp.URL}
	}
	var verif *errkind.VerificationError
	if errors.As(err, &verif) {
		return &VerificationRequiredError{Kind: verif.Kind}
	}
	var ke *errkind.Error
	if errors.As(err, &ke) {
		return &apiError{kind: kindToSentinel(ke.Kind), msg: ke.Msg, err: ke.Err}
	}
	return &apiError{msg: err.Error(), err: err}
}

func kindToSentinel(k errkind.Kind) error {
	switch k {
	case errkind.LoginRequired:
		return ErrLoginRequired
	case errkind.BadCredentials:
		return ErrBadCredentials
	case errkind.NotFound:
		return ErrNotFound
	case errkind.OutOfStock:
		return ErrOutOfStock
	case errkind.QuantityLimit:
		return ErrQuantityLimit
	case errkind.CartEmpty:
		return ErrCartEmpty
	case errkind.CartChanged:
		return ErrCartChanged
	case errkind.RateLimited:
		return ErrRateLimited
	case errkind.InvalidInput:
		return ErrInvalidInput
	default:
		return nil
	}
}
