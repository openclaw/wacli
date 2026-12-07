package app

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types/events"
)

const historyOutsideSyncTimeout = time.Minute

func (a *App) claimEvents(handler func(any)) {
	a.eventOwnerMu.Lock()
	defer a.eventOwnerMu.Unlock()
	a.eventOwner = handler
}

func (a *App) releaseEvents(limits *syncStorageLimits) {
	a.eventOwnerMu.Lock()
	defer a.eventOwnerMu.Unlock()
	a.eventOwner = nil
	if limits.Err() != nil {
		a.eventOwner = func(any) {}
	}
}

func (a *App) storeEvent(evt any) {
	a.eventOwnerMu.RLock()
	defer a.eventOwnerMu.RUnlock()
	if a.eventOwner != nil {
		a.eventOwner(evt)
		return
	}
	a.storeEventOutsideSync(evt)
}

func (a *App) downloadHistoryOutsideSync(ctx context.Context, notif *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
	a.historyTransferMu.Lock()
	defer a.historyTransferMu.Unlock()
	return a.wa.DownloadHistorySync(ctx, notif)
}

func (a *App) waitForHistoryTransfer() {
	a.historyTransferMu.Lock()
	defer a.historyTransferMu.Unlock()
}

func (a *App) storeEventOutsideSync(evt any) {
	defer func() {
		if r := recover(); r != nil {
			a.emitWarning(
				"event_handler_panic",
				fmt.Sprintf("warning: event handler panic (recovered) event=%T: %v\n%s", evt, r, debug.Stack()),
				map[string]any{"event": fmt.Sprintf("%T", evt), "panic": fmt.Sprint(r)},
			)
		}
	}()
	ctx := context.Background()
	opts := SyncOptions{outsideSync: true}
	var messagesStored, lastEvent atomic.Int64
	result := &syncStorageLimits{app: a}
	switch v := evt.(type) {
	case *events.Message:
		if notif := historySyncNotificationFromMessage(v); notif != nil {
			a.downloadAndHandleHistorySync(ctx, opts, notif, &messagesStored, &lastEvent, nil, result)
			break
		}
		a.handleLiveSyncMessage(ctx, opts, v, &messagesStored, nil, nil, result)
	case *events.HistorySync:
		a.handleHistorySync(ctx, opts, v, &messagesStored, &lastEvent, nil, result)
	case *events.Receipt:
		a.handleReceiptPersistenceEvent(ctx, v)
		_, _ = a.handleOutgoingReceiptEvent(ctx, v)
	case *events.CallOffer, *events.CallAccept, *events.CallPreAccept, *events.CallTransport,
		*events.CallOfferNotice, *events.CallRelayLatency, *events.CallTerminate, *events.CallReject:
		a.handleLiveCallEvent(ctx, v)
	case *events.AppState, *events.Star, *events.DeleteForMe,
		*events.Archive, *events.UnarchiveChatsSetting, *events.Pin, *events.Mute, *events.MarkChatAsRead,
		*events.Contact:
		a.handleAppStatePersistenceEvent(ctx, v, nil)
	case *wa.AppStateKeyUnavailable:
		a.warnEmptyAppStateKey(v)
	case *events.GroupInfo:
		a.forgetGroupInfo(v.JID)
	case *events.JoinedGroup:
		a.forgetGroupInfo(v.JID)
	case *events.Connected:
		a.forgetAllGroupInfo()
	}
	if result.persistenceFailed.Load() {
		a.emitWarning("message_store_failed", "warning: some messages WhatsApp delivered during this command could not be saved to wacli.db", nil)
	}
}
