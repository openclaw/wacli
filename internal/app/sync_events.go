package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// loggedOutRecoveryHint is the operator-facing recovery sequence for a revoked
// session. sync deliberately keeps the local device record (see the LoggedOut
// case), and `auth --phone` short-circuits while that record exists — so
// re-pairing needs the explicit local logout first.
const loggedOutRecoveryHint = "To re-authenticate, run `wacli auth logout` to clear the local session, then `wacli auth --phone` to pair again."

func newMediaEnqueuer(ctx context.Context, queue *mediaQueue) func(chatJID, msgID string) {
	return func(chatJID, msgID string) {
		if strings.TrimSpace(chatJID) == "" || strings.TrimSpace(msgID) == "" {
			return
		}
		queue.enqueue(ctx, mediaJob{chatJID: chatJID, msgID: msgID})
	}
}

type staleReconnectRequest struct {
	threshold   time.Duration
	idle        time.Duration
	errorCount  int
	lastSuccess time.Time
	source      string
}

// syncPresence serializes available presence sends with the final
// unavailable cleanup so an in-flight Connected or PushNameSetting
// callback cannot mark the device available after the cleanup send.
type syncPresence struct {
	mu             sync.Mutex
	cleanupStarted bool
}

func (a *App) newSyncEventHandler(ctx context.Context, opts SyncOptions, messagesStored, lastEvent *atomic.Int64, disconnected chan<- struct{}, loggedOut chan<- struct{}, staleReconnect chan<- staleReconnectRequest, enqueueMedia func(string, string), enqueueWebhook func(syncWebhookEvent), limits *syncStorageLimits, ps *syncPresence, mediaQ *mediaQueue) (func(any) bool, *sync.Map) {
	var panicCount atomic.Int64
	var appStateRecoveries sync.Map
	var unattributedReceiptsReported atomic.Bool
	if enqueueWebhook == nil {
		enqueueWebhook = func(syncWebhookEvent) {}
	}
	enqueueWebhookMessage := newSyncWebhookMessageEnqueuer(enqueueWebhook)
	if !opts.WebhookEvents.Enabled(SyncWebhookEventMessage) {
		enqueueWebhookMessage = func(wa.ParsedMessage) {}
	}
	handler := func(evt any) (ok bool) {
		ok = true
		_, isMessage := evt.(*events.Message)
		_, isReveal := evt.(*events.ScheduledMessageReveal)
		isMessage = isMessage || isReveal
		_, isHistory := evt.(*events.HistorySync)
		// whatsmeow treats a handler panic as success. Catch it here so a
		// failed message stays pending in the decrypted event buffer.
		defer func() {
			if r := recover(); r != nil {
				if isMessage {
					ok = false
				}
				if limits != nil {
					limits.persistenceFailed.Store(true)
				}
				n := panicCount.Add(1)
				if a.eventsEnabled() {
					a.emitEvent("event_handler_panic", map[string]any{
						"total": n,
						"event": fmt.Sprintf("%T", evt),
						"panic": fmt.Sprint(r),
						"stack": string(debug.Stack()),
					})
				} else {
					fmt.Fprintf(os.Stderr, "\nevent handler panic (recovered, total=%d) event=%T: %v\n%s\n",
						n, evt, r, debug.Stack())
				}
			}
		}()
		if limits != nil {
			if isMessage || isHistory {
				defer limits.stopIfLimited()
			}
			defer func() {
				if !ok {
					limits.persistenceFailed.Store(true)
				}
			}()
		}
		if a.handleArchiveSnapshot(evt, limits) {
			lastEvent.Store(nowUTC().UnixNano())
			return true
		}
		if opts.standalone && !isMessage {
			switch evt.(type) {
			case *events.Connected, *events.OfflineSyncCompleted:
				// These lifecycle events must still reach the SDK's other
				// handlers. Delivery acknowledgments belong to the original event.
				a.recheckScheduled(ctx, opts, messagesStored, nil, nil, limits)
				return true
			}
			// With synchronous acks, primary-device recovery would take the
			// foreground send lock. Leave the unreadable stanza for sync.
			if _, unreadable := evt.(*events.UndecryptableMessage); unreadable {
				return false
			}
			// Chat-state commands already register ordered app-state persistence.
			if a.chatStateHandlers.Load() == 0 {
				switch evt.(type) {
				case *events.Archive, *events.UnarchiveChatsSetting, *events.MarkChatAsRead, *events.DeleteForMe, *events.Star:
					// Write in dispatch order with the standalone writer's short busy timeout.
					a.observeArchiveEvent(ctx, evt, false)
					if err := a.persistAppStateEvent(ctx, evt, nil); err != nil {
						for _, collection := range appStateCollectionsForEvent(evt) {
							if markErr := a.messageDB(ctx).MarkAppStateRecoveryRequired(string(collection)); markErr != nil {
								a.emitWarning("app_state_recovery_marker_failed", markErr.Error(), nil)
							}
						}
						return false
					}
				}
			}
			if receipt, ok := evt.(*events.Receipt); ok && ctx.Err() == nil {
				a.handleReceiptPersistenceEvent(ctx, receipt)
			}
			return true
		}
		if isMessage && ctx.Err() != nil {
			return false
		}
		if mediaQ != nil {
			if !mediaQ.beginProducer() {
				return !isMessage // shutting down: a message that is not stored is not acked
			}
			defer mediaQ.endProducer()
		}
		if opts.Mode == SyncModeFollow && syncActivityEvent(evt) {
			a.writeHeartbeat()
		}

		switch v := evt.(type) {
		case scheduledRecheck:
			if limits != nil {
				defer limits.stopIfLimited()
			}
			return a.recheckScheduled(ctx, opts, messagesStored, enqueueMedia, enqueueWebhookMessage, limits)
		case *events.ScheduledMessageReveal:
			lastEvent.Store(nowUTC().UnixNano())
			return a.receiveScheduled(ctx, opts, nil, v, messagesStored, enqueueMedia, enqueueWebhookMessage, false, limits)
		case *events.Message:
			lastEvent.Store(nowUTC().UnixNano())
			if !v.Info.IsFromMe && scheduledEnvelope(v.Message) {
				return a.receiveScheduled(ctx, opts, v, nil, messagesStored, enqueueMedia, enqueueWebhookMessage, false, limits)
			}
			if handled, ok := a.cancelScheduled(ctx, v); handled {
				return ok
			}
			if !a.handleLiveSyncMessage(ctx, opts, v, messagesStored, enqueueMedia, enqueueWebhookMessage, limits) {
				return false
			}
			// Only the linked account can supply history. Mixed visible content
			// from any other sender was already handled above.
			if notif := historySyncNotificationFromMessage(v); notif != nil && v.Info.IsFromMe {
				if err := a.messageDB(ctx).BeginHistoryDelivery(v.Info.ID); err != nil {
					a.emitStoreFailed(v.Info.ID, v.Info.Chat.String(), err)
					return false
				}
				// Sync can also receive a late reply to a previous backfill.
				if opts.standalone {
					return false
				}
				return a.downloadAndHandleHistorySync(ctx, opts, v, notif, messagesStored, lastEvent, enqueueMedia, limits)
			}
			return true
		case *events.CallOffer, *events.CallAccept, *events.CallPreAccept, *events.CallTransport,
			*events.CallOfferNotice, *events.CallRelayLatency, *events.CallTerminate, *events.CallReject:
			lastEvent.Store(nowUTC().UnixNano())
			a.handleLiveCallEvent(ctx, v)
		case *events.AppState, *events.Star, *events.DeleteForMe,
			*events.Archive, *events.UnarchiveChatsSetting, *events.Pin, *events.Mute, *events.MarkChatAsRead,
			*events.Contact, *events.LabelEdit, *events.LabelAssociationChat, *events.LabelAssociationMessage:
			lastEvent.Store(nowUTC().UnixNano())
			if limits != nil {
				limits.appStatePending.Add(1)
			}
			a.handleAppStatePersistenceEvent(ctx, v, func(err error) {
				if limits != nil {
					if err != nil {
						limits.persistenceFailed.Store(true)
					}
					limits.appStatePending.Add(-1)
				}
			})
		case *events.HistorySync:
			lastEvent.Store(nowUTC().UnixNano())
			ok = a.handleHistorySync(ctx, opts, v, messagesStored, lastEvent, enqueueMedia, limits)
			// Backfill checks local anchors as soon as it receives this response.
			if ok && opts.afterHistorySync != nil {
				opts.afterHistorySync(v)
			}
		case *events.Receipt:
			lastEvent.Store(nowUTC().UnixNano())
			a.handleReceiptPersistenceEvent(ctx, v)
			unattributed, err := a.handleOutgoingReceiptEvent(ctx, v)
			if err != nil && limits != nil {
				limits.persistenceFailed.Store(true)
			}
			if unattributed {
				a.reportUnattributedReceipts(&unattributedReceiptsReported)
			}
			if opts.WebhookEvents.Enabled(SyncWebhookEventReceipt) {
				if job, ok := newSyncWebhookReceiptEvent(v); ok {
					enqueueWebhook(job)
				}
			}
		case *events.ChatPresence:
			// Deliberately does not touch lastEvent: typing notifications must
			// not keep an idle-exit sync alive.
			if opts.WebhookEvents.Enabled(SyncWebhookEventChatPresence) {
				if job, ok := newSyncWebhookChatPresenceEvent(v); ok {
					enqueueWebhook(job)
				}
			}
			if a.eventsEnabled() {
				if data, ok := a.chatPresenceEventData(ctx, v); ok {
					a.emitEvent("chat_presence", data)
				}
			}
		case *events.Presence:
			// Only users this device subscribed to (presence subscribe) send
			// these. Like typing, they must not keep an idle-exit sync alive.
			if a.eventsEnabled() {
				a.emitEvent("presence", a.presenceEventData(ctx, v))
			}
		case *events.GroupInfo:
			// The group changed: its next message asks for its info again.
			a.forgetGroupInfo(v.JID)
		case *events.JoinedGroup:
			a.forgetGroupInfo(v.JID)
		case *events.UndecryptableMessage:
			if v == nil {
				return
			}
			// A message that arrived but could not be read. Report it, so that a
			// hole in a chat is never silent, and say which recovery this event
			// actually gets: they are not the same.
			lastEvent.Store(nowUTC().UnixNano())
			kind := "undecryptable"
			if v.IsUnavailable {
				kind = "unavailable"
			}
			detail := "fail_mode=" + string(v.DecryptFailMode) + "; unavailable_type=" + string(v.UnavailableType)
			chat := canonicalJIDString(a.canonicalStoreJID(ctx, v.Info.Chat))
			if err := a.db.RecordMessageDiagnostic(chat, string(v.Info.ID), kind, detail); err != nil {
				a.emitWarning("message_diagnostic_store_failed", err.Error(), nil)
				if limits != nil {
					limits.persistenceFailed.Store(true)
				}
			}
			recovery, warning := undecryptableWarning(v)
			a.emitWarning("undecryptable_message", warning,
				map[string]any{
					"chat_jid":         v.Info.Chat.String(),
					"sender_jid":       v.Info.Sender.String(),
					"msg_id":           string(v.Info.ID),
					"is_unavailable":   v.IsUnavailable,
					"unavailable_type": string(v.UnavailableType),
					"fail_mode":        string(v.DecryptFailMode),
					"recovery":         recovery,
				})
		case *events.OfflineSyncPreview:
			// Emitted right after connecting when the server is about to send
			// what this device missed while it was down.
			a.emitOrPrint("offline_sync_preview", map[string]any{
				"total":            v.Total,
				"messages":         v.Messages,
				"receipts":         v.Receipts,
				"notifications":    v.Notifications,
				"app_data_changes": v.AppDataChanges,
			}, "\nReplaying offline backlog: %d message(s), %d event(s) total.\n", v.Messages, v.Total)
		case *events.OfflineSyncCompleted:
			if ctx.Err() == nil && limits.canRecordFreshness() && a.wa.IsConnected() && a.wa.IsAuthed() {
				if err := a.db.RecordSuccessfulSync(nowUTC()); err != nil {
					a.emitWarning("sync_state_write_failed", fmt.Sprintf("record successful sync: %v", err), nil)
				}
			}
			a.emitOrPrint("offline_sync_completed", map[string]any{
				"count": v.Count,
			}, "\nOffline backlog replayed (%d event(s)).\n", v.Count)
		case *events.Connected:
			// Group changes made while disconnected may not all come back as
			// events: ask for every group's info afresh.
			a.forgetAllGroupInfo()
			a.emitOrPrint("connected", nil, "\nConnected.\n")
			ps.mu.Lock()
			if !ps.cleanupStarted && opts.PresenceMode.SendsAvailablePresence() {
				a.sendPresenceBounded(types.PresenceAvailable)
				// Presence subscriptions end with the connection that made
				// them. Started under ps.mu, so the cleanup stops every one.
				a.renewPresenceWatches(ctx)
			}
			ps.mu.Unlock()
		case *events.KeepAliveTimeout:
			a.handleKeepAliveTimeout(opts, v, staleReconnect)
		case *events.PushNameSetting:
			ps.mu.Lock()
			if !ps.cleanupStarted && opts.PresenceMode.SendsAvailablePresence() {
				a.sendPresenceBounded(types.PresenceAvailable)
			}
			ps.mu.Unlock()
		case *events.Disconnected:
			a.emitOrPrint("disconnected", nil, "\nDisconnected.\n")
			select {
			case disconnected <- struct{}{}:
			default:
			}
		case *events.StreamReplaced:
			a.emitOrPrint("stream_replaced", nil, "\nStream replaced.\n")
			// whatsmeow emits StreamReplaced before onDisconnect necessarily
			// clears the socket, so force-close before reconnecting.
			a.wa.Disconnect()
			select {
			case disconnected <- struct{}{}:
			default:
			}
		case *events.AppStateSyncError:
			a.handleAppStateSyncError(ctx, v, &appStateRecoveries)
		case *wa.AppStateKeyUnavailable:
			a.warnEmptyAppStateKey(v)
		case *events.LoggedOut:
			// WhatsApp revoked this session (linked device removed on the phone,
			// or a logout/ban). whatsmeow reconnects on Disconnected, so without
			// this the follow loop spins forever against a dead session. Surface
			// the logout and signal the loop to stop instead of reconnecting.
			a.emitOrPrint("logged_out", map[string]any{
				"reason":      v.Reason.String(),
				"reason_code": int(v.Reason),
				"on_connect":  v.OnConnect,
				"recovery":    loggedOutRecoveryHint,
			}, "\nLogged out of WhatsApp (%s). Stopping sync.\n%s\n", v.Reason.String(), loggedOutRecoveryHint)
			select {
			case loggedOut <- struct{}{}:
			default:
			}
		}
		return ok
	}
	return handler, &appStateRecoveries
}

