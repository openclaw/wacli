package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestHistorySyncBoundsUnhandledPayloadWarnings(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()

	var eventsOut bytes.Buffer
	a.opts.Events = out.NewEventWriter(&eventsOut, true)
	chat := types.JID{User: "123", Server: types.DefaultUserServer}
	const messageCount = 25
	messages := make([]*waHistorySync.HistorySyncMsg, 0, messageCount)
	for i := range messageCount {
		messages = append(messages, &waHistorySync.HistorySyncMsg{
			Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{
					RemoteJID: proto.String(chat.String()),
					ID:        proto.String(fmt.Sprintf("opaque-%d", i)),
				},
				MessageTimestamp: proto.Uint64(uint64(time.Unix(int64(i+1), 0).Unix())),
				Message: &waProto.Message{StickerSyncRmrMessage: &waProto.StickerSyncRMRMessage{
					Filehash: []string{"abc"},
				}},
			},
		})
	}
	history := &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_FULL.Enum(),
		Conversations: []*waHistorySync.Conversation{{
			ID:       proto.String(chat.String()),
			Messages: messages,
		}},
	}}

	var stored atomic.Int64
	var lastEvent atomic.Int64
	a.handleHistorySync(
		context.Background(), SyncOptions{}, history, &stored, &lastEvent,
		func(string, string) {},
	)

	if got := stored.Load(); got != messageCount {
		t.Fatalf("stored messages = %d, want %d", got, messageCount)
	}
	var detailed, summaries int
	for line := range strings.SplitSeq(strings.TrimSpace(eventsOut.String()), "\n") {
		var event struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode event %q: %v", line, err)
		}
		if event.Event != "warning" {
			continue
		}
		switch event.Data["code"] {
		case "unhandled_message_payload":
			detailed++
		case "unhandled_message_payloads_suppressed":
			summaries++
			if got := event.Data["suppressed_messages"]; got != float64(messageCount-1) {
				t.Fatalf("suppressed_messages = %#v, want %d", got, messageCount-1)
			}
		}
	}
	if detailed != 1 || summaries != 1 {
		t.Fatalf("warning events: detailed=%d summaries=%d, want 1 each\n%s", detailed, summaries, eventsOut.String())
	}
}

func TestHistoryUnhandledPayloadWarningsCapsDistinctShapes(t *testing.T) {
	a := newTestApp(t)
	var eventsOut bytes.Buffer
	a.opts.Events = out.NewEventWriter(&eventsOut, true)

	var warnings historyUnhandledPayloadWarnings
	for i := range maxHistoryUnhandledPayloadWarnings + 5 {
		warnings.observe(a, wa.ParsedMessage{
			ID:               fmt.Sprintf("opaque-%d", i),
			UnhandledPayload: fmt.Sprintf("payload-%d", i),
		})
	}
	warnings.flush(a)

	if got := strings.Count(eventsOut.String(), `"code":"unhandled_message_payload"`); got != maxHistoryUnhandledPayloadWarnings {
		t.Fatalf("detailed warnings = %d, want %d", got, maxHistoryUnhandledPayloadWarnings)
	}
	if !strings.Contains(eventsOut.String(), `"suppressed_messages":5`) {
		t.Fatalf("missing suppression summary:\n%s", eventsOut.String())
	}
}

func TestSyncProtocolWarningIncludesSubtypeAndRetainsRow(t *testing.T) {
	for _, source := range []string{"live", "history"} {
		t.Run(source, func(t *testing.T) {
			a := newTestApp(t)
			a.wa = newFakeWA()
			var eventsOut bytes.Buffer
			a.opts.Events = out.NewEventWriter(&eventsOut, true)
			chat := types.NewJID("15550000001", types.DefaultUserServer)
			ts := time.Unix(1700000000, 0)
			message := &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{
				Type: waProto.ProtocolMessage_Type(9999).Enum(),
			}}
			var stored, lastEvent atomic.Int64
			if source == "live" {
				a.handleLiveSyncMessage(context.Background(), SyncOptions{}, &events.Message{
					Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "control", Timestamp: ts},
					Message: message,
				}, &stored, func(string, string) {}, nil)
			} else {
				a.handleHistorySync(context.Background(), SyncOptions{}, historySyncOf(chat, &waProto.WebMessageInfo{
					Key:              &waProto.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String("control")},
					MessageTimestamp: proto.Uint64(uint64(ts.Unix())), Message: message,
				}), &stored, &lastEvent, func(string, string) {})
			}
			row, err := a.db.GetMessage(chat.String(), "control")
			if err != nil || row.Text != "" || row.DisplayText != "(message)" || stored.Load() != 1 {
				t.Fatalf("protocol placeholder not retained: row=%+v stored=%d err=%v", row, stored.Load(), err)
			}
			if row.Diagnostic == nil || row.Diagnostic.Kind != "protocol" || row.Diagnostic.Detail != "protocolMessage:9999" {
				t.Fatalf("stored diagnostic = %+v, want protocol subtype", row.Diagnostic)
			}
			var warnings int
			for line := range strings.SplitSeq(strings.TrimSpace(eventsOut.String()), "\n") {
				var event struct {
					Event string         `json:"event"`
					Data  map[string]any `json:"data"`
				}
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				if event.Event != "warning" || event.Data["code"] != "unhandled_message_payload" {
					continue
				}
				warnings++
				if event.Data["payload"] != "protocolMessage:9999" || event.Data["msg_id"] != "control" {
					t.Fatalf("unexpected protocol warning: %+v", event.Data)
				}
				t.Logf("synthetic %s warning: %s", source, line)
			}
			if warnings != 1 {
				t.Fatalf("got %d protocol warnings, want 1: %s", warnings, eventsOut.String())
			}
		})
	}
}

