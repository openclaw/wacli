package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func scheduledFixture(t *testing.T, id, keyID, text string) (*events.Message, *events.ScheduledMessageReveal) {
	t.Helper()
	msg := ackTestMessage(id)
	key := make([]byte, 32)
	rand.Read(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	payload, err := proto.Marshal(&waE2E.Message{Conversation: proto.String(text)})
	if err != nil {
		t.Fatal(err)
	}
	msg.Message = &waE2E.Message{ConditionalRevealMessage: &waE2E.ConditionalRevealMessage{
		ConditionalRevealMessageType: waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE.Enum(),
		RevealKeyID:                  proto.String(keyID), EncIV: nonce, EncPayload: aead.Seal(nil, nonce, payload, nil),
	}}
	reveal := &events.ScheduledMessageReveal{ChatJID: msg.Info.Chat, SenderJID: msg.Info.Sender, RevealKeyID: keyID, RevealKey: key}
	reveal.ScheduledTimestamp.Time = msg.Info.Timestamp.Add(time.Hour)
	return msg, reveal
}

func scheduledHandler(t *testing.T, dir string, hooks *[]syncWebhookEvent) (*App, func(any) bool) {
	t.Helper()
	a, err := New(Options{StoreDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	a.wa = newFakeWA()
	t.Cleanup(func() { a.Close() })
	handler, _ := a.newSyncEventHandler(t.Context(), SyncOptions{}, &atomic.Int64{}, &atomic.Int64{}, nil, nil, nil,
		func(string, string) {}, func(evt syncWebhookEvent) { *hooks = append(*hooks, evt) }, nil, &syncPresence{}, nil)
	return a, handler
}

func TestScheduledReceiveAcrossRestart(t *testing.T) {
	for _, firstKey := range []bool{false, true} {
		t.Run(map[bool]string{false: "envelope first", true: "key first"}[firstKey], func(t *testing.T) {
			dir := t.TempDir()
			var hooks []syncWebhookEvent
			sealed, reveal := scheduledFixture(t, "future", "key", "tomorrow")
			var first, second any = sealed, reveal
			if firstKey {
				first, second = second, first
			}
			a, handle := scheduledHandler(t, dir, &hooks)
			if !handle(first) {
				t.Fatal("first delivery refused")
			}
			if n, err := a.db.CountMessages(); err != nil || n != 0 || len(hooks) != 0 {
				t.Fatalf("premature rows=%d hooks=%d err=%v", n, len(hooks), err)
			}
			a.Close()
			a, handle = scheduledHandler(t, dir, &hooks)
			if !handle(second) {
				t.Fatal("second delivery refused")
			}
			a.Close()
			a, handle = scheduledHandler(t, dir, &hooks)
			if !handle(first) || !handle(second) {
				t.Fatal("replay refused")
			}
			got, err := a.db.SearchMessages(store.SearchMessagesParams{Query: "tomorrow"})
			if err != nil || len(got) != 1 || got[0].MsgID != "future" || !got[0].Timestamp.Equal(reveal.ScheduledTimestamp.Time) {
				t.Fatalf("search=%+v err=%v", got, err)
			}
			if len(hooks) != 1 || hooks[0].Message.Text != "tomorrow" || !hooks[0].Message.Timestamp.Equal(reveal.ScheduledTimestamp.Time) {
				t.Fatalf("hooks=%+v", hooks)
			}
			chat, err := a.db.GetChat(ackTestChat().String())
			if err != nil || chat.UnreadCount != 1 {
				t.Fatalf("chat=%+v err=%v", chat, err)
			}
		})
	}
}

func TestScheduledCancellationSurvivesReplay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   waE2E.ProtocolMessage_Type
		before bool
	}{
		{"unschedule", waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE, false},
		{"unschedule before envelope", waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE, true},
		{"revoke", waE2E.ProtocolMessage_REVOKE, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hooks []syncWebhookEvent
			dir := t.TempDir()
			a, handle := scheduledHandler(t, dir, &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "canceled")
			cancel := ackTestMessage("cancel")
			cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: tc.kind.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
			if !tc.before && !handle(sealed) {
				t.Fatal("envelope refused")
			}
			if !handle(cancel) {
				t.Fatal("cancel refused")
			}
			a.Close()
			a, handle = scheduledHandler(t, dir, &hooks)
			if !handle(reveal) || !handle(sealed) || !handle(cancel) {
				t.Fatal("replay refused")
			}
			if tc.kind == waE2E.ProtocolMessage_REVOKE {
				if !handle(historySyncWithTextMessages(ackTestChat(), reveal.ScheduledTimestamp.Time, "future")) {
					t.Fatal("history refused")
				}
				got, err := a.db.GetMessage(ackTestChat().String(), "future")
				if err != nil || !got.Revoked {
					t.Fatalf("revoked=%v err=%v", got.Revoked, err)
				}
			} else if n, err := a.db.CountMessages(); err != nil || n != 0 {
				t.Fatalf("canceled rows=%d err=%v", n, err)
			}
			if len(hooks) != 0 {
				t.Fatal("canceled schedule emitted webhook")
			}
		})
	}
}