func (a *App) handleKeepAliveTimeout(opts SyncOptions, evt *events.KeepAliveTimeout, staleReconnect chan<- staleReconnectRequest) {
	if opts.Mode != SyncModeFollow || opts.StaleThreshold <= 0 || evt == nil || evt.LastSuccess.IsZero() {
		return
	}
	idle := time.Since(evt.LastSuccess)
	if idle < opts.StaleThreshold {
		return
	}
	req := staleReconnectRequest{
		threshold:   opts.StaleThreshold,
		idle:        idle,
		errorCount:  evt.ErrorCount,
		lastSuccess: evt.LastSuccess,
		source:      "keepalive_timeout",
	}
	select {
	case staleReconnect <- req:
	default:
	}
}

func syncActivityEvent(evt any) bool {
	switch evt.(type) {
	case nil, scheduledRecheck,
		*events.KeepAliveTimeout,
		*events.PairError,
		*events.LoggedOut,
		*events.StreamReplaced,
		*events.ManualLoginReconnect,
		*events.TemporaryBan,
		*events.ConnectFailure,
		*events.ClientOutdated,
		*events.CATRefreshError,
		*events.StreamError,
		*events.Disconnected,
		*events.AppStateSyncError,
		*events.MediaRetryError:
		return false
	default:
		return true
	}
}

