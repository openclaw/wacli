package wa

import (
	"bytes"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestDecryptReactionAfterSocketCloses(t *testing.T) {
	ctx := t.Context()
	c, err := New(Options{StorePath: filepath.Join(t.TempDir(), "session.db")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(c.Close)
	device := c.client.Store
	device.ID = &types.JID{User: "15550000000", Device: 1, Server: types.DefaultUserServer}
	device.LID = types.JID{User: "100000", Server: types.HiddenUserServer}
	device.Account = testAccount()
	if err := device.Save(ctx); err != nil {
		t.Fatalf("save device: %v", err)
	}
	chat := types.JID{User: "120363000000", Server: types.GroupServer}
	author := types.JID{User: "100001", Server: types.HiddenUserServer}
	if err := device.MsgSecrets.PutMessageSecret(ctx, chat, author, "original", bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatalf("store message secret: %v", err)
	}
	key := &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), Participant: proto.String(author.String()), FromMe: proto.Bool(false), ID: proto.String("original")}
	root := &types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: author, IsGroup: true}, ID: "original"}
	encrypted, err := c.client.EncryptReaction(ctx, root, &waE2E.ReactionMessage{Key: key, Text: proto.String("👍")})
	if err != nil {
		t.Fatalf("EncryptReaction: %v", err)
	}

	got, err := c.DecryptReaction(ctx, &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: device.LID, IsGroup: true}, ID: "reaction"},
		Message: &waE2E.Message{EncReactionMessage: encrypted},
	})
	if err != nil {
		t.Fatalf("DecryptReaction without a connection: %v", err)
	}
	if got.GetText() != "👍" {
		t.Fatalf("reaction = %q, want 👍", got.GetText())
	}
}
