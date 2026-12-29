package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

// slowNameWA answers for a chat's name only once the request ends.
type slowNameWA struct {
	fakeSendFileWA
	asked func()
}

func (f *slowNameWA) ResolveChatName(ctx context.Context, chat types.JID, _ string) string {
	f.asked()
	<-ctx.Done()
	return chat.String()
}

type slowNameApp struct {
	*app.App
	client *slowNameWA
}

func (a *slowNameApp) WA() app.WAClient { return a.client }

// Each kind of send is stored as soon as its caller leaves, under the name that
// the group already had.
func TestDepartedCallerKeepsChatName(t *testing.T) {
	group := types.NewJID("120363001234567890", types.GroupServer)
	id, now := "SENT", time.Now()
	note := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(note, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, persist := range map[string]func(context.Context, *slowNameApp) error{
		"text": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundTextWith(ctx, a.DB(), a.WA(), group, id, "text", now)
		},
		"file": func(ctx context.Context, a *slowNameApp) error {
			res, err := sendFile(ctx, a, group, note, sendFileOptions{})
			if err != nil {
				return err
			}
			return res.storeWarning
		},
		"sticker": func(ctx context.Context, a *slowNameApp) error {
			res, err := sendSticker(ctx, a, group, minimalStickerWebP(t), sendStickerOptions{})
			if err != nil {
				return err
			}
			return res.storeWarning
		},
		"reaction": func(ctx context.Context, a *slowNameApp) error {
			return upsertSentReaction(ctx, a.DB(), a.WA(), group, types.MessageID(id), "target", "👍", now)
		},
		"location": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundLocationWith(ctx, a.DB(), a.WA(), group, id, locationOptions{}, now)
		},
		"contact": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundContactWith(ctx, a.DB(), a.WA(), group, id, contactOptions{}, now)
		},
		"poll": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundPoll(ctx, a, group, id, types.EmptyJID, "Q?", []string{"a", "b"}, 1, now)
		},
		"poll vote": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundVote(ctx, a, group, "", "target", id, []string{"a"}, now)
		},
		"selection": func(ctx context.Context, a *slowNameApp) error {
			return persistOutboundSelection(ctx, a, group, "", id, selectOption{DisplayText: "a"}, now)
		},
	} {
		t.Run(name, func(t *testing.T) {
			base, err := app.New(app.Options{StoreDir: t.TempDir(), AllowUnauthed: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(base.Close)
			if err := base.DB().UpsertChat(group.String(), "group", "Stored name", now.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			ctx, leave := wa.WithSendCaller(t.Context())
			// The message went out, so the request no longer ends with its caller.
			request, end := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer end()
			a := &slowNameApp{App: base, client: &slowNameWA{fakeSendFileWA: fakeSendFileWA{sentID: types.MessageID(id)}, asked: leave}}
			if err := persist(request, a); err != nil {
				t.Fatal(err)
			}
			if request.Err() != nil {
				t.Fatal("the send waited for the chat's name after its caller left")
			}
			if _, err := base.DB().GetMessage(group.String(), id); err != nil {
				t.Fatalf("message: %v", err)
			}
			chat, err := base.DB().GetChat(group.String())
			if err != nil || chat.Name != "Stored name" {
				t.Fatalf("chat name=%q err=%v, want the stored one", chat.Name, err)
			}
		})
	}
}

// A contact's name is stored on this device, so its first message still gets it.
func TestDepartedCallerNamesNewDirectChat(t *testing.T) {
	ctx, leave := wa.WithSendCaller(t.Context())
	leave()
	chat := types.NewJID("15550000001", types.DefaultUserServer)
	if name := outboundChatName(ctx, openSendTestDB(t), fakeTextResolver{}, chat, chat.String()); name != "Chat" {
		t.Fatalf("name=%q, want the contact's", name)
	}
}

type noLIDLookupWA struct {
	fakeSendFileWA
	t *testing.T
}

func (f *noLIDLookupWA) ResolvePNToLID(_ context.Context, jid types.JID) types.JID {
	f.t.Error("asked for a LID after the message went out")
	return jid
}

type noLIDLookupApp struct {
	*app.App
	client *noLIDLookupWA
}

func (a *noLIDLookupApp) WA() app.WAClient                          { return a.client }
func (a *noLIDLookupApp) LocalResolver() (app.LocalResolver, error) { return a.client, nil }

// Sync's resolver asks WhatsApp for a LID it doesn't have. Storing a poll, a vote
// or a selection sent to a phone number must not wait for that.
func TestSentToNumberStoredWithoutLIDLookup(t *testing.T) {
	base, err := app.New(app.Options{StoreDir: t.TempDir(), AllowUnauthed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(base.Close)
	if err := os.WriteFile(filepath.Join(base.StoreDir(), "session.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &noLIDLookupApp{App: base, client: &noLIDLookupWA{t: t}}
	chat, now := types.NewJID("15550000001", types.DefaultUserServer), time.Now()
	for id, err := range map[string]error{
		"poll":      persistOutboundPoll(t.Context(), a, chat, "poll", types.EmptyJID, "Q?", []string{"a", "b"}, 1, now),
		"vote":      persistOutboundVote(t.Context(), a, chat, "", "poll", "vote", []string{"a"}, now),
		"selection": persistOutboundSelection(t.Context(), a, chat, "", "selection", selectOption{DisplayText: "a"}, now),
	} {
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if _, err := base.DB().GetMessage(chat.String(), id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
}
