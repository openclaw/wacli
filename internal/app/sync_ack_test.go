package app

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// A message is acked to WhatsApp only after it is stored. whatsmeow withholds the
// receipt when a success-status handler returns false, so the server can
// redeliver it.

type ackTestSetup struct {
	opts   SyncOptions
	limits func(a *App, cancel context.CancelFunc) *syncStorageLimits
	mediaQ *mediaQueue
}

func ackTestHandler(t *testing.T, setup ackTestSetup) (*App, *fakeWA, *bytes.Buffer, *syncStorageLimits) {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	var evbuf bytes.Buffer
	a.opts.Events = out.NewEventWriter(&evbuf, true)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var limits *syncStorageLimits
	if setup.limits != nil {
		limits = setup.limits(a, cancel)
	}
	var messagesStored, lastEvent atomic.Int64
	a.addSyncEventHandler(ctx, setup.opts, &messagesStored, &lastEvent,
		make(chan struct{}, 1), make(chan struct{}, 1), make(chan staleReconnectRequest, 1),
		func(string, string) {}, nil, limits, &syncPresence{}, setup.mediaQ)
	return a, f, &evbuf, limits
}

func ackTestChat() types.JID {
	return types.JID{User: "15551234567", Server: types.DefaultUserServer}
}

func ackTestMessage(id string) *events.Message {
	chat := ackTestChat()
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat},
			ID:            types.MessageID(id),
			Timestamp:     time.Date(2026, 10, 28, 4, 4, 54, 0, time.UTC),
			PushName:      "Alice",
		},
		Message: &waProto.Message{Conversation: proto.String("hello")},
	}
}

func ackTestHistoryNotification(t *testing.T, f *fakeWA, id string, msgIDs ...string) *events.Message {
	t.Helper()
	if len(msgIDs) > 0 {
		f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
			return historySyncWithTextMessages(ackTestChat(), time.Date(2026, 10, 28, 4, 0, 0, 0, time.UTC), msgIDs...).Data, nil
		}
	}
	syncType := waE2E.HistorySyncType_RECENT
	info := ackTestMessage(id).Info
	info.IsFromMe = true
	return &events.Message{
		Info: info,
		Message: &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{
			HistorySyncNotification: &waE2E.HistorySyncNotification{SyncType: &syncType}}},
	}
}

func messageCapLimits(max int64) func(*App, context.CancelFunc) *syncStorageLimits {
	return func(a *App, cancel context.CancelFunc) *syncStorageLimits {
		opts := SyncOptions{MaxMessages: max}
		return &syncStorageLimits{app: a, opts: opts, cancel: cancel}
	}
}

func TestSyncHandlerAcksAStoredMessage(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	if !f.emitForAck(ackTestMessage("m1")) {
		t.Fatal("stored message was refused; want ack")
	}
	if n, _ := a.db.CountMessages(); n != 1 {
		t.Fatalf("messages = %d, want 1", n)
	}
}

func TestSyncHandlerRefusesAckAndReportsWhenStoreFails(t *testing.T) {
	a, f, evbuf, _ := ackTestHandler(t, ackTestSetup{})
	_ = a.db.Close()
	if f.emitForAck(ackTestMessage("m2")) {
		t.Fatal("message acked although the store failed; it would be lost")
	}
	if !strings.Contains(evbuf.String(), `"event":"store_failed"`) || !strings.Contains(evbuf.String(), "m2") {
		t.Fatalf("no store_failed event naming the message: %s", evbuf.String())
	}
}

func TestSyncHandlerRefusesAckAndMarksPersistenceFailedWhenStoreFailsUncapped(t *testing.T) {
	a, f, _, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(0)})
	_ = a.db.Close()
	if f.emitForAck(ackTestMessage("m2")) {
		t.Fatal("message acked although the store failed; it would be lost")
	}
	if !limits.persistenceFailed.Load() {
		t.Fatal("a failed store must still keep the sync from recording freshness")
	}
}

func TestSyncHandlerDefersMessagesBeyondTheStorageCap(t *testing.T) {
	a, f, evbuf, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(1)})
	if !f.emitForAck(ackTestMessage("m1")) {
		t.Fatal("first message under the cap was refused")
	}
	if f.emitForAck(ackTestMessage("m2")) {
		t.Fatal("a message beyond the cap must stay pending")
	}
	if limits.Err() == nil {
		t.Fatal("cap was not reached")
	}
	if n, _ := a.db.CountMessages(); n != 1 {
		t.Fatalf("messages = %d, want 1", n)
	}
	if strings.Contains(evbuf.String(), `"event":"store_failed"`) {
		t.Fatalf("a deliberate cap drop is not a store failure: %s", evbuf.String())
	}
}

func TestSyncHandlerRefusesAckWhenTheStorageCapCannotBeChecked(t *testing.T) {
	a, f, _, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(10)})
	_ = a.db.Close()
	if f.emitForAck(ackTestMessage("m2")) {
		t.Fatal("message acked although the cap check failed; a failed check is not the user's cap")
	}
	if limits.Err() == nil {
		t.Fatal("cap check did not fail; the test does not exercise the check-failure path")
	}
}

func TestStandaloneDeliveryAppliesPhoneReadActions(t *testing.T) {
	a, f := newFakeSyncApp(t)
	msg := ackTestMessage("read")
	f.connectEvents = []any{msg, &events.MarkChatAsRead{
		JID: ackTestChat(), Timestamp: msg.Info.Timestamp.Add(time.Minute),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true)},
	}}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	f.emit(&events.MarkChatAsRead{JID: ackTestChat(), Timestamp: msg.Info.Timestamp.Add(2 * time.Minute),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestStandaloneDeliveryAppliesDeleteForMe(t *testing.T) {
	a, f := newFakeSyncApp(t)
	msg := ackTestMessage("deleted")
	f.connectEvents = []any{msg, &events.DeleteForMe{
		ChatJID: ackTestChat(), MessageID: msg.Info.ID, Timestamp: msg.Info.Timestamp.Add(time.Minute),
	}}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(msg) {
		t.Fatal("replay refused")
	}
	if row, err := a.db.GetMessage(ackTestChat().String(), msg.Info.ID); err != nil || !row.DeletedForMe {
		t.Fatalf("deleted=%v err=%v", row.DeletedForMe, err)
	}
}

func TestSyncHandlerMarkerOnlySnapshotDoesNotCountLateArrival(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "marker")
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp, "latest").Data
	data.Conversations[0].MarkedAsUnread = proto.Bool(true)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("snapshot refused")
	}
	requireUnread(t, a, ackTestChat(), true, 0)
	msg := ackTestMessage("late")
	msg.Info.Timestamp = notif.Info.Timestamp.Add(-time.Minute)
	if !f.emitForAck(msg) {
		t.Fatal("late message refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestStandaloneDeliveryAppliesPhoneReads(t *testing.T) {
	a, f := newFakeSyncApp(t)
	first, second := ackTestMessage("first"), ackTestMessage("second")
	second.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	f.connectEvents = []any{first, second, &events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"first"},
	}}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	f.emit(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat(), IsFromMe: true}, Type: types.ReceiptTypeRead, MessageIDs: []types.MessageID{"second"},
	})
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerDeferredHistoryPreservesPartialRead(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first, second := ackTestMessage("first"), ackTestMessage("second")
	second.Info.Timestamp = first.Info.Timestamp.Add(time.Second)
	if !f.emitForAck(first) || !f.emitForAck(second) {
		t.Fatal("live message refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), first.Info.Timestamp, []string{"first"}); err != nil {
		t.Fatal(err)
	}
	notif := ackTestHistoryNotification(t, f, "deferred")
	notif.Info.Timestamp = second.Info.Timestamp.Add(time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), first.Info.Timestamp, "first", "second").Data
	data.Conversations[0].UnreadCount = proto.Uint32(2)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("deferred history refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerHistoryMissingPollSecretIsBounded(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("poll")
	msg.Message = &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
		Name: proto.String("Choice?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("A")}, {OptionName: proto.String("B")}},
	}}
	if !f.emitForAck(msg) {
		t.Fatal("poll refused")
	}
	notif := ackTestHistoryNotification(t, f, "history")
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "vote").Data
	data.Conversations[0].Messages[0].Message.Message = pollVotePayload(ackTestChat(), "poll")
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	f.decryptPollVoteFunc = func(*events.Message) (*waE2E.PollVoteMessage, error) {
		return nil, whatsmeow.ErrOriginalMessageSecretNotFound
	}
	if f.emitForAck(notif) || !f.emitForAck(notif) || len(f.historyReceipts) != 1 {
		t.Fatal("expected a single retry for a missing history poll secret")
	}
	if _, err := a.db.GetMessage(ackTestChat().String(), "vote"); err != nil {
		t.Fatal(err)
	}
	f.decryptPollVoteFunc = func(*events.Message) (*waE2E.PollVoteMessage, error) {
		return nil, fmt.Errorf("failed to get original message secret key: %w", sql.ErrConnDone)
	}
	if f.emitForAck(notif) {
		t.Fatal("database error confirmed on replay")
	}
}