// onPersisted runs at the ordered write boundary, including when this event
// was queued behind startup replay. Sync uses it to track freshness safely.
func (a *App) handleAppStatePersistenceEvent(ctx context.Context, evt any, onPersisted func(error)) {
	a.observeArchiveEvent(ctx, evt, false)
	ticket, sequence := a.appStatePersist.reserveLive()
	admitted := evt
	switch evt.(type) {
	case *events.Archive, *events.Pin, *events.MarkChatAsRead, *events.UnarchiveChatsSetting:
		admitted = archiveMutation{event: evt, order: archiveOrder{sequence: sequence}, preservePin: a.observedNewerArchive(ctx, evt)}
	}
	report := func(err error) {
		if onPersisted != nil {
			onPersisted(err)
		}
	}
	markers, markerErr := a.markLiveAppStateRecovery(evt)
	if markerErr != nil {
		a.emitWarning(
			"app_state_recovery_marker_failed",
			fmt.Sprintf("warning: failed to mark live app state recovery: %v", markerErr),
			map[string]any{"error": markerErr.Error()},
		)
		persistCtx := context.WithoutCancel(ctx)
		firstErr := a.persistAppStateEvent(persistCtx, admitted, nil)
		retryMarkers, retryErr := a.markLiveAppStateRecovery(evt)
		if retryErr != nil {
			a.emitWarning(
				"app_state_recovery_marker_failed",
				fmt.Sprintf("warning: failed to restore live app state recovery before ordered replay: %v", retryErr),
				map[string]any{"error": retryErr.Error()},
			)
		}
		a.appStatePersist.completeOne(ticket, func() {
			orderedErr := a.persistAppStateEvent(persistCtx, admitted, nil)
			report(errors.Join(markerErr, firstErr, retryErr, orderedErr))
			if orderedErr == nil {
				a.clearLiveAppStateRecovery(retryMarkers)
			} else if retryErr != nil {
				if _, finalMarkerErr := a.markLiveAppStateRecovery(evt); finalMarkerErr != nil {
					a.emitWarning(
						"app_state_recovery_marker_failed",
						fmt.Sprintf("warning: failed to restore live app state recovery after ordered replay failure: %v", finalMarkerErr),
						map[string]any{"error": finalMarkerErr.Error()},
					)
				}
			}
		})
		return
	}
	persistCtx := context.WithoutCancel(ctx)
	a.appStatePersist.completeOne(ticket, func() {
		persistenceErr := a.persistAppStateEvent(persistCtx, admitted, nil)
		if persistenceErr == nil {
			a.clearLiveAppStateRecovery(markers)
		}
		report(persistenceErr)
	})
}

type appStateRecoveryMarker struct {
	collection appstate.WAPatchName
	generation int64
}

func (a *App) markLiveAppStateRecovery(evt any) ([]appStateRecoveryMarker, error) {
	collections := appStateCollectionsForEvent(evt)
	names := make([]string, len(collections))
	for i, collection := range collections {
		names[i] = string(collection)
	}
	generations, err := a.db.MarkAppStateRecoveryGenerations(names)
	if err != nil {
		return nil, err
	}
	markers := make([]appStateRecoveryMarker, 0, len(collections))
	for i, collection := range collections {
		markers = append(markers, appStateRecoveryMarker{collection: collection, generation: generations[i]})
	}
	return markers, nil
}

func (a *App) clearLiveAppStateRecovery(markers []appStateRecoveryMarker) {
	for _, marker := range markers {
		if err := a.db.ClearAppStateRecoveryIntent(string(marker.collection), marker.generation); err != nil {
			a.emitWarning(
				"app_state_recovery_marker_clear_failed",
				fmt.Sprintf("warning: failed to clear live app state recovery for %s: %v", marker.collection, err),
				map[string]any{"collection": string(marker.collection), "error": err.Error()},
			)
		}
	}
}

func (a *App) persistAppStateEvent(ctx context.Context, evt any, tracker *appStatePersistenceTracker) error {
	var err error
	switch v := evt.(type) {
	case archiveMutation:
		err = a.persistArchiveDelta(ctx, v)
	case *events.Archive, *events.Pin, *events.MarkChatAsRead, *events.UnarchiveChatsSetting:
		var version uint64
		if tracker != nil {
			version = tracker.version
		}
		m := a.archiveMutation(evt, version)
		if tracker == nil {
			m.preservePin = a.observedNewerArchive(ctx, evt)
		} else if tracker.sequence != 0 {
			m.preservePin = tracker.preservePin[tracker.index]
			m.eligibleAtDispatch = tracker.eligibleUnpin[tracker.index]
			m.order.sequence, m.order.index = tracker.sequence, tracker.index
		}
		err = a.persistArchiveDelta(ctx, m)
	default:
		err = a.storeAppStateEvent(ctx, evt)
	}
	if tracker != nil {
		tracker.record(err)
	}
	return err
}

