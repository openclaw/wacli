package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waAICommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSyncRichResponseRetrieval(t *testing.T) {
	for _, source := range []string{"live", "history"} {
		for _, server := range []string{types.BotServer, types.DefaultUserServer} {
			t.Run(source+"/"+server, func(t *testing.T) {
				a := newTestApp(t)
				a.wa = newFakeWA()
				chat := types.NewJID("15550000001", server)
				stamp := time.Unix(1700000000, 0)
				if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic rich response", stamp); err != nil {
					t.Fatal(err)
				}
				if err := a.db.UpsertMessage(store.UpsertMessageParams{ChatJID: chat.String(), MsgID: "rich", Timestamp: stamp, DisplayText: "(message)"}); err != nil {
					t.Fatal(err)
				}
				message := &waProto.Message{RichResponseMessage: &waE2E.AIRichResponseMessage{
					UnifiedResponse: &waAICommon.AIRichResponseUnifiedResponse{Data: []byte(`{"sections":[{"view_model":{"__typename":"GenAIVStackLayoutViewModel","primitives":[{"__typename":"GenAIMetadataTextPrimitive","text":"hiddenmetadata"},{"__typename":"GenAIMarkdownTextUXPrimitive","text":"syntheticanswer"}]}}]}`)},
				}}
				var stored, last atomic.Int64
				if source == "live" {
					a.handleLiveSyncMessage(context.Background(), SyncOptions{}, &events.Message{
						Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "rich", Timestamp: stamp}, Message: message,
					}, &stored, nil, nil)
				} else {
					a.handleHistorySync(context.Background(), SyncOptions{}, historySyncOf(chat, &waProto.WebMessageInfo{
						Key: &waProto.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String("rich")}, MessageTimestamp: proto.Uint64(uint64(stamp.Unix())), Message: message,
					}), &stored, &last, nil)
				}
				row, err := a.db.GetMessage(chat.String(), "rich")
				if err != nil || row.Text != "syntheticanswer" || row.FromMe {
					t.Fatalf("rich response row: %+v, %v", row, err)
				}
				for query, want := range map[string]int{"syntheticanswer": 1, "hiddenmetadata": 0} {
					found, err := a.db.SearchMessages(store.SearchMessagesParams{ChatJID: chat.String(), Query: query})
					if err != nil || len(found) != want {
						t.Fatalf("search %q: %d rows, %v; want %d", query, len(found), err, want)
					}
				}
			})
		}
	}
}
