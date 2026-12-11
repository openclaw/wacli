package wa

import (
	"bytes"
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/out"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type emitted struct {
	event string
	data  map[string]any
}

func testObserver(got *[]emitted) *nodeObserver {
	return &nodeObserver{
		own: func() (types.JID, types.JID) {
			return types.NewADJID("15550000001", 0, 7), types.NewJID("123456789", types.HiddenUserServer)
		},
		emit: func(event string, data map[string]any) { *got = append(*got, emitted{event, data}) },
	}
}

func TestNodeObserverNamesWacliPeerSends(t *testing.T) {
	var got []emitted
	l := newWhatsmeowLogger("Client", "ERROR", &bytes.Buffer{})
	l.setNodeObserver(testObserver(&got))
	send := l.Sub("Send")

	notePeerSend("3EB0AAAA", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_PEER_DATA_OPERATION_REQUEST_MESSAGE.Enum(),
		PeerDataOperationRequestMessage: &waE2E.PeerDataOperationRequestMessage{
			PeerDataOperationRequestType: waE2E.PeerDataOperationRequestType_COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY.Enum(),
		},
	}}, "RequestAppStateRecovery/regular_low")
	send.Debugf("%s", &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "3EB0AAAA", "category": "peer", "push_priority": "high_force"}})
	// Not a peer message: ignored.
	send.Debugf("%s", &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "3EB0BBBB", "type": "text"}})

	if len(got) != 1 || got[0].event != "peer_message_sent" {
		t.Fatalf("events = %+v", got)
	}
	d := got[0].data
	if d["type"] != "PEER_DATA_OPERATION_REQUEST_MESSAGE" || d["peer_request_type"] != "COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY" ||
		d["caller"] != "RequestAppStateRecovery/regular_low" || d["source"] != "wacli" || d["id"] != "3EB0AAAA" {
		t.Fatalf("data = %+v", d)
	}
}

func TestNodeObserverInfersWhatsmeowKeyRequest(t *testing.T) {
	var got []emitted
	// The level filter must not hide the hint or the node.
	l := newWhatsmeowLogger("Client", "ERROR", &bytes.Buffer{})
	l.setNodeObserver(testObserver(&got))
	l.Infof("Sending key request for app state keys %+v", []string{"00ff"})
	l.Sub("Send").Debugf("%s", &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "3EB0CCCC", "category": "peer"}})
	l.Sub("Send").Debugf("%s", &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": "3EB0DDDD", "category": "peer"}})
	if len(got) != 2 {
		t.Fatalf("events = %+v", got)
	}
	if got[0].data["type"] != "APP_STATE_SYNC_KEY_REQUEST" || got[0].data["source"] != "whatsmeow" || got[0].data["type_inferred"] != true {
		t.Fatalf("first = %+v", got[0].data)
	}
	if got[1].data["type"] != "unknown" {
		t.Fatalf("second = %+v", got[1].data)
	}
}

func TestNodeObserverReceiptsToOwnDevices(t *testing.T) {
	var got []emitted
	o := testObserver(&got)
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A1", "type": "hist_sync", "to": types.NewJID("15550000001", types.DefaultUserServer)}})
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A2", "type": "peer_msg"}})
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A3", "type": "retry", "to": types.NewADJID("123456789", 0, 0).ToNonAD()}})
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A3b", "type": "retry", "to": types.NewJID("123456789", types.HiddenUserServer)},
		Content: []waBinary.Node{{Tag: "retry", Attrs: waBinary.Attrs{"count": 2}}}})
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A4", "type": "retry", "to": types.NewJID("120363000000000000", types.GroupServer),
		"participant": types.NewADJID("15550000001", 0, 0)}})
	// A retry receipt to someone else, and an ordinary read receipt: ignored.
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A5", "type": "retry", "to": types.NewJID("15550000002", types.DefaultUserServer)}})
	o.observeSent(&waBinary.Node{Tag: "receipt", Attrs: waBinary.Attrs{"id": "A6", "type": "read", "to": types.NewJID("15550000001", types.DefaultUserServer)}})

	var names []string
	for _, e := range got {
		names = append(names, e.event+":"+e.data["id"].(string))
	}
	want := "protocol_receipt_sent:A1 protocol_receipt_sent:A2 retry_receipt_sent_to_own_device:A3b retry_receipt_sent_to_own_device:A4"
	if strings.Join(names, " ") != want {
		t.Fatalf("events = %s\nwant     %s", strings.Join(names, " "), want)
	}
	if got[2].data["count"] != "2" || got[3].data["via"] != "participant" {
		t.Fatalf("retry data = %+v / %+v", got[2].data, got[3].data)
	}
}

func TestEmitDiagnosticWritesOnlyWithEvents(t *testing.T) {
	prev := libsignalEvents.Load()
	t.Cleanup(func() { libsignalEvents.Store(prev) })

	var off bytes.Buffer
	SetLibsignalEvents(out.NewEventWriter(&off, false))
	emitDiagnostic("peer_message_sent", map[string]any{"id": "3EB0AAAA"})
	if off.Len() != 0 {
		t.Fatalf("wrote without --events: %q", off.String())
	}

	var on bytes.Buffer
	SetLibsignalEvents(out.NewEventWriter(&on, true))
	emitDiagnostic("peer_message_sent", map[string]any{"id": "3EB0AAAA"})
	if !strings.Contains(on.String(), `"event":"peer_message_sent"`) || !strings.Contains(on.String(), `"ts":`) {
		t.Fatalf("event = %q", on.String())
	}
}
