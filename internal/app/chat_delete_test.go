package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
)

func deleteChatTestApp(t *testing.T) (*App, *fakeWA) {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	return a, f
}

func storeChatMessage(t *testing.T, a *App, chat types.JID, id string, at time.Time, fromMe bool) {
	t.Helper()
	sender := chat.String()
	if fromMe {
		sender = ""
	}
	if err := a.db.UpsertChat(chat.String(), "dm", "Greta Sala", at); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	if err := a.db.UpsertMessage(store.UpsertMessageParams{
		ChatJID:   chat.String(),
		MsgID:     id,
		SenderJID: sender,
		Timestamp: at,
		FromMe:    fromMe,
		Text:      "text " + id,
	}); err != nil {
		t.Fatalf("UpsertMessage %s: %v", id, err)
	}
}

func deleteChatCalls(f *fakeWA) []fakeDeleteChatCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeDeleteChatCall(nil), f.deleteChatCalls...)
}

func TestDeleteChatNamesTheNewestStoredMessageAtOrBeforeThrough(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550006666", Server: types.DefaultUserServer}
	lid := types.JID{User: "200000000000006", Server: types.HiddenUserServer}
	f.lids[lid] = chat
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "theirs", through.Add(-time.Hour), false)
	storeChatMessage(t, a, chat, "mine", through.Add(-time.Minute), true)

	deleted, err := a.DeleteChat(context.Background(), chat, through.Add(750*time.Millisecond))
	if err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	if deleted.Chat != chat || deleted.LastMessageID != "mine" || !deleted.Through.Equal(through.Add(-time.Minute)) {
		t.Fatalf("deleted = %+v, want mine at %s", deleted, through.Add(-time.Minute))
	}
	calls := deleteChatCalls(f)
	if len(calls) != 1 {
		t.Fatalf("delete calls = %+v, want one", calls)
	}
	call := calls[0]
	if call.target != lid || !call.lastMsgTS.Equal(through.Add(-time.Minute)) {
		t.Fatalf("delete call = %+v, want %s through %s", call, lid, through.Add(-time.Minute))
	}
	if key := call.lastMsgKey; key == nil || key.GetID() != "mine" || !key.GetFromMe() || key.GetRemoteJID() != chat.String() || key.GetParticipant() != "" {
		t.Fatalf("last message key = %+v, want his own message in %s", call.lastMsgKey, chat)
	}

	f.mu.Lock()
	fetches := append([]fakeAppStateFetch(nil), f.appStateFetches...)
	f.mu.Unlock()
	if len(fetches) == 0 || fetches[0].name != string(appstate.WAPatchRegularHigh) {
		t.Fatalf("app state fetches = %+v, want regular_high synced before the delete", fetches)
	}
}

