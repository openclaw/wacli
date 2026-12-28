package wa

import (
	"fmt"
	"testing"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestAIMarksKeepTheLatest(t *testing.T) {
	c, _, _ := newPhoneRequestClient(t)
	chat := types.NewJID("5551230000", types.DefaultUserServer)
	device := chat
	device.Device = 3
	observe := func(n int) {
		c.aiMarks.observe(c.client, &waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"id": fmt.Sprint(n), "from": device},
			Content: []waBinary.Node{{Tag: "bot", Attrs: waBinary.Attrs{"biz_bot": "1"}}}})
	}
	// The phone resends from device 0 what a linked device sent.
	expect := func(n int, want string) {
		t.Helper()
		info := types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: fmt.Sprint(n)}
		if got := c.SentByAI(info); got != want {
			t.Fatalf("mark %d = %q, want %q", n, got, want)
		}
	}
	for n := range maxAIMarks {
		observe(n)
	}
	expect(0, "meta")
	expect(0, "meta") // Reading keeps the mark.
	observe(maxAIMarks)
	expect(0, "")
	expect(maxAIMarks, "meta")
	observe(1)
	observe(maxAIMarks + 1)
	expect(1, "meta")
	expect(2, "")
	if len(c.aiMarks.marks) != maxAIMarks || len(c.aiMarks.order) != maxAIMarks {
		t.Fatalf("marks=%d order=%d, want %d", len(c.aiMarks.marks), len(c.aiMarks.order), maxAIMarks)
	}
}

func TestParseLiveMessageReadsPhoneResendMark(t *testing.T) {
	chat := types.NewJID("5551230000", types.DefaultUserServer)
	for _, marked := range []bool{true, false} {
		evt := &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "resent"},
			Message: &waE2E.Message{Conversation: proto.String("hello")},
			SourceWebMsg: &waWeb.WebMessageInfo{
				Key:               &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String("resent")},
				Is1PBizBotMessage: proto.Bool(marked),
			},
		}
		want := ""
		if marked {
			want = "meta"
		}
		if got := ParseLiveMessage(evt).SentByAI; got != want {
			t.Errorf("Is1PBizBotMessage=%v: SentByAI=%q, want %q", marked, got, want)
		}
	}
}
