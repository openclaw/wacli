package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

var (
	privateGroup     = types.NewJID("12345-123", types.GroupServer)
	privateAuthor    = types.NewJID("15550000001", types.DefaultUserServer)
	privateAuthorLID = types.NewJID("20001", types.HiddenUserServer)
	privateOther     = types.NewJID("15550000002", types.DefaultUserServer)
	privateOtherLID  = types.NewJID("20002", types.HiddenUserServer)
	privateSelf      = types.NewJID("15550000009", types.DefaultUserServer)
	privateSelfLID   = types.NewJID("20009", types.HiddenUserServer)
)

// privateReplyWA records sends and knows exact phone/LID pairs, like the real
// resolver. Registration answers with the LID, as WhatsApp does for a chat
// that was migrated.
type privateReplyWA struct {
	*historyTextWA
	lidToPN    map[types.JID]types.JID
	pnToLID    map[types.JID]types.JID
	registered map[string]types.JID
	// lookup answers GetUserInfo by call number, starting at 1.
	lookup  func(call int) (types.JID, error)
	lookups int
}

func (w *privateReplyWA) ResolveLIDToPN(_ context.Context, jid types.JID) types.JID {
	if pn, ok := w.lidToPN[jid.ToNonAD()]; ok {
		return pn
	}
	return jid
}

func (w *privateReplyWA) ResolvePNToLID(_ context.Context, jid types.JID) types.JID {
	if lid, ok := w.pnToLID[jid.ToNonAD()]; ok {
		return lid
	}
	return jid
}

func (w *privateReplyWA) IsOnWhatsApp(_ context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
	if jid, ok := w.registered[phones[0]]; ok {
		return []types.IsOnWhatsAppResponse{{Query: phones[0], JID: jid, IsIn: true}}, nil
	}
	return nil, nil
}

func (w *privateReplyWA) CachedPNToLID(ctx context.Context, jid types.JID) types.JID {
	return w.ResolvePNToLID(ctx, jid)
}

func (w *privateReplyWA) GetUserInfo(_ context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
	if w.lookup == nil {
		return nil, nil
	}
	w.lookups++
	lid, err := w.lookup(w.lookups)
	if err != nil {
		return nil, err
	}
	return map[types.JID]types.UserInfo{jids[0]: {LID: lid}}, nil
}

func newPrivateReplyWA() *privateReplyWA {
	pairs := map[types.JID]types.JID{privateAuthorLID: privateAuthor, privateOtherLID: privateOther, privateSelfLID: privateSelf}
	w := &privateReplyWA{
		historyTextWA: &historyTextWA{sender: &recordingTextSender{linkedJID: privateSelf.String(), linkedLID: privateSelfLID}},
		lidToPN:       pairs,
		pnToLID:       map[types.JID]types.JID{},
	}
	for lid, pn := range pairs {
		w.pnToLID[pn] = lid
	}
	return w
}