func TestStandaloneDeliveryDefersPrimaryRecovery(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	evt := &events.UndecryptableMessage{Info: ackTestMessage("pending").Info}
	if f.emitForAck(evt) {
		t.Fatal("standalone command allowed inline primary recovery")
	}
	if _, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond, AfterConnect: func(ctx context.Context) error {
		if !f.emitForAck(evt) {
			t.Fatal("sync refused primary recovery")
		}
		f.emit(&events.OfflineSyncCompleted{})
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestFirstSeenEditUnreadUntilOriginal(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	original := ackTestMessage("target")
	edit := ackTestMessage("edit")
	edit.Info.Timestamp = original.Info.Timestamp.Add(time.Minute)
	edit.Message = secretEditEnvelope(ackTestChat(), "target")
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("updated"), nil }
	if !f.emitForAck(edit) || !f.emitForAck(edit) {
		t.Fatal("edit refused")
	}
	requireUnread(t, a, ackTestChat(), true, 0)
	if !f.emitForAck(original) || !f.emitForAck(original) {
		t.Fatal("original refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerEditDoesNotResolveMissingReadAnchor(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("target")
	later := ackTestMessage("later")
	later.Info.Timestamp = msg.Info.Timestamp.Add(time.Minute)
	edit := ackTestMessage("edit")
	edit.Info.Timestamp = msg.Info.Timestamp.Add(2 * time.Minute)
	edit.Message = secretEditEnvelope(ackTestChat(), "target")
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("updated"), nil }
	if !f.emitForAck(&events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"target"}, Timestamp: msg.Info.Timestamp.Add(time.Second)}) ||
		!f.emitForAck(later) || !f.emitForAck(edit) || !f.emitForAck(msg) {
		t.Fatal("receipt, edit or original refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerReadAfterEditWaitsForOriginal(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("target")
	later := ackTestMessage("later")
	later.Info.Timestamp = msg.Info.Timestamp.Add(time.Minute)
	edit := ackTestMessage("edit")
	edit.Info.Timestamp = msg.Info.Timestamp.Add(2 * time.Minute)
	edit.Message = secretEditEnvelope(ackTestChat(), "target")
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("updated"), nil }
	if !f.emitForAck(edit) || !f.emitForAck(&events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"target"}, Timestamp: msg.Info.Timestamp.Add(time.Second)}) ||
		!f.emitForAck(later) || !f.emitForAck(msg) {
		t.Fatal("receipt, edit or original refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerReceiptWithPartiallyKnownMessages(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first := ackTestMessage("known")
	next := ackTestMessage("pending")
	next.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	middle := ackTestMessage("middle")
	middle.Info.Timestamp = first.Info.Timestamp.Add(30 * time.Second)
	if !f.emitForAck(first) || !f.emitForAck(middle) || !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"known", "pending"}, Timestamp: next.Info.Timestamp.Add(time.Minute),
	}) || !f.emitForAck(next) {
		t.Fatal("receipt or redelivery refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerHistoryResolvesOutgoingReadAnchor(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	older := ackTestMessage("before")
	if !f.emitForAck(older) {
		t.Fatal("incoming message refused")
	}
	notif := ackTestHistoryNotification(t, f, "history")
	notif.Info.Timestamp = older.Info.Timestamp.Add(time.Hour)
	anchorAt := older.Info.Timestamp.Add(time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), anchorAt, "reply").Data
	data.Conversations[0].Messages[0].Message.Key.FromMe = proto.Bool(true)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if err := a.db.ClearChatUnreadThroughAt(ackTestChat().String(), anchorAt, []string{"reply"}, true, notif.Info.Timestamp); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(notif) {
		t.Fatal("history refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerHistoryResolvesPendingRead(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "history", "anchor")
	if !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"anchor"}, Timestamp: notif.Info.Timestamp,
	}) || !f.emitForAck(notif) {
		t.Fatal("read or history refused")
	}
	older := ackTestMessage("earlier")
	older.Info.Timestamp = older.Info.Timestamp.Add(-time.Hour)
	if !f.emitForAck(older) {
		t.Fatal("older message refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerMissingAnchorBeyondLocalRead(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first, next := ackTestMessage("first"), ackTestMessage("pending")
	first.Info.Timestamp = time.Now().Add(-time.Hour)
	next.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	if !f.emitForAck(first) {
		t.Fatal("first message refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), first.Info.Timestamp, []string{"first"}); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"pending"}, Timestamp: next.Info.Timestamp.Add(time.Minute),
	}) || !f.emitForAck(next) {
		t.Fatal("receipt or redelivery refused")
	}
	middle := ackTestMessage("middle")
	middle.Info.Timestamp = first.Info.Timestamp.Add(30 * time.Second)
	if !f.emitForAck(middle) {
		t.Fatal("intermediate message refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerMissingAnchorPreservesAlreadyStoredNewerMessage(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	later := ackTestMessage("later")
	earlier := ackTestMessage("earlier")
	earlier.Info.Timestamp = later.Info.Timestamp.Add(-time.Minute)
	if !f.emitForAck(later) || !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"earlier"}, Timestamp: later.Info.Timestamp.Add(time.Minute),
	}) {
		t.Fatal("receipt refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	if !f.emitForAck(earlier) {
		t.Fatal("anchor refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerPhoneReadCoversRecoveredComment(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	comment := ackTestMessage("comment")
	comment.Info.Chat = types.NewJID("456", types.GroupServer)
	comment.Info.IsGroup = true
	comment.Message = &waE2E.Message{EncCommentMessage: &waE2E.EncCommentMessage{
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String("root")}, EncIV: make([]byte, 12),
	}}
	f.decryptCommentFunc = func(*events.Message) (*waE2E.Message, error) {
		return nil, whatsmeow.ErrOriginalMessageSecretNotFound
	}
	if f.emitForAck(comment) || !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: comment.Info.Chat}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"comment"}, Timestamp: comment.Info.Timestamp.Add(time.Minute),
	}) {
		t.Fatal("unexpected comment or receipt result")
	}
	f.decryptCommentFunc = func(*events.Message) (*waE2E.Message, error) {
		return &waE2E.Message{Conversation: proto.String("recovered")}, nil
	}
	if !f.emitForAck(comment) {
		t.Fatal("recovered comment refused")
	}
	requireUnread(t, a, comment.Info.Chat, false, 0)
}