func TestDeleteChatRefusesWhenTheStoreHoldsALaterMessage(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550007777", Server: types.DefaultUserServer}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "seen", through.Add(-time.Hour), false)
	storeChatMessage(t, a, chat, "unseen", through.Add(time.Second), false)

	_, err := a.DeleteChat(context.Background(), chat, through)
	var refusal *ChatDeleteRefusal
	if !errors.As(err, &refusal) || refusal.Code != ChatDeleteNewerMessages {
		t.Fatalf("error = %v, want a %s refusal", err, ChatDeleteNewerMessages)
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}

// A message that waited for this device and is stored as a standalone command
// connects refuses the delete, although no sync ran.
func TestDeleteChatRefusesWhenALaterMessageWasQueued(t *testing.T) {
	a, f := newFakeSyncApp(t)
	queued := ackTestMessage("queued")
	chat := queued.Info.Chat
	f.lids[types.JID{User: "200000000000067", Server: types.HiddenUserServer}] = chat
	through := queued.Info.Timestamp.Add(-time.Minute)
	storeChatMessage(t, a, chat, "seen", through, false)
	f.connectEvents = []any{queued}
	if err := a.Connect(t.Context(), false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	_, err := a.DeleteChat(t.Context(), chat, through)
	var refusal *ChatDeleteRefusal
	if !errors.As(err, &refusal) || refusal.Code != ChatDeleteNewerMessages {
		t.Fatalf("error = %v, want a %s refusal", err, ChatDeleteNewerMessages)
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}

func TestDeleteChatRefusesAChatTheStoreDoesNotHold(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550008888", Server: types.DefaultUserServer}

	_, err := a.DeleteChat(context.Background(), chat, time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC))
	var refusal *ChatDeleteRefusal
	if !errors.As(err, &refusal) || refusal.Code != ChatDeleteNotFound {
		t.Fatalf("error = %v, want a %s refusal", err, ChatDeleteNotFound)
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}

func TestDeleteChatRefusesEveryChatButAOneToOne(t *testing.T) {
	for name, chat := range map[string]types.JID{
		"group":      {User: "120363000000000001", Server: types.GroupServer},
		"status":     types.StatusBroadcastJID,
		"broadcast":  {User: "1700000000", Server: types.BroadcastServer},
		"newsletter": {User: "120363000000000002", Server: types.NewsletterServer},
		"bot":        {User: "13135550002", Server: types.BotServer},
		// A legacy bot number sits on the phone-number server: only the SDK's
		// bot classifier tells it from a person, with a device part or without.
		"legacy bot":        types.MetaAIJID,
		"legacy bot device": {User: types.MetaAIJID.User, Device: 2, Server: types.DefaultUserServer},
	} {
		t.Run(name, func(t *testing.T) {
			a, f := deleteChatTestApp(t)
			// Stored, so that only the refusal stops the delete.
			if err := a.db.UpsertChat(chat.ToNonAD().String(), "group", "Sailing club", time.Now()); err != nil {
				t.Fatalf("UpsertChat: %v", err)
			}
			_, err := a.DeleteChat(context.Background(), chat, time.Now())
			var refusal *ChatDeleteRefusal
			if !errors.As(err, &refusal) || refusal.Code != ChatDeleteNotOneToOne {
				t.Fatalf("error = %v, want a %s refusal", err, ChatDeleteNotOneToOne)
			}
			f.mu.Lock()
			fetches := len(f.appStateFetches)
			f.mu.Unlock()
			if calls := deleteChatCalls(f); len(calls) != 0 || fetches != 0 {
				t.Fatalf("delete calls = %+v, app state fetches = %d; want WhatsApp untouched", calls, fetches)
			}
		})
	}
}

func TestDeleteChatWithoutAStoredMessageReachesThroughTheTime(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550009999", Server: types.DefaultUserServer}
	f.lids[types.JID{User: "200000000000009", Server: types.HiddenUserServer}] = chat
	if err := a.db.UpsertChat(chat.String(), "dm", "Lia Conti", time.Time{}); err != nil {
		t.Fatalf("UpsertChat: %v", err)
	}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)

	deleted, err := a.DeleteChat(context.Background(), chat, through.Add(400*time.Millisecond))
	if err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	if deleted.LastMessageID != "" || !deleted.Through.Equal(through) {
		t.Fatalf("deleted = %+v, want no message and the time's second", deleted)
	}
	calls := deleteChatCalls(f)
	if len(calls) != 1 || calls[0].lastMsgKey != nil || !calls[0].lastMsgTS.Equal(through) {
		t.Fatalf("delete calls = %+v, want one keyless range through %s", calls, through)
	}
}

func TestDeleteChatOfALIDReadsThePhoneNumberRows(t *testing.T) {
	a, f := deleteChatTestApp(t)
	pn := types.JID{User: "15550001212", Server: types.DefaultUserServer}
	lid := types.JID{User: "200000000000002", Server: types.HiddenUserServer}
	f.lids[lid] = pn
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, pn, "pn-last", through.Add(-time.Minute), false)

	deleted, err := a.DeleteChat(context.Background(), lid, through)
	if err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	if deleted.Chat != lid || deleted.LastMessageID != "pn-last" {
		t.Fatalf("deleted = %+v, want the LID asked for, through the phone number's message", deleted)
	}
	calls := deleteChatCalls(f)
	if len(calls) != 1 || calls[0].target != lid || calls[0].lastMsgKey.GetRemoteJID() != pn.String() {
		t.Fatalf("delete calls = %+v, want the LID with the stored message's key", calls)
	}

	storeChatMessage(t, a, pn, "pn-later", through.Add(time.Minute), false)
	_, err = a.DeleteChat(context.Background(), lid, through)
	var refusal *ChatDeleteRefusal
	if !errors.As(err, &refusal) || refusal.Code != ChatDeleteNewerMessages {
		t.Fatalf("error = %v, want a later phone-number message to refuse the LID's delete", err)
	}
}

func TestDeleteChatOfAPhoneNumberTargetsItsLID(t *testing.T) {
	a, f := deleteChatTestApp(t)
	pn := types.JID{User: "15550001212", Server: types.DefaultUserServer}
	lid := types.JID{User: "200000000000002", Server: types.HiddenUserServer}
	f.lids[lid] = pn
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, pn, "pn-last", through, false)

	deleted, err := a.DeleteChat(context.Background(), pn, through)
	if err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	if deleted.Chat != pn || deleted.LastMessageID != "pn-last" {
		t.Fatalf("deleted = %+v, want the phone number asked for", deleted)
	}
	calls := deleteChatCalls(f)
	if len(calls) != 1 || calls[0].target != lid || calls[0].lastMsgKey.GetRemoteJID() != pn.String() {
		t.Fatalf("delete calls = %+v, want the LID with the stored message's key", calls)
	}
}

