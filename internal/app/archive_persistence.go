package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types/events"
)

// Full fetches and phone recoveries can dispatch concurrently. A completion
// can close a mixed batch, so unresolved writes belong to the collection,
// never to just one completion.
type archiveWrites struct {
	through     int64
	admissions  []int64
	completed   bool
	mu          sync.Mutex
	retry       atomic.Bool
	retryQueued atomic.Bool
	failed      []archiveMutation
	stored      map[archiveKey]archiveOrder
	missing     map[archiveKey]store.ChatArchiveField
}

type archiveKey struct {
	kind string
	chat string
}

type archiveOrder struct {
	pinned   bool
	local    bool
	failed   bool
	floor    uint64
	ceiling  uint64
	at       time.Time
	version  uint64
	sequence uint64
	index    int
}

type archiveMutation struct {
	preservePin        bool
	eligibleAtDispatch bool
	admission          int64
	received           time.Time
	event              any
	order              archiveOrder
}

func (a *App) archiveMutation(evt any, version uint64) archiveMutation {
	return archiveMutation{event: evt, order: archiveOrder{version: version, sequence: a.appStatePersist.sequence.Add(1)}}
}

func (a *App) archiveKey(ctx context.Context, evt any) archiveKey {
	switch v := evt.(type) {
	case *events.Pin:
		if v != nil && v.Action != nil && !v.JID.IsEmpty() {
			return archiveKey{"pin", canonicalJIDString(a.canonicalStoreJID(ctx, v.JID))}
		}
	case *events.Archive:
		if v != nil && v.Action != nil && !v.JID.IsEmpty() {
			return archiveKey{"archive", canonicalJIDString(a.canonicalStoreJID(ctx, v.JID))}
		}
	case *events.MarkChatAsRead:
		if v != nil && v.Action != nil && !v.JID.IsEmpty() {
			kind := "unread"
			if v.Action.GetRead() {
				// A later, shorter read does not cover an earlier read-through.
				// Even within one second the actual anchors can differ.
				through, ids := markChatAsReadPosition(v)
				kind = fmt.Sprintf("read/%d/%q", through.Unix(), ids)
			}
			return archiveKey{kind, canonicalJIDString(a.canonicalStoreJID(ctx, v.JID))}
		}
	case *events.UnarchiveChatsSetting:
		if v != nil && v.Action != nil && v.Action.UnarchiveChats != nil {
			return archiveKey{kind: "setting"}
		}
	}
	return archiveKey{}
}

func snapshotActionTime(evt any) time.Time {
	switch v := evt.(type) {
	case *events.Pin:
		return v.Timestamp
	case *events.Archive:
		return v.Timestamp
	case *events.UnarchiveChatsSetting:
		return v.Timestamp
	case *events.MarkChatAsRead:
		return v.Timestamp
	}
	return time.Time{}
}

func (x archiveOrder) newerThan(y archiveOrder, kind string) bool {
	// SQLite orders archive actions, preferences and unread markers by
	// phone time. A delayed delta may arrive during a newer snapshot.
	timed := x.at.UnixMilli() > 0 && y.at.UnixMilli() > 0 && !x.at.Equal(y.at)
	if kind != "pin" && timed {
		return x.at.After(y.at)
	}
	// Only the private fetch has an exact version. A public completion
	// might belong to another dispatch entirely. A private delta at or
	// above the observed ceiling necessarily covers the older snapshot.
	if y.ceiling != 0 && x.version >= y.ceiling {
		return true
	}
	if x.ceiling != 0 && y.version >= x.ceiling {
		return false
	}
	// A delayed public delta can come from a batch older than the failed
	// pin. Neither arrival order nor a device clock proves which value wins.
	if kind == "pin" && y.failed && x.after(y) && x.version == 0 && !x.local {
		return x.pinned == y.pinned
	}
	// Successful pins follow SDK order, even across devices with skewed clocks.
	if x.version != 0 && y.version != 0 && x.version != y.version {
		return x.version > y.version
	}
	return x.after(y)
}

