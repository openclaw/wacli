package app

import (
	"context"
	"sync"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types/events"
)

// The SDK identifies a recovery by collection, not by request. A metadata
// request and a pre-write replay can therefore share one ordered batch.
// All fields are guarded by appStateRecoveryMu.
type archiveSnapshots struct {
	closed    bool
	waiters   map[*appStateRecoveryCapture]bool
	mutations []any
	pending   map[*syncStorageLimits]bool
}

func (a *App) subscribeArchiveSnapshot(c *appStateRecoveryCapture) {
	a.waMu.Lock()
	a.ensureSessionHandlerLocked()
	a.waMu.Unlock()
	s := &a.archiveSnapshots
	a.appStateRecoveryMu.Lock()
	defer a.appStateRecoveryMu.Unlock()
	if s.waiters == nil {
		s.waiters = make(map[*appStateRecoveryCapture]bool)
	}
	s.waiters[c] = true
}

func (a *App) unsubscribeArchiveSnapshot(c *appStateRecoveryCapture) {
	a.appStateRecoveryMu.Lock()
	defer a.appStateRecoveryMu.Unlock()
	delete(a.archiveSnapshots.waiters, c)
}

func archiveSnapshotMutation(evt any) bool {
	switch v := evt.(type) {
	case *events.Archive:
		return v != nil && v.FromFullSync
	case *events.UnarchiveChatsSetting:
		return v != nil && v.FromFullSync
	case *events.Pin:
		return v != nil && v.FromFullSync
	case *events.MarkChatAsRead:
		return v != nil && v.FromFullSync
	}
	return false
}

// Capture at the session callback, including full syncs the SDK starts
// before startup recovery. Ordinary deltas must still persist immediately.
func (a *App) handleArchiveSnapshot(evt any, limits *syncStorageLimits) bool {
	done, _ := evt.(*events.AppStateSyncComplete)
	if !archiveSnapshotMutation(evt) && (done == nil || done.Name != appstate.WAPatchRegularLow) {
		return false
	}
	a.appStateRecoveryMu.Lock()
	defer a.appStateRecoveryMu.Unlock()
	s := &a.archiveSnapshots
	if s.closed || (a.appStateRecoveryClosing && done != nil) {
		return true
	}
	if limits != nil && !s.pending[limits] {
		if s.pending == nil {
			s.pending = make(map[*syncStorageLimits]bool)
		}
		limits.appStatePending.Add(1)
		s.pending[limits] = true
	}
	if done == nil {
		a.observeArchiveEvent(context.Background(), evt, false)
		m := a.archiveMutation(evt, 0)
		m.received = time.Now()
		m.eligibleAtDispatch = a.archiveUnpinEligible(context.Background(), evt)
		if journal := a.wa.ContactJournal(); journal != nil {
			m.order.floor, m.order.ceiling = journal.RegularLowBounds()
		}
		m.admission = a.admitArchiveFields(a.pendingMutationFields(context.Background(), m))
		s.mutations = append(s.mutations, m)
		return true
	}
	batch, pending := append(s.mutations, done), s.pending
	s.mutations, s.pending = nil, nil
	ticket := a.appStatePersist.reserve()
	// Reserve during dispatch. A waiter drains the ordered writes outside
	// the SDK handler lock. Concurrent waiters share the result.
	persist := sync.OnceValue(func() error {
		ctx := context.Background()
		var err error
		frontier := a.appStatePersist.complete(ticket, func() {
			err = a.persistFetchedAppStateEvents(ctx, batch, &appStatePersistenceTracker{})
			for limits := range pending {
				if err != nil {
					limits.persistenceFailed.Store(true)
				}
				limits.appStatePending.Add(-1)
			}
		})
		_ = a.appStatePersist.waitThrough(ctx, frontier)
		return err
	})
	if !done.Recovery || len(s.waiters) == 0 {
		// An SDK-initiated full sync does not answer the pending phone request.
		a.appStateRecoveryWorkers.Go(func() {
			if err := persist(); err != nil {
				a.warnAppStateRecovery(string(done.Name), err)
			}
		})
		return true
	}
	for c := range s.waiters {
		c.completed <- appStateRecoveryCompletion{persist: persist}
		delete(s.waiters, c)
	}
	return true
}

func (a *App) archiveUnpinEligible(ctx context.Context, evt any) bool {
	v, ok := evt.(*events.Archive)
	if !ok || v == nil || !v.Action.GetArchived() || v.Timestamp.IsZero() || v.JID.IsEmpty() {
		return false
	}
	chat := canonicalJIDString(a.canonicalStoreJID(ctx, v.JID))
	eligible, err := a.db.ArchiveUnpinEligible(chat, v.Timestamp)
	// On a read error retain the ordinary guard at persistence time.
	return err == nil && eligible
}

func (a *App) admitArchiveFields(fields []store.ChatArchiveField) int64 {
	var id int64
	if err := retrySnapshotWrite(func() error {
		var err error
		id, err = a.db.AdmitChatArchiveFields(fields)
		return err
	}); err != nil {
		a.emitWarning("app_state_recovery_marker_failed", "failed to protect a buffered archive change", nil)
	}
	return id
}

// Disconnect can interrupt dispatch after the SDK has already moved its
// cursor. Keep the typed writes, but never infer omissions without completion.
func (a *App) drainIncompleteArchiveSnapshot(final bool) {
	a.appStateRecoveryMu.Lock()
	s := &a.archiveSnapshots
	s.closed = final
	batch := s.mutations
	s.mutations, s.pending = nil, nil
	a.appStateRecoveryMu.Unlock()
	if len(batch) > 0 {
		if err := a.persistArchiveSnapshot(context.Background(), batch, nil, &appStatePersistenceTracker{}); err != nil {
			a.warnAppStateRecovery(string(appstate.WAPatchRegularLow), err)
		}
	}
}