func seedPrivateReplySource(t *testing.T, db *store.DB, p store.UpsertMessageParams) {
	t.Helper()
	if p.ChatJID == "" {
		p.ChatJID = privateGroup.String()
	}
	p.MsgID, p.Timestamp = "ORIGINAL", time.Now()
	if err := db.UpsertChat(p.ChatJID, "group", "Fixture", p.Timestamp); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMessage(p); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateReplyQuotesGroupMessageToItsAuthor(t *testing.T) {
	for _, tc := range []struct {
		name          string
		to            types.JID
		source        store.UpsertMessageParams
		replyToSender string
		forget        func(*privateReplyWA)
		allowSelf     bool
		wantStored    types.JID
	}{
		{name: "phone recipient and phone author", to: privateAuthor, source: store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"}, wantStored: privateAuthor},
		{name: "device suffix on stored author", to: privateAuthor, source: store.UpsertMessageParams{SenderJID: "15550000001:7@s.whatsapp.net", Text: "Original"}, wantStored: privateAuthor},
		{name: "LID recipient and phone author", to: privateAuthorLID, source: store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"}, wantStored: privateAuthor},
		{name: "phone recipient and LID author", to: privateAuthor, source: store.UpsertMessageParams{SenderJID: privateAuthorLID.String(), Text: "Original"}, wantStored: privateAuthor},
		{name: "unmapped but equal LIDs", to: privateAuthorLID, source: store.UpsertMessageParams{SenderJID: privateAuthorLID.String(), Text: "Original"}, forget: func(w *privateReplyWA) { w.lidToPN, w.pnToLID = nil, nil }, wantStored: privateAuthorLID},
		{name: "only phone to LID is mapped", to: privateAuthorLID, source: store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"}, forget: func(w *privateReplyWA) { w.lidToPN = nil }, wantStored: privateAuthorLID},
		{name: "matching reply-to-sender in the other form", to: privateAuthor, source: store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"}, replyToSender: privateAuthorLID.String(), wantStored: privateAuthor},
		{name: "own message to own phone chat", to: privateSelf, source: store.UpsertMessageParams{FromMe: true, Text: "Original"}, allowSelf: true, wantStored: privateSelf},
		{name: "own message to own LID chat", to: privateSelfLID, source: store.UpsertMessageParams{FromMe: true, Text: "Original"}, allowSelf: true, wantStored: privateSelf},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openSendTestDB(t)
			seedPrivateReplySource(t, db, tc.source)
			transport := newPrivateReplyWA()
			if tc.forget != nil {
				tc.forget(transport)
			}
			a := &fakeSendFileApp{wa: transport, db: db}
			id, warning, err := sendTextWithHistory(context.Background(), a, nil, tc.to, "reply", " ORIGINAL ", tc.replyToSender, nil, nil, textEphemeralOptions{}, textSendOptions{allowSelf: tc.allowSelf, replyToChat: " " + privateGroup.String() + " "})
			if err != nil || warning != nil {
				t.Fatalf("send error=%v warning=%v", err, warning)
			}
			sender := transport.sender
			if sender.textCalls != 0 || sender.protoCalls != 1 || sender.protoRecipient != tc.to {
				t.Fatalf("text=%d proto=%d recipient=%s", sender.textCalls, sender.protoCalls, sender.protoRecipient)
			}
			wire := sender.protoMsg.GetExtendedTextMessage().GetContextInfo()
			if wire.GetRemoteJID() != privateGroup.String() || wire.GetStanzaID() != "ORIGINAL" || wire.GetParticipant() != tc.to.String() || wire.GetQuotedMessage().GetConversation() != "Original" {
				t.Fatalf("native quote = %v", wire)
			}
			stored, err := db.GetMessage(canonicalOutboundChat(context.Background(), transport, tc.to).String(), string(id))
			if err != nil || stored.QuotedMsgID != "ORIGINAL" || stored.QuotedSenderJID != tc.wantStored.String() || stored.DisplayText != "> Original\nreply" {
				t.Fatalf("history quote = %q/%q display %q err=%v", stored.QuotedMsgID, stored.QuotedSenderJID, stored.DisplayText, err)
			}
			if _, err := db.GetMessage(privateGroup.String(), string(id)); err == nil {
				t.Fatal("private reply was recorded in the group")
			}
		})
	}
}

func TestPrivateReplyRefusesBeforeSending(t *testing.T) {
	fromAuthor := store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"}
	for _, tc := range []struct {
		name          string
		to            types.JID
		source        *store.UpsertMessageParams
		mutate        func(*testing.T, *store.DB)
		forget        func(*privateReplyWA)
		replyToSender string
		replyToChat   string
		allowSelf     bool
		want          string
	}{
		{name: "missing source", to: privateAuthor, want: "not found in local store for group"},
		{name: "missing source with explicit sender", to: privateAuthor, replyToSender: privateAuthor.String(), want: "not found in local store for group"},
		{name: "source only in the direct chat", to: privateAuthor, source: &store.UpsertMessageParams{ChatJID: privateAuthor.String(), SenderJID: privateAuthor.String(), Text: "Original"}, want: "not found in local store for group"},
		{name: "revoked source", to: privateAuthor, source: &fromAuthor, mutate: func(t *testing.T, db *store.DB) {
			if err := db.MarkMessageRevoked(privateGroup.String(), "ORIGINAL"); err != nil {
				t.Fatal(err)
			}
		}, want: "stored message was deleted"},
		{name: "source deleted for me", to: privateAuthor, source: &fromAuthor, mutate: func(t *testing.T, db *store.DB) {
			if err := db.MarkMessageDeletedForMe(privateGroup.String(), "ORIGINAL", privateAuthor.String(), false, time.Now()); err != nil {
				t.Fatal(err)
			}
		}, want: "stored message was deleted"},
		{name: "unsupported content", to: privateAuthor, source: &store.UpsertMessageParams{SenderJID: privateAuthor.String(), MediaType: "location"}, want: "unsupported stored media type"},
		{name: "empty content", to: privateAuthor, source: &store.UpsertMessageParams{SenderJID: privateAuthor.String()}, want: "no supported text content"},
		{name: "direct chat as source", to: privateAuthor, source: &fromAuthor, replyToChat: privateAuthor.String(), want: "must be a group JID"},
		{name: "status as source", to: privateAuthor, source: &fromAuthor, replyToChat: types.StatusBroadcastJID.String(), want: "must be a group JID"},
		{name: "bare group server", to: privateAuthor, source: &fromAuthor, replyToChat: "@g.us", want: "must be a group JID"},
		{name: "another phone recipient", to: privateOther, source: &fromAuthor, want: "did not write quoted message"},
		{name: "another LID recipient", to: privateOtherLID, source: &fromAuthor, want: "did not write quoted message"},
		{name: "unmapped LID recipient", to: privateAuthorLID, source: &fromAuthor, forget: func(w *privateReplyWA) { w.lidToPN, w.pnToLID = nil, nil }, want: "did not write quoted message"},
		{name: "wrong recipient with a false sender override", to: privateOther, source: &fromAuthor, replyToSender: privateOther.String(), want: "did not write quoted message"},
		{name: "sender override names someone else", to: privateAuthor, source: &fromAuthor, replyToSender: privateOther.String(), want: "is not the author"},
		{name: "invalid sender override", to: privateAuthor, source: &fromAuthor, replyToSender: "not a jid", want: "invalid --reply-to-sender"},
		{name: "unknown author", to: privateAuthor, source: &store.UpsertMessageParams{Text: "Original"}, want: "is unknown"},
		{name: "own message to someone else", to: privateAuthor, source: &store.UpsertMessageParams{FromMe: true, Text: "Original"}, want: "did not write quoted message"},
		{name: "someone else's message to self", to: privateSelf, source: &fromAuthor, allowSelf: true, want: "did not write quoted message"},
		{name: "group recipient", to: privateGroup, source: &fromAuthor, want: "only be used when sending to a person"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openSendTestDB(t)
			if tc.source != nil {
				seedPrivateReplySource(t, db, *tc.source)
			}
			if tc.mutate != nil {
				tc.mutate(t, db)
			}
			transport := newPrivateReplyWA()
			if tc.forget != nil {
				tc.forget(transport)
			}
			replyToChat := tc.replyToChat
			if replyToChat == "" {
				replyToChat = privateGroup.String()
			}
			a := &fakeSendFileApp{wa: transport, db: db}
			id, warning, err := sendTextWithHistory(context.Background(), a, nil, tc.to, "reply", "ORIGINAL", tc.replyToSender, nil, nil, textEphemeralOptions{}, textSendOptions{allowSelf: tc.allowSelf, replyToChat: replyToChat})
			if err == nil || !strings.Contains(err.Error(), tc.want) || id != "" || warning != nil {
				t.Fatalf("id=%q warning=%v error=%v, want %q", id, warning, err, tc.want)
			}
			if transport.sender.textCalls+transport.sender.protoCalls != 0 {
				t.Fatal("a refused private reply was sent")
			}
		})
	}
}

// With no stored phone/LID mapping the author check asks WhatsApp. A failed
// lookup says nothing about the author, so it takes the usual single retry
// instead of being reported as a wrong recipient.
func TestPrivateReplyAuthorLookup(t *testing.T) {
	usyncTimeout := fmt.Errorf("failed to send usync query: %w", whatsmeow.ErrIQTimedOut)
	disconnected := errors.New("not connected")
	for _, tc := range []struct {
		name       string
		lookup     func(int) (types.JID, error)
		want       string
		lookups    int
		reconnects int
		sends      int
	}{
		{name: "author confirmed", lookup: func(int) (types.JID, error) { return privateAuthorLID, nil }, lookups: 1, sends: 1},
		{name: "timeout then confirmed", lookup: func(call int) (types.JID, error) {
			if call == 1 {
				return types.JID{}, usyncTimeout
			}
			return privateAuthorLID, nil
		}, lookups: 2, reconnects: 1, sends: 1},
		{name: "disconnected then confirmed", lookup: func(call int) (types.JID, error) {
			if call == 1 {
				return types.JID{}, disconnected
			}
			return privateAuthorLID, nil
		}, lookups: 2, reconnects: 1, sends: 1},
		{name: "timeout then someone else", lookup: func(call int) (types.JID, error) {
			if call == 1 {
				return types.JID{}, usyncTimeout
			}
			return privateOtherLID, nil
		}, want: "did not write quoted message", lookups: 2, reconnects: 1},
		{name: "timeout twice", lookup: func(int) (types.JID, error) { return types.JID{}, usyncTimeout }, want: "failed to get user info", lookups: 2, reconnects: 1},
		{name: "someone else", lookup: func(int) (types.JID, error) { return privateOtherLID, nil }, want: "did not write quoted message", lookups: 1},
		{name: "no LID known", lookup: func(int) (types.JID, error) { return types.JID{}, nil }, want: "did not write quoted message", lookups: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openSendTestDB(t)
			seedPrivateReplySource(t, db, store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"})
			transport := newPrivateReplyWA()
			transport.lidToPN, transport.pnToLID, transport.lookup = nil, nil, tc.lookup
			reconnects := 0
			reconnect := func(context.Context) error { reconnects++; return nil }
			a := &fakeSendFileApp{wa: transport, db: db}
			_, _, err := sendTextWithHistory(context.Background(), a, reconnect, privateAuthorLID, "reply", "ORIGINAL", "", nil, nil, textEphemeralOptions{}, textSendOptions{replyToChat: privateGroup.String()})
			if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
			if tc.want != "did not write quoted message" && err != nil && strings.Contains(err.Error(), "did not write") {
				t.Fatalf("a failed lookup was reported as a wrong recipient: %v", err)
			}
			if transport.lookups != tc.lookups || reconnects != tc.reconnects || transport.sender.protoCalls != tc.sends || transport.sender.textCalls != 0 {
				t.Fatalf("lookups=%d reconnects=%d sends=%d, want %d/%d/%d", transport.lookups, reconnects, transport.sender.protoCalls, tc.lookups, tc.reconnects, tc.sends)
			}
		})
	}
}

func TestOrdinaryReplyNamesNoSourceChat(t *testing.T) {
	for _, chat := range []types.JID{privateAuthor, privateGroup} {
		db := openSendTestDB(t)
		seedPrivateReplySource(t, db, store.UpsertMessageParams{ChatJID: chat.String(), SenderJID: privateAuthor.String(), Text: "Original"})
		transport := newPrivateReplyWA()
		a := &fakeSendFileApp{wa: transport, db: db}
		if _, _, err := sendTextWithHistory(context.Background(), a, nil, chat, "reply", "ORIGINAL", "", nil, nil, textEphemeralOptions{}, textSendOptions{}); err != nil {
			t.Fatal(err)
		}
		wire := transport.sender.protoMsg.GetExtendedTextMessage().GetContextInfo()
		if wire.RemoteJID != nil || wire.GetStanzaID() != "ORIGINAL" || wire.GetParticipant() != privateAuthor.String() {
			t.Fatalf("ordinary quote in %s changed: %v", chat, wire)
		}
	}
}

// Without the flag a group message still cannot be quoted in a direct chat.
func TestGroupMessageStillNeedsReplyToChat(t *testing.T) {
	db := openSendTestDB(t)
	seedPrivateReplySource(t, db, store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"})
	transport := newPrivateReplyWA()
	a := &fakeSendFileApp{wa: transport, db: db}
	_, _, err := sendTextWithHistory(context.Background(), a, nil, privateAuthor, "reply", "ORIGINAL", privateAuthor.String(), nil, nil, textEphemeralOptions{}, textSendOptions{})
	if err == nil || !strings.Contains(err.Error(), "not found in local store for chat") || transport.sender.protoCalls != 0 {
		t.Fatalf("error=%v sends=%d", err, transport.sender.protoCalls)
	}
}

type privateReplyApp struct {
	*app.App
	client *privateReplyWA
}

func (a *privateReplyApp) WA() app.WAClient                                  { return a.client }
func (a *privateReplyApp) Connect(context.Context, bool, func(string)) error { return nil }

// The real CLI, socket server and delegated executor carry the source group
// from the command line to the native message.
func TestPrivateReplyDelegatesWhileStoreLocked(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir := lockedDelegateStore(t)
	base, err := app.New(app.Options{StoreDir: t.TempDir(), AllowUnauthed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(base.Close)
	seedPrivateReplySource(t, base.DB(), store.UpsertMessageParams{SenderJID: privateAuthor.String(), Text: "Original"})
	transport := newPrivateReplyWA()
	transport.registered = map[string]types.JID{"+" + privateAuthor.User: privateAuthorLID}
	a := &privateReplyApp{App: base, client: transport}
	kinds := make(chan string, 2)
	stop, err := startSendDelegateServerForStore(context.Background(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		kinds <- req.Kind
		return executeDelegatedText(ctx, a, req)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	args := func(to types.JID) []string {
		return []string{"--store", dir, "--json", "--timeout", "5s", "send", "text", "--to", to.String(), "--message", "reply", "--reply-to", "ORIGINAL", "--reply-to-chat", privateGroup.String(), "--post-send-wait", "0"}
	}

	stdout, stderr, err := runPresenceDelegateHelper(t, args(privateOther))
	if err == nil || !strings.Contains(stderr, "did not write quoted message") || transport.sender.protoCalls != 0 {
		t.Fatalf("wrong recipient: err=%v sends=%d stdout=%q stderr=%q", err, transport.sender.protoCalls, stdout, stderr)
	}
	stdout, stderr, err = runPresenceDelegateHelper(t, args(privateAuthor))
	if err != nil || !strings.Contains(stdout, `"sent":true`) {
		t.Fatalf("delegated send: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	for range 2 {
		if kind := <-kinds; kind != privateReplyTextKind {
			t.Fatalf("delegated kind = %q", kind)
		}
	}
	wire := transport.sender.protoMsg.GetExtendedTextMessage().GetContextInfo()
	if transport.sender.protoCalls != 1 || transport.sender.protoRecipient != privateAuthorLID || wire.GetRemoteJID() != privateGroup.String() || wire.GetStanzaID() != "ORIGINAL" || wire.GetParticipant() != privateAuthorLID.String() {
		t.Fatalf("sends=%d recipient=%s quote=%v", transport.sender.protoCalls, transport.sender.protoRecipient, wire)
	}
}

func TestPrivateReplyIsRefusedByOlderSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir := lockedDelegateStore(t)
	server := startPresenceDelegateTestSocket(t, dir, func(req sendDelegateRequest) sendDelegateResponse {
		// An older process ignores reply_to_chat and knows only "text".
		if req.Kind == "text" {
			return sendDelegateResponse{OK: true, Sent: true, ID: "sent-without-group-quote"}
		}
		return sendDelegateResponse{Error: fmt.Sprintf("unsupported send kind %q", req.Kind)}
	})
	defer server.stop()
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", dir, "--json", "--timeout", "2s", "send", "text", "--to", privateAuthor.String(),
		"--message", "reply", "--reply-to", "ORIGINAL", "--reply-to-chat", privateGroup.String(),
	})
	if err == nil || !strings.Contains(stderr, "sent nothing; restart `wacli sync` after upgrading") || !strings.Contains(stderr, "unsupported send kind") || strings.Contains(stdout, `"sent":true`) {
		t.Fatalf("older sync did not refuse: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestDelegatedPrivateReplyRequiresKindAndSource(t *testing.T) {
	for _, tc := range []struct {
		req  sendDelegateRequest
		want string
	}{
		{sendDelegateRequest{Kind: "text", ReplyTo: "ORIGINAL", ReplyToChat: privateGroup.String()}, "requires both"},
		{sendDelegateRequest{Kind: privateReplyTextKind, ReplyTo: "ORIGINAL"}, "requires both"},
		{sendDelegateRequest{Kind: privateReplyTextKind, ReplyToChat: privateGroup.String()}, "requires --reply-to"},
		{sendDelegateRequest{Kind: privateReplyTextKind, ReplyTo: "ORIGINAL", ReplyToChat: privateAuthor.String()}, "must be a group JID"},
	} {
		tc.req.Version, tc.req.To, tc.req.Message = sendDelegateVersion, privateAuthor.String(), "reply"
		// A nil app panics on use: an answer proves the refusal came first.
		if _, err := executeDelegatedSend(context.Background(), nil, tc.req); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: error=%v, want %q", tc.req, err, tc.want)
		}
	}
}

func TestSendTextValidatesReplyToChatBeforeDelegating(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir := lockedDelegateStore(t)
	server := startPresenceDelegateTestSocket(t, dir, func(sendDelegateRequest) sendDelegateResponse {
		return sendDelegateResponse{OK: true, Sent: true, ID: "incorrectly-sent"}
	})
	defer server.stop()
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--reply-to-chat", privateGroup.String()}, "requires --reply-to"},
		// A script that lost the group JID must not fall back to an ordinary send.
		{[]string{"--reply-to", "ORIGINAL", "--reply-to-chat", ""}, "--reply-to-chat needs a value"},
		{[]string{"--reply-to", "ORIGINAL", "--reply-to-chat", " "}, "--reply-to-chat needs a value"},
		{[]string{"--reply-to", "ORIGINAL", "--reply-to-chat", privateAuthor.String()}, "must be a group JID"},
	} {
		args := append([]string{"--store", dir, "--timeout", "2s", "send", "text", "--to", privateAuthor.String(), "--message", "reply"}, tc.flags...)
		stdout, stderr, err := runPresenceDelegateHelper(t, args)
		if err == nil || !strings.Contains(stderr, tc.want) {
			t.Fatalf("%v: err=%v stdout=%q stderr=%q, want %q", tc.flags, err, stdout, stderr, tc.want)
		}
	}
}