// All private mutations in a fetch share one ticket.
func (x archiveOrder) after(y archiveOrder) bool {
	return x.sequence > y.sequence || x.sequence == y.sequence && x.index > y.index
}

func (x archiveOrder) bound() uint64 { return max(x.version, x.ceiling) }

func (w *archiveWrites) require(field store.ChatArchiveField) {
	key := archiveKey{field.Kind, field.Chat}
	if field.Kind == "read" {
		key.kind = fmt.Sprintf("read/%d/%q", field.ReadThrough, field.ReadIDs)
	}
	old, ok := w.missing[key]
	if ok && key.kind != "pin" && field.ActionMS < old.ActionMS {
		return
	}
	if !ok || key.kind != "pin" || field.Version > old.Version || field.Version == old.Version && field.ActionMS >= old.ActionMS {
		w.missing[key] = field
	}
}

// A pin can be covered by storing that exact value. For a different value,
// require evidence it supersedes the failure. A delayed unversioned action
// and the upper bound of an overlapping batch cannot prove that on their own.
func (x archiveOrder) covers(field store.ChatArchiveField) bool {
	if field.Kind == "pin" {
		return x.pinned == field.Pinned || x.local || (field.Version != 0 && (x.version >= field.Version || x.floor > field.Version))
	}
	// Read ranges already match by key, but the same range can be read
	// again after an intervening marker. SQLite orders these fields by
	// action time. Even a newer cursor can carry a stale, ignored action.
	return field.ActionMS > 0 && x.at.UnixMilli() >= field.ActionMS
}

// A mapping can arrive after a failed write, including across a restart.
func (a *App) resolvePendingArchiveFields(ctx context.Context) {
	missing := a.archiveWrites.missing
	for old, v := range missing {
		if !strings.HasSuffix(old.chat, "@lid") {
			continue
		}
		key := archiveKey{old.kind, a.canonicalStoreJIDString(ctx, old.chat)}
		if key != old {
			v.Chat = key.chat
			a.archiveWrites.require(v)
			delete(missing, old)
		}
	}
}

func (w *archiveWrites) note(key archiveKey, order archiveOrder) {
	if key.kind == "" {
		return
	}
	if w.stored == nil {
		w.stored = make(map[archiveKey]archiveOrder)
	}
	// A live event has no version. Its dispatch position, not the old
	// stored version, determines whether it supersedes a queued retry.
	// The store reconciles read positions monotonically. Never retain a
	// per-message history in the process just to skip an idempotent retry.
	if !strings.HasPrefix(key.kind, "read/") {
		order.failed = false
		w.stored[key] = order
	}
	if field, ok := w.missing[key]; ok && order.covers(field) {
		w.retire(key)
	}
}

func (w *archiveWrites) retire(key archiveKey) {
	delete(w.missing, key)
	// A delta can repair a field before any completion in this process.
	// Persist the reduced set now. Only a completed batch can settle gaps.
	w.retry.Store(true)
}

// A stored read can cover a missing unread marker. The reverse is not
// true: an unread marker says nothing about the messages already read.
func (a *App) coverPendingReads(ctx context.Context, chat string) error {
	w := &a.archiveWrites
	for k, field := range w.missing {
		if chat != "" && field.Chat != chat {
			continue
		}
		var covered bool
		var err error
		switch field.Kind {
		case "read":
			covered, err = a.messageDB(ctx).ReadCoversArchiveField(field)
		case "unread":
			if field.ActionMS > 0 {
				covered, err = a.messageDB(ctx).ReadClearedMarkerAfter(field.Chat, field.ActionMS)
			}
		}
		if err != nil {
			return err
		}
		if covered {
			w.retire(k)
		}
	}
	return nil
}

