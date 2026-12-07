package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func incomingText(chat types.JID, id, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat},
			ID:            id,
			Timestamp:     time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
			PushName:      "Alice",
		},
		Message: &waE2E.Message{Conversation: proto.String(text)},
	}
}

func TestConnectStoresMessagesDeliveredDuringOneShotCommand(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	chat := types.JID{User: "15550001111", Server: types.DefaultUserServer}
	f.connectEvents = []any{incomingText(chat, "waiting", "sent while offline")}

	ctx, cancel := context.WithCancel(t.Context())
	if err := a.Connect(ctx, false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	cancel()
	f.emit(incomingText(chat, "late", "sent as the command ends"))

	for id, want := range map[string]string{"waiting": "sent while offline", "late": "sent as the command ends"} {
		msg, err := a.db.GetMessage(chat.String(), id)
		if err != nil {
			t.Fatalf("message %q was not stored: %v", id, err)
		}
		if msg.Text != want {
			t.Fatalf("message %q text = %q, want %q", id, msg.Text, want)
		}
	}
	stored, err := a.db.GetChat(chat.String())
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if stored.UnreadCount != 2 {
		t.Fatalf("unread count = %d, want 2", stored.UnreadCount)
	}
}

func openWithEventStorage(a *App) (func(), error) {
	if err := a.OpenWA(); err != nil {
		return nil, err
	}
	return func() { a.wa.RemoveEventHandler(a.sessionHandler) }, nil
}

func TestConnectStoresHistoryReceiptsAndChatStateQuietly(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	chat := types.JID{User: "15550001111", Server: types.DefaultUserServer}
	group := types.JID{User: "120363000000000001", Server: types.GroupServer}
	history := make([]*waHistorySync.HistorySyncMsg, 0, 30)
	for i := range 30 {
		history = append(history, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false), ID: proto.String(fmt.Sprintf("history-%d", i))},
			MessageTimestamp: proto.Uint64(uint64(1796000000 + i)),
			Message:          &waE2E.Message{Conversation: proto.String("older")},
		}})
	}
	history = append(history, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false), ID: proto.String("history-key")},
		MessageTimestamp: proto.Uint64(1796000100),
		Message:          &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(group.String())}},
	}})
	live := incomingText(chat, "live", "hello")
	f.connectEvents = []any{
		&events.HistorySync{Data: &waHistorySync.HistorySync{
			SyncType:      waHistorySync.HistorySync_RECENT.Enum(),
			Conversations: []*waHistorySync.Conversation{{ID: proto.String(chat.String()), Messages: history}},
		}},
		live,
		&events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{Chat: group, Sender: chat, IsGroup: true},
				ID:            "group-key",
				Timestamp:     live.Info.Timestamp,
			},
			Message: &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(group.String())}},
		},
		&events.Receipt{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsFromMe: true},
			MessageIDs:    []types.MessageID{"live"},
			Timestamp:     live.Info.Timestamp.Add(time.Minute),
			Type:          types.ReceiptTypeReadSelf,
		},
		&events.Mute{JID: chat, Action: &waSyncAction.MuteAction{Muted: proto.Bool(true), MuteEndTimestamp: proto.Int64(-1)}},
	}

	stderr := captureStderr(t, func() {
		if err := a.Connect(t.Context(), false, nil); err != nil {
			t.Fatalf("Connect: %v", err)
		}
	})
	if stderr != "" {
		t.Fatalf("one-shot storage wrote to stderr: %q", stderr)
	}
	if count, err := a.db.CountMessages(); err != nil || count != 33 {
		t.Fatalf("stored messages = %d, %v; want 33", count, err)
	}
	stored, err := a.db.GetChat(chat.String())
	if err != nil {
		t.Fatalf("GetChat: %v", err)
	}
	if stored.UnreadCount != 0 || stored.MutedUntil != -1 {
		t.Fatalf("chat = %+v, want read and muted", stored)
	}
}

func TestSyncStoresMessagesDeliveredWhileItLeaves(t *testing.T) {
	for _, tc := range []struct {
		name        string
		maxMessages int64
		wantTail    bool
	}{
		{name: "uncapped", wantTail: true},
		{name: "storage limit reached", maxMessages: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t)
			f := newFakeWA()
			a.wa = f
			chat := types.JID{User: "15550001111", Server: types.DefaultUserServer}
			f.connectEvents = []any{incomingText(chat, "during", "during sync")}

			res, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: 50 * time.Millisecond, MaxMessages: tc.maxMessages})
			if (err != nil) != (tc.maxMessages > 0) {
				t.Fatalf("Sync: %v", err)
			}
			if res.MessagesStored != 1 {
				t.Fatalf("sync stored %d messages, want 1", res.MessagesStored)
			}
			f.emit(incomingText(chat, "tail", "after sync"))
			_, err = a.db.GetMessage(chat.String(), "tail")
			if (err == nil) != tc.wantTail {
				t.Fatalf("tail message lookup = %v, want stored %t", err, tc.wantTail)
			}
		})
	}
}

func TestConnectDownloadsAnnouncedHistory(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	chat := types.JID{User: "15550001111", Server: types.DefaultUserServer}
	notif := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_RECENT.Enum()}
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
		return &waHistorySync.HistorySync{
			SyncType: waHistorySync.HistorySync_RECENT.Enum(),
			Conversations: []*waHistorySync.Conversation{{ID: proto.String(chat.String()), Messages: []*waHistorySync.HistorySyncMsg{{
				Message: &waWeb.WebMessageInfo{
					Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false), ID: proto.String("announced")},
					MessageTimestamp: proto.Uint64(1796000000),
					Message:          &waE2E.Message{Conversation: proto.String("older")},
				},
			}}}},
		}, nil
	}
	f.connectEvents = []any{&events.Message{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{HistorySyncNotification: notif}}}}

	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if _, err := a.db.GetMessage(chat.String(), "announced"); err != nil {
		t.Fatalf("announced history was not stored: %v", err)
	}
}

func TestCloseLetsAnnouncedHistoryDownloadFinishBeforeDisconnecting(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	closed := make(chan struct{})
	connectedThroughout := true
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
		go func() {
			a.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(200 * time.Millisecond):
		}
		connectedThroughout = f.IsConnected()
		return &waHistorySync.HistorySync{}, nil
	}
	f.emit(&events.Message{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		HistorySyncNotification: &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_RECENT.Enum()},
	}}})

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the download finished")
	}
	if !connectedThroughout {
		t.Fatal("Close disconnected while announced history was downloading")
	}
}

func TestConnectWarnsWhenAMessageCannotBeStored(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := a.db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	stderr := captureStderr(t, func() {
		f.emit(incomingText(types.JID{User: "15550001111", Server: types.DefaultUserServer}, "lost", "hello"))
	})
	if !strings.Contains(stderr, "could not be saved") {
		t.Fatalf("stderr = %q, want a warning about the unsaved message", stderr)
	}
}

func (a *App) addSyncEventHandler(ctx context.Context, opts SyncOptions, messagesStored, lastEvent *atomic.Int64, disconnected, loggedOut chan<- struct{}, staleReconnect chan<- staleReconnectRequest, enqueueMedia func(string, string), enqueueWebhook func(syncWebhookEvent), limits *syncStorageLimits, ps *syncPresence, mediaQ *mediaQueue) (uint32, *sync.Map) {
	handler, recoveries := a.newSyncEventHandler(ctx, opts, messagesStored, lastEvent, disconnected, loggedOut, staleReconnect, enqueueMedia, enqueueWebhook, limits, ps, mediaQ)
	return a.wa.AddEventHandler(handler), recoveries
}
