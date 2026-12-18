package wa

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waAICommon"
	"go.mau.fi/whatsmeow/proto/waAICommonDeprecated"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func liveEvent(msg *waProto.Message) *events.Message {
	chat, _ := types.ParseJID("123@s.whatsapp.net")
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat},
			ID:            "MSGID",
			Timestamp:     time.Unix(1, 0),
		},
		Message: msg,
	}
}

// A payload the parser understands must not be flagged, otherwise the warning
// becomes noise and gets ignored.
func TestParseLiveMessageLeavesUnhandledPayloadEmptyForText(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		Conversation: proto.String("hello"),
	}))
	if pm.Text != "hello" {
		t.Fatalf("expected text to be extracted, got %q", pm.Text)
	}
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected no unhandled payload, got %q", pm.UnhandledPayload)
	}
}

// A payload the parser extracts nothing from is stored as "(message)". Naming
// the field is what makes that row diagnosable after the fact.
func TestParseLiveMessageNamesUnextractedPayload(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
			Filehash: []string{"abc"},
		},
	}))
	if pm.Text != "" || pm.Media != nil {
		t.Fatalf("expected no content, got text=%q media=%v", pm.Text, pm.Media)
	}
	if pm.UnhandledPayload != "stickerSyncRmrMessage" {
		t.Fatalf("expected stickerSyncRmrMessage, got %q", pm.UnhandledPayload)
	}
}

// messageContextInfo travels alongside real payloads and carries no content of
// its own, so reporting it would point at the wrong field.
func TestMarkUnhandledPayloadIgnoresMessageContextInfo(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		MessageContextInfo: &waProto.MessageContextInfo{
			MessageSecret: []byte{1, 2, 3},
		},
	}))
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected context-info-only message to be ignored, got %q", pm.UnhandledPayload)
	}
}

// An empty message has nothing to report; flagging it would fire on every
// keep-alive-shaped payload.
func TestMarkUnhandledPayloadIgnoresEmptyMessage(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{}))
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected empty message to be ignored, got %q", pm.UnhandledPayload)
	}
}

// History messages reach the same placeholder path, so they need the same
// diagnostic.
func TestParseHistoryMessageNamesUnextractedPayload(t *testing.T) {
	pm := ParseHistoryMessage("123@s.whatsapp.net", &waProto.WebMessageInfo{
		Key:              &waProto.MessageKey{ID: proto.String("HIST")},
		MessageTimestamp: proto.Uint64(1),
		Message: &waProto.Message{
			StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
				Filehash: []string{"abc"},
			},
		},
	})
	if pm.UnhandledPayload != "stickerSyncRmrMessage" {
		t.Fatalf("expected stickerSyncRmrMessage, got %q", pm.UnhandledPayload)
	}
}

// A revoke produces no text by design; treating it as unhandled would flag
// every deletion.
func TestMarkUnhandledPayloadIgnoresRevoke(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		ProtocolMessage: &waProto.ProtocolMessage{
			Type: waProto.ProtocolMessage_REVOKE.Enum(),
			Key:  &waProto.MessageKey{ID: proto.String("ORIGINAL")},
		},
	}))
	if !pm.Revoked {
		t.Fatal("expected message to be marked revoked")
	}
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected revoke to be handled, got %q", pm.UnhandledPayload)
	}
}

// A payload wrapped in deviceSentMessage must be named by its leaf. Reporting
// the wrapper would send an operator looking at the envelope instead of the
// content that went missing.
func TestMarkUnhandledPayloadNamesLeafInsideDeviceSent(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		DeviceSentMessage: &waProto.DeviceSentMessage{
			DestinationJID: proto.String("456@s.whatsapp.net"),
			Message: &waProto.Message{
				StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
					Filehash: []string{"abc"},
				},
			},
		},
	}))
	if pm.UnhandledPayload != "stickerSyncRmrMessage" {
		t.Fatalf("expected the leaf payload, got %q", pm.UnhandledPayload)
	}
}

// The edit case is the reason this diagnostic exists: naming protocolMessage
// here would report every unhandled edit as the same generic wrapper.
func TestMarkUnhandledPayloadNamesLeafInsideProtocolEdit(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		ProtocolMessage: &waProto.ProtocolMessage{
			Type: waProto.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:  &waProto.MessageKey{ID: proto.String("ORIGINAL")},
			EditedMessage: &waProto.Message{
				StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
					Filehash: []string{"abc"},
				},
			},
		},
	}))
	if pm.ID != "ORIGINAL" {
		t.Fatalf("expected the edit to adopt the original id, got %q", pm.ID)
	}
	if pm.UnhandledPayload != "stickerSyncRmrMessage" {
		t.Fatalf("expected the leaf payload, got %q", pm.UnhandledPayload)
	}
}

// editedMessage is the other wrapper shape the parser unwraps.
func TestMarkUnhandledPayloadNamesLeafInsideEditedMessage(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		EditedMessage: &waProto.FutureProofMessage{
			Message: &waProto.Message{
				StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
					Filehash: []string{"abc"},
				},
			},
		},
	}))
	if !pm.Edited {
		t.Fatal("expected the message to be marked edited")
	}
	if pm.UnhandledPayload != "stickerSyncRmrMessage" {
		t.Fatalf("expected the leaf payload, got %q", pm.UnhandledPayload)
	}
}

// A wrapper around content the parser understands stays unflagged.
func TestMarkUnhandledPayloadIgnoresWrappedText(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		DeviceSentMessage: &waProto.DeviceSentMessage{
			Message: &waProto.Message{Conversation: proto.String("hello")},
		},
	}))
	if pm.Text != "hello" {
		t.Fatalf("expected wrapped text to be extracted, got %q", pm.Text)
	}
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected no unhandled payload, got %q", pm.UnhandledPayload)
	}
}

