package app

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type historySyncRow struct {
	name            string
	conversations   int
	syncType        *waHistorySync.HistorySync_HistorySyncType
	chunk, progress *uint32
	text            string
}

func (r historySyncRow) blob() *waHistorySync.HistorySync {
	d := &waHistorySync.HistorySync{SyncType: r.syncType, ChunkOrder: r.chunk, Progress: r.progress}
	for range r.conversations {
		d.Conversations = append(d.Conversations, &waHistorySync.Conversation{ID: proto.String("123@s.whatsapp.net")})
	}
	return d
}

func (r historySyncRow) wantJSON() map[string]any {
	m := map[string]any{"conversations": float64(r.conversations)}
	if r.syncType != nil {
		m["sync_type"] = r.syncType.String()
	}
	if r.chunk != nil {
		m["chunk_order"] = float64(*r.chunk)
	}
	if r.progress != nil {
		m["progress"] = float64(*r.progress)
	}
	return m
}

func syncHistoryBlob(t *testing.T, setup func(*fakeWA, *waHistorySync.HistorySync), blob *waHistorySync.HistorySync, jsonEvents bool) string {
	t.Helper()
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	setup(f, blob)
	return captureStderr(t, func() {
		if jsonEvents {
			a.opts.Events = out.NewEventWriter(os.Stderr, true)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := a.Sync(ctx, SyncOptions{Mode: SyncModeOnce, IdleExit: 50 * time.Millisecond}); err != nil {
			t.Fatalf("Sync: %v", err)
		}
	})
}

func TestHistorySyncReportsTypeChunkAndProgress(t *testing.T) {
	routes := map[string]func(*fakeWA, *waHistorySync.HistorySync){
		"event": func(f *fakeWA, blob *waHistorySync.HistorySync) {
			f.connectEvents = []any{&events.HistorySync{Data: blob}}
		},
		// The notification carries different values: they must come from the downloaded blob.
		"notification": func(f *fakeWA, blob *waHistorySync.HistorySync) {
			notif := &waE2E.HistorySyncNotification{SyncType: waE2E.HistorySyncType_NON_BLOCKING_DATA.Enum(), ChunkOrder: proto.Uint32(9), Progress: proto.Uint32(99)}
			f.connectEvents = []any{&events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{IsFromMe: true}}, Message: &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{HistorySyncNotification: notif}}}}
			f.downloadHistory = func(*waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) { return blob, nil }
		},
	}
	rows := []historySyncRow{
		{name: "all fields", conversations: 3, syncType: waHistorySync.HistorySync_RECENT.Enum(), chunk: proto.Uint32(3), progress: proto.Uint32(42),
			text: "3 conversations, type RECENT, chunk 3, progress 42"},
		{name: "explicit zero chunk", conversations: 1, syncType: waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(), chunk: proto.Uint32(0),
			text: "1 conversations, type INITIAL_BOOTSTRAP, chunk 0"},
		{name: "push names without conversations", conversations: 0, syncType: waHistorySync.HistorySync_PUSH_NAME.Enum(),
			text: "0 conversations, type PUSH_NAME"},
		{name: "no optional fields", conversations: 2, text: "2 conversations"},
	}
	for route, setup := range routes {
		for _, tc := range rows {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				var got []map[string]any
				for line := range strings.SplitSeq(strings.TrimSpace(syncHistoryBlob(t, setup, tc.blob(), true)), "\n") {
					var evt struct {
						Event string         `json:"event"`
						Data  map[string]any `json:"data"`
					}
					if err := json.Unmarshal([]byte(line), &evt); err != nil {
						t.Fatalf("stderr line is not valid JSON %q: %v", line, err)
					}
					if evt.Event == "history_sync" {
						got = append(got, evt.Data)
					}
				}
				if len(got) != 1 || !reflect.DeepEqual(got[0], tc.wantJSON()) {
					t.Fatalf("history_sync events = %#v, want one %#v", got, tc.wantJSON())
				}
				if raw, want := syncHistoryBlob(t, setup, tc.blob(), false), "\nProcessing history sync ("+tc.text+")...\n"; !strings.Contains(raw, want) {
					t.Fatalf("missing %q in:\n%q", want, raw)
				}
			})
		}
	}
}
