package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (f *cryptoEditWA) DecryptComment(ctx context.Context, evt *events.Message) (*waE2E.Message, error) {
	return f.client.DecryptComment(ctx, evt)
}

func TestEncryptedAnnouncementComment(t *testing.T) {
	ctx := t.Context()
	a := newTestApp(t)
	f := newCryptoEditWA(t)
	a.wa = f
	chat := types.NewJID("123456", types.GroupServer)
	author := types.NewJID("200001", types.HiddenUserServer)
	sender := f.client.Store.LID
	root := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: author, IsGroup: true}, ID: "root"}
	if err := f.client.Store.MsgSecrets.PutMessageSecret(ctx, chat, author, root.ID, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	msg, err := f.client.EncryptComment(ctx, &root, &waE2E.Message{Conversation: proto.String("synthetic reply")})
	if err != nil {
		t.Fatal(err)
	}
	var count, last atomic.Int64
	for _, id := range []string{"live", "history", "missing", "damaged", "incomplete"} {
		envelope := proto.Clone(msg).(*waE2E.Message)
		switch id {
		case "missing":
			envelope.EncCommentMessage.TargetMessageKey.ID = proto.String("absent")
		case "incomplete":
			envelope.EncCommentMessage.EncIV = nil
		case "damaged":
			envelope.EncCommentMessage.EncPayload[0] ^= 1
		}
		if id == "history" {
			hist := historySyncOf(chat, &waWeb.WebMessageInfo{
				Key:         &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(id), Participant: proto.String(sender.String())},
				Participant: proto.String(sender.String()), MessageTimestamp: proto.Uint64(1700000000), Message: envelope,
				Is1PBizBotMessage: proto.Bool(true)})
			a.handleHistorySync(ctx, SyncOptions{}, hist, &count, &last, func(string, string) {})
		} else {
			evt := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: true}, ID: id, Timestamp: time.Unix(1700000000, 0)}, Message: envelope}
			a.handleLiveSyncMessage(ctx, SyncOptions{}, evt, &count, func(string, string) {}, nil)
			if evt.Message.GetEncCommentMessage() == nil {
				t.Fatal("mutated SDK event")
			}
		}
		row, err := a.db.GetMessage(chat.String(), id)
		if err != nil {
			t.Fatal(err)
		}
		switch id {
		case "missing", "damaged", "incomplete":
			detail := "encCommentMessage:decrypt_failed"
			if id == "missing" {
				detail = "encCommentMessage:missing_secret"
			}
			if id == "incomplete" {
				detail = "encCommentMessage:invalid_nonce"
			}
			if row.Diagnostic == nil || row.Diagnostic.Kind != "undecryptable" || row.Diagnostic.Detail != detail || row.Text != "" {
				t.Errorf("%s diagnostic = %+v", id, row.Diagnostic)
			}
		default:
			if row.Text != "synthetic reply" || row.QuotedMsgID != "root" || row.QuotedSenderJID != author.String() || row.Diagnostic != nil || row.FromMe {
				t.Errorf("%s stored text %q, parent %q, author %q, diagnostic %+v", id, row.Text, row.QuotedMsgID, row.QuotedSenderJID, row.Diagnostic)
			}
			if marked := row.SentByAI == "meta"; marked != (id == "history") {
				t.Errorf("%s sent_by_ai=%q", id, row.SentByAI)
			}
		}
	}
	rows, err := a.db.SearchMessages(store.SearchMessagesParams{ChatJID: chat.String(), Query: "synthetic", Limit: 10})
	if err != nil || len(rows) != 2 {
		t.Fatalf("indexed %d replies, want 2, err=%v", len(rows), err)
	}
}

func TestEncryptedCommentKeepsEnvelopeIdentity(t *testing.T) {
	a := newTestApp(t)
	f := newCryptoEditWA(t)
	a.wa = f
	chat := types.NewJID("123456", types.GroupServer)
	author := types.NewJID("200001", types.HiddenUserServer)
	root := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: author, IsGroup: true}, ID: "root"}
	if err := f.client.Store.MsgSecrets.PutMessageSecret(t.Context(), chat, author, root.ID, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	for id, body := range map[string]*waE2E.Message{
		"unsupported": {},
		"device":      {DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(chat.String()), Message: &waE2E.Message{Conversation: proto.String("reply")}}},
	} {
		msg, err := f.client.EncryptComment(t.Context(), &root, body)
		if err != nil {
			t.Fatal(err)
		}
		evt := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: f.client.Store.LID, IsGroup: true}, ID: id, Timestamp: time.Unix(1700000000, 0)}, Message: msg}
		a.handleLiveSyncMessage(t.Context(), SyncOptions{}, evt, &atomic.Int64{}, func(string, string) {}, nil)
		row, err := a.db.GetMessage(chat.String(), id)
		if err != nil || row.FromMe || row.SenderJID != evt.Info.Sender.String() {
			t.Fatalf("%s identity %q from_me=%t err=%v", id, row.SenderJID, row.FromMe, err)
		}
		if id == "unsupported" && (row.Diagnostic == nil || row.Diagnostic.Detail != "encCommentMessage:invalid_content") {
			t.Fatalf("empty reply diagnostic %+v", row.Diagnostic)
		}
		if id == "device" && row.Text != "reply" {
			t.Fatalf("reply text %q", row.Text)
		}
	}
}

func TestEncryptedOwnHistoryDocumentReply(t *testing.T) {
	a := newTestApp(t)
	f := newCryptoEditWA(t)
	f.linkedLID = f.client.Store.LID.String()
	a.wa = f
	chat := types.NewJID("123456", types.GroupServer)
	author := types.NewJID("200001", types.HiddenUserServer)
	root := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: author, IsGroup: true}, ID: "root"}
	if err := f.client.Store.MsgSecrets.PutMessageSecret(t.Context(), chat, author, root.ID, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	content := &waE2E.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Caption: proto.String("minutes"), FileName: proto.String("minutes.pdf")}}}}
	encrypted, err := f.client.EncryptComment(t.Context(), &root, content)
	if err != nil {
		t.Fatal(err)
	}
	hist := historySyncOf(chat, &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{ID: proto.String("outgoing"), RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(true)},
		MessageTimestamp: proto.Uint64(1700000000), Message: encrypted,
	})
	a.handleHistorySync(t.Context(), SyncOptions{}, hist, &atomic.Int64{}, &atomic.Int64{}, func(string, string) {})
	row, err := a.db.GetMessage(chat.String(), "outgoing")
	if err != nil || row.SenderJID != f.linkedLID || row.MediaCaption != "minutes" || !row.FromMe || row.QuotedMsgID != "root" {
		t.Fatalf("caption=%q from_me=%v parent=%q diagnostic=%+v err=%v", row.MediaCaption, row.FromMe, row.QuotedMsgID, row.Diagnostic, err)
	}
}