func TestScheduledRescheduleRejectsStaleReveal(t *testing.T) {
	var hooks []syncWebhookEvent
	dir := t.TempDir()
	a, handle := scheduledHandler(t, dir, &hooks)
	first, old := scheduledFixture(t, "future", "original", "old")
	next, fresh := scheduledFixture(t, "future", "replacement", "updated")
	next.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
	fresh.ScheduledTimestamp.Time = old.ScheduledTimestamp.Add(time.Hour)
	if !handle(first) || !handle(next) {
		t.Fatal("schedule refused")
	}
	a.Close()
	a, handle = scheduledHandler(t, dir, &hooks)
	if !handle(first) || !handle(old) || len(hooks) != 0 {
		t.Fatal("stale schedule released")
	}
	if !handle(fresh) || !handle(old) || !handle(next) {
		t.Fatal("replay refused")
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "updated" || !got.Timestamp.Equal(fresh.ScheduledTimestamp.Time) || len(hooks) != 1 {
		t.Fatalf("message=%+v hooks=%d err=%v", got, len(hooks), err)
	}
}

func TestScheduledGroupIsolationAndConcurrentReplay(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "group")
	sealed.Info.Chat = types.NewJID("120363001", types.GroupServer)
	sealed.Info.IsGroup = true
	if !handle(sealed) || !handle(reveal) {
		t.Fatal("delivery refused")
	}
	reveal.ChatJID = sealed.Info.Chat
	other := *reveal
	other.SenderJID = types.NewJID("15555550000", types.DefaultUserServer)
	if !handle(&other) || len(hooks) != 0 {
		t.Fatal("matched a different chat or sender")
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if !handle(reveal) {
				t.Error("replay refused")
			}
		})
	}
	wg.Wait()
	got, err := a.db.GetMessage(sealed.Info.Chat.String(), "future")
	if err != nil || got.Text != "group" || got.SenderJID != sealed.Info.Sender.String() || len(hooks) != 1 {
		t.Fatalf("message=%+v hooks=%d err=%v", got, len(hooks), err)
	}
}

func TestScheduledHistoryNoLiveEffects(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "history")
	history := historySyncWithTextMessages(ackTestChat(), sealed.Info.Timestamp, "future")
	history.Data.Conversations[0].Messages[0].Message.Message = sealed.Message
	if !handle(reveal) || !handle(history) || !handle(sealed) || !handle(reveal) {
		t.Fatal("history refused")
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "history" || len(hooks) != 0 {
		t.Fatalf("message=%+v hooks=%d err=%v", got, len(hooks), err)
	}
}

func TestScheduledWriteFailureDefersAck(t *testing.T) {
	for _, table := range []string{"scheduled_messages", "messages"} {
		t.Run(table, func(t *testing.T) {
			var hooks []syncWebhookEvent
			dir := t.TempDir()
			a, handle := scheduledHandler(t, dir, &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "retry")
			db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("CREATE TRIGGER reject_schedule BEFORE INSERT ON " + table + " BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
				t.Fatal(err)
			}
			if handle(sealed) != (table == "messages") || handle(reveal) || len(hooks) != 0 {
				t.Fatal("confirmed a failed write")
			}
			if _, err = db.Exec("DROP TRIGGER reject_schedule"); err != nil {
				t.Fatal(err)
			}
			a.Close()
			_, handle = scheduledHandler(t, dir, &hooks)
			if !handle(sealed) || !handle(reveal) || len(hooks) != 1 {
				t.Fatal("retry failed")
			}
			var pending int
			if err = db.QueryRow("SELECT count(*) FROM scheduled_messages WHERE envelope IS NOT NULL OR reveal_key IS NOT NULL").Scan(&pending); err != nil || pending != 0 {
				t.Fatalf("remaining payloads=%d err=%v", pending, err)
			}
		})
	}
}