func (a *App) storeAppStateEvent(ctx context.Context, evt any) error {
	var err error
	switch v := evt.(type) {
	case *events.AppState:
		err = a.handleLiveCallEvent(ctx, v)
	case *events.Star:
		err = a.handleStarEvent(ctx, v)
	case *events.DeleteForMe:
		err = a.handleDeleteForMeEvent(ctx, v)
	case *events.Archive, *events.UnarchiveChatsSetting, *events.Pin, *events.Mute, *events.MarkChatAsRead:
		err = a.handleChatStateEvent(ctx, v)
	case *events.LabelEdit, *events.LabelAssociationChat, *events.LabelAssociationMessage:
		err = a.handleLabelEvent(ctx, v)
	case *events.Contact:
		err = a.handleContactEvent(ctx, v)
	}
	if err == nil {
		a.observeArchiveEvent(ctx, evt, true)
	}
	return err
}

func appStateCollectionsForEvent(evt any) []appstate.WAPatchName {
	switch v := evt.(type) {
	case *events.Archive, *events.UnarchiveChatsSetting, *events.Pin, *events.MarkChatAsRead:
		return []appstate.WAPatchName{appstate.WAPatchRegularLow}
	case *events.Mute, *events.Star, *events.DeleteForMe:
		return []appstate.WAPatchName{appstate.WAPatchRegularHigh}
	case *events.LabelEdit, *events.LabelAssociationChat, *events.LabelAssociationMessage:
		return []appstate.WAPatchName{appstate.WAPatchRegular}
	case *events.Contact:
		return []appstate.WAPatchName{appstate.WAPatchCriticalUnblockLow}
	case *events.AppState:
		if v == nil || v.SyncActionValue == nil || (v.GetCallLogAction() == nil && v.GetDeleteIndividualCallLog() == nil) {
			return nil
		}
		return appstate.AllPatchNames[:]
	default:
		return nil
	}
}

func (a *App) handleReceiptPersistenceEvent(ctx context.Context, evt *events.Receipt) {
	if evt == nil || evt.Chat.IsEmpty() || !readByThisAccountElsewhere(evt) {
		return
	}
	a.handleReceiptEvent(ctx, evt)
}

// readByThisAccountElsewhere reports whether a receipt says this account read
// the chat on another of its devices.
//
// WhatsApp only marks such a read "read-self" when read receipts are turned off
// in the privacy settings. With them on, the phone broadcasts an ordinary
// "read" receipt and this device receives that same one, sent by this account:
// matching on the type alone therefore misses every account whose senders can
// see blue ticks, and their unread counts never clear. A "read" receipt from
// anyone else acknowledges an outgoing message and says nothing about what has
// been read here.
func readByThisAccountElsewhere(evt *events.Receipt) bool {
	switch evt.Type {
	case types.ReceiptTypeReadSelf:
		return true
	case types.ReceiptTypeRead:
		return evt.IsFromMe
	default:
		return false
	}
}

func (a *App) handleReceiptEvent(ctx context.Context, evt *events.Receipt) {
	chat := a.canonicalStoreJID(ctx, evt.Chat)
	chatJID := canonicalJIDString(chat)
	db := a.messageDB(ctx)
	if err := clearChatUnreadFromEvent(db, chatJID, evt.Timestamp, evt.MessageIDs, evt.Timestamp); err != nil {
		a.emitWarning(
			"receipt_read_self_store_failed",
			fmt.Sprintf("warning: failed to clear unread count from read-self receipt for chat %s: %v", chat, err),
			map[string]any{"chat_jid": chat.String(), "error": err.Error()},
		)
	}
}

func (a *App) handleDeleteForMeEvent(ctx context.Context, evt *events.DeleteForMe) error {
	if evt == nil || evt.ChatJID.IsEmpty() || strings.TrimSpace(evt.MessageID) == "" {
		return nil
	}
	chat, _, err := a.storedMessageChat(ctx, evt.ChatJID, evt.IsFromMe, evt.MessageID)
	if err != nil {
		return err
	}
	chatJID := canonicalJIDString(chat)
	db := a.messageDB(ctx)
	var name string
	if db == a.db {
		name = a.wa.ResolveChatName(ctx, chat, "")
	}
	if err := db.UpsertChat(chatJID, chatKind(chat), name, evt.Timestamp); err != nil {
		a.emitWarning(
			"delete_for_me_chat_store_failed",
			fmt.Sprintf("warning: failed to store chat for delete-for-me message %s: %v", evt.MessageID, err),
			map[string]any{"message_id": evt.MessageID, "error": err.Error()},
		)
		return err
	}

	senderJID := ""
	if !evt.IsFromMe {
		switch {
		case !evt.SenderJID.IsEmpty():
			senderJID = canonicalJIDString(a.canonicalStoreJID(ctx, evt.SenderJID))
		case chat.Server == types.DefaultUserServer:
			senderJID = chatJID
		}
	}
	if err := db.MarkMessageDeletedForMe(chatJID, evt.MessageID, senderJID, evt.IsFromMe, evt.Timestamp); err != nil {
		a.emitWarning(
			"delete_for_me_store_failed",
			fmt.Sprintf("warning: failed to store delete-for-me state for message %s: %v", evt.MessageID, err),
			map[string]any{"message_id": evt.MessageID, "error": err.Error()},
		)
		return err
	}
	return nil
}

func (a *App) handleLiveCallEvent(ctx context.Context, evt any) error {
	self := a.linkedLiveCallIdentity()
	var alternateSelf []types.JID
	if _, ok := evt.(*events.AppState); ok {
		identities := a.linkedIdentities()
		if len(identities) > 0 {
			self = identities[0]
			alternateSelf = identities[1:]
		}
	}
	// Each whatsmeow app-state event carries one call-log action; this parser
	// returns one call record, while that record may contain many participants.
	call, ok := wa.ParseLiveCallEvent(evt, self, alternateSelf...)
	if ok {
		if err := a.storeParsedCallEvent(ctx, call, "", ""); err != nil {
			a.emitWarning(
				"call_event_store_failed",
				fmt.Sprintf("warning: failed to store call event %s: %v", call.EventType, err),
				map[string]any{"event_type": call.EventType, "call_id": call.CallID, "error": err.Error()},
			)
			return err
		}
		return nil
	}

	deleted, ok := wa.ParseCallLogDeleteEvent(evt)
	if !ok {
		return nil
	}
	if err := a.deleteParsedCallEvents(ctx, deleted); err != nil {
		a.emitWarning(
			"call_event_delete_failed",
			fmt.Sprintf("warning: failed to delete call log events: %v", err),
			map[string]any{"chat_jid": deleted.Chat.String(), "direction": deleted.Direction, "error": err.Error()},
		)
		return err
	}
	return nil
}

