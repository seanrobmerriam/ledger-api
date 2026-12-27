package ledger

import "fmt"

// Code is a stable, machine-readable error code. The HTTP layer maps each
// code to a status; clients switch on the code, never on the message.
type Code string

const (
	CodeInvalid            Code = "invalid_request"
	CodeNotFound           Code = "not_found"
	CodeInsufficientFunds  Code = "insufficient_funds"
	CodeCurrencyMismatch   Code = "currency_mismatch"
	CodeSameAccount        Code = "same_account"
	CodeHoldNotActive      Code = "hold_not_active"
	CodeCaptureExceedsHold Code = "capture_exceeds_hold"
	// CodeIdempotencyKeyReuse means a key was sent again with a different
	// request. It is never stored, since it is about the key, not the request.
	CodeIdempotencyKeyReuse Code = "idempotency_key_reuse"
)

// Error is a business-rule failure. Anything that is not an *Error is an
// internal fault.
type Error struct {
	Code   Code
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Detail
}

// Is reports whether target is an *Error with the same code, so callers can
// write errors.Is(err, ledger.ErrNotFound).
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Sentinels for errors.Is checks.
var (
	ErrInvalid             = &Error{Code: CodeInvalid}
	ErrNotFound            = &Error{Code: CodeNotFound}
	ErrInsufficientFunds   = &Error{Code: CodeInsufficientFunds}
	ErrCurrencyMismatch    = &Error{Code: CodeCurrencyMismatch}
	ErrSameAccount         = &Error{Code: CodeSameAccount}
	ErrHoldNotActive       = &Error{Code: CodeHoldNotActive}
	ErrCaptureExceedsHold  = &Error{Code: CodeCaptureExceedsHold}
	ErrIdempotencyKeyReuse = &Error{Code: CodeIdempotencyKeyReuse}
)

func errorf(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...)}
}
