package app

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSyncHousekeeping(t *testing.T) {
	for _, source := range []string{"live", "history"} {
		t.Run(source, func(t *testing.T) {
			a := newTestApp(t)
			f := newFakeWA()
			a.wa = f
			var output bytes.Buffer
			a.opts.Events = out.NewEventWriter(&output, true)
			group := types.NewJID("456", types.GroupServer)
			sender := types.NewJID("123", types.HiddenUserServer)
			pn := types.NewJID("789", types.DefaultUserServer)
			f.lids[sender] = pn
			if err := a.db.UpsertGroup(group.String(), "Team", "", time.Time{}); err != nil {
				t.Fatal(err)
			}
			if err := a.db.ReplaceGroupParticipants(group.String(), []store.GroupParticipant{{UserJID: pn.String()}, {UserJID: f.LinkedJID()}}); err != nil {
				t.Fatal(err)
			}
			signals := newTestSyncSignals()
			var hooks []string
			id, _ := a.addSyncEventHandler(t.Context(), SyncOptions{}, &signals.stored, &signals.lastEvent,
				signals.disconnected, signals.loggedOut, signals.stale, nil,
				func(job syncWebhookEvent) { hooks = append(hooks, job.Message.ID) }, nil, &syncPresence{}, nil)
			t.Cleanup(func() { f.RemoveEventHandler(id) })
			emit := func(id string, m *waE2E.Message, own bool) {
				author := sender
				if own {
					author = types.EmptyJID
				}
				if source == "live" {
					f.emit(&events.Message{Info: types.MessageInfo{
						MessageSource: types.MessageSource{Chat: group, Sender: author, IsGroup: true, IsFromMe: own},
						ID:            id, Timestamp: time.Unix(1700000000, 0),
					}, Message: m})
				} else {
					f.emit(historySyncOf(group, &waWeb.WebMessageInfo{
						Key: &waCommon.MessageKey{
							RemoteJID: proto.String(group.String()), Participant: proto.String(author.String()),
							ID: proto.String(id), FromMe: proto.Bool(own),
						},
						MessageTimestamp: proto.Uint64(1700000000), Message: m,
					}))
				}
			}
			checkLabel := func(user, want string) {
				t.Helper()
				participants, err := a.db.ListGroupParticipants(group.String())
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range participants {
					if p.UserJID == user && p.Label != nil && *p.Label == want {
						return
					}
				}
				t.Fatalf("missing label %q for %s: %+v", want, user, participants)
			}
			label := func(text string, ts int64) *waE2E.Message {
				return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
					Type:        waE2E.ProtocolMessage_GROUP_MEMBER_LABEL_CHANGE.Enum(),
					MemberLabel: &waE2E.MemberLabel{Label: proto.String(text), LabelTimestamp: proto.Int64(ts)},
				}, MessageContextInfo: &waE2E.MessageContextInfo{}}
			}
			key := &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(group.String())}}
			emit("label", key, false)
			emit("label", label("Coach", 20), false)
			checkLabel(pn.String(), "Coach")
			emit("clear", label("", 30), false)
			emit("late", label("Older", 25), false)
			checkLabel(pn.String(), "")
			emit("own", label("Me", 15), true)
			checkLabel(f.LinkedJID(), "Me")
			emit("share", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum()}}, false)
			emit("history", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum()}}, false)
			if n, err := a.db.CountMessages(); err != nil || n != 0 || signals.stored.Load() != 0 || len(hooks) != 0 || strings.Contains(output.String(), `"event":"warning"`) {
				t.Fatalf("controls: rows=%d err=%v stored=%d hooks=%v events=%s", n, err, signals.stored.Load(), hooks, output.String())
			}
			// A pre-upgrade placeholder is not evidence for deleting or rewriting a row.
			old := time.Unix(1600000000, 0)
			if err := a.db.UpsertChat(group.String(), "group", "Team", old); err != nil {
				t.Fatal(err)
			}
			if err := a.db.UpsertMessage(store.UpsertMessageParams{
				ChatJID: group.String(), MsgID: "legacy", Timestamp: old, DisplayText: "(message)",
			}); err != nil {
				t.Fatal(err)
			}
			emit("legacy", key, false)
			if m, err := a.db.GetMessage(group.String(), "legacy"); err != nil || m.DisplayText != "(message)" || !m.Timestamp.Equal(old) || m.Diagnostic != nil {
				t.Fatalf("legacy placeholder changed: %+v err=%v", m, err)
			}

			mixed := label("Captain", 40)
			mixed.AssociatedChildMessage = &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: proto.String("hello")}}
			mixed.SenderKeyDistributionMessage = key.SenderKeyDistributionMessage
			emit("mixed", mixed, false)
			emit("mixed", key, false)
			checkLabel(pn.String(), "Captain")
			m, err := a.db.GetMessage(group.String(), "mixed")
			if err != nil || m.Text != "hello" || signals.stored.Load() != 1 || m.Diagnostic != nil {
				t.Fatalf("mixed row=%+v err=%v stored=%d", m, err, signals.stored.Load())
			}
			if source == "live" && (len(hooks) != 1 || hooks[0] != "mixed") {
				t.Fatalf("hooks=%v", hooks)
			}
		})
	}
}

func TestSyncHousekeepingHistoryNotificationWithText(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	signals := attachTestSyncHandler(t, a, SyncOptions{})
	chat := types.NewJID("123", types.DefaultUserServer)
	f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
		return &waHistorySync.HistorySync{}, nil
	}
	notif := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_RECENT.Enum()}
	f.emit(&events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsFromMe: true}, ID: "mixed", Timestamp: time.Unix(1700000000, 0)},
		Message: &waE2E.Message{
			// An absent enum defaults to REVOKE in the protobuf getter.
			ProtocolMessage: &waE2E.ProtocolMessage{
				Key: &waCommon.MessageKey{ID: proto.String("other")}, HistorySyncNotification: notif,
			},
			Conversation: proto.String("visible"),
		},
	})
	m, err := a.db.GetMessage(chat.String(), "mixed")
	if err != nil || m.Text != "visible" || signals.stored.Load() != 1 || len(f.deleteHistoryCalls) != 1 {
		t.Fatalf("row=%+v err=%v stored=%d history=%d", m, err, signals.stored.Load(), len(f.deleteHistoryCalls))
	}
}
