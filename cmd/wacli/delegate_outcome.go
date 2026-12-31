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
// fate: never sent, or unknown. Only the first says that nothing changed.
// whatsmeow sends a request again after a dropped connection, so what comes back
// need not be about the first attempt: its own ErrNotConnected can end that
// retry, and a 4xx can refuse it after the first attempt went through.
func explainWireFailure(action string, err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return withFate(fmt.Errorf("%s: no answer before the deadline, so it may still have gone through; check before retrying: %w", action, err))
	case errors.Is(err, wa.ErrNotConnected):
		return withFate(fmt.Errorf("%s: not connected to WhatsApp, so nothing was sent; retry once connected: %w", action, err))
	default:
		return withFate(fmt.Errorf("%s failed and may still have gone through; check before retrying: %w", action, err))
	}
}

// isWireRefusal says whether WhatsApp answered a request with a 4xx.
func isWireRefusal(err error) bool {
	var iqErr *whatsmeow.IQError
	return errors.As(err, &iqErr) && iqErr.Code >= 400 && iqErr.Code < 500
}

// explainWireRefusal words a 4xx once a fresh look showed that no earlier
// attempt went through either.
func explainWireRefusal(action string, err error) error {
	return withFate(fmt.Errorf("%s: WhatsApp refused it, so nothing changed: %w", action, err))
}

// refuseMistypedField refuses a request whose field has the wrong JSON type, for
// the kinds that answer codes. nil is any other decoding failure, or another
// kind's. Decoding goes on past such a field, so the kind is known.
func refuseMistypedField(kind string, err error) *delegateRefusal {
	var mistyped *json.UnmarshalTypeError
	if (kind != blockKind && kind != leaveGroupKind) || !errors.As(err, &mistyped) {
		return nil
	}
	return &delegateRefusal{
		code:   delegateInvalidRequest,
		reason: fmt.Sprintf("%s must be a JSON %s, not a %s", mistyped.Field, mistyped.Type, mistyped.Value),
	}
}

// validateAccountChange refuses a malformed block or leave_group request; other
// kinds pass. It runs before the request queues, so that the refusal does not
// wait, or expire, behind other operations.
func validateAccountChange(req sendDelegateRequest) (err error) {
	switch req.Kind {
	case blockKind:
		_, _, err = parseBlockRequest(req)
	case leaveGroupKind:
		_, err = parseLeaveRequest(req)
	}
	return err
}

// requireDelegateConfirm refuses an account-changing request that does not
// carry confirm: true, the delegated form of the command's --confirm.
func requireDelegateConfirm(req sendDelegateRequest, command string) error {
	if req.Confirm == nil || !*req.Confirm {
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
