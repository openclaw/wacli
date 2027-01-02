package app

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSentByAIFollowsStoredMessage(t *testing.T) {
	dir := t.TempDir()
	chat := ackTestChat().String()
	open := func(marks map[types.MessageID]string) *App {
		t.Helper()
		a, err := New(Options{StoreDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		f := newFakeWA()
		f.aiMarks = marks
		a.wa = f
		return a
	}
	deliver := func(a *App, evt *events.Message) string {
		t.Helper()
		webhook := "no webhook"
		if !a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, func(pm wa.ParsedMessage) {
			webhook = a.newSyncWebhookPayload(t.Context(), pm).SentByAI
		}) {
			t.Fatalf("%s refused", evt.Info.ID)
		}
		return webhook
	}
	contentless := func(id string) *events.Message {
		evt := ackTestMessage(id)
		evt.Message = &waE2E.Message{}
		return evt
	}
	raw, err := sql.Open("sqlite3", filepath.Join(dir, "wacli.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	column := func(id string) (mark sql.NullString, journal int) {
		t.Helper()
		if err := raw.QueryRow(`SELECT sent_by_ai,(SELECT count(*) FROM message_changes WHERE msg_id=?1) FROM messages WHERE msg_id=?1`, id).Scan(&mark, &journal); err != nil {
			t.Fatal(err)
		}
		return mark, journal
	}

	a := open(map[types.MessageID]string{"marked": "meta", "purged": "meta"})
	for _, id := range []string{"marked", "purged", "late"} {
		deliver(a, ackTestMessage(id))
	}
	if err := a.db.MarkMessageRevoked(chat, "purged"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.PurgeMessage(chat, "purged"); err != nil {
		t.Fatal(err)
	}
	a.Close()

	a = open(map[types.MessageID]string{"purged": "meta", "late": "third_party"})
	defer a.Close()
	if got := deliver(a, ackTestMessage("marked")); got != "meta" {
		t.Errorf("unmarked replay after restart: webhook sent_by_ai=%q, want meta", got)
	}
	if got := deliver(a, ackTestMessage("purged")); got != "" {
		t.Errorf("marked replay of a purged message: webhook sent_by_ai=%q", got)
	}
	_, before := column("late")
	if got := deliver(a, contentless("late")); got != "no webhook" {
		t.Errorf("contentless replay sent a webhook with sent_by_ai=%q", got)
	}
	row, err := a.db.GetMessage(chat, "late")
	if err != nil || row.SentByAI != "third_party" || row.Text != "hello" {
		t.Errorf("contentless marked replay left sent_by_ai=%q text=%q err=%v", row.SentByAI, row.Text, err)
	}
	if _, after := column("late"); after-before != 1 {
		t.Errorf("late mark added %d journal entries, want 1", after-before)
	}
	deliver(a, contentless("purged"))
	if mark, _ := column("purged"); mark.Valid {
		t.Errorf("purged row stores sent_by_ai=%q", mark.String)
	}
}

func TestLateAIMarkRespectsDatabaseSizeLimit(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	evt := ackTestMessage("late")
	if !a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, nil) {
		t.Fatal("first delivery refused")
	}
	f.aiMarks = map[types.MessageID]string{"late": "meta"}
	evt.Message = &waE2E.Message{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	limits := &syncStorageLimits{app: a, opts: SyncOptions{MaxDBSizeBytes: 1}, cancel: cancel}
	if a.handleLiveSyncMessage(ctx, SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, nil, limits) {
		t.Error("over-limit mark update was acknowledged")
	}
	if limits.Err() == nil {
		t.Error("over-limit mark update did not stop sync")
	}
	if row, err := a.db.GetMessage(ackTestChat().String(), "late"); err != nil || row.SentByAI != "" {
		t.Errorf("over-limit mark update stored sent_by_ai=%q err=%v", row.SentByAI, err)
	}
}

func TestLateAIMarkOnPurgedMessageIgnoresDatabaseSizeLimit(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	evt := ackTestMessage("purged")
	if !a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, nil) {
		t.Fatal("first delivery refused")
	}
	chat := ackTestChat().String()
	if err := a.db.MarkMessageRevoked(chat, "purged"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.PurgeMessage(chat, "purged"); err != nil {
		t.Fatal(err)
	}
	f.aiMarks = map[types.MessageID]string{"purged": "meta"}
	evt.Message = &waE2E.Message{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	limits := &syncStorageLimits{app: a, opts: SyncOptions{MaxDBSizeBytes: 1}, cancel: cancel}
	if !a.handleLiveSyncMessage(ctx, SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, nil, limits) {
		t.Error("repeat of a purged message was not acknowledged")
	}
	if err := limits.Err(); err != nil {
		t.Errorf("repeat of a purged message stopped sync: %v", err)
	}
	if row, err := a.db.GetMessage(chat, "purged"); err != nil || row.SentByAI != "" {
		t.Errorf("purged message sent_by_ai=%q err=%v", row.SentByAI, err)
	}
}

func TestScheduledReleaseKeepsAIMark(t *testing.T) {
	t.Run("live envelope across restart", func(t *testing.T) {
		dir := t.TempDir()
		var hooks []syncWebhookEvent
		sealed, reveal := scheduledFixture(t, "future", "key", "tomorrow")
		a, handle := scheduledHandler(t, dir, &hooks)
		a.wa.(*fakeWA).aiMarks = map[types.MessageID]string{"future": "third_party"}
		if !handle(sealed) {
			t.Fatal("envelope refused")
		}
		a.Close()
		a, handle = scheduledHandler(t, dir, &hooks)
		if !handle(reveal) {
			t.Fatal("reveal refused")
		}
		row, err := a.db.GetMessage(ackTestChat().String(), "future")
		if err != nil || row.Text != "tomorrow" || row.SentByAI != "third_party" {
			t.Fatalf("released text=%q sent_by_ai=%q err=%v", row.Text, row.SentByAI, err)
		}
		if len(hooks) != 1 || a.newSyncWebhookPayload(t.Context(), hooks[0].Message).SentByAI != "third_party" {
			t.Fatalf("hooks=%+v", hooks)
		}
	})
	for _, keyFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "history envelope then key", true: "key then history envelope"}[keyFirst], func(t *testing.T) {
			var hooks []syncWebhookEvent
			a, handle := scheduledHandler(t, t.TempDir(), &hooks)
			sealed, reveal := scheduledFixture(t, "future", "key", "history")
			history := historySyncWithTextMessages(ackTestChat(), sealed.Info.Timestamp, "future")
			history.Data.Conversations[0].Messages[0].Message.Message = sealed.Message
			history.Data.Conversations[0].Messages[0].Message.Is1PBizBotMessage = proto.Bool(true)
			var first, second any = history, reveal
			if keyFirst {
				first, second = second, first
			}
			if !handle(first) || !handle(second) {
				t.Fatal("history refused")
			}
			row, err := a.db.GetMessage(ackTestChat().String(), "future")
			if err != nil || row.Text != "history" || row.SentByAI != "meta" {
				t.Fatalf("released text=%q sent_by_ai=%q err=%v", row.Text, row.SentByAI, err)
			}
		})
	}
}
