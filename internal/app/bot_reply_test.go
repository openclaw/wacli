package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waAICommon"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestBotReplyExport(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	chat := types.NewJID("123", types.BotServer)
	const response = `{"sections":[{"view_model":{"__typename":"GenAIMarkdownTextUXPrimitive","text":"Choose"}}],"passthrough_payload":{"file_metadata":{"a":{"filename":"a.png"},"b":{"filename":"b.pdf"}},"inline_widgets":[{"options":["Open","Skip"]}]}}`
	rich := &waProto.Message{RichResponseMessage: &waE2E.AIRichResponseMessage{UnifiedResponse: &waAICommon.AIRichResponseUnifiedResponse{Data: []byte(response)}}}
	event := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "original", Timestamp: time.Unix(1700000000, 0), PushName: "outside-response"}, Message: rich}
	var stored atomic.Int64
	dir := filepath.Join(a.StoreDir(), "bot-replies")
	a.handleLiveSyncMessage(context.Background(), SyncOptions{}, event, &stored, nil, nil)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("export must be opt-in: %v", err)
	}
	opts := SyncOptions{ExportBotReplies: true}
	a.handleLiveSyncMessage(context.Background(), opts, event, &stored, nil, nil)
	event.Info.ID = "../replacement"
	event.Message = &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("original")},
		TimestampMS: proto.Int64(1700000001000), EditedMessage: rich,
	}}
	for range 2 {
		a.handleLiveSyncMessage(context.Background(), opts, event, &stored, nil, nil)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected original and one edit, got %d files: %v", len(entries), err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatalf("mode %v", info.Mode())
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var record botReplyExport
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		if record.Chat != chat.String() || record.MessageID != "original" || string(record.Response) != response || strings.Contains(string(data), "outside-response") {
			t.Fatal("reply payload or identity changed")
		}
		if record.EventID == "../replacement" && record.EditMS != 1700000001000 {
			t.Fatal("missing edit time")
		}
	}
}

func TestBotReplyExportScope(t *testing.T) {
	a := newTestApp(t)
	chat := types.NewJID("123", types.BotServer)
	data := &waAICommon.AIRichResponseUnifiedResponse{Data: []byte("{}")}
	event := &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsFromMe: true}, ID: "out"}, Message: &waProto.Message{RichResponseMessage: &waE2E.AIRichResponseMessage{UnifiedResponse: data}}}
	if err := a.exportBotReply(event); err != nil {
		t.Fatal(err)
	}
	event.Info.IsFromMe = false
	event.Info.Chat = types.NewJID("123", types.DefaultUserServer)
	if err := a.exportBotReply(event); err != nil {
		t.Fatal(err)
	}
	event.Info.Chat = chat
	for _, bad := range [][]byte{[]byte("{"), make([]byte, (4<<20)+1)} {
		data.Data = bad
		if err := a.exportBotReply(event); err == nil {
			t.Fatal("expected export error")
		}
	}
	if _, err := os.Stat(filepath.Join(a.StoreDir(), "bot-replies")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected export: %v", err)
	}
}
