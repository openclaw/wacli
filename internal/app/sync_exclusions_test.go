package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSyncExclusions(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	ctx := context.Background()
	chat := types.NewJID("123", types.DefaultUserServer)
	lid := types.NewJID("124", types.HiddenUserServer)
	f.lids[lid] = chat
	group := types.NewJID("456", types.GroupServer)
	parent := types.NewJID("789", types.GroupServer)
	info := &types.GroupInfo{JID: group}
	info.LinkedParentJID = parent
	f.groups[group] = info
	x, err := ParseSyncExclusions([]string{chat.String(), "333@g.us"}, []string{parent.String()})
	if err != nil {
		t.Fatal(err)
	}
	if a.excludedFromSync(ctx, SyncExclusions{}, group, "") || f.groupInfoCalls != 0 {
		t.Fatal("default should not resolve groups")
	}
	for _, j := range []types.JID{chat, lid, parent, group, types.NewJID("unknown", types.GroupServer)} {
		if !a.excludedFromSync(ctx, x, j, "") {
			t.Errorf("not excluded: %v", j)
		}
	}
	other := types.NewJID("888", types.GroupServer)
	f.groups[other] = &types.GroupInfo{JID: other}
	if a.excludedFromSync(ctx, x, other, "") || !a.excludedFromSync(ctx, x, other, parent.String()) {
		t.Fatal("unexpected history parent handling")
	}
	if _, err := ParseSyncExclusions([]string{"not-a-jid"}, nil); err == nil {
		t.Fatal("accepted invalid JID")
	}
	if _, err := ParseSyncExclusions(nil, []string{chat.String()}); err == nil {
		t.Fatal("accepted DM as community")
	}
}

func TestSyncExclusionsBeforeMessageSideEffects(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	chat := types.NewJID("123", types.DefaultUserServer)
	allowed := types.NewJID("456", types.DefaultUserServer)
	x, err := ParseSyncExclusions([]string{chat.String()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := SyncOptions{Exclusions: x, DownloadMedia: true}
	var stored, last atomic.Int64
	media := func(string, string) { t.Fatal("downloaded excluded media") }
	webhook := func(wa.ParsedMessage) { t.Fatal("sent excluded webhook") }
	ts := time.Unix(1700000000, 0)
	msg := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "photo", Timestamp: ts}, Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), URL: proto.String("https://example.org/photo")}}}
	a.handleLiveSyncMessage(context.Background(), opts, msg, &stored, media, webhook)
	hs := historySyncWithTextMessages(chat, ts, "private")
	hs.Data.Conversations = append(hs.Data.Conversations, historySyncWithTextMessages(allowed, ts, "public").Data.Conversations...)
	a.handleHistorySync(context.Background(), opts, hs, &stored, &last, media)
	if stored.Load() != 1 {
		t.Fatalf("stored %d messages", stored.Load())
	}
	for _, id := range []string{"private", "photo"} {
		if _, err := a.db.GetMessage(chat.String(), id); err == nil {
			t.Fatal("excluded message persisted")
		}
	}
	if _, err := a.db.GetMessage(allowed.String(), "public"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncExclusionsDeviceSentLive(t *testing.T) {
	self := types.NewJID("111", types.DefaultUserServer)
	dest := types.NewJID("222", types.DefaultUserServer)
	for _, excluded := range []types.JID{self, dest} {
		t.Run(excluded.String(), func(t *testing.T) {
			a := newTestApp(t)
			a.wa = newFakeWA()
			x, err := ParseSyncExclusions([]string{excluded.String()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			v := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: self, Sender: self}, DeviceSentMeta: &types.DeviceSentMeta{DestinationJID: dest.String()}, ID: "linked", Timestamp: time.Unix(1700000000, 0)}, Message: &waE2E.Message{Conversation: proto.String("linked")}}
			var stored atomic.Int64
			hooks := 0
			a.handleLiveSyncMessage(context.Background(), SyncOptions{Exclusions: x}, v, &stored, nil, func(pm wa.ParsedMessage) {
				hooks++
				if pm.Chat != dest {
					t.Fatal("wrong webhook destination")
				}
			})
			want := 0
			if excluded == self {
				want = 1
			}
			if int(stored.Load()) != want || hooks != want {
				t.Fatalf("stores=%d webhooks=%d want %d", stored.Load(), hooks, want)
			}
		})
	}
}