func (a *App) linkedIdentities() []types.JID {
	identities := make([]types.JID, 0, 2)
	if linked := strings.TrimSpace(a.wa.LinkedLID()); linked != "" {
		if jid, err := types.ParseJID(linked); err == nil {
			identities = append(identities, jid)
		}
	}
	if linked := strings.TrimSpace(a.wa.LinkedJID()); linked != "" {
		if jid, err := types.ParseJID(linked); err == nil {
			identities = append(identities, jid)
		}
	}
	return identities
}

func (a *App) linkedLiveCallIdentity() types.JID {
	if linked := strings.TrimSpace(a.wa.LinkedJID()); linked != "" {
		if jid, err := types.ParseJID(linked); err == nil {
			return jid
		}
	}
	return types.JID{}
}

func (a *App) handleStarEvent(ctx context.Context, evt *events.Star) error {
	if evt == nil || evt.ChatJID.IsEmpty() || strings.TrimSpace(evt.MessageID) == "" || evt.Action == nil {
		return nil
	}
	chat, _, err := a.storedMessageChat(ctx, evt.ChatJID, evt.IsFromMe, evt.MessageID)
	if err != nil {
		return err
	}
	senderJID := ""
	if !evt.SenderJID.IsEmpty() {
		senderJID = canonicalJIDString(a.canonicalStoreJID(ctx, evt.SenderJID))
	}
	if err := a.messageDB(ctx).SetStarred(store.SetStarredParams{
		ChatJID:   canonicalJIDString(chat),
		MsgID:     evt.MessageID,
		SenderJID: senderJID,
		FromMe:    evt.IsFromMe,
		Starred:   evt.Action.GetStarred(),
		StarredAt: evt.Timestamp,
	}); err != nil {
		a.emitWarning(
			"starred_store_failed",
			fmt.Sprintf("warning: failed to store starred state for message %s: %v", evt.MessageID, err),
			map[string]any{"message_id": evt.MessageID, "error": err.Error()},
		)
		return err
	}
	return nil
}

func (a *App) validateHDParent(ctx context.Context, pm *wa.ParsedMessage) {
	key := pm.HDParentKey
	if key == nil {
		return
	}
	pm.HDParentKey = nil
	if !a.messageKeyChatMatches(ctx, pm.Chat, pm.FromMe, key) || !a.hdAuthorMatches(ctx, pm, key.GetParticipant()) {
		pm.ParentMsgID, pm.AssociationType = "", ""
	}
}

func (a *App) hdAuthorMatches(ctx context.Context, pm *wa.ParsedMessage, participant string) bool {
	if participant == "" {
		return true
	}
	author, err := types.ParseJID(participant)
	if err != nil || author.User == "" || (author.Server != types.DefaultUserServer && author.Server != types.HiddenUserServer) {
		return false
	}
	if pm.FromMe {
		for _, own := range a.linkedIdentities() {
			if a.sameCanonicalIdentity(ctx, own, author) {
				return true
			}
		}
		return false
	}
	sender, err := types.ParseJID(pm.SenderJID)
	if pm.SenderJID == "" && (pm.Chat.Server == types.DefaultUserServer || pm.Chat.Server == types.HiddenUserServer) {
		sender = pm.Chat
	} else if err != nil || sender.Server == types.GroupServer {
		return false
	}
	return a.sameCanonicalIdentity(ctx, sender, author)
}

func (a *App) handleLiveSyncMessage(ctx context.Context, opts SyncOptions, v *events.Message, messagesStored *atomic.Int64, enqueueMedia func(string, string), enqueueWebhook func(wa.ParsedMessage), limits ...*syncStorageLimits) bool {
	observedArchiveMS, observedSettingMS, archiveDisabled := a.observedArchiveBoundary(ctx, v.Info.Chat)
	var ok bool
	v, ok = a.decryptSecretEdit(ctx, v)
	if v == nil {
		return ok
	}
	pm := wa.ParseLiveMessage(v)
	if pm.Housekeeping {
		return a.handleHousekeeping(ctx, pm, limits...)
	}
	if pm.SentByAI == "" && !pm.Edited && !pm.Revoked && pm.ID == v.Info.ID {
		pm.SentByAI = a.wa.SentByAI(v.Info)
		if pm.SentByAI == "" && opts.scheduled != nil {
			pm.SentByAI = opts.scheduled.SentByAI
		}
	}
	contentReady := true
	if v.Message.GetEncCommentMessage() != nil {
		contentReady = a.decryptComment(ctx, &pm, v)
	}
	if pm.ReactionToID != "" && pm.ReactionEmoji == "" && v.Message.GetEncReactionMessage() != nil {
		contentReady = a.decryptEncryptedReaction(ctx, &pm, v) && contentReady
	}
	// Protocol retries can share an ID with decoded content. Preserve useful
	// payloads so a later retry cannot look like a first unread transition.
	// An explicit empty edit is a content update, not a protocol retry.
	if !pm.Edited && !pm.HasContent() && pm.ID != "" && !pm.Chat.IsEmpty() && pm.Chat != types.StatusBroadcastJID {
		chat := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
		if existing, err := a.db.GetMessage(chat, pm.ID); err == nil && !existing.IsUnreadPlaceholder() {
			if pm.SentByAI != "" && existing.SentByAI == "" && existing.PayloadPurgedAt == nil {
				if err := a.markSentByAIForSync(ctx, chat, pm, limits...); err != nil {
					if !errors.Is(err, errSyncStorageLimitReached) && ctx.Err() == nil {
						a.emitStoreFailed(pm.ID, pm.Chat.String(), err)
					}
					return false
				}
			}
			return contentReady
		}
	}
	a.validateHDParent(ctx, &pm)
	incrementUnread := a.shouldIncrementLiveUnread(ctx, pm)
	storeOptions := messageStoreOptions{scheduled: opts.scheduled, localOnly: opts.standalone, incrementUnread: incrementUnread, archiveIncoming: incrementUnread && !pm.Edited && !archiveDisabled, archiveObservedMS: observedArchiveMS, archiveSettingObservedMS: observedSettingMS}
	stored := false
	if storeOptions.archiveIncoming {
		if ticket, queued := a.appStatePersist.reserveAfterPending(); queued {
			// Store content synchronously; only reconcile its boundary again
			// after older fetches have exposed their archive timestamps.
			defer func() {
				a.appStatePersist.completeOne(ticket, func() {
					if !stored {
						return
					}
					chat := canonicalJIDString(a.canonicalStoreJID(context.WithoutCancel(ctx), pm.Chat))
					if err := a.db.ReconcileChatArchiveIncoming(chat, pm.ID, pm.Timestamp); err != nil {
						for _, limit := range limits {
							if limit != nil {
								limit.persistenceFailed.Store(true)
							}
						}
						a.emitWarning("archive_incoming_reconcile_failed", fmt.Sprintf("warning: failed to reconcile incoming archive state: %v", err), nil)
					}
				})
			}()
		}
	}
	err := a.storeParsedMessageForSync(ctx, pm, storeOptions, limits...)
	if err != nil {
		if !errors.Is(err, errSyncStorageLimitReached) && ctx.Err() == nil {
			a.emitStoreFailed(pm.ID, pm.Chat.String(), err)
		}
		return false
	}
	stored = true
	if !contentReady {
		return false
	}
	sideEffectCtx := ctx
	if ctx.Err() != nil {
		sideEffectCtx = context.WithoutCancel(ctx)
	}
	if !a.handlePollSideEffects(sideEffectCtx, pm, v, storeOptions) {
		return false
	}
	if !opts.standalone {
		a.emitSyncProgress(messagesStored.Add(1))
	}
	if enqueueWebhook != nil {
		enqueueWebhook(pm)
	}
	if opts.DownloadMedia && pm.Media != nil && pm.ID != "" {
		enqueueMedia(canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat)), pm.ID)
	}
	return true
}