func TestScheduledRevealWithNewPhoneMapping(t *testing.T) {
	var hooks []syncWebhookEvent
	dir := t.TempDir()
	a, handle := scheduledHandler(t, dir, &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "mapped")
	lid := types.NewJID("100000000001", types.HiddenUserServer)
	sealed.Info.Sender, sealed.Info.Chat = lid, lid
	if !handle(sealed) {
		t.Fatal("envelope refused")
	}
	a.Close()
	a, handle = scheduledHandler(t, dir, &hooks)
	a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
	if !handle(reveal) || len(hooks) != 1 || !handle(sealed) || len(hooks) != 1 {
		t.Fatal("alias retry failed")
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "mapped" {
		t.Fatalf("alias message=%+v err=%v", got, err)
	}
}

func TestScheduledRevealDoesNotReplayHistoryContent(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "scheduled")
	if !handle(sealed) || !handle(historySyncWithTextMessages(ackTestChat(), reveal.ScheduledTimestamp.Time, "future")) || !handle(reveal) {
		t.Fatal("delivery refused")
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "text future" || len(hooks) != 0 {
		t.Fatalf("duplicate history message=%+v hooks=%d err=%v", got, len(hooks), err)
	}
}

func TestScheduledAliasHalvesMergeWithoutRedelivery(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{true: "mixed", false: "separate"}[mixed], func(t *testing.T) {
			var hooks []syncWebhookEvent
			dir := t.TempDir()
			a, handle := scheduledHandler(t, dir, &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "mapped")
			lid := types.NewJID("100000000001", types.HiddenUserServer)
			sealed.Info.Sender, sealed.Info.Chat = lid, lid
			if mixed {
				reveal.ChatJID = lid
			}
			if !handle(sealed) || !handle(reveal) || len(hooks) != 0 {
				t.Fatal("unverified identities matched")
			}
			a.Close()
			a, handle = scheduledHandler(t, dir, &hooks)
			a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
			if !handle(scheduledRecheck{}) || len(hooks) != 1 || !handle(scheduledRecheck{}) || len(hooks) != 1 {
				t.Fatal("split alias retry failed")
			}
		})
	}
}

func TestScheduledCancelAfterFailedCompletion(t *testing.T) {
	for _, kind := range []waE2E.ProtocolMessage_Type{waE2E.ProtocolMessage_REVOKE, waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE} {
		t.Run(kind.String(), func(t *testing.T) {
			var hooks []syncWebhookEvent
			dir := t.TempDir()
			a, handle := scheduledHandler(t, dir, &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "hidden")
			db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("CREATE TRIGGER reject_finish BEFORE UPDATE ON scheduled_messages WHEN new.state='released' BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
				t.Fatal(err)
			}
			if !handle(sealed) || handle(reveal) || len(hooks) != 0 {
				t.Fatal("confirmed incomplete release")
			}
			cancel := ackTestMessage("cancel")
			cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: kind.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
			if !handle(cancel) || !handle(reveal) {
				t.Fatal("revoke refused")
			}
			got, err := a.db.GetMessage(ackTestChat().String(), "future")
			if !errors.Is(err, sql.ErrNoRows) && !(err == nil && got.Revoked && kind == waE2E.ProtocolMessage_REVOKE) {
				t.Fatalf("failed release left a row: %+v err=%v", got, err)
			}
		})
	}
}

func TestScheduledCorrectedRevealAfterInvalidKey(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "correct")
	invalid := *reveal
	invalid.RevealKey = make([]byte, 32)
	if !handle(sealed) || handle(&invalid) || len(hooks) != 0 {
		t.Fatal("confirmed invalid content")
	}
	if !handle(reveal) || len(hooks) != 1 {
		t.Fatal("corrected reveal failed")
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "correct" {
		t.Fatalf("message=%+v err=%v", got, err)
	}
}

