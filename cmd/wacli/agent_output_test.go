package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/store"
)

func TestCompactJSONShrinksMessages(t *testing.T) {
	page := store.MessagePage{Messages: []store.Message{
		{ChatJID: "1@g.us", ChatName: "Team", MsgID: "A", SenderJID: "7@s.whatsapp.net", Timestamp: time.Unix(1_800_000_000, 0).UTC(), Text: strings.Repeat("ж", 50), QuotedMsgID: "Q"},
		{ChatJID: "1@g.us", MsgID: "B", FromMe: true, Timestamp: time.Unix(1_800_000_100, 0).UTC(), MediaType: "document", Filename: "invoice.pdf", Revoked: true},
	}}
	got := compactJSON(page, &senderNames{flags: &rootFlags{storeDir: t.TempDir()}}, 10)
	b, _ := json.Marshal(got)
	var v struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(b, &v); err != nil || len(v.Messages) != 2 {
		t.Fatalf("shape: %s (%v)", b, err)
	}
	first, second := v.Messages[0], v.Messages[1]
	if first["id"] != "A" || first["chat"] != "1@g.us" || first["from"] != "7@s.whatsapp.net" || first["reply_to"] != "Q" {
		t.Fatalf("first: %v", first)
	}
	if text, _ := first["text"].(string); !strings.HasPrefix(text, strings.Repeat("ж", 10)+"…") || !strings.Contains(text, "+40 chars") {
		t.Fatalf("clipped text: %q", text)
	}
	if second["me"] != true || second["file"] != "invoice.pdf" || second["deleted"] != true || second["from"] != nil {
		t.Fatalf("second: %v", second)
	}
	for _, k := range []string{"DirectPath", "LocalPath", "DownloadedAt", "MsgID", "starred", "edited"} {
		if _, ok := first[k]; ok {
			t.Fatalf("%s should be left out: %v", k, first)
		}
	}
}

func TestCompactJSONTurnsNullMessagesIntoEmptyList(t *testing.T) {
	b, _ := json.Marshal(compactJSON(store.MessagePage{}, &senderNames{flags: &rootFlags{storeDir: t.TempDir()}}, 0))
	if !strings.Contains(string(b), `"messages":[]`) {
		t.Fatalf("empty page: %s", b)
	}
}

func TestInboxOnEmptyStoreIsAnEmptyList(t *testing.T) {
	var stdout string
	var err error
	_ = captureRootStderr(t, func() {
		stdout = captureRootStdout(t, func() {
			err = execute([]string{"--store", t.TempDir(), "--json", "--compact", "inbox"})
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Success bool `json:"success"`
		Data    struct {
			Chats   []any `json:"chats"`
			HasMore bool  `json:"has_more"`
		} `json:"data"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &env); jerr != nil || !env.Success || env.Data.Chats == nil || len(env.Data.Chats) != 0 {
		t.Fatalf("inbox: %s (%v)", stdout, jerr)
	}
}