func TestSyncHandlerTimestampOnlyReceiptCoversOlderRedelivery(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("deferred")
	if !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		Timestamp: msg.Info.Timestamp.Add(time.Minute),
	}) || !f.emitForAck(msg) {
		t.Fatal("receipt or redelivery refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerDeferredCommentDoesNotDoubleCountSnapshot(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("comment")
	msg.Info.Chat = types.NewJID("456", types.GroupServer)
	msg.Info.IsGroup = true
	msg.Message = &waE2E.Message{EncCommentMessage: &waE2E.EncCommentMessage{
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String("root")}, EncIV: make([]byte, 12),
	}}
	notif := ackTestHistoryNotification(t, f, "snapshot")
	data := historySyncWithTextMessages(msg.Info.Chat, msg.Info.Timestamp, "comment").Data
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	data.Conversations[0].Messages[0].Message.Message = msg.Message
	data.Conversations[0].Messages[0].Message.Participant = proto.String(msg.Info.Sender.String())
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	f.decryptCommentFunc = func(*events.Message) (*waE2E.Message, error) {
		return nil, whatsmeow.ErrOriginalMessageSecretNotFound
	}
	if f.emitForAck(notif) {
		t.Fatal("incomplete comment acknowledged")
	}
	f.decryptCommentFunc = func(*events.Message) (*waE2E.Message, error) {
		return &waE2E.Message{Conversation: proto.String("now readable")}, nil
	}
	if !f.emitForAck(msg) || !f.emitForAck(notif) {
		t.Fatal("recovery refused")
	}
	requireUnread(t, a, msg.Info.Chat, true, 1)
}

func TestSyncHandlerPendingReadPreservesSameSecondArrival(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	anchor, other := ackTestMessage("anchor"), ackTestMessage("other")
	receipt := &events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"anchor"}, Timestamp: anchor.Info.Timestamp.Add(time.Minute)}
	if !f.emitForAck(receipt) || !f.emitForAck(other) || !f.emitForAck(anchor) {
		t.Fatal("receipt or redelivery refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	if !f.emitForAck(receipt) {
		t.Fatal("replayed receipt refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	rows, err := a.db.ReadReceiptCandidates(ackTestChat().String(), 1)
	if err != nil || len(rows) != 1 || rows[0].MsgID != "other" {
		t.Fatalf("remaining receipt candidates: %v, %v", rows, err)
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), other.Info.Timestamp, []string{"other"}); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerMissingEditSecretIsBounded(t *testing.T) {
	for _, recoverSecret := range []bool{false, true} {
		a, f, _, _ := ackTestHandler(t, ackTestSetup{})
		msg := ackTestMessage("edit")
		msg.Message = secretEditEnvelope(ackTestChat(), "target")
		if !f.emitForAck(ackTestMessage("target")) {
			t.Fatal("target refused")
		}
		f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) {
			return nil, whatsmeow.ErrOriginalMessageSecretNotFound
		}
		if f.emitForAck(msg) {
			t.Fatal("first missing secret confirmed")
		}
		if recoverSecret {
			f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("fixed"), nil }
		}
		if !f.emitForAck(msg) {
			t.Fatal("edit did not resolve on redelivery")
		}
		if row, err := a.db.GetMessage(ackTestChat().String(), "target"); err != nil || row.Edited != recoverSecret {
			t.Fatalf("edited=%v err=%v", row.Edited, err)
		}
	}
}

