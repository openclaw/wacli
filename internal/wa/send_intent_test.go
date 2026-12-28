package wa

import (
	"context"
	"errors"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"path/filepath"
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

func TestDepartedCallerRecordsNoSendIntent(t *testing.T) {
	c, err := New(Options{StorePath: filepath.Join(t.TempDir(), "session.db"), RecordSendIntent: func(context.Context, types.JID, types.MessageID) error {
		t.Error("recorded a send whose caller already left")
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	caller, leave := context.WithCancel(t.Context())
	leave()
	_, err = c.sendTrackedMessage(WithCaller(t.Context(), caller), c.client, types.NewJID("15550000001", types.DefaultUserServer), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the send canceled", err)
	}
}

func TestSendStartGuardSurvivesPairing(t *testing.T) {
	c, err := New(Options{StorePath: filepath.Join(t.TempDir(), "session.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	device := c.client.Store
	// Saving a new device swaps in fresh SQL stores, as whatsmeow does while pairing.
	device.ID = &types.JID{User: "15550000000", Device: 7, Server: types.DefaultUserServer}
	device.Account = testAccount()
	if err := device.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := device.Sessions.(*sendStartStore); ok {
		t.Fatal("test premise: saving the device should replace the session store")
	}
	if _, ok := device.EventBuffer.(*sendStartBuffer); ok {
		t.Fatal("test premise: saving the device should replace the event buffer")
	}
	c.client.DangerousInternals().DispatchEvent(&events.PairSuccess{ID: *device.ID})

	departed := errors.New("the caller left")
	ctx := context.WithValue(t.Context(), sendStartKey{}, func() error { return departed })
	const address = "15550000001:0"
	if err := device.Sessions.PutManySessions(ctx, map[string][]byte{address: {1}}); !errors.Is(err, departed) {
		t.Fatalf("err = %v, want the departed caller to stop the send", err)
	}
	if saved, err := device.Sessions.HasSession(t.Context(), address); err != nil || saved {
		t.Fatalf("saved=%v err=%v, want no session saved", saved, err)
	}
	// Only a channel message starts here. The others still have lookups ahead.
	for server, want := range map[string]error{types.NewsletterServer: departed, types.DefaultUserServer: nil} {
		if err := device.EventBuffer.AddOutgoingEvent(ctx, types.NewJID("15550000001", server), "id", "wa", []byte{1}); !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", server, err, want)
		}
	}
}
