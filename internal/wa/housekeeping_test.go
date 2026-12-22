package wa

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHousekeepingBodies(t *testing.T) {
	for kind, field := range housekeepingBodies {
		t.Run(kind.String(), func(t *testing.T) {
			p := &waE2E.ProtocolMessage{Type: kind.Enum()}
			body := p.ProtoReflect().Descriptor().Fields().ByName(field)
			if body == nil {
				t.Fatalf("no protobuf field %q", field)
			}
			p.ProtoReflect().Mutable(body)
			m := &waE2E.Message{ProtocolMessage: p, MessageContextInfo: &waE2E.MessageContextInfo{}}
			if pm := ParseLiveMessage(liveEvent(m)); !pm.Housekeeping || pm.UnhandledPayload != "" {
				t.Fatalf("control: %+v", pm)
			}
			m.ImageMessage = &waE2E.ImageMessage{Caption: proto.String("visible")}
			if pm := ParseLiveMessage(liveEvent(m)); pm.Housekeeping || pm.Media == nil {
				t.Fatalf("mixed media: %+v", pm)
			}
		})
	}
}

func TestHousekeepingRetainsUnrecognizedContent(t *testing.T) {
	control := func() *waE2E.Message {
		return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum()}}
	}
	for name, add := range map[string]func(*waE2E.Message){
		"unparsed sibling": func(m *waE2E.Message) { m.StickerSyncRmrMessage = &waE2E.StickerSyncRMRMessage{} },
		"other protocol body": func(m *waE2E.Message) {
			m.ProtocolMessage.EditedMessage = &waE2E.Message{Conversation: proto.String("visible")}
		},
		"unknown message field":  func(m *waE2E.Message) { m.ProtoReflect().SetUnknown([]byte{0xf8, 0x7f, 1}) },
		"unknown protocol field": func(m *waE2E.Message) { m.ProtocolMessage.ProtoReflect().SetUnknown([]byte{0xf8, 0x7f, 1}) },
		"unknown type with sender key": func(m *waE2E.Message) {
			m.ProtocolMessage.Type = waE2E.ProtocolMessage_Type(9999).Enum()
			m.SenderKeyDistributionMessage = &waE2E.SenderKeyDistributionMessage{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := control()
			add(m)
			if pm := ParseLiveMessage(liveEvent(m)); pm.Housekeeping || pm.UnhandledPayload == "" {
				t.Fatalf("lost diagnostic: %+v", pm)
			}
		})
	}
	raw := &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: &waE2E.Message{
		EphemeralMessage: &waE2E.FutureProofMessage{Message: control()},
	}}}
	if pm := ParseHistoryMessage("123@g.us", &waWeb.WebMessageInfo{Message: raw}); !pm.Housekeeping {
		t.Fatalf("wrapped control: %+v", pm)
	}
	for _, wrapper := range []proto.Message{raw.DeviceSentMessage, raw.DeviceSentMessage.Message.EphemeralMessage} {
		wrapper.ProtoReflect().SetUnknown([]byte{0xf8, 0x7f, 1})
		if pm := ParseHistoryMessage("123@g.us", &waWeb.WebMessageInfo{Message: raw}); pm.Housekeeping || pm.UnhandledPayload == "" {
			t.Errorf("unknown field in %T: %+v", wrapper, pm)
		}
		wrapper.ProtoReflect().SetUnknown(nil)
	}
	raw.StickerSyncRmrMessage = &waE2E.StickerSyncRMRMessage{}
	if pm := ParseHistoryMessage("123@g.us", &waWeb.WebMessageInfo{Message: raw}); pm.Housekeeping || pm.UnhandledPayload == "" {
		t.Fatalf("mixed wrapper: %+v", pm)
	}
	edit := &events.Message{RawMessage: &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: control()}}}
	if pm := ParseLiveMessage(edit.UnwrapRaw()); pm.Housekeeping {
		t.Fatal("edit misclassified as housekeeping")
	}
}
