package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

// DeleteForMe serializes the patch with other regular_high writers. Refresh
// can change the target, so the follow process rechecks it inside the gate.
// A storage warning after acceptance is never a reason to resend the patch.
func (a *App) DeleteForMe(ctx context.Context, recheck func() (store.Message, types.MessageInfo, error)) (storeWarning, err error) {
	const collection = appstate.WAPatchRegularHigh
	release, err := a.beginChatStateWrite(ctx, collection)
	if err != nil {
		return nil, fmt.Errorf("prepare delete for me: %w; nothing was deleted", err)
	}
	defer release()
	msg, info, err := recheck()
	if err != nil {
		return nil, err
	}
	if !a.wa.IsConnected() {
		return nil, fmt.Errorf("WhatsApp is not connected; nothing was deleted")
	}
	pending, err := a.beginLocalAppStateWrite(collection)
	if err != nil {
		return nil, fmt.Errorf("%w; nothing was deleted", err)
	}
	deadline, bounded := ctx.Deadline()
	if ctx.Err() != nil || (bounded && !time.Now().Before(deadline)) {
		return nil, fmt.Errorf("request expired before dispatch; nothing was deleted")
	}
	pending.reserve(a)
	if err := a.wa.DeleteMessageForMeOnce(ctx, info); err != nil {
		if errors.Is(err, wa.ErrNotSubmitted) {
			err = fmt.Errorf("%w; nothing was deleted", err)
		} else {
			err = fmt.Errorf("delete outcome unknown: check your chat before retrying: %w", err)
		}
		return nil, errors.Join(err, a.failLocalAppStateWrite(ctx, &pending, nil))
	}
	return a.finishAcknowledgedDelete(ctx, &pending, func() error {
		return a.db.MarkBoundMessageDeletedForMe(msg)
	}), nil
}

// The single-attempt transport returns at the server acknowledgement.
// Fetch the resulting changes under the same coordinator, retaining
// recovery debt on any failure without asking the caller to resend.
func (a *App) finishAcknowledgedDelete(ctx context.Context, pending *pendingLocalAppStateWrite, persist func() error) (storeWarning error) {
	storeWarning = a.completeLocalAppStateWrite(ctx, pending, nil, persist)
	fetchErr, persistErr := a.fetchAndPersistAppState(ctx, pending.collection, false, &appStatePersistenceTracker{})
	if warning := errors.Join(storeWarning, fetchErr, persistErr); warning != nil {
		return warning
	}
	return a.db.ClearAppStateRecoveryIntent(string(pending.collection), pending.generation)
}
