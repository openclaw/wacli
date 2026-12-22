package wa

import (
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

func TestParsedMediaCaptions(t *testing.T) {
	const recording = "the recording from this morning"
	const caption = "leak under the sink"
	for _, tc := range []struct {
		name                string
		message             *waProto.Message
		kind, text, caption string
	}{
		{"audio placeholder", &waProto.Message{AudioMessage: &waProto.AudioMessage{
			Mimetype: proto.String("audio/ogg; codecs=opus"), PTT: proto.Bool(true),
		}}, "audio", "[Audio]", ""},
		{"audio with text", &waProto.Message{
			Conversation: proto.String(recording), AudioMessage: &waProto.AudioMessage{Mimetype: proto.String("audio/ogg; codecs=opus")},
		}, "audio", recording, recording},
		{"image", &waProto.Message{ImageMessage: &waProto.ImageMessage{Mimetype: proto.String("image/jpeg"), Caption: proto.String(caption)}}, "image", caption, caption},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm := ParseLiveMessage(liveEvent(tc.message))
			if pm.Media == nil || pm.Media.Type != tc.kind || pm.Text != tc.text || pm.Media.Caption != tc.caption {
				t.Fatalf("got text %q and media %+v, want %q and %s with caption %q", pm.Text, pm.Media, tc.text, tc.kind, tc.caption)
			}
		})
	}
}