// The ordered queue also receives delayed SDK dispatches. A newer write to
// the same field covers an old retry, but never covers a different field.
func (a *App) applyArchiveMutation(ctx context.Context, m archiveMutation) error {
	w := &a.archiveWrites
	key := a.archiveKey(ctx, m.event)
	if key.kind != "" {
		m.order.at = snapshotActionTime(m.event)
		if pin, ok := m.event.(*events.Pin); ok {
			m.order.pinned = pin.Action.GetPinned()
		}
	}
	last := w.stored[key]
	if last.newerThan(m.order, key.kind) {
		// The unarchive that overtook this buffered archive covers only
		// its archive flag. Apply the original unpin without re-archiving.
		if w.needsImplicitUnpin(m, key) {
			pin := archiveKey{"pin", key.chat}
			if w.stored[pin].after(m.order) {
				return errors.New("waiting for an unambiguous newer pin")
			}
			if err := a.messageDB(ctx).SetChatPinned(key.chat, false); err != nil {
				return err
			}
			w.note(pin, m.order)
		}
		a.observeArchiveEvent(ctx, m.event, true)
		return nil
	}
	if last.after(m.order) && !m.order.newerThan(last, key.kind) {
		return errors.New("waiting for an unambiguous newer chat setting")
	}
	// Archiving also unpins. Retrying a failed archive must preserve a
	// newer independent pin, even though the archive itself still matters.
	pin := archiveKey{"pin", key.chat}
	archive, isArchive := m.event.(*events.Archive)
	if read, ok := m.event.(*events.MarkChatAsRead); ok && read != nil && !m.received.IsZero() && key.kind != "" {
		db := a.messageDB(ctx)
		var err error
		if read.Action.GetRead() {
			through, ids := markChatAsReadPosition(read)
			err = clearChatUnreadInOrder(db, key.chat, through, ids, read.Timestamp, m.received)
		} else {
			err = db.MarkChatUnreadInOrder(key.chat, read.Timestamp, m.received)
		}
		if err != nil {
			return err
		}
		w.note(key, m.order)
		if read.Action.GetRead() {
			return a.coverPendingReads(ctx, key.chat)
		}
		return nil
	}
	if isArchive && key.kind == "archive" {
		lastPin := w.stored[pin]
		covered := lastPin.newerThan(m.order, "pin")
		ambiguous := archive.Action.GetArchived() && !covered && lastPin.after(m.order) && !m.order.newerThan(lastPin, "pin")
		unpinned, err := a.messageDB(ctx).ApplyChatArchiveAction(key.chat, archive.Action.GetArchived(), archive.Timestamp, !m.preservePin && !covered && !ambiguous, m.eligibleAtDispatch)
		if err != nil {
			a.emitChatStateWarning("archive", archive.JID, err)
			return err
		}
		if unpinned {
			w.note(pin, m.order)
		} else if ambiguous {
			// Persist the archive flag independently while the two
			// overlapping snapshots disagree about the pin.
			w.require(store.ChatArchiveField{Kind: "pin", Chat: key.chat, Version: m.order.bound(), ActionMS: archive.Timestamp.UnixMilli()})
		}
		a.observeArchiveEvent(ctx, m.event, true)
	} else if err := a.storeAppStateEvent(ctx, m.event); err != nil {
		return err
	}
	w.note(key, m.order)
	if strings.HasPrefix(key.kind, "read/") {
		return a.coverPendingReads(ctx, key.chat)
	}
	return nil
}

func (w *archiveWrites) needsImplicitUnpin(m archiveMutation, key archiveKey) bool {
	archive, ok := m.event.(*events.Archive)
	if !ok || archive == nil || !archive.Action.GetArchived() || !m.eligibleAtDispatch || m.preservePin || !w.stored[key].after(m.order) {
		return false
	}
	pin := w.stored[archiveKey{"pin", key.chat}]
	if !pin.newerThan(m.order, "pin") {
		return true
	}
	// A delayed older pin cannot discharge an outstanding unpin.
	return m.order.failed && pin.pinned && pin.at.UnixMilli() > 0 && pin.at.Before(archive.Timestamp)
}

