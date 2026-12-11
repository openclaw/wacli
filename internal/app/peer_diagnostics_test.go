package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// eventsNamed returns the data of every event with that name.
func eventsNamed(t *testing.T, b *lockedBuffer, name string) []map[string]any {
	t.Helper()
	b.mu.Lock()
	log := b.buf.String()
	b.mu.Unlock()
	var found []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(log), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("event line %q: %v", line, err)
		}
		if ev.Event == name {
			found = append(found, ev.Data)
		}
	}
	return found
}

func TestPeerProtocolMessagesAndHistorySyncTypesAreReported(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	var log lockedBuffer
	a.opts.Events = out.NewEventWriter(&log, true)
	own := types.NewADJID("15550000001", 0, 0)
	info := types.MessageInfo{
		MessageSource: types.MessageSource{Chat: own.ToNonAD(), Sender: own, IsFromMe: true},
		ID:            "3EB0PEER0001", Category: "peer", Timestamp: time.Unix(1_800_000_000, 0),
	}
	a.notePeerProtocolMessage(&events.Message{Info: info, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum(),
		AppStateSyncKeyShare: &waE2E.AppStateSyncKeyShare{Keys: []*waE2E.AppStateSyncKey{
			{KeyID: &waE2E.AppStateSyncKeyId{KeyID: []byte{0, 1, 0xab}}},
		}},
	}}})
	a.notePeerProtocolMessage(&events.Message{Info: info, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_PEER_DATA_OPERATION_REQUEST_RESPONSE_MESSAGE.Enum(),
		PeerDataOperationRequestResponseMessage: &waE2E.PeerDataOperationRequestResponseMessage{
			PeerDataOperationRequestType: waE2E.PeerDataOperationRequestType_COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY.Enum(),
			StanzaID:                     proto.String("3EB0REQ00001"),
		},
	}}})
	a.notePeerProtocolMessage(&events.Message{Info: info, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_HISTORY_SYNC_NOTIFICATION.Enum(),
		HistorySyncNotification: &waE2E.HistorySyncNotification{
			SyncType: waE2E.HistorySyncType_ON_DEMAND.Enum(), ChunkOrder: proto.Uint32(3), Progress: proto.Uint32(40),
		},
	}}})
	// A revoke made from the phone in someone's chat is not peer traffic.
	a.notePeerProtocolMessage(&events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: types.NewJID("15550000002", types.DefaultUserServer), Sender: own, IsFromMe: true},
		ID:            "3EB0REVOKE01",
	}, Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum()}}})

	a.handleHistorySync(t.Context(), SyncOptions{}, &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_RECENT.Enum(), ChunkOrder: proto.Uint32(1), Progress: proto.Uint32(10),
	}}, new(atomic.Int64), new(atomic.Int64), func(string, string) {})

	got := eventsNamed(t, &log, "peer_protocol_message_received")
	if len(got) != 3 {
		t.Fatalf("peer protocol events = %+v", got)
	}
	if got[0]["type"] != "APP_STATE_SYNC_KEY_SHARE" || fmt.Sprint(got[0]["key_ids"]) != "[0001ab]" || got[0]["sender_device"] != float64(0) {
		t.Fatalf("key share = %+v", got[0])
	}
	if got[1]["peer_request_type"] != "COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY" || got[1]["stanza_id"] != "3EB0REQ00001" {
		t.Fatalf("response = %+v", got[1])
	}
	if got[2]["type"] != "HISTORY_SYNC_NOTIFICATION" || got[2]["sync_type"] != "ON_DEMAND" || got[2]["chunk_order"] != float64(3) || got[2]["progress"] != float64(40) {
		t.Fatalf("history notification = %+v", got[2])
	}
	hs := eventsNamed(t, &log, "history_sync")
	if len(hs) != 1 || hs[0]["sync_type"] != "RECENT" || hs[0]["chunk_order"] != float64(1) || hs[0]["progress"] != float64(10) {
		t.Fatalf("history_sync = %+v", hs)
	}
}