func TestScheduledAliasRecoveryPolicy(t *testing.T) {
	for _, history := range []bool{true, false} {
		t.Run(map[bool]string{true: "history", false: "standalone"}[history], func(t *testing.T) {
			dir := t.TempDir()
			var hooks []syncWebhookEvent
			sealed, reveal := scheduledFixture(t, "future", "key", "mapped")
			lid := types.NewJID("100000000001", types.HiddenUserServer)
			sealed.Info.Sender, sealed.Info.Chat = lid, lid
			a, handle := scheduledHandler(t, dir, &hooks)
			var evt any = sealed
			if history {
				h := historySyncWithTextMessages(lid, sealed.Info.Timestamp, "future")
				h.Data.Conversations[0].Messages[0].Message.Message = sealed.Message
				evt = h
			}
			if !handle(reveal) || !handle(evt) || len(hooks) != 0 {
				t.Fatal("unverified identities matched")
			}
			a.Close()
			a, handle = scheduledHandler(t, dir, &hooks)
			a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
			if history {
				if !handle(scheduledRecheck{}) {
					t.Fatal("history recovery failed")
				}
				chat, err := a.db.GetChat(ackTestChat().String())
				if err != nil || chat.UnreadCount != 0 {
					t.Fatalf("history unread=%d err=%v", chat.UnreadCount, err)
				}
			} else {
				if err := a.attachStandalone(t.Context()); err != nil {
					t.Fatal(err)
				}
				if !a.dispatchSessionEvent(&events.OfflineSyncCompleted{}) {
					t.Fatal("standalone recovery failed")
				}
			}
			got, err := a.db.GetMessage(ackTestChat().String(), "future")
			if err != nil || got.Text != "mapped" || len(hooks) != 0 {
				t.Fatalf("text=%q hooks=%d err=%v", got.Text, len(hooks), err)
			}
		})
	}
}

func TestScheduledRescheduleSameSecondReverseDelivery(t *testing.T) {
	var hooks []syncWebhookEvent
	_, handle := scheduledHandler(t, t.TempDir(), &hooks)
	first, old := scheduledFixture(t, "future", "original", "old")
	next, fresh := scheduledFixture(t, "future", "replacement", "updated")
	if !handle(next) || !handle(first) || !handle(fresh) || !handle(old) || len(hooks) != 1 || hooks[0].Message.Text != "updated" {
		t.Fatalf("unexpected release: %+v", hooks)
	}
}

func TestScheduledLiveEnvelopeAfterHistory(t *testing.T) {
	var hooks []syncWebhookEvent
	_, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "live")
	h := historySyncWithTextMessages(ackTestChat(), sealed.Info.Timestamp, "future")
	h.Data.Conversations[0].Messages[0].Message.Message = sealed.Message
	if !handle(h) || !handle(sealed) || !handle(h) || !handle(reveal) || !handle(sealed) || len(hooks) != 1 {
		t.Fatalf("live webhook count %d", len(hooks))
	}
}

func TestScheduledReplacementAfterUnschedule(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			var hooks []syncWebhookEvent
			_, handle := scheduledHandler(t, t.TempDir(), &hooks)
			first, old := scheduledFixture(t, "future", "original", "old")
			next, fresh := scheduledFixture(t, "future", "replacement", "updated")
			cancel := ackTestMessage("cancel")
			cancel.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
			cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
			next.Info.Timestamp = cancel.Info.Timestamp.Add(delay)
			early := *cancel
			early.Info.ID = "early"
			early.Info.Timestamp = first.Info.Timestamp.Add(-time.Minute)
			for _, evt := range []any{&early, first, cancel, next, cancel, old, fresh} {
				if !handle(evt) {
					t.Fatal("delivery refused")
				}
			}
			if len(hooks) != 1 || hooks[0].Message.Text != "updated" {
				t.Fatal("new schedule lost")
			}
		})
	}
}

func TestScheduledOnceLearnsMappingDuringReplay(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "mapped")
	lid := types.NewJID("100000000001", types.HiddenUserServer)
	sealed.Info.Sender, sealed.Info.Chat = lid, lid
	if !handle(sealed) || !handle(reveal) {
		t.Fatal("delivery refused")
	}
	f := a.wa.(*fakeWA)
	_, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeOnce, IdleExit: time.Millisecond, AfterConnect: func(context.Context) error {
		f.mu.Lock()
		f.lids[lid] = ackTestChat()
		f.mu.Unlock()
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "mapped" {
		t.Fatalf("text=%q err=%v", got.Text, err)
	}
}

