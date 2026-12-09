package wa

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"reflect"
	"testing"
)

func TestReceivedMentionMetadata(t *testing.T) {
	raw := []string{"123@lid", "456@s.whatsapp.net", "123@lid"}
	m := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("@123"), ContextInfo: &waE2E.ContextInfo{MentionedJID: raw}}}
	pm := ParseLiveMessage(&events.Message{Message: m})
	if !reflect.DeepEqual(pm.MentionedJIDs, raw) {
		t.Fatal(pm.MentionedJIDs)
	}
	raw[0] = "mutated"
	if pm.MentionedJIDs[0] != "123@lid" {
		t.Fatal("retained mutable protocol slice")
	}
	empty := ParseLiveMessage(&events.Message{Message: &waE2E.Message{Conversation: proto.String("@123 is just text")}})
	if empty.MentionedJIDs == nil || len(empty.MentionedJIDs) != 0 {
		t.Fatalf("plain text mentions=%v", empty.MentionedJIDs)
	}
}
