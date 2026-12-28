package wa_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/wa"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestSentByAIRealTransport(t *testing.T) {
	fixture := newTransportFixture(t)
	dir := t.TempDir()
	wa.PairedSessionStoreAt(t, filepath.Join(dir, "session.db"))
	hooks := make(chan map[string]any, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		hooks <- body
	}))
	defer receiver.Close()

	fixture.sync(t, dir, func(ctx context.Context, s transportSync) error {
		chat := types.NewJID("5551230000", types.DefaultUserServer)
		ownDevice := *s.device.ID
		ownDevice.Device = 1
		incoming := newTransportPayloadSender(t, ctx, s.device, chat)
		own := newTransportPayloadSender(t, ctx, s.device, ownDevice)
		text := func(body string) *waE2E.Message { return &waE2E.Message{Conversation: proto.String(body)} }
		at := time.Unix(1700000000, 0)
		check := func(step, id, target, want string, node waBinary.Node, bot waBinary.Attrs) {
			t.Helper()
			if bot != nil {
				node.Content = append(node.Content.([]waBinary.Node), waBinary.Node{Tag: "bot", Attrs: bot})
			}
			s.deliver(t, ctx, id, node)
			m, err := s.app.DB().GetMessage(chat.String(), target)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			var row, hook map[string]any
			if err := json.Unmarshal(raw, &row); err != nil {
				t.Fatal(err)
			}
			select {
			case hook = <-hooks:
			case <-ctx.Done():
				t.Fatalf("%s: no webhook", step)
			}
			var wantRow, wantHook any
			if want != "" {
				wantRow = want
			}
			// The webhook reports this delivery. The archive keeps what it knew.
			if bot != nil && id == target {
				wantHook = wantRow
			}
			t.Logf("%s: messages JSON sent_by_ai=%v, webhook SentByAI=%v", step, row["sent_by_ai"], hook["SentByAI"])
			if row["sent_by_ai"] != wantRow || hook["SentByAI"] != wantHook || hook["ID"] != target {
				t.Errorf("%s: want sent_by_ai=%v SentByAI=%v for %s, got webhook ID %v", step, wantRow, wantHook, target, hook["ID"])
			}
		}
		check("no mark", "plain", "plain", "", incoming("plain", chat, at, "", text("one")), nil)
		check("Meta's AI", "meta", "meta", "meta", incoming("meta", chat, at, "", text("two")), waBinary.Attrs{"biz_bot": "1"})
		check("third-party AI", "other", "other", "third_party", incoming("other", chat, at, "", text("three")), waBinary.Attrs{"biz_bot": "3"})
		check("unknown value", "unknown", "unknown", "", incoming("unknown", chat, at, "", text("four")), waBinary.Attrs{"biz_bot": "2"})
		check("own business account", "own", "own", "meta", own("own", chat, at, "", text("five")), waBinary.Attrs{"biz_bot": "1"})
		check("marked edit of an unmarked message", "edit", "plain", "", incoming("edit", chat, at.Add(time.Second), "", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("plain")}, EditedMessage: text("one, corrected"),
		}}), waBinary.Attrs{"biz_bot": "1"})
		return nil
	}, func(opts *app.SyncOptions) {
		opts.WebhookURL, opts.WebhookAllowPrivate = receiver.URL, true
	})
}