func TestSyncHandlerReadBeforeFirstLocalMessage(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	older := ackTestMessage("missing")
	if !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"missing"}, Timestamp: older.Info.Timestamp.Add(time.Minute),
	}) || !f.emitForAck(older) {
		t.Fatal("read or replay refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	// Sent after the named message, before the read receipt itself.
	later := ackTestMessage("uncovered")
	later.Info.Timestamp = older.Info.Timestamp.Add(30 * time.Second)
	if !f.emitForAck(later) {
		t.Fatal("later message refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerBoundsUnavailableLivePoll(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	vote := livePollVote(ackTestChat(), ackTestChat(), time.Now(), "missing", "vote")
	if f.emitForAck(vote) || !f.emitForAck(vote) {
		t.Fatal("expected one replay for an unavailable poll")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 1 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSyncHandlerSecretStoreFailures(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	fault := func(*events.Message) (*waE2E.Message, error) {
		return nil, fmt.Errorf("failed to get original message secret key: %w", sql.ErrConnDone)
	}
	f.decryptCommentFunc, f.decryptSecretFunc = fault, fault
	comment := ackTestMessage("comment")
	comment.Info.Chat = types.NewJID("456", types.GroupServer)
	comment.Info.IsGroup = true
	comment.Info.IsFromMe = true
	comment.Message = &waE2E.Message{EncCommentMessage: &waE2E.EncCommentMessage{
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String("root")}, EncIV: make([]byte, 12),
	}}
	edit := ackTestMessage("edit")
	edit.Message = secretEditEnvelope(ackTestChat(), "target")
	if f.emitForAck(comment) || f.emitForAck(comment) || f.emitForAck(edit) {
		t.Fatal("database error confirmed")
	}
	f.decryptCommentFunc = func(*events.Message) (*waE2E.Message, error) {
		return &waE2E.Message{Conversation: proto.String("recovered")}, nil
	}
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("fixed"), nil }
	if !f.emitForAck(comment) || !f.emitForAck(edit) {
		t.Fatal("replay rejected")
	}
	if row, err := a.db.GetMessage(comment.Info.Chat.String(), "comment"); err != nil || row.Text != "recovered" {
		t.Fatalf("comment=%q err=%v", row.Text, err)
	}
	if row, err := a.db.GetMessage(ackTestChat().String(), "target"); err != nil || row.Text != "fixed" {
		t.Fatalf("edit=%q err=%v", row.Text, err)
	}
}

func TestSyncHandlerZeroUnreadSnapshotCoversOlderRedelivery(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "read")
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp, "anchor").Data
	data.Conversations[0].UnreadCount = proto.Uint32(0)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	earlier := ackTestMessage("earlier")
	earlier.Info.Timestamp = notif.Info.Timestamp.Add(-time.Minute)
	if !f.emitForAck(notif) || !f.emitForAck(earlier) {
		t.Fatal("snapshot or replay refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	later := ackTestMessage("later")
	later.Info.Timestamp = notif.Info.Timestamp.Add(time.Minute)
	if !f.emitForAck(later) {
		t.Fatal("later arrival refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerRetriesMissingReactionSecretOnce(t *testing.T) {
	for _, history := range []bool{false, true} {
		for _, recoverSecret := range []bool{false, true} {
			t.Run(fmt.Sprintf("history=%v/recovered=%v", history, recoverSecret), func(t *testing.T) {
				a, f, output, _ := ackTestHandler(t, ackTestSetup{})
				msg := ackTestMessage("reaction")
				msg.Message = &waE2E.Message{EncReactionMessage: &waE2E.EncReactionMessage{
					TargetMessageKey: &waCommon.MessageKey{ID: proto.String("target")},
				}}
				if history {
					data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "reaction").Data
					data.Conversations[0].Messages[0].Message.Message = msg.Message
					msg = ackTestHistoryNotification(t, f, "history")
					f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
				}
				f.decryptReactionErr = fmt.Errorf("failed to decrypt reaction: %w", whatsmeow.ErrOriginalMessageSecretNotFound)
				if f.emitForAck(msg) || len(f.historyReceipts) != 0 || len(f.deleteHistoryCalls) != 0 {
					t.Fatal("first missing secret confirmed")
				}
				if !strings.Contains(output.String(), "encrypted_reaction_decrypt_failed") {
					t.Fatal("missing reaction warning")
				}
				want := ""
				if recoverSecret {
					want = "👍"
					f.decryptReactionErr = nil
					f.decryptedReaction = &waE2E.ReactionMessage{Text: proto.String(want)}
				}
				if !f.emitForAck(msg) || (history && len(f.historyReceipts) != 1) {
					t.Fatal("did not resolve on redelivery")
				}
				row, err := a.db.GetMessage(ackTestChat().String(), "reaction")
				if err != nil || row.ReactionToID != "target" || row.ReactionEmoji != want {
					t.Fatalf("reaction=%+v err=%v", row, err)
				}
				if n, err := a.db.CountMessages(); err != nil || n != 1 {
					t.Fatalf("rows=%d err=%v", n, err)
				}
			})
		}
	}
}

func TestSyncHandlerRefusesAckWhenItPanicsOnAMessage(t *testing.T) {
	_, f, _, _ := ackTestHandler(t, ackTestSetup{})
	f.decryptReactionPanic = "boom"
	evt := ackTestMessage("m3")
	evt.Message = &waProto.Message{EncReactionMessage: &waProto.EncReactionMessage{
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String("m1")}}}
	if f.emitForAck(evt) {
		t.Fatal("a message whose handler panicked was acked; it would be lost")
	}
	if !f.emitForAck(&events.Receipt{}) {
		t.Fatal("after a panic, unrelated events must still be acked")
	}
}

func TestSyncHandlerRefusesAMessageWhileShuttingDown(t *testing.T) {
	q := newMediaQueue(1)
	q.accepting = false
	a, f, _, _ := ackTestHandler(t, ackTestSetup{mediaQ: q})
	if f.emitForAck(ackTestMessage("m5")) {
		t.Fatal("a message that arrived during shutdown was acked although it was not stored")
	}
	if n, _ := a.db.CountMessages(); n != 0 {
		t.Fatalf("messages = %d, want 0", n)
	}
	if !f.emitForAck(&events.Receipt{}) {
		t.Fatal("non-message events during shutdown must still be acked")
	}
}

func TestSyncHandlerKeepsAHistoryChunkWhoseStoreFailed(t *testing.T) {
	a, f, evbuf, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "n1", "h1", "h2")
	db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_history BEFORE INSERT ON messages WHEN new.msg_id='h1' BEGIN SELECT RAISE(ABORT,'failed history insert'); END"); err != nil {
		t.Fatal(err)
	}
	if f.emitForAck(notif) {
		t.Fatal("history notification acked although its messages were not stored")
	}
	if len(f.historyReceipts) != 0 || len(f.deleteHistoryCalls) != 0 {
		t.Fatal("history blob deleted from the server although its messages were not stored")
	}
	if !strings.Contains(evbuf.String(), `"event":"store_failed"`) || !strings.Contains(evbuf.String(), "h1") {
		t.Fatalf("no store_failed event naming the history message: %s", evbuf.String())
	}
}

func TestSyncHandlerAcksAndDeletesAStoredHistoryChunk(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "n2", "h1", "h2")
	if !f.emitForAck(notif) {
		t.Fatal("stored history chunk was refused")
	}
	if n, _ := a.db.CountMessages(); n != 2 {
		t.Fatalf("messages = %d, want 2", n)
	}
	if len(f.historyReceipts) != 1 || f.historyReceipts[0] != "n2" {
		t.Fatalf("history receipts=%v", f.historyReceipts)
	}
	if len(f.deleteHistoryCalls) != 1 {
		t.Fatalf("delete calls = %d, want 1", len(f.deleteHistoryCalls))
	}
}

func TestSyncHandlerIgnoresForeignHistoryNotification(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "foreign")
	notif.Info.IsFromMe = false
	notif.Message.Conversation = proto.String("visible")
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
		t.Fatal("downloaded history from another sender")
		return nil, nil
	}
	if !f.emitForAck(notif) || len(f.historyReceipts) != 0 || len(f.deleteHistoryCalls) != 0 {
		t.Fatal("unexpected history handling")
	}
	if row, err := a.db.GetMessage(ackTestChat().String(), "foreign"); err != nil || row.Text != "visible" {
		t.Fatalf("mixed message text=%q err=%v", row.Text, err)
	}
}

func TestSyncHandlerDeferredHistoryIncludesNewerUnread(t *testing.T) {
	for _, read := range []bool{false, true} {
		a, f, _, _ := ackTestHandler(t, ackTestSetup{})
		if !f.emitForAck(ackTestMessage("new")) {
			t.Fatal("live message refused")
		}
		notif := ackTestHistoryNotification(t, f, "deferred")
		liveAt := notif.Info.Timestamp
		notif.Info.Timestamp = liveAt.Add(time.Minute)
		data := historySyncWithTextMessages(ackTestChat(), liveAt.Add(-time.Hour), "old").Data
		data.Conversations[0].UnreadCount = proto.Uint32(1)
		f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
		if read {
			if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), liveAt, []string{"new"}); err != nil {
				t.Fatal(err)
			}
		}
		if !f.emitForAck(notif) || !f.emitForAck(notif) {
			t.Fatal("history refused")
		}
		if read {
			requireUnread(t, a, ackTestChat(), false, 0)
		} else {
			requireUnread(t, a, ackTestChat(), true, 2)
		}
	}
}