func (a *App) persistArchiveSnapshot(ctx context.Context, batch []any, done *events.AppStateSyncComplete, tracker *appStatePersistenceTracker) error {
	var version uint64
	if done != nil {
		version = done.Version
	}
	w := &a.archiveWrites
	w.mu.Lock()
	defer w.mu.Unlock()
	w.completed = done != nil
	a.resolvePendingArchiveFields(ctx)
	if tracker.admission > 0 {
		w.admissions = append(w.admissions, tracker.admission)
	}
	mutations := w.failed
	prior := len(mutations)
	for i, evt := range batch {
		m, ok := evt.(archiveMutation)
		if !ok {
			m = a.archiveMutation(evt, version)
			m.received = tracker.received
			m.preservePin = tracker.preservePin[i+1]
			m.eligibleAtDispatch = tracker.eligibleUnpin[i+1]
			if !tracker.startup {
				m.eligibleAtDispatch = a.archiveUnpinEligible(ctx, evt)
			}
			if m.received.IsZero() {
				m.received = time.Now()
			}
			if tracker.sequence != 0 {
				m.order.sequence, m.order.index = tracker.sequence, i+1
			}
		}
		m.order.at = snapshotActionTime(m.event)
		if pin, ok := m.event.(*events.Pin); ok && pin != nil {
			m.order.pinned = pin.Action.GetPinned()
		}
		if m.admission > 0 {
			w.admissions = append(w.admissions, m.admission)
		}
		mutations = append(mutations, m)
	}
	w.failed = mutations
	// Arm before the first mutation. The very error that interrupts the
	// batch could also prevent us from marking it afterwards.
	err := retrySnapshotWrite(func() error { return a.markArchiveSnapshot(ctx) })
	if err == nil {
		err = a.drainArchiveWrites(ctx, prior)
	}
	w.retry.Store(err != nil && !errors.Is(err, errArchiveFieldsPending))
	return err
}

var errArchiveFieldsPending = errors.New("waiting for a snapshot covering previously failed chat settings")

func (a *App) pendingMutationFields(ctx context.Context, m archiveMutation) []store.ChatArchiveField {
	k := a.archiveKey(ctx, m.event)
	if k.kind == "" {
		return nil
	}
	field := store.ChatArchiveField{Kind: k.kind, Chat: k.chat, Version: m.order.bound(), ActionMS: snapshotActionTime(m.event).UnixMilli()}
	if pin, ok := m.event.(*events.Pin); ok {
		field.Pinned = pin.Action.GetPinned()
	}
	if read, ok := m.event.(*events.MarkChatAsRead); ok && read.Action.GetRead() {
		through, ids := markChatAsReadPosition(read)
		field.Kind, field.ReadThrough, field.ReadIDs = "read", through.Unix(), ids
	}
	fields := []store.ChatArchiveField{field}
	if archive, ok := m.event.(*events.Archive); ok && archive.Action.GetArchived() {
		field.Kind = "pin"
		fields = append(fields, field)
	}
	return fields
}

func (a *App) markArchiveSnapshot(ctx context.Context) error {
	w := &a.archiveWrites
	// Write the whole prospective set first. A crash partway through can
	// leave extra pending keys, never a falsely complete snapshot.
	fields := make([]store.ChatArchiveField, 0, len(w.missing)+len(w.failed))
	for _, field := range w.missing {
		fields = append(fields, field)
	}
	for _, m := range w.failed {
		fields = append(fields, a.pendingMutationFields(ctx, m)...)
	}
	if err := a.db.BeginChatArchiveSnapshot(fields, w.through, w.admissions); err != nil {
		return err
	}
	w.admissions = nil
	w.through = 0
	return nil
}

func retrySnapshotWrite(write func() error) error {
	if err := write(); err != nil {
		return write()
	}
	return nil
}