func TestParseLiveMessageExtractsCommentMessage(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		CommentMessage: &waE2E.CommentMessage{
			TargetMessageKey: &waCommon.MessageKey{
				ID: proto.String("TARGET-123"),
			},
			Message: &waProto.Message{
				Conversation: proto.String("this is a comment"),
			},
		},
	}))
	if pm.Text != "this is a comment" {
		t.Fatalf("expected comment text, got %q", pm.Text)
	}
	if pm.ReplyToID != "TARGET-123" {
		t.Fatalf("expected ReplyToID TARGET-123, got %q", pm.ReplyToID)
	}
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected no unhandled payload, got %q", pm.UnhandledPayload)
	}
}

func TestParseLiveMessageExtractsAlbumMessage(t *testing.T) {
	pm := ParseLiveMessage(liveEvent(&waProto.Message{
		AlbumMessage: &waE2E.AlbumMessage{
			ExpectedImageCount: proto.Uint32(3),
			ExpectedVideoCount: proto.Uint32(1),
		},
	}))
	if pm.Text != "[Album: 3 images, 1 videos]" {
		t.Fatalf("expected album text, got %q", pm.Text)
	}
	if pm.UnhandledPayload != "" {
		t.Fatalf("expected no unhandled payload, got %q", pm.UnhandledPayload)
	}
}

// A protocol message the parser does not apply is named with its type, so a
// "(message)" row from an internal control can be told from a missed mutation
// (#546). One without a type keeps the bare field name.
func TestMarkUnhandledPayloadNamesProtocolType(t *testing.T) {
	cases := []struct {
		name     string
		protocol *waProto.ProtocolMessage
		want     string
	}{
		{"internal control", &waProto.ProtocolMessage{Type: waProto.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE.Enum()}, "protocolMessage:APP_STATE_SYNC_KEY_SHARE"},
		{"revoke without key", &waProto.ProtocolMessage{Type: waProto.ProtocolMessage_REVOKE.Enum()}, "protocolMessage:REVOKE"},
		{"unknown type number", &waProto.ProtocolMessage{Type: waProto.ProtocolMessage_Type(9999).Enum()}, "protocolMessage:9999"},
		{"no type", &waProto.ProtocolMessage{}, "protocolMessage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pm := ParseLiveMessage(liveEvent(&waProto.Message{ProtocolMessage: tc.protocol}))
			if pm.HasContent() {
				t.Fatalf("expected no content, got %+v", pm)
			}
			if pm.UnhandledPayload != tc.want {
				t.Fatalf("UnhandledPayload = %q, want %q", pm.UnhandledPayload, tc.want)
			}
		})
	}
}

func TestRichResponseTextFromLiveAndHistory(t *testing.T) {
	const unified = `{"sections":[{"view_model":{"__typename":"GenAIVStackLayoutViewModel","primitives":[{"__typename":"GenAIMarkdownTextUXPrimitive","text":"First"},{"__typename":"GenAIBotThinkingStatusPrimitive","title":"Working"},{"__typename":"FOATextPrimitive","text":"Second"}]}}]}`
	msg := &waProto.Message{RichResponseMessage: &waE2E.AIRichResponseMessage{
		UnifiedResponse: &waAICommon.AIRichResponseUnifiedResponse{Data: []byte(unified)},
		Submessages:     []*waAICommonDeprecated.AIRichResponseSubMessage{{MessageText: proto.String("Fallback")}},
	}}
	if got := ParseLiveMessage(liveEvent(msg)).Text; got != "First\n\nSecond" {
		t.Fatalf("live rich text = %q", got)
	}
	msg.RichResponseMessage.UnifiedResponse = nil
	if got := ParseHistoryMessage("123@bot", &waProto.WebMessageInfo{Message: msg}).Text; got != "Fallback" {
		t.Fatalf("history rich text = %q", got)
	}
	for _, data := range []string{"{", `{"sections":[{"view_model":{"__typename":"UnknownModel"}}]}`, `{"sections":[{"view_model":{"__typename":"GenAISingleLayoutViewModel"}}]}`} {
		msg.RichResponseMessage.UnifiedResponse = &waAICommon.AIRichResponseUnifiedResponse{Data: []byte(data)}
		if got := ParseLiveMessage(liveEvent(msg)).Text; got != "Fallback" {
			t.Fatalf("fallback for %q = %q", data, got)
		}
	}
}

func TestDirectBotReplyEditKeepsIncomingIdentity(t *testing.T) {
	bot, _ := types.ParseJID("123@bot")
	change := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{RemoteJID: proto.String("456@lid"), FromMe: proto.Bool(true), ID: proto.String("original")},
		EditedMessage: &waProto.Message{Conversation: proto.String("The complete reply.")},
	}}
	event := liveEvent(change)
	event.Info.Chat, event.Info.Sender = bot, bot
	historical := &waProto.WebMessageInfo{Key: &waCommon.MessageKey{RemoteJID: proto.String(bot.String()), ID: proto.String("update")}, Message: change}
	for _, got := range []ParsedMessage{ParseLiveMessage(event), ParseHistoryMessage(bot.String(), historical)} {
		if got.Chat != bot || got.SenderJID != bot.String() || got.FromMe || !got.Edited || got.ID != "original" || got.Text != "The complete reply." {
			t.Fatalf("bot reply edit = %+v", got)
		}
	}
}