func TestScheduledSupersedesFailedRelease(t *testing.T) {
	for _, cancelReplacement := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel", false: "release"}[cancelReplacement], func(t *testing.T) {
			dir := t.TempDir()
			var hooks []syncWebhookEvent
			a, handle := scheduledHandler(t, dir, &hooks)
			first, old := scheduledFixture(t, "future", "original", "old")
			next, fresh := scheduledFixture(t, "future", "replacement", "updated")
			next.Info.Timestamp = first.Info.Timestamp.Add(time.Minute)
			fresh.ScheduledTimestamp.Time = old.ScheduledTimestamp.Add(time.Hour)
			db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("CREATE TRIGGER reject_finish BEFORE UPDATE ON scheduled_messages WHEN new.state='released' BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
				t.Fatal(err)
			}
			if !handle(first) || handle(old) || len(hooks) != 0 {
				t.Fatal("confirmed incomplete release")
			}
			if _, err = db.Exec("DROP TRIGGER reject_finish"); err != nil {
				t.Fatal(err)
			}
			if cancelReplacement {
				cancel := ackTestMessage("cancel")
				cancel.Info.Timestamp = next.Info.Timestamp.Add(time.Minute)
				cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
				if !handle(next) || !handle(cancel) || !handle(fresh) || len(hooks) != 0 {
					t.Fatal("unexpected release")
				}
				got, err := a.db.GetMessage(ackTestChat().String(), "future")
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("failed release left a row: %+v err=%v", got, err)
				}
				return
			}
			if !handle(next) || !handle(old) || !handle(fresh) || len(hooks) != 1 || hooks[0].Message.Text != "updated" {
				t.Fatal("replacement not delivered")
			}
			got, err := a.db.GetMessage(ackTestChat().String(), "future")
			if err != nil || got.Text != "updated" {
				t.Fatalf("text=%q err=%v", got.Text, err)
			}
		})
	}
}

func TestScheduledAliasMergeKeepsNewerCancellation(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "canceled")
	lid := types.NewJID("100000000001", types.HiddenUserServer)
	cancel := ackTestMessage("cancel")
	cancel.Info.Timestamp = sealed.Info.Timestamp.Add(-time.Minute)
	cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
	if !handle(cancel) {
		t.Fatal("first cancel refused")
	}
	cancel.Info.Timestamp = sealed.Info.Timestamp.Add(time.Minute)
	cancel.Info.Sender, cancel.Info.Chat = lid, lid
	if !handle(cancel) {
		t.Fatal("second cancel refused")
	}
	a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
	if !handle(sealed) || !handle(reveal) || len(hooks) != 0 {
		t.Fatal("cancellation lost in alias merge")
	}
}

func TestScheduledReplacementAfterFinalCleanupFailure(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "replacement", true: "cancel and replace"}[canceled], func(t *testing.T) {
			dir := t.TempDir()
			var hooks []syncWebhookEvent
			a, handle := scheduledHandler(t, dir, &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "unconfirmed")
			db, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec("CREATE TRIGGER reject_cleanup BEFORE UPDATE ON scheduled_messages WHEN new.state='released' AND new.envelope IS NULL BEGIN SELECT RAISE(ABORT, 'fixture'); END"); err != nil {
				t.Fatal(err)
			}
			lid := types.NewJID("100000000001", types.HiddenUserServer)
			sealed.Info.Sender, sealed.Info.Chat = lid, lid
			reveal.SenderJID, reveal.ChatJID = lid, lid
			if !handle(sealed) || handle(reveal) || len(hooks) != 0 {
				t.Fatal("confirmed incomplete release")
			}
			if _, err = db.Exec("DROP TRIGGER reject_cleanup"); err != nil {
				t.Fatal(err)
			}
			a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
			cancel := ackTestMessage("cancel")
			cancel.Info.Timestamp = sealed.Info.Timestamp.Add(time.Minute)
			cancel.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
			if canceled {
				if !handle(cancel) || !handle(sealed) || !handle(reveal) || len(hooks) != 0 {
					t.Fatal("canceled release replayed")
				}
				got, err := a.db.SearchMessages(store.SearchMessagesParams{Query: "unconfirmed"})
				if err != nil || len(got) != 0 {
					t.Fatalf("visible rows=%d err=%v", len(got), err)
				}
			}
			next, fresh := scheduledFixture(t, "future", "replacement", "updated")
			next.Info.Timestamp = cancel.Info.Timestamp.Add(time.Minute)
			if !handle(next) || !handle(fresh) || len(hooks) != 1 || hooks[0].Message.Text != "updated" {
				t.Fatal("replacement blocked")
			}
		})
	}
}