func TestSyncHandlerReportsStoredBackfillEvenIfReceiptFails(t *testing.T) {
	var completed int
	var client *fakeWA
	a, f, _, _ := ackTestHandler(t, ackTestSetup{opts: SyncOptions{afterHistorySync: func(*events.HistorySync) {
		if len(client.historyReceipts) != 0 {
			t.Error("backfill completion waited for the receipt write")
		}
		completed++
	}}})
	client = f
	notif := ackTestHistoryNotification(t, f, "response")
	historySyncNotificationFromMessage(notif).SyncType = waE2E.HistorySyncType_ON_DEMAND.Enum()
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp, "page").Data
	data.SyncType = waHistorySync.HistorySync_ON_DEMAND.Enum()
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	f.historyReceiptErr = fmt.Errorf("synthetic disconnect")
	if f.emitForAck(notif) || completed != 1 || len(f.deleteHistoryCalls) != 0 {
		t.Fatal("expected local completion without network confirmation")
	}
	if _, err := a.db.GetMessage(ackTestChat().String(), "page"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncHandlerStoresLateOnDemandHistory(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "late")
	historySyncNotificationFromMessage(notif).SyncType = waE2E.HistorySyncType_ON_DEMAND.Enum()
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp, "delayed").Data
	// On-demand pages can include votes for polls outside the page.
	data.SyncType = waHistorySync.HistorySync_ON_DEMAND.Enum()
	data.Conversations[0].Messages[0].Message.Message = pollVotePayload(ackTestChat(), "earlier-poll")
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) || len(f.historyReceipts) != 1 || len(f.deleteHistoryCalls) != 0 {
		t.Fatal("sync did not handle the late backfill reply")
	}
	if _, err := a.db.GetMessage(ackTestChat().String(), "delayed"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncHandlerHistoryReplayPreservesLocalUnread(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "retry")
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp.Add(-time.Hour), "old").Data
	data.Conversations[0].UnreadCount = proto.Uint32(0)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) || !f.emitForAck(ackTestMessage("new")) || !f.emitForAck(notif) {
		t.Fatal("failed to store replay")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerOfflineOwnReplyThenPhoneMarker(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	reply := ackTestMessage("offline-reply")
	reply.Info.IsFromMe = true
	reply.Info.Timestamp = time.Now().Add(-time.Hour)
	if !f.emitForAck(reply) {
		t.Fatal("reply refused")
	}
	if err := a.db.MarkChatUnreadAt(ackTestChat().String(), reply.Info.Timestamp.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), true, 0)
	if !f.emitForAck(reply) {
		t.Fatal("duplicate refused")
	}
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestStandaloneDeliveryGroupPollUsesAddressingMode(t *testing.T) {
	a, f := newFakeSyncApp(t)
	lid := types.NewJID("789", types.HiddenUserServer)
	f.lids[lid] = ackTestChat()
	group := types.NewJID("456", types.GroupServer)
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []types.AddressingMode{types.AddressingModeLID, types.AddressingModePN} {
		msg := ackTestMessage("poll-" + string(mode))
		msg.Info.Chat, msg.Info.IsGroup, msg.Info.IsFromMe, msg.Info.AddressingMode = group, true, true, mode
		msg.Message = &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
			Name: proto.String("Choice?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("A")}, {OptionName: proto.String("B")}},
		}}
		if !f.emitForAck(msg) {
			t.Fatal("poll refused")
		}
		want := ackTestChat()
		if mode == types.AddressingModeLID {
			want = lid
		}
		poll, err := a.db.GetPoll(group.String(), msg.Info.ID)
		if err != nil || poll.SenderJID != want.String() || f.groupInfoCalls != 0 {
			t.Fatalf("mode=%s sender=%s group lookups=%d err=%v", mode, poll.SenderJID, f.groupInfoCalls, err)
		}
	}
}

func TestSyncHandlerPartialReadWithinHistorySnapshot(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "snapshot")
	notif.Info.Timestamp = time.Now().Add(-time.Hour).Truncate(time.Second)
	first := notif.Info.Timestamp.Add(-time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), first, "B", "C", "D").Data
	data.Conversations[0].UnreadCount = proto.Uint32(3)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("snapshot refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), first, []string{"B"}); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), true, 2)
	f.emit(&events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"C"}, Timestamp: notif.Info.Timestamp.Add(time.Minute)})
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerDeferredHistoryImportsUnreadSuffix(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("A")
	msg.Info.Timestamp = time.Now().Add(-time.Hour)
	if !f.emitForAck(msg) {
		t.Fatal("live message refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), msg.Info.Timestamp, []string{"A"}); err != nil {
		t.Fatal(err)
	}
	notif := ackTestHistoryNotification(t, f, "deferred")
	notif.Info.Timestamp = msg.Info.Timestamp.Add(time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "A", "B").Data
	data.Conversations[0].UnreadCount = proto.Uint32(2)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) || !f.emitForAck(notif) {
		t.Fatal("history refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestDeferredHistoryLiveAtBoundary(t *testing.T) {
	for _, marker := range []bool{false, true} {
		a, f, _, _ := ackTestHandler(t, ackTestSetup{})
		m := ackTestMessage("live")
		if !f.emitForAck(m) {
			t.Fatal("live message refused")
		}
		at := m.Info.Timestamp
		if marker {
			at = at.Add(time.Minute)
		}
		data := historySyncWithTextMessages(ackTestChat(), at, "covered").Data
		data.Conversations[0].UnreadCount = proto.Uint32(0)
		data.Conversations[0].MarkedAsUnread = proto.Bool(marker)
		f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
		notification := ackTestHistoryNotification(t, f, "deferred")
		if !f.emitForAck(notification) || !f.emitForAck(notification) {
			t.Fatal("snapshot refused")
		}
		requireUnread(t, a, ackTestChat(), true, 1)
	}
}

func TestStandaloneArchiveWriterBusy(t *testing.T) {
	a, f := newFakeSyncApp(t)
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ROLLBACK")
	start := time.Now()
	f.emit(&events.Archive{JID: ackTestChat(), Timestamp: time.Now(), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("standalone archive waited %s for busy writer", elapsed)
	}
}

func TestStandaloneArchiveBeforeMessage(t *testing.T) {
	a, f := newFakeSyncApp(t)
	m := ackTestMessage("inbound")
	base := m.Info.Timestamp.Add(-time.Minute)
	if err := a.db.SetChatArchiveSetting(true, base); err != nil {
		t.Fatal(err)
	}
	if err := a.db.UpsertChat(m.Info.Chat.String(), "dm", "fixture", base); err != nil {
		t.Fatal(err)
	}
	f.connectEvents = []any{
		&events.Archive{JID: m.Info.Chat, Timestamp: base.Add(time.Second), Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}},
		&events.UnarchiveChatsSetting{Timestamp: base.Add(2 * time.Second), Action: &waSyncAction.UnarchiveChatsSetting{UnarchiveChats: proto.Bool(false)}},
		m,
	}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	if c, err := a.db.GetChat(m.Info.Chat.String()); err != nil || !c.Archived {
		t.Fatalf("expected archived chat: %v %v", c.Archived, err)
	}
}

func TestPhoneReadAfterSameSecondMarker(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	m := ackTestMessage("anchor")
	f.emit(m)
	for i, read := range []bool{true, false, true} {
		f.emit(&events.MarkChatAsRead{JID: m.Info.Chat, Timestamp: m.Info.Timestamp.Add(time.Duration(i+1) * time.Millisecond),
			Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(read),
				MessageRange: &waSyncAction.SyncActionMessageRange{
					LastMessageTimestamp: proto.Int64(m.Info.Timestamp.Unix()),
					Messages:             []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("anchor")}}},
				}}})
		requireUnread(t, a, m.Info.Chat, !read, 0)
	}
}

