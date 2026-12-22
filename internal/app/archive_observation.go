package app

import (
	"context"
	"maps"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Carry dispatch order across the persistence queue. These are ordering hints,
// not preferences: only successfully persisted settings enable an unarchive.
func (a *App) observeArchiveEvent(ctx context.Context, evt any, persisted bool) {
	var jid string
	var ms int64
	setting := false
	switch v := evt.(type) {
	case *events.Archive:
		if v == nil || v.Action == nil || v.Timestamp.IsZero() || v.JID.IsEmpty() {
			return
		}
		// Keep the event identity stable until this exact event is persisted.
		// Its phone mapping can appear while it waits in the queue.
		jid = canonicalJIDString(v.JID.ToNonAD())
		ms = v.Timestamp.UnixMilli()
	case *events.UnarchiveChatsSetting:
		if v == nil || v.Action == nil || v.Action.UnarchiveChats == nil || v.Timestamp.IsZero() {
			return
		}
		setting = true
		ms = v.Timestamp.UnixMilli()
	default:
		return
	}
	a.archiveObservationMu.Lock()
	defer a.archiveObservationMu.Unlock()
	if setting {
		v := evt.(*events.UnarchiveChatsSetting)
		pending := a.archiveSettingObserved
		if persisted {
			if pending != nil && (pending == v || pending.Timestamp.Before(v.Timestamp) ||
				(pending.Timestamp.Equal(v.Timestamp) && pending.Action.GetUnarchiveChats() == v.Action.GetUnarchiveChats())) {
				a.archiveSettingObserved = nil
			}
		} else if pending == nil || !v.Timestamp.Before(pending.Timestamp) {
			a.archiveSettingObserved = v
		}
		return
	}
	if persisted {
		if a.archiveObserved[jid] == ms {
			delete(a.archiveObserved, jid)
		}
		return
	}
	if a.archiveObserved == nil {
		a.archiveObserved = make(map[string]int64)
	}
	a.archiveObserved[jid] = max(a.archiveObserved[jid], ms)
}

func (a *App) observedArchiveBoundary(ctx context.Context, chat types.JID) (int64, int64, bool) {
	archive, setting, disabled := a.observedArchiveTimes(ctx, chat)
	// A buffered preference can be older than the stored one. SQLite
	// would ignore it, so it must not suppress an incoming boundary.
	if setting > 0 {
		if stored, err := a.messageDB(ctx).ArchiveSettingTime(); err == nil {
			if stored > setting {
				return archive, 0, false
			}
			// The minimum setting time stored with the arrival excludes
			// older preferences. Keep the boundary for a subsequent enable.
			if stored < setting {
				disabled = false
			}
		}
	}
	return max(archive, setting), setting, disabled
}

func (a *App) observedNewerArchive(ctx context.Context, evt any) bool {
	v, ok := evt.(*events.Archive)
	if !ok || v == nil || !v.Action.GetArchived() || v.Timestamp.IsZero() || v.JID.IsEmpty() {
		return false
	}
	archive, _, _ := a.observedArchiveTimes(ctx, v.JID)
	return archive > v.Timestamp.UnixMilli()
}

func (a *App) observedArchiveTimes(ctx context.Context, chat types.JID) (int64, int64, bool) {
	jid := canonicalJIDString(a.canonicalStoreJID(ctx, chat))
	a.archiveObservationMu.Lock()
	observed := maps.Clone(a.archiveObserved)
	var setting int64
	disabled := false
	if pending := a.archiveSettingObserved; pending != nil {
		setting = pending.Timestamp.UnixMilli()
		disabled = !pending.Action.GetUnarchiveChats()
	}
	a.archiveObservationMu.Unlock()
	var boundary int64
	for raw, ms := range observed {
		if raw == jid || a.canonicalStoreJIDString(ctx, raw) == jid {
			boundary = max(boundary, ms)
		}
	}
	return boundary, setting, disabled
}
