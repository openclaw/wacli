package app

import (
	"context"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
	"testing"
	"time"
)

func TestParsedProtocolDiagnosticAndReadableRedelivery(t *testing.T) {
	a := newTestApp(t)
	a.wa = newFakeWA()
	chat := types.NewJID("123", types.DefaultUserServer)
	pm := wa.ParsedMessage{Chat: chat, ID: "m", SenderJID: chat.String(), Timestamp: time.Now(), UnhandledPayload: "protocolMessage:EPHEMERAL_SYNC_RESPONSE"}
	if err := a.storeParsedMessage(context.Background(), pm, messageStoreOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := a.db.GetMessage(chat.String(), "m")
	if err != nil || m.Diagnostic == nil || m.Diagnostic.Kind != "protocol" {
		t.Fatalf("diagnostic=%+v %v", m, err)
	}
	pm.UnhandledPayload = ""
	pm.Text = "readable"
	pm.Timestamp = pm.Timestamp.Add(time.Second)
	if err := a.storeParsedMessage(context.Background(), pm, messageStoreOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err = a.db.GetMessage(chat.String(), "m")
	if err != nil || m.Diagnostic != nil || m.Text != "readable" {
		t.Fatalf("redelivery=%+v %v", m, err)
	}
}