func (a *App) emitStoreFailed(msgID, chat string, err error) {
	a.emitOrPrint("store_failed", map[string]any{
		"message_id": msgID,
		"chat":       chat,
		"error":      err.Error(),
	}, "\nwarning: failed to store message %s in %s: %v (fix the storage error and restart sync to allow redelivery)\n", msgID, chat, err)
}

func (a *App) downloadAndHandleHistorySync(ctx context.Context, opts SyncOptions, evt *events.Message, notif *waE2E.HistorySyncNotification, messagesStored, lastEvent *atomic.Int64, enqueueMedia func(string, string), limits ...*syncStorageLimits) bool {
	onDemand := notif.GetSyncType() == waE2E.HistorySyncType_ON_DEMAND
	data, err := a.wa.DownloadHistorySync(ctx, notif)
	if err == nil && (data == nil || (onDemand && data.GetSyncType() != waHistorySync.HistorySync_ON_DEMAND)) {
		err = errors.New("missing or mismatched history chunk")
	}
	if err != nil {
		code, what := "history_download_failed", "history sync"
		if onDemand {
			code, what = "on_demand_history_download_failed", "on-demand history sync"
		}
		a.emitWarning(code, fmt.Sprintf("warning: failed to download %s: %v", what, err), map[string]any{"error": err.Error()})
		return false
	}
	hs := &events.HistorySync{Data: data}
	opts.historySource = &evt.Info
	if !a.handleHistorySync(ctx, opts, hs, messagesStored, lastEvent, enqueueMedia, limits...) {
		return false
	}
	// Backfill waits for the page in SQLite. A failed network receipt
	// leaves the envelope pending without repeating the local request.
	if onDemand && opts.afterHistorySync != nil {
		opts.afterHistorySync(hs)
	}
	if ctx.Err() != nil {
		return false
	}
	if err := a.wa.SendHistorySyncReceipt(ctx, evt.Info.ID); err != nil {
		a.emitWarning("history_receipt_failed", err.Error(), nil)
		return false
	}
	if err := a.db.FinishHistoryDelivery(evt.Info.ID); err != nil {
		a.emitWarning("history_order_cleanup_failed", err.Error(), nil)
	}
	if onDemand {
		return true
	}
	if err := a.wa.DeleteHistorySyncMedia(ctx, notif); err != nil {
		a.emitWarning(
			"history_delete_failed",
			fmt.Sprintf("warning: failed to delete history sync media: %v", err),
			map[string]any{"error": err.Error()},
		)
	}
	return true
}

func historySyncNotificationFromMessage(v *events.Message) *waE2E.HistorySyncNotification {
	if v == nil || v.Message == nil {
		return nil
	}
	return v.Message.GetProtocolMessage().GetHistorySyncNotification()
}

const maxHistoryUnhandledPayloadWarnings = 10

type historyUnhandledPayloadWarnings struct {
	seen       map[string]struct{}
	reported   int
	suppressed int
}

func (w *historyUnhandledPayloadWarnings) observe(a *App, pm wa.ParsedMessage) {
	payload := strings.TrimSpace(pm.UnhandledPayload)
	if pm.PartialPayload != "" {
		payload = "partial:" + pm.PartialPayload
	}
	if payload == "" {
		return
	}
	if w.seen == nil {
		w.seen = make(map[string]struct{})
	}
	if _, ok := w.seen[payload]; ok {
		w.suppressed++
		return
	}
	w.seen[payload] = struct{}{}
	if w.reported >= maxHistoryUnhandledPayloadWarnings {
		w.suppressed++
		return
	}
	w.reported++
	a.warnUnhandledPayload(pm)
}

func (w *historyUnhandledPayloadWarnings) flush(a *App) {
	if w.suppressed == 0 {
		return
	}
	a.emitWarning(
		"unhandled_message_payloads_suppressed",
		fmt.Sprintf(
			"history sync suppressed %d additional unhandled-payload warnings across %d payload shapes",
			w.suppressed, len(w.seen),
		),
		map[string]any{
			"suppressed_messages": w.suppressed,
			"unique_payloads":     len(w.seen),
		},
	)
}