func TestScheduledLiveRevealAfterHistory(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "live")
	h := historySyncWithTextMessages(ackTestChat(), sealed.Info.Timestamp, "future")
	h.Data.Conversations[0].Messages[0].Message.Message = sealed.Message
	if !handle(h) || !handle(reveal) || !handle(reveal) || len(hooks) != 1 {
		t.Fatalf("live webhook count %d", len(hooks))
	}
	chat, err := a.db.GetChat(ackTestChat().String())
	if err != nil || chat.UnreadCount != 1 {
		t.Fatalf("unread=%d err=%v", chat.UnreadCount, err)
	}
}

func TestScheduledAliasMergeKeepsCompletedRelease(t *testing.T) {
	dir := t.TempDir()
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, dir, &hooks)
	sealed, reveal := scheduledFixture(t, "future", "key", "once")
	lid := types.NewJID("100000000001", types.HiddenUserServer)
	sealed.Info.Sender, sealed.Info.Chat = lid, lid
	reveal.ChatJID, reveal.SenderJID = lid, lid
	if !handle(sealed) || !handle(reveal) || len(hooks) != 1 {
		t.Fatal("first release failed")
	}
	sealed.Info.Sender, sealed.Info.Chat = ackTestChat(), ackTestChat()
	reveal.ChatJID, reveal.SenderJID = ackTestChat(), ackTestChat()
	if !handle(sealed) || !handle(reveal) || len(hooks) != 1 {
		t.Fatal("replay under a different address caused a duplicate webhook")
	}
	if n, err := a.db.CountMessages(); err != nil || n != 1 {
		t.Fatalf("messages=%d err=%v", n, err)
	}
	a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
	if !handle(scheduledRecheck{}) || !handle(reveal) || len(hooks) != 1 {
		t.Fatalf("webhook count %d", len(hooks))
	}
}

func TestScheduledEarlierRevokeAcrossAliases(t *testing.T) {
	var hooks []syncWebhookEvent
	a, handle := scheduledHandler(t, t.TempDir(), &hooks)
	lid := types.NewJID("100000000001", types.HiddenUserServer)
	revoke := ackTestMessage("revoke")
	revoke.Info.Sender, revoke.Info.Chat = lid, lid
	revoke.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("future"), FromMe: proto.Bool(true)}}}
	if !handle(revoke) {
		t.Fatal("revoke refused")
	}
	hooks = nil
	a.wa.(*fakeWA).lids = map[types.JID]types.JID{lid: ackTestChat()}
	sealed, reveal := scheduledFixture(t, "future", "key", "revoked")
	if !handle(sealed) || !handle(reveal) || len(hooks) != 0 {
		t.Fatal("revoked message released")
	}
}

func TestScheduledReleaseResolvesEarlierEdit(t *testing.T) {
	a, f, _, _ := ackTestHandler(t, ackTestSetup{})
	sealed, reveal := scheduledFixture(t, "future", "key", "original")
	edit := ackTestMessage("edit")
	edit.Info.Timestamp = reveal.ScheduledTimestamp.Add(time.Minute)
	edit.Message = secretEditEnvelope(ackTestChat(), "future")
	f.decryptSecretFunc = func(*events.Message) (*waE2E.Message, error) { return decryptedProtocolEdit("updated"), nil }
	if !f.emitForAck(sealed) || !f.emitForAck(edit) || !f.emitForAck(reveal) {
		t.Fatal("delivery refused")
	}
	requireUnread(t, a, ackTestChat(), true, 1)
	got, err := a.db.GetMessage(ackTestChat().String(), "future")
	if err != nil || got.Text != "updated" || !got.Timestamp.Equal(reveal.ScheduledTimestamp.Time) {
		t.Fatalf("edited=%q timestamp=%v err=%v", got.Text, got.Timestamp, err)
	}
}

func TestScheduledPendingPartHonorsSizeCap(t *testing.T) {
	_, f, _, limits := ackTestHandler(t, ackTestSetup{limits: func(a *App, cancel context.CancelFunc) *syncStorageLimits {
		size, err := a.dbDiskSize()
		if err != nil {
			t.Fatal(err)
		}
		return &syncStorageLimits{app: a, opts: SyncOptions{MaxDBSizeBytes: size + 1}, cancel: cancel}
	}})
	sealed, _ := scheduledFixture(t, "future", "key", strings.Repeat("x", 256*1024))
	if !f.emitForAck(sealed) || limits.Err() == nil {
		t.Fatalf("pending delivery did not stop at cap: %v", limits.Err())
	}
}