func (a *App) drainArchiveWrites(ctx context.Context, prior int) error {
	w := &a.archiveWrites
	unresolved := w.failed[:0]
	var firstErr error
	for i, m := range w.failed {
		err := a.applyArchiveMutation(ctx, m)
		if err != nil && i >= prior {
			err = a.applyArchiveMutation(ctx, m)
		}
		if err != nil {
			m.order.failed = true
			unresolved = append(unresolved, m)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	// A later successful write in the same drain may cover an earlier failure.
	w.failed = nil
	for _, m := range unresolved {
		key := a.archiveKey(ctx, m.event)
		if !w.stored[key].newerThan(m.order, key.kind) || w.needsImplicitUnpin(m, key) {
			w.failed = append(w.failed, m)
		}
	}
	// Read-self receipts can repair a previously failed range without
	// dispatching another app-state mutation for that chat.
	if err := a.coverPendingReads(ctx, ""); err != nil {
		return errors.Join(firstErr, err)
	}
	if len(w.failed) > 0 || len(w.missing) > 0 {
		if err := a.markArchiveSnapshot(ctx); err != nil {
			return errors.Join(firstErr, err)
		}
		if len(w.failed) > 0 {
			return firstErr
		}
		w.retry.Store(false)
		return errArchiveFieldsPending
	}
	// A retry during disconnect must not manufacture a completion.
	if !w.completed {
		err := a.markArchiveSnapshot(ctx)
		w.retry.Store(err != nil)
		return err
	}
	if err := retrySnapshotWrite(func() error { return a.db.SettleChatArchiveRecovery(nowUTC()) }); err != nil {
		return err
	}
	w.retry.Store(false)
	return nil
}

func (a *App) retryArchiveSnapshot() error {
	w := &a.archiveWrites
	w.mu.Lock()
	defer w.mu.Unlock()
	return a.retryArchiveSnapshotLocked()
}

func (a *App) retryArchiveSnapshotLocked() error {
	w := &a.archiveWrites
	if !w.retry.Load() {
		return nil
	}
	if err := a.markArchiveSnapshot(context.Background()); err != nil {
		return err
	}
	return a.drainArchiveWrites(context.Background(), len(w.failed))
}

func (a *App) persistArchiveDelta(ctx context.Context, m archiveMutation) error {
	w := &a.archiveWrites
	w.mu.Lock()
	defer w.mu.Unlock()
	a.resolvePendingArchiveFields(ctx)
	if err := a.applyArchiveMutation(ctx, m); err != nil {
		return err
	}
	// A snapshot retry has its own durable marker. A failed retry must
	// not turn the successfully stored live delta into full-replay debt.
	_ = a.retryArchiveSnapshotLocked()
	return nil
}

func (a *App) localArchiveWrite(order archiveOrder, kind, chat string, persist func() error) func() error {
	return func() error {
		w := &a.archiveWrites
		w.mu.Lock()
		defer w.mu.Unlock()
		if err := persist(); err != nil {
			return err
		}
		order.local = true
		w.note(archiveKey{kind, chat}, order)
		if kind == "read" {
			if err := a.coverPendingReads(context.Background(), chat); err != nil {
				return err
			}
		}
		_ = a.retryArchiveSnapshotLocked()
		return nil
	}
}

func (a *App) retryArchiveOnEvent(evt any) {
	w := &a.archiveWrites
	if !w.retry.Load() {
		return
	}
	// These events already revisit the failed writes in the ordered writer.
	switch evt.(type) {
	case *events.AppStateSyncComplete, *events.Archive, *events.Pin, *events.MarkChatAsRead, *events.UnarchiveChatsSetting:
		return
	}
	a.appStateRecoveryMu.Lock()
	defer a.appStateRecoveryMu.Unlock()
	if a.appStateRecoveryClosing || !w.retryQueued.CompareAndSwap(false, true) {
		return
	}
	ticket := a.appStatePersist.reserve()
	a.appStateRecoveryWorkers.Go(func() {
		a.appStatePersist.completeOne(ticket, func() {
			defer w.retryQueued.Store(false)
			_ = a.retryArchiveSnapshot()
		})
	})
}
