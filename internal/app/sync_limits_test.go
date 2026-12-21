package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func syncToMessageLimit(t *testing.T, a *App, limit int64) {
	t.Helper()
	res, err := a.Sync(t.Context(), SyncOptions{Mode: SyncModeFollow, MaxMessages: limit})
	want := fmt.Sprintf("sync storage limit reached: message is %d, limit is %d", limit, limit)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Sync error = %v, want %q", err, want)
	}
	if res.MessagesStored != limit {
		t.Fatalf("MessagesStored = %d, want %d", res.MessagesStored, limit)
	}
}

func TestSyncStopsAtMaxMessages(t *testing.T) {
	a, f := newFakeSyncApp(t)
	chat := types.NewJID("123", types.DefaultUserServer)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	f.connectEvents = []any{historySyncWithTextMessages(chat, base, "m1", "m2", "m3")}

	syncToMessageLimit(t, a, 2)
	if n, err := a.db.CountMessages(); err != nil || n != 2 {
		t.Fatalf("db messages = %d, err=%v; want 2", n, err)
	}
}

func TestSyncFlushesHistoryPollsAtMaxMessages(t *testing.T) {
	a, f := newFakeSyncApp(t)
	chat := types.NewJID("123", types.DefaultUserServer)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	creation := &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false), ID: proto.String("poll-limit"),
		},
		MessageTimestamp: proto.Uint64(uint64(base.Unix())),
		Message: &waProto.Message{
			PollCreationMessageV3: &waProto.PollCreationMessage{
				Name: proto.String("Limit poll?"),
				Options: []*waProto.PollCreationMessage_Option{
					{OptionName: proto.String("Yes")},
					{OptionName: proto.String("No")},
				},
			},
		},
	}
	after := historyMessage(chat, "after-limit", false, base.Add(time.Second), "text after-limit")
	f.connectEvents = []any{historySyncOf(chat, creation, after.Message)}

	syncToMessageLimit(t, a, 1)
	poll, err := a.db.GetPoll(chat.String(), "poll-limit")
	if err != nil {
		t.Fatalf("GetPoll after limit cancellation: %v", err)
	}
	if poll.Question != "Limit poll?" {
		t.Fatalf("poll question = %q", poll.Question)
	}
}

func TestSyncFlushesFinalPollVoteAtMaxMessages(t *testing.T) {
	chat := types.NewJID("123", types.DefaultUserServer)
	voter := types.NewJID("777", types.DefaultUserServer)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	const pollID, voteID = "poll-limit", "vote-limit"
	for _, tc := range []struct {
		name  string
		event any
	}{
		{"history", historySyncOf(chat, historyPollVote(chat, voter, base, pollID, voteID))},
		{"live", livePollVote(chat, voter, base, pollID, voteID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, f := newFakeSyncApp(t)
			if err := a.db.UpsertPoll(store.Poll{
				ChatJID: chat.String(), MsgID: pollID, SenderJID: chat.String(),
				Question: "Final limit?", Options: []string{"Yes", "No"}, SelectableCount: 1, CreatedAt: base,
			}); err != nil {
				t.Fatal(err)
			}
			f.decryptPollVoteFunc = func(*events.Message) (*waE2E.PollVoteMessage, error) {
				return &waE2E.PollVoteMessage{SelectedOptions: whatsmeow.HashPollOptions([]string{"Yes"})}, nil
			}
			f.connectEvents = []any{tc.event}

			syncToMessageLimit(t, a, 1)
			votes, err := a.db.ListPollVotes(chat.String(), pollID)
			if err != nil {
				t.Fatal(err)
			}
			if len(votes) != 1 || votes[0].VoterJID != voter.String() || votes[0].VoteMsgID != voteID ||
				!slices.Equal(votes[0].Selected, []string{"Yes"}) {
				t.Fatalf("votes = %+v", votes)
			}
		})
	}
}

func TestSyncRejectsExistingDBOverSizeLimit(t *testing.T) {
	a, f := newFakeSyncApp(t)

	_, err := a.Sync(context.Background(), SyncOptions{
		Mode:           SyncModeOnce,
		AllowQR:        false,
		MaxDBSizeBytes: 1,
	})
	if err == nil || !strings.Contains(err.Error(), "sync storage limit reached: database size") {
		t.Fatalf("Sync error = %v", err)
	}
	if f.IsConnected() {
		t.Fatal("sync connected before rejecting oversized DB")
	}
}

func TestSyncWarnsWhenStorageUncapped(t *testing.T) {
	a, _ := newFakeSyncApp(t)

	out := captureStderr(t, func() {
		_, err := a.Sync(context.Background(), SyncOptions{
			Mode:         SyncModeOnce,
			AllowQR:      false,
			IdleExit:     time.Millisecond,
			WarnNoLimits: true,
		})
		if err != nil {
			t.Fatalf("Sync: %v", err)
		}
	})
	if !strings.Contains(out, "warning: sync storage is uncapped") {
		t.Fatalf("stderr = %q", out)
	}
}

func livePollVote(chat, voter types.JID, ts time.Time, pollID, voteID string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   chat,
				Sender: voter,
			},
			ID:        voteID,
			Timestamp: ts,
		},
		Message: pollVotePayload(chat, pollID),
	}
}

func pollVotePayload(chat types.JID, pollID string) *waProto.Message {
	return &waProto.Message{PollUpdateMessage: &waProto.PollUpdateMessage{
		PollCreationMessageKey: &waCommon.MessageKey{
			ID: proto.String(pollID), RemoteJID: proto.String(chat.String()),
		},
	}}
}

func historyPollVote(chat, voter types.JID, ts time.Time, pollID, voteID string) *waWeb.WebMessageInfo {
	return &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{
			RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(false), ID: proto.String(voteID),
		},
		Participant:      proto.String(voter.String()),
		MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
		Message:          pollVotePayload(chat, pollID),
	}
}

func historySyncWithTextMessages(chat types.JID, start time.Time, ids ...string) *events.HistorySync {
	msgs := make([]*waWeb.WebMessageInfo, len(ids))
	for i, id := range ids {
		at := start.Add(time.Duration(i) * time.Second)
		msgs[i] = historyMessage(chat, id, false, at, "text "+id).Message
	}
	return historySyncOf(chat, msgs...)
}
