package wa

import (
	"context"
	"errors"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"testing"
)

func TestSendIntentPrecedesTransport(t *testing.T) {
	recorded := false
	sent := false
	extra := whatsmeow.SendRequestExtra{ID: "chosen-id", MediaHandle: "media"}
	_, err := sendWithIntent(context.Background(), types.NewJID("123", types.DefaultUserServer), extra,
		func(_ context.Context, _ types.JID, id types.MessageID) error {
			if id != "chosen-id" {
				t.Fatal(id)
			}
			recorded = true
			return nil
		},
		func(e whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
			if !recorded || e.ID != "chosen-id" || e.MediaHandle != "media" {
				t.Fatal("transport preceded durable intent")
			}
			sent = true
			return whatsmeow.SendResponse{}, nil
		})
	if err != nil || !sent {
		t.Fatal(err)
	}
	sent = false
	_, err = sendWithIntent(context.Background(), types.EmptyJID, extra, func(context.Context, types.JID, types.MessageID) error { return errors.New("disk full") }, func(whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = true
		return whatsmeow.SendResponse{}, nil
	})
	if err == nil || sent {
		t.Fatal("transmitted despite failed intent")
	}
}
