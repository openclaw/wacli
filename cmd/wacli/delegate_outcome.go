package main

import (
	"context"
	"errors"
	"fmt"

	"go.mau.fi/whatsmeow"

	"github.com/openclaw/wacli/internal/wa"
)

// Refusal codes the delegate kinds block and leave_group share. Nothing
// changed on WhatsApp.
const (
	delegateInvalidRequest = "invalid_request"
	delegateNotFound       = "not_found"
)

// delegateRefusal is a delegated request refused with nothing changed on
// WhatsApp. writeDelegateResult answers its code beside the sentence.
type delegateRefusal struct {
	code   string
	reason string
}

func (r *delegateRefusal) Error() string { return r.code + ": " + r.reason }

// RefusalCode lets writeDelegateResult tell a refusal from a failure.
func (r *delegateRefusal) RefusalCode() string { return r.code }

func refuseDelegated(code, format string, args ...any) error {
	return &delegateRefusal{code: code, reason: fmt.Sprintf(format, args...)}
}

// explainWireFailure words a failed WhatsApp request by what is known of its
// fate: never sent, refused by WhatsApp, or unknown. Only the first two say
// that nothing changed.
func explainWireFailure(action string, err error) error {
	var iqErr *whatsmeow.IQError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		// writeDelegateResult says it may still have gone through.
		return err
	case errors.Is(err, wa.ErrNotConnected), errors.Is(err, whatsmeow.ErrNotConnected):
		return fmt.Errorf("%s: sync is not connected to WhatsApp, so nothing was sent; retry once it reconnects: %w", action, err)
	case errors.As(err, &iqErr):
		return fmt.Errorf("%s: WhatsApp refused it, so nothing changed: %w", action, err)
	default:
		return fmt.Errorf("%s failed and may still have gone through; check before retrying: %w", action, err)
	}
}