func TestDeleteChatRefusesAPhoneNumberWithoutAKnownLID(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550002323", Server: types.DefaultUserServer}
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "last", through, false)

	_, err := a.DeleteChat(context.Background(), chat, through)
	var refusal *ChatDeleteRefusal
	if !errors.As(err, &refusal) || refusal.Code != ChatDeleteLIDUnknown {
		t.Fatalf("error = %v, want a %s refusal", err, ChatDeleteLIDUnknown)
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}

// With the mapping unreadable, the chat's rows under its phone number, a later
// message among them, would go unseen.
func TestDeleteChatStopsWhenTheChatsMappingCannotBeRead(t *testing.T) {
	pn := types.JID{User: "15550001212", Server: types.DefaultUserServer}
	lid := types.JID{User: "200000000000002", Server: types.HiddenUserServer}
	for name, chat := range map[string]types.JID{"LID": lid, "phone number": pn} {
		t.Run(name, func(t *testing.T) {
			a, f := deleteChatTestApp(t)
			f.lids[lid] = pn
			through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
			storeChatMessage(t, a, chat, "seen", through, false)
			f.chatAliasErr = errors.New("session database is locked")

			_, err := a.DeleteChat(context.Background(), chat, through)
			if !errors.Is(err, f.chatAliasErr) {
				t.Fatalf("error = %v, want the failed mapping read", err)
			}
			if calls := deleteChatCalls(f); len(calls) != 0 {
				t.Fatalf("delete calls = %+v, want none", calls)
			}
		})
	}
}

func TestDeleteChatReturnsWhatsAppsError(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550003434", Server: types.DefaultUserServer}
	f.lids[types.JID{User: "200000000000034", Server: types.HiddenUserServer}] = chat
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "last", through.Add(-time.Minute), false)

	for name, tt := range map[string]struct {
		err     error
		unknown bool
	}{
		"rejected":  {err: fmt.Errorf("%w (regular_high): 500", whatsmeow.ErrAppStateUpdate)},
		"not sent":  {err: fmt.Errorf("%w: %w", wa.ErrNotSubmitted, wa.ErrNotConnected)},
		"no answer": {err: whatsmeow.ErrIQTimedOut, unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			f.deleteChatErr = tt.err
			_, err := a.DeleteChat(context.Background(), chat, through)
			var refusal *ChatDeleteRefusal
			if !errors.Is(err, tt.err) || errors.As(err, &refusal) {
				t.Fatalf("error = %v, want WhatsApp's failure, not a refusal", err)
			}
			if got := strings.Contains(err.Error(), "may still have gone through"); got != tt.unknown {
				t.Fatalf("error = %v, outcome unknown = %v, want %v", err, got, tt.unknown)
			}
			if got := strings.Contains(err.Error(), "nothing was deleted"); got == tt.unknown {
				t.Fatalf("error = %v, want it to say whether something was deleted", err)
			}
		})
	}
}