// Keep the history blob and withhold receipts for an incomplete chunk.
func (a *App) handleHistorySync(ctx context.Context, opts SyncOptions, v *events.HistorySync, messagesStored, lastEvent *atomic.Int64, enqueueMedia func(string, string), limits ...*syncStorageLimits) bool {
	var unhandledWarnings historyUnhandledPayloadWarnings
	defer unhandledWarnings.flush(a)
	fields := map[string]any{"conversations": len(v.Data.Conversations)}
	detail := fmt.Sprintf("%d conversations", len(v.Data.Conversations))
	if v.Data.SyncType != nil {
		fields["sync_type"] = v.Data.GetSyncType().String()
		detail += ", type " + v.Data.GetSyncType().String()
	}
	if v.Data.ChunkOrder != nil {
		fields["chunk_order"] = v.Data.GetChunkOrder()
		detail += fmt.Sprintf(", chunk %d", v.Data.GetChunkOrder())
	}
	if v.Data.Progress != nil {
		fields["progress"] = v.Data.GetProgress()
		detail += fmt.Sprintf(", progress %d", v.Data.GetProgress())
	}
	a.emitOrPrint("history_sync", fields, "\nProcessing history sync (%s)...\n", detail)
	complete := a.storeHistoryCallLogRecords(ctx, v, lastEvent)
	for _, conv := range v.Data.Conversations {
		lastEvent.Store(nowUTC().UnixNano())
		chatID := strings.TrimSpace(conv.GetID())
		if chatID == "" {
			continue
		}
		ctx, err := a.historyAliasContext(ctx, chatID)
		if err != nil {
			a.emitWarning("history_alias_failed", fmt.Sprintf("warning: cannot verify history destination: %v", err), map[string]any{"chat_jid": chatID, "error": err.Error()})
			complete = false
			continue
		}
		conversationReady := true
		if err := a.storeHistoryMemberLabels(ctx, conv); err != nil {
			a.reportMemberLabelError(err, limits...)
			conversationReady = false
		}
		var pendingPolls []historyPollSideEffect
		privateAliases := make(map[string]bool)
		for _, m := range conv.Messages {
			lastEvent.Store(nowUTC().UnixNano())
			if m.Message == nil {
				continue
			}
			pm := wa.ParseHistoryMessage(chatID, m.Message)
			if pm.Housekeeping {
				conversationReady = a.handleHousekeeping(ctx, pm, limits...) && conversationReady
				continue
			}
			if pm.ID == "" || pm.Chat.IsEmpty() {
				continue
			}
			unwrapped := (&events.Message{RawMessage: m.Message.GetMessage()}).UnwrapRaw()
			protocol := unwrapped.Message.GetProtocolMessage()
			if !pm.FromMe && (scheduledEnvelope(unwrapped.Message) || (protocol.GetKey() != nil &&
				(protocol.GetType() == waE2E.ProtocolMessage_REVOKE || protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE))) {
				evt, err := a.wa.ParseWebMessage(pm.Chat, m.Message)
				if err != nil {
					a.emitStoreFailed(pm.ID, chatID, err)
					conversationReady = false
					continue
				}
				if scheduledEnvelope(evt.Message) {
					conversationReady = a.receiveScheduled(ctx, opts, evt, nil, messagesStored, enqueueMedia, nil, true, limits...) && conversationReady
					continue
				}
				if handled, ok := a.cancelScheduled(ctx, evt); handled {
					conversationReady = conversationReady && ok
					continue
				}
			}
			if isSecretEdit(unwrapped.Message) {
				evt, err := a.wa.ParseWebMessage(pm.Chat, m.Message)
				if err != nil {
					a.emitWarning(
						"encrypted_edit_parse_failed",
						fmt.Sprintf("warning: failed to parse encrypted edit %s: %v", pm.ID, err),
						map[string]any{"message_id": pm.ID, "error": err.Error()},
					)
					continue
				}
				evt, ok := a.decryptSecretEdit(ctx, evt)
				if evt == nil {
					conversationReady = conversationReady && ok
					continue
				}
				pm = wa.ParseLiveMessage(evt)
			}
			if unwrapped.Message.GetEncCommentMessage() != nil {
				evt, err := a.wa.ParseWebMessage(pm.Chat, m.Message)
				if err != nil {
					pm.UnhandledPayload = "encCommentMessage:parse_failed"
				} else {
					// For outgoing group history with no explicit author, ParseWebMessage
					// supplies a phone JID but EncryptComment used the device LID.
					if pm.FromMe && m.Message.GetOriginalSelfAuthorUserJIDString() == "" {
						if lid, err := types.ParseJID(a.wa.LinkedLID()); err == nil && lid.Server == types.HiddenUserServer {
							evt.Info.Sender = lid.ToNonAD()
						}
					}
					// History can omit the group participant for our own messages.
					pm.SenderJID = evt.Info.Sender.String()
					conversationReady = a.decryptComment(ctx, &pm, evt) && conversationReady
				}
			}
			var pollEvt *events.Message
			if normalized, evt, ok := a.normalizeHistoryPollMessage(pm, m.Message); ok {
				pm = normalized
				pollEvt = evt
			}
			if pm.ReactionToID != "" && pm.ReactionEmoji == "" && unwrapped.Message.GetEncReactionMessage() != nil {
				evt, err := a.wa.ParseWebMessage(pm.Chat, m.Message)
				if err != nil {
					a.emitWarning(
						"encrypted_reaction_parse_failed",
						fmt.Sprintf("warning: failed to parse encrypted reaction message %s: %v", pm.ID, err),
						map[string]any{"message_id": pm.ID, "error": err.Error()},
					)
				} else {
					conversationReady = a.decryptEncryptedReaction(ctx, &pm, evt) && conversationReady
				}
			}
			a.validateHDParent(ctx, &pm)
			if err := a.storeParsedMessageForSync(ctx, pm, messageStoreOptions{skipOwnReadMark: true, historySync: true, privateAliases: privateAliases}, limits...); err == nil {
				unhandledWarnings.observe(a, pm)
				a.emitSyncProgress(messagesStored.Add(1))
				if pm.Poll != nil || pm.PollAdd != nil || pm.PollVote != nil {
					pendingPolls = append(pendingPolls, historyPollSideEffect{pm: pm, evt: pollEvt, hist: m.Message})
				}
			} else if ctx.Err() != nil {
				a.handleHistoryPollSideEffectsBatch(context.WithoutCancel(ctx), pendingPolls)
				return false
			} else {
				a.emitStoreFailed(pm.ID, pm.Chat.String(), err)
				conversationReady = false
			}
			if opts.DownloadMedia && pm.Media != nil && pm.ID != "" {
				enqueueMedia(canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat)), pm.ID)
			}
		}
		flushCtx := ctx
		if ctx.Err() != nil {
			flushCtx = context.WithoutCancel(ctx)
		}
		conversationReady = a.handleHistoryPollSideEffectsBatch(flushCtx, pendingPolls) && conversationReady
		// Don't apply a snapshot that counts rows an interrupted import
		// hasn't saved yet. Those rows could next arrive as live messages.
		if conversationReady && !a.storeHistoryUnreadCount(ctx, chatID, conv, opts.historySource, privateAliases) {
			conversationReady = false
		}
		complete = complete && conversationReady
	}
	if !a.eventsEnabled() {
		a.emitOrPrint("progress", map[string]any{"messages_synced": messagesStored.Load()}, "\rSynced %d messages...", messagesStored.Load())
	}
	return complete
}

func (a *App) storeHistoryCallLogRecords(ctx context.Context, v *events.HistorySync, lastEvent *atomic.Int64) bool {
	if v == nil || v.Data == nil {
		return false
	}
	complete := true
	identities := a.linkedIdentities()
	self := types.JID{}
	var alternateSelf []types.JID
	if len(identities) > 0 {
		self = identities[0]
		alternateSelf = identities[1:]
	}
	for _, record := range v.Data.GetCallLogRecords() {
		lastEvent.Store(nowUTC().UnixNano())
		call, ok := wa.ParseCallLogRecord(record, self, alternateSelf...)
		if !ok {
			continue
		}
		if err := a.storeParsedCallEvent(ctx, call, "", ""); err != nil {
			complete = false
			a.emitWarning(
				"history_call_log_store_failed",
				fmt.Sprintf("warning: failed to store history call log %s: %v", call.CallID, err),
				map[string]any{"call_id": call.CallID, "error": err.Error()},
			)
		}
	}
	return complete
}

func readableMessage(pm wa.ParsedMessage) bool {
	return pm.ID != "" && !pm.Chat.IsEmpty() && pm.Chat != types.StatusBroadcastJID &&
		pm.HasContent() && !pm.Revoked && pm.ReactionToID == "" && pm.ReactionEmoji == ""
}

