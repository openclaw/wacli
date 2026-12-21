package wa

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waGroupHistory"
	"google.golang.org/protobuf/proto"
)

func TestSharedGroupHistory(t *testing.T) {
	bundle := &waProto.MessageHistoryBundle{
		DirectPath: proto.String("/synthetic/history"),
		Mimetype:   proto.String("application/octet-stream"),
		MediaKey:   []byte{1}, FileSHA256: []byte{2}, FileEncSHA256: []byte{3},
	}
	msg := &waProto.Message{MessageHistoryBundle: bundle}
	for _, pm := range []ParsedMessage{ParseLiveMessage(liveEvent(msg)), ParseHistoryMessage("", &waProto.WebMessageInfo{Message: msg})} {
		m := pm.Media
		if m == nil || pm.UnhandledPayload != "" || m.DirectPath != bundle.GetDirectPath() || m.MimeType != bundle.GetMimetype() ||
			!bytes.Equal(m.MediaKey, bundle.MediaKey) || !bytes.Equal(m.FileSHA256, bundle.FileSHA256) || !bytes.Equal(m.FileEncSHA256, bundle.FileEncSHA256) {
			t.Fatal("missing shared history attachment")
		}
		mt, err := MediaTypeFromString(m.Type)
		if err != nil || mt != whatsmeow.MediaGroupHistory || directMediaMMSType(mt) != "group-history" {
			t.Fatal("wrong group history download type")
		}
		m.MediaKey[0] = 4
		if bundle.MediaKey[0] != 1 {
			t.Fatal("aliased media key")
		}
	}
	notice := ParseLiveMessage(liveEvent(&waProto.Message{MessageHistoryNotice: &waE2E.MessageHistoryNotice{}}))
	if notice.Text == "" || notice.Media != nil || notice.UnhandledPayload != "" {
		t.Fatal("history notice should be readable without a fabricated attachment")
	}
}

func TestSharedGroupHistoryDownload(t *testing.T) {
	history := &waGroupHistory.GroupHistory{Messages: []*waProto.WebMessageInfo{{
		Key:     &waProto.MessageKey{ID: proto.String("video")},
		Message: &waProto.Message{VideoMessage: &waProto.VideoMessage{Mimetype: proto.String("video/mp4")}},
	}}}
	plain, err := proto.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{7}, 32)
	encrypted, encHash, fileHash := encryptedMediaFixture(t, plain, key, whatsmeow.MediaGroupHistory)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mms-type") != "group-history" {
			http.Error(w, "incorrect media type", 400)
			return
		}
		_, _ = w.Write(encrypted)
	}))
	defer server.Close()
	old := directMediaBaseURL
	directMediaBaseURL = server.URL
	defer func() { directMediaBaseURL = old }()
	pm := ParseLiveMessage(liveEvent(&waProto.Message{MessageHistoryBundle: &waProto.MessageHistoryBundle{
		DirectPath: proto.String("/history"), FileSHA256: fileHash, FileEncSHA256: encHash, MediaKey: key,
	}}))
	m := pm.Media
	if m == nil {
		t.Fatal("missing shared history attachment")
	}
	target := filepath.Join(t.TempDir(), "history")
	if _, err := DownloadMediaDirectToFile(context.Background(), m.DirectPath, m.FileEncSHA256, m.FileSHA256, m.MediaKey, m.FileLength, m.Type, target, 0); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	var got waGroupHistory.GroupHistory
	if err := proto.Unmarshal(data, &got); err != nil || !proto.Equal(history, &got) {
		t.Fatal("shared video did not round trip")
	}
}