// WhatsApp took the delete, so a failure to catch up afterwards is a warning,
// and what is missing is fetched again before the next change.
func TestDeleteChatWarnsWhenOnlyTheLocalUpdateFails(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550003535", Server: types.DefaultUserServer}
	f.lids[types.JID{User: "200000000000035", Server: types.HiddenUserServer}] = chat
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "last", through, false)
	pending := func() bool {
		t.Helper()
		required, err := a.db.AppStateRecoveryRequired(string(appstate.WAPatchRegularHigh))
		if err != nil {
			t.Fatal(err)
		}
		return required
	}

	deleted, err := a.DeleteChat(context.Background(), chat, through)
	if err != nil || deleted.StoreWarning != nil || pending() {
		t.Fatalf("deleted = %+v, error = %v, pending = %v; want a settled delete", deleted, err, pending())
	}
	fetchErr := errors.New("connection lost")
	f.appStateFetchErrs = []error{nil, fetchErr}
	deleted, err = a.DeleteChat(context.Background(), chat, through)
	if err != nil || deleted.LastMessageID != "last" || !errors.Is(deleted.StoreWarning, fetchErr) || !pending() {
		t.Fatalf("deleted = %+v, error = %v, pending = %v; want the delete with a warning", deleted, err, pending())
	}
	if calls := deleteChatCalls(f); len(calls) != 2 {
		t.Fatalf("delete calls = %+v, want one each", calls)
	}
}

func TestDeleteChatSaysThatAFailedPreparationDeletedNothing(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550003636", Server: types.DefaultUserServer}
	f.lids[types.JID{User: "200000000000036", Server: types.HiddenUserServer}] = chat
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, chat, "last", through, false)
	f.appStateFetchErr = errors.New("connection lost")

	_, err := a.DeleteChat(context.Background(), chat, through)
	if !errors.Is(err, f.appStateFetchErr) || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("error = %v, want the failed sync and that nothing was deleted", err)
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}

// storelessLIDs is a client whose own store has no mapping yet.
type storelessLIDs struct{ *fakeWA }

func (storelessLIDs) LocalChatAlias(context.Context, types.JID) (types.JID, error) {
	return types.EmptyJID, nil
}

func TestDeleteChatAsksWhatsAppForALIDTheStoreDoesNotHold(t *testing.T) {
	a, f := deleteChatTestApp(t)
	a.wa = storelessLIDs{f}
	pn := types.JID{User: "15550003737", Server: types.DefaultUserServer}
	lid := types.JID{User: "200000000000037", Server: types.HiddenUserServer}
	f.lids[lid] = pn
	through := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	storeChatMessage(t, a, pn, "last", through, false)

	if _, err := a.DeleteChat(context.Background(), pn, through); err != nil {
		t.Fatalf("DeleteChat: %v", err)
	}
	if calls := deleteChatCalls(f); len(calls) != 1 || calls[0].target != lid {
		t.Fatalf("delete calls = %+v, want one for %s", calls, lid)
	}
}

func TestDeleteChatNeedsATime(t *testing.T) {
	a, f := deleteChatTestApp(t)
	chat := types.JID{User: "15550005656", Server: types.DefaultUserServer}
	storeChatMessage(t, a, chat, "last", time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC), false)

	if _, err := a.DeleteChat(context.Background(), chat, time.Time{}); err == nil {
		t.Fatal("DeleteChat without a time: want an error")
	}
	if calls := deleteChatCalls(f); len(calls) != 0 {
		t.Fatalf("delete calls = %+v, want none", calls)
	}
}