func TestSameSecondUnreadAfterNamedReceipt(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("read")
	at := msg.Info.Timestamp.Add(time.Second)
	receipt := &events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"read"}, Timestamp: at}
	f.emit(msg)
	f.emit(receipt)
	if err := a.db.MarkChatUnreadAt(ackTestChat().String(), at); err != nil {
		t.Fatal(err)
	}
	f.emit(receipt)
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestDeferredHistorySameSecondReadPosition(t *testing.T) {
	for _, pending := range []bool{false, true} {
		a, f, _, _ := ackTestHandler(t, ackTestSetup{})
		first := ackTestMessage("first")
		if !pending && !f.emitForAck(first) {
			t.Fatal("live message refused")
		}
		notif := ackTestHistoryNotification(t, f, "deferred")
		notif.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
		read := func(id string) {
			t.Helper()
			if err := a.db.ClearChatUnreadThroughAt(ackTestChat().String(), first.Info.Timestamp, []string{id}, true, notif.Info.Timestamp.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		read("first")
		data := historySyncWithTextMessages(ackTestChat(), first.Info.Timestamp, "first", "second").Data
		conv := data.Conversations[0]
		conv.Messages[1].Message.MessageTimestamp = conv.Messages[0].Message.MessageTimestamp
		conv.UnreadCount = proto.Uint32(2)
		f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
		if !f.emitForAck(notif) || !f.emitForAck(notif) {
			t.Fatal("history refused")
		}
		requireUnread(t, a, ackTestChat(), true, 1)
		read("second")
		read("first")
		notif.Info.ID = "another"
		if !f.emitForAck(notif) {
			t.Fatal("second snapshot refused")
		}
		requireUnread(t, a, ackTestChat(), false, 0)
	}
}

func TestDeferredHistoryExplicitReadWithoutCount(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("existing")
	if !f.emitForAck(msg) {
		t.Fatal("incoming message refused")
	}
	notif := ackTestHistoryNotification(t, f, "read")
	notif.Info.Timestamp = msg.Info.Timestamp.Add(time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, msg.Info.ID).Data
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("snapshot without read state refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	data.Conversations[0].MarkedAsUnread = proto.Bool(false)
	if !f.emitForAck(notif) {
		t.Fatal("explicit read refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestDeferredHistoryAfterManualUnread(t *testing.T) {
	for _, count := range []uint32{0, 2} {
		a, f, _, _ := ackTestHandler(t, ackTestSetup{})
		notif := ackTestHistoryNotification(t, f, "deferred")
		if err := a.db.MarkChatUnreadAt(ackTestChat().String(), notif.Info.Timestamp.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp.Add(-time.Minute), "first", "second").Data
		data.Conversations[0].UnreadCount = proto.Uint32(count)
		f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
		if !f.emitForAck(notif) || !f.emitForAck(notif) {
			t.Fatal("history refused")
		}
		requireUnread(t, a, ackTestChat(), true, int(count))
		if err := a.db.ClearChatUnreadThroughAt(ackTestChat().String(), notif.Info.Timestamp.Add(-59*time.Second), []string{"second"}, true, notif.Info.Timestamp.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		requireUnread(t, a, ackTestChat(), true, 0)
		notif.Info.ID = "fresh"
		notif.Info.Timestamp = notif.Info.Timestamp.Add(time.Hour)
		data.Conversations[0].UnreadCount = proto.Uint32(0)
		if !f.emitForAck(notif) {
			t.Fatal("newer snapshot refused")
		}
		requireUnread(t, a, ackTestChat(), false, 0)
	}
}

func TestPhoneReadBeforeDeletedOriginal(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("unread")
	if !f.emitForAck(msg) {
		t.Fatal("live message refused")
	}
	chat := ackTestChat().String()
	if err := a.db.MarkMessageDeletedForMe(chat, "gone", chat, false, msg.Info.Timestamp.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.emit(&events.MarkChatAsRead{JID: ackTestChat(), Timestamp: msg.Info.Timestamp.Add(time.Second),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true),
			MessageRange: &waSyncAction.SyncActionMessageRange{
				LastMessageTimestamp: proto.Int64(msg.Info.Timestamp.Add(-time.Second).Unix()),
				Messages:             []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("gone")}}},
			}}})
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerPhoneActionUsesStoredAnchorTime(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("known")
	if !f.emitForAck(msg) {
		t.Fatal("live message refused")
	}
	f.emit(&events.MarkChatAsRead{JID: ackTestChat(), Timestamp: msg.Info.Timestamp.Add(time.Minute),
		Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(true),
			MessageRange: &waSyncAction.SyncActionMessageRange{
				LastMessageTimestamp: proto.Int64(msg.Info.Timestamp.Add(time.Second).Unix()),
				Messages:             []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("known")}}},
			}}})
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerOfflineReadExtendsLaterPartialRead(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first, second := ackTestMessage("A"), ackTestMessage("B")
	first.Info.Timestamp = time.Now().Add(-time.Hour)
	second.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	if !f.emitForAck(first) || !f.emitForAck(second) {
		t.Fatal("incoming message refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), first.Info.Timestamp, []string{"A"}); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	if !f.emitForAck(&events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()},
		Type: types.ReceiptTypeReadSelf, MessageIDs: []types.MessageID{"B"}, Timestamp: second.Info.Timestamp.Add(time.Minute)}) {
		t.Fatal("receipt refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestStandaloneDeliveryPreservesLaterUnreadMarker(t *testing.T) {
	a, f := newFakeSyncApp(t)
	msg := ackTestMessage("read")
	msg.Info.Timestamp = time.Now().Add(-time.Hour)
	if err := a.db.SetChatUnread(ackTestChat().String(), true); err != nil {
		t.Fatal(err)
	}
	f.connectEvents = []any{&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{msg.Info.ID}, Timestamp: msg.Info.Timestamp.Add(time.Minute),
	}}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestSyncHandlerPartialHistoryThenLiveCopy(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TRIGGER reject_copy BEFORE INSERT ON messages WHEN new.msg_id='live' BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END"); err != nil {
		t.Fatal(err)
	}
	msg := ackTestMessage("live")
	notification := ackTestHistoryNotification(t, f, "chunk")
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp.Add(-time.Second), "older", "live").Data
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if f.emitForAck(notification) {
		t.Fatal("partial import acknowledged")
	}
	if _, err := db.Exec("DROP TRIGGER reject_copy"); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(msg) || !f.emitForAck(notification) {
		t.Fatal("replay refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestDeferredHistorySameSecondFailedFirst(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first := ackTestHistoryNotification(t, f, "first")
	next := ackTestHistoryNotification(t, f, "clear")
	data := historySyncWithTextMessages(ackTestChat(), first.Info.Timestamp, "message").Data
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if _, err := db.Exec("CREATE TRIGGER reject_history BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT,'failed insert'); END"); err != nil {
		t.Fatal(err)
	}
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	if f.emitForAck(first) {
		t.Fatal("failed import confirmed")
	}
	if _, err := db.Exec("DROP TRIGGER reject_history"); err != nil {
		t.Fatal(err)
	}
	data.Conversations[0].UnreadCount = proto.Uint32(0)
	if !f.emitForAck(next) {
		t.Fatal("second snapshot refused")
	}
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	if !f.emitForAck(first) || !f.emitForAck(first) {
		t.Fatal("redelivery refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerSameSecondSnapshotReplay(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first := ackTestHistoryNotification(t, f, "first")
	next := ackTestHistoryNotification(t, f, "next")
	data := historySyncWithTextMessages(ackTestChat(), first.Info.Timestamp, "same").Data
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	for _, step := range []struct {
		notification *events.Message
		count        uint32
		want         int
	}{{first, 1, 1}, {next, 0, 0}, {first, 1, 0}} {
		data.Conversations[0].UnreadCount = proto.Uint32(step.count)
		if !f.emitForAck(step.notification) {
			t.Fatal("snapshot refused")
		}
		requireUnread(t, a, ackTestChat(), step.want != 0, step.want)
	}
}

func TestSyncHandlerFreshHistorySnapshotWithoutNewMessages(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	first := ackTestHistoryNotification(t, f, "first")
	next := ackTestHistoryNotification(t, f, "next")
	next.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	data := historySyncWithTextMessages(ackTestChat(), first.Info.Timestamp, "existing").Data
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	if !f.emitForAck(first) {
		t.Fatal("initial snapshot refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	data.Conversations[0].UnreadCount = proto.Uint32(0)
	if !f.emitForAck(next) {
		t.Fatal("updated snapshot refused")
	}
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	if !f.emitForAck(first) {
		t.Fatal("duplicate snapshot refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerFreshMarkerAfterLocalRead(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("existing")
	msg.Info.Timestamp = time.Now().Add(-time.Hour)
	if !f.emitForAck(msg) {
		t.Fatal("live message refused")
	}
	if err := a.db.ClearChatUnreadThrough(ackTestChat().String(), msg.Info.Timestamp, []string{"existing"}); err != nil {
		t.Fatal(err)
	}
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "existing").Data
	data.Conversations[0].MarkedAsUnread = proto.Bool(true)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	old := ackTestHistoryNotification(t, f, "before-read")
	old.Info.Timestamp = time.Now().Add(-time.Minute)
	if !f.emitForAck(old) {
		t.Fatal("deferred snapshot refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	fresh := ackTestHistoryNotification(t, f, "after-read")
	fresh.Info.Timestamp = time.Now().Add(time.Minute)
	if !f.emitForAck(fresh) {
		t.Fatal("fresh snapshot refused")
	}
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestSyncHandlerFirstHistoryUnreadAndReplayAtSameTimestamp(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	latest := ackTestMessage("recent")
	if !f.emitForAck(latest) {
		t.Fatal("initial message refused")
	}
	notif := ackTestHistoryNotification(t, f, "chunk")
	data := historySyncWithTextMessages(ackTestChat(), latest.Info.Timestamp.Add(-time.Second), "earlier", "recent").Data
	data.Conversations[0].UnreadCount = proto.Uint32(2)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("initial history refused")
	}
	requireUnread(t, a, ackTestChat(), true, 2)
	if err := a.db.SetChatUnreadCount(ackTestChat().String(), 0); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(notif) {
		t.Fatal("replayed history refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerRollsBackOnUnreadFailure(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_unread BEFORE UPDATE OF unread_count ON chats BEGIN SELECT RAISE(ABORT, 'synthetic unread failure'); END"); err != nil {
		t.Fatal(err)
	}
	msg := ackTestMessage("retry")
	if f.emitForAck(msg) {
		t.Fatal("message confirmed after unread failure")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 0 {
		t.Fatalf("partial commit: rows=%d err=%v", n, err)
	}
	if _, err = db.Exec("DROP TRIGGER reject_unread"); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(msg) || !f.emitForAck(msg) {
		t.Fatal("retry refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerRedeliveryBeforeReadBoundary(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	older, newer := ackTestMessage("older"), ackTestMessage("newer")
	newer.Info.Timestamp = older.Info.Timestamp.Add(time.Minute)
	if !f.emitForAck(newer) || !f.emitForAck(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"newer"}, Timestamp: newer.Info.Timestamp.Add(time.Minute),
	}) || !f.emitForAck(older) {
		t.Fatal("redelivery refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	if n, err := a.db.CountMessages(); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSyncHandlerLateArrivalBetweenHistoryAndNotification(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "later-snapshot")
	data := historySyncWithTextMessages(ackTestChat(), notif.Info.Timestamp.Add(-time.Hour), "older").Data
	data.Conversations[0].UnreadCount = proto.Uint32(0)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	middle := ackTestMessage("middle")
	middle.Info.Timestamp = notif.Info.Timestamp.Add(-time.Minute)
	if !f.emitForAck(notif) || !f.emitForAck(middle) {
		t.Fatal("snapshot or message refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	f.emit(&events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"middle"}, Timestamp: middle.Info.Timestamp.Add(30 * time.Second),
	})
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestSyncHandlerHistoryWithoutMessageBoundary(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	if !f.emitForAck(ackTestMessage("before")) {
		t.Fatal("live message refused")
	}
	notif := ackTestHistoryNotification(t, f, "snapshot")
	notif.Info.Timestamp = notif.Info.Timestamp.Add(time.Minute)
	data := &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{{
		ID: proto.String(ackTestChat().String()), UnreadCount: proto.Uint32(0),
	}}}
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if !f.emitForAck(notif) {
		t.Fatal("history refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	late := ackTestMessage("late")
	late.Info.Timestamp = notif.Info.Timestamp.Add(-30 * time.Second)
	if !f.emitForAck(late) {
		t.Fatal("late message refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
}

func TestSyncHandlerHistoryCanFinishWithDuplicateAtCap(t *testing.T) {
	a, f, _, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(2)})
	if !f.emitForAck(ackTestMessage("known")) {
		t.Fatal("live message refused")
	}
	notif := ackTestHistoryNotification(t, f, "tail", "new", "known")
	if !f.emitForAck(notif) || len(f.historyReceipts) != 1 || limits.Err() == nil {
		t.Fatal("duplicate tail prevented confirmation at cap")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSyncHandlerConfirmsCompleteHistoryAtExactCap(t *testing.T) {
	a, f, _, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(2)})
	notif := ackTestHistoryNotification(t, f, "exact", "one", "two")
	if !f.emitForAck(notif) || len(f.historyReceipts) != 1 || len(f.deleteHistoryCalls) != 1 {
		t.Fatal("complete history at cap was not confirmed")
	}
	if limits.Err() == nil || f.emitForAck(ackTestMessage("beyond")) {
		t.Fatal("storage limit did not stop the next message")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSyncHandlerPhoneReadThenNewerOfflineSnapshot(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("before")
	msg.Info.Timestamp = time.Now().Add(-time.Hour)
	receipt := &events.Receipt{
		MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"before"}, Timestamp: msg.Info.Timestamp.Add(time.Minute),
	}
	if !f.emitForAck(msg) || !f.emitForAck(receipt) {
		t.Fatal("queued message or phone read refused")
	}
	requireUnread(t, a, ackTestChat(), false, 0)
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "before").Data
	data.Conversations[0].MarkedAsUnread = proto.Bool(true)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	notif := ackTestHistoryNotification(t, f, "snapshot")
	notif.Info.Timestamp = receipt.Timestamp.Add(time.Minute)
	if !f.emitForAck(notif) || !f.emitForAck(receipt) {
		t.Fatal("snapshot or replayed receipt refused")
	}
	requireUnread(t, a, ackTestChat(), true, 0)
}

func TestSyncHandlerDefersAHistoryChunkCutByTheStorageCap(t *testing.T) {
	a, f, evbuf, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(1)})
	notif := ackTestHistoryNotification(t, f, "n4", "h1", "h2", "h3")
	if f.emitForAck(notif) {
		t.Fatal("a history chunk cut by the user's cap must stay pending")
	}
	if limits.Err() == nil {
		t.Fatal("cap was not reached")
	}
	if n, _ := a.db.CountMessages(); n != 1 {
		t.Fatalf("messages = %d, want 1", n)
	}
	if strings.Contains(evbuf.String(), `"event":"store_failed"`) {
		t.Fatalf("a deliberate cap drop is not a store failure: %s", evbuf.String())
	}
}

func TestSyncHandlerRefusesAHistoryChunkThatFailedToDownload(t *testing.T) {
	_, f, _, _ := ackTestHandler(t, ackTestSetup{})
	notif := ackTestHistoryNotification(t, f, "n3") // fake download returns "not supported"
	if f.emitForAck(notif) {
		t.Fatal("history notification acked although the download failed")
	}
	if len(f.deleteHistoryCalls) != 0 {
		t.Fatal("history blob deleted although it never downloaded")
	}
}

func TestSyncHandlerRefusesAHistoryChunkInterruptedByShutdown(t *testing.T) {
	var stop context.CancelFunc
	a, f, _, _ := ackTestHandler(t, ackTestSetup{limits: func(_ *App, cancel context.CancelFunc) *syncStorageLimits {
		stop = cancel
		return nil
	}})
	notif := ackTestHistoryNotification(t, f, "n5", "h1", "h2")
	download := f.downloadHistory
	f.downloadHistory = func(n *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
		data, err := download(n)
		// Shutdown lands mid-chunk: the store fails and sync is cancelled,
		// not by the user's cap.
		stop()
		_ = a.db.Close()
		return data, err
	}
	if f.emitForAck(notif) {
		t.Fatal("history chunk acked although shutdown interrupted it before it was stored")
	}
	if len(f.deleteHistoryCalls) != 0 {
		t.Fatal("history blob deleted although its messages were not stored")
	}
}

func TestStandaloneHistoryOrderBeforeRead(t *testing.T) {
	a, f := newFakeSyncApp(t)
	msg := ackTestMessage("read")
	notification := ackTestHistoryNotification(t, f, "before", "read")
	data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "read").Data
	data.Conversations[0].UnreadCount = proto.Uint32(1)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	f.emit(msg)
	if f.emitForAck(notification) {
		t.Fatal("standalone confirmed history")
	}
	f.emit(&events.Receipt{MessageSource: types.MessageSource{Chat: ackTestChat()}, Type: types.ReceiptTypeReadSelf,
		MessageIDs: []types.MessageID{"read"}, Timestamp: msg.Info.Timestamp})
	requireUnread(t, a, ackTestChat(), false, 0)
	f.Disconnect()
	f.connectEvents = []any{notification}
	if _, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	requireUnread(t, a, ackTestChat(), false, 0)
}

func TestStandaloneBacklogWaitStopsAtCommandDeadline(t *testing.T) {
	a, f := newFakeSyncApp(t)
	f.connectEvents = []any{&events.OfflineSyncPreview{Messages: 20}, ackTestMessage("first")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := a.Connect(ctx, false, nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		a.ingestion.finishBacklog()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("active backlog was abandoned")
	case <-time.After(10 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("backlog wait ignored command cancellation")
	}
}

func TestStandaloneDeliveryUsesOneOwnerAcrossSync(t *testing.T) {
	a, f := newFakeSyncApp(t)
	var output bytes.Buffer
	a.opts.Events = out.NewEventWriter(&output, true)
	msg := ackTestMessage("attachment")
	msg.Info.Chat = types.NewJID("456", types.GroupServer)
	msg.Info.IsGroup = true
	msg.Message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("caption"), DirectPath: proto.String("/synthetic")}}
	f.connectEvents = []any{msg, ackTestMessage("text")}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	m, err := a.db.GetMessage(msg.Info.Chat.String(), msg.Info.ID)
	if err != nil || m.MediaType != "image" || m.DirectPath != "/synthetic" || m.LocalPath != "" {
		t.Fatalf("media metadata=%+v err=%v", m, err)
	}
	if len(f.handlers) != 1 || f.groupInfoCalls != 0 || output.Len() != 0 {
		t.Fatalf("handlers=%d group lookups=%d output=%s", len(f.handlers), f.groupInfoCalls, output.String())
	}
	if !f.emitForAck(ackTestMessage("text")) {
		t.Fatal("duplicate refused")
	}
	chat, err := a.db.GetChat(ackTestChat().String())
	if err != nil || chat.UnreadCount != 1 {
		t.Fatalf("duplicate unread count=%d err=%v", chat.UnreadCount, err)
	}
	res, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond, AfterConnect: func(ctx context.Context) error {
		if len(f.handlers) != 1 {
			t.Fatalf("sync installed %d handlers", len(f.handlers))
		}
		f.emit(ackTestMessage("sync"))
		return nil
	}})
	if err != nil || res.MessagesStored != 1 {
		t.Fatalf("sync=%+v err=%v", res, err)
	}
	if f.emitForAck(ackTestMessage("late")) {
		t.Fatal("late SDK dispatch acknowledged after sync cleanup")
	}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	if !f.emitForAck(ackTestMessage("late")) {
		t.Fatal("late message refused on next command")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 4 {
		t.Fatalf("messages=%d err=%v", n, err)
	}
}

func TestSyncHandlerRetriesVoteAfterMissingPollArrives(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	msg := ackTestMessage("poll")
	msg.Message = &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
		Name: proto.String("Choice?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("A")}, {OptionName: proto.String("B")}},
	}}
	vote := livePollVote(ackTestChat(), ackTestChat(), msg.Info.Timestamp.Add(time.Minute), "poll", "vote")
	f.decryptPollVoteFunc = func(*events.Message) (*waE2E.PollVoteMessage, error) {
		return &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{"A"})}, nil
	}
	decrypt := f.decryptPollVoteFunc
	f.decryptPollVoteFunc = func(*events.Message) (*waE2E.PollVoteMessage, error) {
		return nil, whatsmeow.ErrOriginalMessageSecretNotFound
	}
	if f.emitForAck(vote) || !f.emitForAck(msg) || f.emitForAck(vote) {
		t.Fatal("confirmed a vote without its poll or secret")
	}
	f.decryptPollVoteFunc = decrypt
	if !f.emitForAck(vote) {
		t.Fatal("vote refused after its secret was available")
	}
	if votes, err := a.db.ListPollVotes(ackTestChat().String(), "poll"); err != nil || len(votes) != 1 || len(votes[0].Selected) != 1 || votes[0].Selected[0] != "A" {
		t.Fatalf("votes=%+v err=%v", votes, err)
	}
}

func TestSyncHandlerRetriesPollWriteAfterMessageCommit(t *testing.T) {
	for _, source := range []string{"live", "history"} {
		t.Run(source, func(t *testing.T) {
			a, f, _, limits := ackTestHandler(t, ackTestSetup{limits: messageCapLimits(0)})
			db, err := sql.Open("sqlite3", filepath.Join(a.StoreDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("CREATE TRIGGER reject_poll BEFORE INSERT ON polls BEGIN SELECT RAISE(ABORT, 'synthetic poll failure'); END"); err != nil {
				t.Fatal(err)
			}
			msg := ackTestMessage("poll")
			msg.Message = &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
				Name: proto.String("Choice?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("A")}, {OptionName: proto.String("B")}},
			}}
			if source == "history" {
				notif := ackTestHistoryNotification(t, f, "history", "poll")
				data := historySyncWithTextMessages(ackTestChat(), msg.Info.Timestamp, "poll").Data
				data.Conversations[0].Messages[0].Message.Message = msg.Message
				f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return data, nil }
				msg = notif
			}
			if f.emitForAck(msg) || limits.canRecordFreshness() || len(f.historyReceipts) != 0 || len(f.deleteHistoryCalls) != 0 {
				t.Fatal("incomplete poll was confirmed")
			}
			if n, err := a.db.CountMessages(); err != nil || n != 1 {
				t.Fatalf("expected partial commit: rows=%d err=%v", n, err)
			}
			if _, err = db.Exec("DROP TRIGGER reject_poll"); err != nil {
				t.Fatal(err)
			}
			if !f.emitForAck(msg) {
				t.Fatal("refused after successful replay")
			}
			if poll, err := a.db.GetPoll(ackTestChat().String(), "poll"); err != nil || poll.Question != "Choice?" {
				t.Fatalf("poll=%+v err=%v", poll, err)
			}
			if n, err := a.db.CountMessages(); err != nil || n != 1 {
				t.Fatalf("duplicate replay: rows=%d err=%v", n, err)
			}
		})
	}
}
