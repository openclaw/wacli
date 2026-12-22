package wa

import (
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestHDMediaAssociation(t *testing.T) {
	const chat = "123@s.whatsapp.net"
	for _, tc := range []struct {
		name   string
		kind   waE2E.MessageAssociation_AssociationType
		video  bool
		remote string
		want   bool
	}{
		{"image", waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD, false, chat, true},
		{"video", waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, true, "", true},
		{"album", waE2E.MessageAssociation_MEDIA_ALBUM, false, chat, false},
		{"wrong media", waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, false, chat, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}
			if tc.video {
				inner = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}
			}
			msg := &waE2E.Message{
				MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
					AssociationType:  tc.kind.Enum(),
					ParentMessageKey: &waCommon.MessageKey{ID: proto.String("standard"), RemoteJID: proto.String(tc.remote)},
				}},
				AssociatedChildMessage: &waE2E.FutureProofMessage{Message: inner},
			}
			for _, pm := range []ParsedMessage{ParseLiveMessage(liveEvent(msg)), ParseHistoryMessage(chat, &waProto.WebMessageInfo{Message: msg})} {
				if tc.want {
					if pm.ParentMsgID != "standard" || pm.AssociationType != tc.kind.String() {
						t.Errorf("HD parent %q, kind %q", pm.ParentMsgID, pm.AssociationType)
					}
				} else if pm.ParentMsgID != "" || pm.AssociationType != "" {
					t.Errorf("unexpected link %q, %q", pm.ParentMsgID, pm.AssociationType)
				}
			}
		})
	}
}