func TestHistoryReplayPreservesEarlierDiagnostic(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	chat := types.NewJID("15550000001", types.DefaultUserServer)
	if err := a.db.RecordMessageDiagnostic(chat.String(), "existing", "unavailable", "original"); err != nil {
		t.Fatal(err)
	}
	var stored, last atomic.Int64
	a.handleHistorySync(context.Background(), SyncOptions{}, historySyncOf(chat, &waProto.WebMessageInfo{
		Key:              &waProto.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String("existing")},
		MessageTimestamp: proto.Uint64(1700000000),
		Message:          &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{Type: waProto.ProtocolMessage_Type(9999).Enum()}},
	}), &stored, &last, func(string, string) {})
	row, err := a.db.GetMessage(chat.String(), "existing")
	if err != nil || row.Diagnostic == nil || row.Diagnostic.Kind != "unavailable" || row.Diagnostic.Detail != "original" {
		t.Fatalf("history overwrote diagnostic: %+v err=%v", row.Diagnostic, err)
	}
}

func TestPartialNativeFlowWarnsWithoutExposingParameters(t *testing.T) {
	for _, source := range []string{"live", "history"} {
		t.Run(source, func(t *testing.T) {
			a := newTestApp(t)
			a.wa = newFakeWA()
			var eventsOut bytes.Buffer
			a.opts.Events = out.NewEventWriter(&eventsOut, true)
			chat := types.NewJID("15550000001", types.DefaultUserServer)
			message := &waProto.Message{InteractiveMessage: &waProto.InteractiveMessage{
				Body: &waProto.InteractiveMessage_Body{Text: proto.String("Use code")},
				InteractiveMessage: &waProto.InteractiveMessage_NativeFlowMessage_{
					NativeFlowMessage: &waProto.InteractiveMessage_NativeFlowMessage{
						Buttons: []*waProto.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
							{Name: proto.String("cta_copy"), ButtonParamsJSON: proto.String(`{"copy_code":"synthetic-private-value"}`)},
							{Name: proto.String("cta_url"), ButtonParamsJSON: proto.String(`{"display_text":"Help","url":"https://example.org"}`)},
						},
					},
				},
			}}
			var stored, lastEvent atomic.Int64
			if source == "live" {
				a.handleLiveSyncMessage(t.Context(), SyncOptions{}, &events.Message{
					Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: "mixed", Timestamp: time.Unix(1000, 0)},
					Message: message,
				}, &stored, func(string, string) {}, nil)
			} else {
				a.handleHistorySync(t.Context(), SyncOptions{}, historySyncOf(chat, &waProto.WebMessageInfo{
					Key:              &waProto.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String("mixed")},
					MessageTimestamp: proto.Uint64(1000), Message: message,
				}), &stored, &lastEvent, func(string, string) {})
			}
			row, err := a.db.GetMessage(chat.String(), "mixed")
			if err != nil || row.Text != "Use code" || len(row.Buttons) != 1 || row.Diagnostic != nil {
				t.Fatalf("mixed payload = %+v, %v", row, err)
			}
			log := eventsOut.String()
			if strings.Count(log, "partial_message_payload") != 1 || !strings.Contains(log, "nativeFlowButton") || strings.Contains(log, "synthetic-private-value") {
				t.Fatalf("unexpected warning: %s", log)
			}
		})
	}
}

func TestHistoryDistinguishesPartialAndUnhandledWarnings(t *testing.T) {
	a := newTestApp(t)
	var eventsOut bytes.Buffer
	a.opts.Events = out.NewEventWriter(&eventsOut, true)
	var warnings historyUnhandledPayloadWarnings
	for range 2 {
		warnings.observe(a, wa.ParsedMessage{ID: "empty", UnhandledPayload: "productMessage"})
		warnings.observe(a, wa.ParsedMessage{ID: "mixed", Text: "Body", PartialPayload: "productMessage"})
	}
	if warnings.reported != 2 || warnings.suppressed != 2 || !strings.Contains(eventsOut.String(), "partial_message_payload") {
		t.Fatalf("warnings = %+v, events = %s", warnings, eventsOut.String())
	}
}
