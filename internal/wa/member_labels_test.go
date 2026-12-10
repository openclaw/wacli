package wa

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestParseMemberLabelFromContext(t *testing.T) {
	label := &waE2E.MemberLabel{Label: proto.String("Coach"), LabelTimestamp: proto.Int64(20)}
	msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hello"), ContextInfo: &waE2E.ContextInfo{MemberLabel: label}}}
	parsed := ParseLiveMessage(&events.Message{Message: msg})
	if parsed.MemberLabel.GetLabel() != "Coach" || parsed.MemberLabel.GetLabelTimestamp() != 20 {
		t.Fatalf("label=%v", parsed.MemberLabel)
	}
}
