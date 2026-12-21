package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.mau.fi/whatsmeow"

	"github.com/openclaw/wacli/internal/wa"
)

// Refusal codes the account-changing kinds block and leave_group share. A
// refusal changed nothing on WhatsApp.
const (
	delegateInvalidRequest = "invalid_request"
	delegateNotFound       = "not_found"
)

// delegateRefusal is a request refused with nothing changed on WhatsApp. The
// delegate answers its code beside the sentence, and the commands print the
// same sentence, so both paths read alike.
type delegateRefusal struct {
	code   string
	reason string
}

func (r *delegateRefusal) Error() string { return r.code + ": " + r.reason }

func refuseDelegated(code, format string, args ...any) error {
	return &delegateRefusal{code: code, reason: fmt.Sprintf(format, args...)}
}

// fateError is a failure whose words already say what became of the request:
// nothing was sent, or it may still have gone through. The delegate answers it
// as it is, whatever the caller's deadline did meanwhile, so a failure known
// to have sent nothing is never worded as one that may have.
type fateError struct{ err error }

func (e *fateError) Error() string { return e.err.Error() }
func (e *fateError) Unwrap() error { return e.err }

func withFate(err error) error { return &fateError{err: err} }

// explainWireFailure words a failed WhatsApp request by what is known of its
// fate: never sent, refused by WhatsApp, or unknown. Only the first two say
// that nothing changed.
func explainWireFailure(action string, err error) error {
	var iqErr *whatsmeow.IQError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return withFate(fmt.Errorf("%s: no answer before the deadline, so it may still have gone through; check before retrying: %w", action, err))
	case errors.Is(err, wa.ErrNotConnected), errors.Is(err, whatsmeow.ErrNotConnected):
		return withFate(fmt.Errorf("%s: not connected to WhatsApp, so nothing was sent; retry once connected: %w", action, err))
	case errors.As(err, &iqErr):
		return withFate(fmt.Errorf("%s: WhatsApp refused it, so nothing changed: %w", action, err))
	default:
		return withFate(fmt.Errorf("%s failed and may still have gone through; check before retrying: %w", action, err))
	}
}

// delegateBool is a true/false request field that must be a JSON boolean. It
// decodes any JSON value, so a request that gives another type is refused by
// its kind with invalid_request instead of failing to decode with no code.
type delegateBool struct {
	value bool
	valid bool
}

func newDelegateBool(v bool) *delegateBool { return &delegateBool{value: v, valid: true} }

func (b *delegateBool) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &b.value); err != nil {
		*b = delegateBool{}
		return nil
	}
	b.valid = true
	return nil
}

func (b delegateBool) MarshalJSON() ([]byte, error) { return json.Marshal(b.value) }

// get returns the value, with ok false when the field was left out or is not
// a JSON boolean.
func (b *delegateBool) get() (value, ok bool) {
	if b == nil || !b.valid {
		return false, false
	}
	return b.value, true
}

// requireDelegateConfirm refuses an account-changing request that does not
// carry confirm: true, the delegated form of the command's --confirm.
func requireDelegateConfirm(req sendDelegateRequest, command string) error {
	if confirmed, ok := req.Confirm.get(); !ok || !confirmed {
		return refuseDelegated(delegateInvalidRequest, "confirm must be true: %s changes the WhatsApp account, like `wacli %s --confirm`", req.Kind, command)
	}
	return nil
}

// requireConfirmFlag refuses an account-changing command run without --confirm.
func requireConfirmFlag(confirm bool, command string) error {
	if !confirm {
		return fmt.Errorf("refusing to run `wacli %s` without --confirm: it changes your WhatsApp account; nothing was sent", command)
	}
	return nil
}