func (a *App) shouldIncrementLiveUnread(ctx context.Context, pm wa.ParsedMessage) bool {
	if pm.FromMe || !readableMessage(pm) {
		return false
	}
	chat := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
	if chat == "" {
		return false
	}
	// This check also avoids queuing archive reconciliation for a duplicate.
	// On a miss or read error, the writer decides under its transaction lock.
	existing, err := a.messageDB(ctx).GetMessage(chat, pm.ID)
	if err == nil && existing.Edited && !pm.Edited {
		_, err = a.messageDB(ctx).ReceiptAnchorTimestamp(chat, pm.ID)
	}
	return err != nil || existing.IsUnreadPlaceholder()
}

func (a *App) storeHistoryUnreadCount(ctx context.Context, chatID string, conv *waHistorySync.Conversation, source *types.MessageInfo, privateAliases map[string]bool) bool {
	if conv == nil || (conv.UnreadCount == nil && conv.MarkedAsUnread == nil) {
		return true
	}
	chat, err := types.ParseJID(chatID)
	if err != nil || chat.IsEmpty() {
		return true
	}
	count := int(conv.GetUnreadCount())
	_, pinned := ctx.Value(historyAliasKey{}).(historyAlias)
	chat = a.canonicalStoreJID(ctx, chat)
	// A LID conversation was checked before storing any rows. For a
	// phone-only snapshot, check the author named by our saved reply.
	for author := range privateAliases {
		if pinned {
			break
		}
		verified, err := a.verifyPrivateAlias(ctx, chat, author)
		if err != nil {
			a.emitWarning("history_unread_alias_failed", fmt.Sprintf("warning: cannot verify history unread destination: %v", err), map[string]any{"chat_jid": chat.String(), "error": err.Error()})
			return false
		}
		if !verified {
			return true
		}
	}
	latest := conv.GetLastMsgTimestamp()
	var latestIDs []string
	for _, m := range conv.GetMessages() {
		msg := m.GetMessage()
		if ts := msg.GetMessageTimestamp(); ts > latest {
			latest, latestIDs = ts, latestIDs[:0]
		}
		if id := msg.GetKey().GetID(); id != "" && latest != 0 && msg.GetMessageTimestamp() == latest {
			latestIDs = append(latestIDs, id)
		}
	}
	var snapshotID string
	var snapshotTS int64
	if source != nil {
		snapshotID, snapshotTS = source.ID, source.Timestamp.Unix()
	}
	reported := conv.UnreadCount
	if reported == nil && !conv.GetMarkedAsUnread() {
		// With both fields absent we returned above. An explicit false clears the count.
		reported = new(uint32)
	}
	storeErr := a.db.ApplyHistoryUnread(canonicalJIDString(chat), reported, conv.GetMarkedAsUnread(), latest, snapshotID, snapshotTS, latestIDs...)
	if storeErr != nil {
		a.emitWarning(
			"history_unread_store_failed",
			fmt.Sprintf("warning: failed to store unread count for chat %s: %v", chat, storeErr),
			map[string]any{"chat_jid": chat.String(), "unread_count": count, "error": storeErr.Error()},
		)
	}
	return storeErr == nil
}

func (a *App) emitSyncProgress(total int64) {
	if total <= 0 || total%25 != 0 {
		return
	}
	a.emitOrPrint("progress", map[string]any{"messages_synced": total}, "\rSynced %d messages...", total)
}

func (a *App) storeParsedMessageForSync(ctx context.Context, pm wa.ParsedMessage, options messageStoreOptions, limits ...*syncStorageLimits) error {
	if len(limits) > 0 && limits[0] != nil {
		return limits[0].StoreParsedMessage(ctx, pm, options)
	}
	return a.storeParsedMessage(ctx, pm, options)
}

func (a *App) markSentByAIForSync(ctx context.Context, chat string, pm wa.ParsedMessage, limits ...*syncStorageLimits) error {
	mark := func() error { return a.messageDB(ctx).MarkSentByAI(chat, pm.ID, pm.SentByAI) }
	if len(limits) > 0 && limits[0] != nil {
		before := limits[0].opts
		before.MaxMessages = 0
		return limits[0].write(before, mark)
	}
	return mark()
}

func (a *App) decryptEncryptedReaction(ctx context.Context, pm *wa.ParsedMessage, msg *events.Message) bool {
	reaction, err := a.wa.DecryptReaction(ctx, msg)
	if err != nil {
		a.emitWarning(
			"encrypted_reaction_decrypt_failed",
			fmt.Sprintf("warning: failed to decrypt reaction message %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		if !errors.Is(err, whatsmeow.ErrOriginalMessageSecretNotFound) {
			return !secretLookupFailed(err)
		}
		// The persisted fallback is also the retry marker across restarts.
		// Don't hold a whole history chunk forever for a missing secret.
		chat := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
		prev, lookupErr := a.messageDB(ctx).GetMessage(chat, pm.ID)
		if lookupErr != nil || prev.ReactionToID != pm.ReactionToID {
			return false
		}
		pm.ReactionEmoji = prev.ReactionEmoji
		return true
	}
	if reaction == nil {
		return true
	}
	pm.ReactionEmoji = reaction.GetText()
	if pm.ReactionToID == "" {
		if key := reaction.GetKey(); key != nil {
			pm.ReactionToID = key.GetID()
		}
	}
	return true
}

// Failure events do not identify the exact retry path. Even typed unavailable
// messages can prompt a primary-device request, without guaranteeing recovery.
func undecryptableWarning(v *events.UndecryptableMessage) (recovery, warning string) {
	what := fmt.Sprintf("message %s in %s from %s", v.Info.ID, v.Info.Chat, v.Info.Sender)
	if v.UnavailableType != events.UnavailableTypeUnknown {
		return "requested_if_possible", fmt.Sprintf(
			"warning: %s was reported unavailable (%s); recovery depends on WhatsApp and a readable copy may not arrive",
			what, v.UnavailableType)
	}
	arrival := "decryption failed"
	if v.IsUnavailable {
		arrival = "nothing readable arrived"
	}
	return "requested_if_possible", fmt.Sprintf(
		"warning: could not read %s (%s, fail mode %s); a copy is asked back where the failure allows it, so the message can stay missing here",
		what, arrival, undecryptableFailMode(v.DecryptFailMode))
}

func undecryptableFailMode(mode events.DecryptFailMode) string {
	if mode == events.DecryptFailShow {
		return "show"
	}
	return string(mode)
}

// sendPresence sends a global presence update if the WhatsApp client is ready.
// Errors are logged as warnings but never stop sync.
func (a *App) sendPresence(ctx context.Context, presence types.Presence) {
	if a.wa == nil {
		return
	}
	if err := a.wa.SendPresence(ctx, presence); err != nil {
		a.emitWarning(
			"send_presence_failed",
			fmt.Sprintf("warning: failed to send %s presence: %v", presence, err),
			map[string]any{"presence": string(presence), "error": err.Error()},
		)
	}
}

// sendPresenceBounded sends a presence update with a 5-second timeout so a
// stalled WhatsApp write cannot hold the event handler dispatch lock or
// block shutdown from reaching the final unavailable cleanup send.
func (a *App) sendPresenceBounded(presence types.Presence) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.sendPresence(ctx, presence)
}
