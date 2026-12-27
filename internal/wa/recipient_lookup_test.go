package wa_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

func TestRecipientLookupTransport(t *testing.T) {
	s := newReplayServer(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Separate clients share only the synthetic session. Device lists must be
	// discovered independently of a previously stored phone/LID mapping.
	for i, tc := range []struct {
		lid      types.JID
		wantInfo int
		device   string
	}{
		{replayRecipient, 1, "0"},
		{replayRecipient, 0, "7"},
		{types.NewJID("777222", types.HiddenUserServer), 1, "0"},
	} {
		a, cli := s.client(t, dir)
		var registration, info, devices int
		attempt := s.start(&replayAttempt{dir: dir, onLookup: func(query waBinary.Node, reply *waBinary.Node) {
			user := waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": tc.lid}}
			switch query.Attrs["context"] {
			case "interactive":
				registration++
				user.Attrs["pn_jid"] = replayChat
				user.Content = []waBinary.Node{{Tag: "contact", Attrs: waBinary.Attrs{"type": "in"}, Content: []byte("+" + replayChat.User)}}
			case "background":
				info++
				reply.Attrs["type"] = "error"
				reply.Content = []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "429", "text": "rate-overlimit"}}}
				return
			case "message":
				devices++
				device := waBinary.Node{Tag: "device", Attrs: waBinary.Attrs{"id": tc.device}}
				user.Content = []waBinary.Node{{Tag: "devices", Content: []waBinary.Node{{Tag: "device-list", Content: []waBinary.Node{device}}}}}
			default:
				t.Errorf("unexpected lookup context %v", query.Attrs["context"])
				return
			}
			reply.Content = []waBinary.Node{{Tag: "usync", Content: []waBinary.Node{{Tag: "list", Content: []waBinary.Node{user}}}}}
		}})
		if err := a.Connect(ctx, false, nil); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		got := wa.WarmupRecipient(ctx, a.WA(), replayChat, &stderr)
		// Exercise the SDK's device query without sending a message.
		list, err := cli.GetUserDevices(ctx, []types.JID{got})
		a.Close()
		attempt.check(t, 0)
		t.Logf("attempt %d: registration=%d user info=%d device queries=%d devices=%v stderr=%q", i, registration, info, devices, list, stderr.String())
		if err != nil || len(list) != 1 || list[0].ToNonAD() != tc.lid || (i == 1 && list[0].Device != 7) {
			t.Fatalf("devices=%v err=%v", list, err)
		}
		if got != tc.lid || registration != 1 || info != tc.wantInfo || devices != 1 || attempt.sends != 0 || strings.Contains(stderr.String(), "429") != (tc.wantInfo == 1) || (tc.wantInfo == 0 && stderr.Len() != 0) {
			t.Errorf("unexpected lookup for %s", got)
		}
	}
}
