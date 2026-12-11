package app

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// A voice note and a photo arrive in the same sync; --download-media-types
// decides which of them is queued for download. Without it, both are.
func TestSyncDownloadMediaTypesFiltersQueue(t *testing.T) {
	messages := map[string]*waProto.Message{
		"voice": {AudioMessage: &waProto.AudioMessage{
			PTT: proto.Bool(true), Mimetype: proto.String("audio/ogg; codecs=opus"),
			DirectPath: proto.String("/synthetic/voice"), MediaKey: []byte{1, 2, 3},
			FileSHA256: []byte{4, 5, 6}, FileEncSHA256: []byte{7, 8, 9}, FileLength: proto.Uint64(123),
		}},
		"photo": {ImageMessage: &waProto.ImageMessage{
			Mimetype:   proto.String("image/jpeg"),
			DirectPath: proto.String("/synthetic/photo"), MediaKey: []byte{1, 2, 3},
			FileSHA256: []byte{4, 5, 6}, FileEncSHA256: []byte{7, 8, 9}, FileLength: proto.Uint64(456),
		}},
	}
	for _, tc := range []struct {
		name  string
		types []string
		want  []string
	}{
		{name: "unset", types: nil, want: []string{"photo", "voice"}},
		{name: "audio", types: []string{"audio"}, want: []string{"voice"}},
		{name: "image and audio", types: []string{"image", "audio"}, want: []string{"photo", "voice"}},
		{name: "video only", types: []string{"video"}, want: nil},
	} {
		for _, source := range []string{"live", "history"} {
			t.Run(tc.name+"/"+source, func(t *testing.T) {
				a := newTestApp(t)
				a.wa = newFakeWA()
				chat := types.NewJID("15550000001", types.DefaultUserServer)
				ts := time.Unix(1700000000, 0)
				if err := a.db.UpsertChat(chat.String(), "dm", "Synthetic chat", ts); err != nil {
					t.Fatal(err)
				}
				opts := SyncOptions{DownloadMedia: true, DownloadMediaTypes: tc.types}
				var stored, lastEvent atomic.Int64
				var queued []string
				enqueue := func(_, id string) { queued = append(queued, id) }
				for _, id := range []string{"photo", "voice"} {
					if source == "live" {
						a.handleLiveSyncMessage(context.Background(), opts, &events.Message{
							Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: types.MessageID(id), Timestamp: ts},
							Message: messages[id],
						}, &stored, enqueue, nil)
						continue
					}
					a.handleHistorySync(context.Background(), opts, historySyncOf(chat, &waProto.WebMessageInfo{
						Key:              &waProto.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(id)},
						MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
						Message:          messages[id],
					}), &stored, &lastEvent, enqueue)
				}
				slices.Sort(queued)
				if !slices.Equal(queued, tc.want) {
					t.Fatalf("download queue = %v, want %v", queued, tc.want)
				}
				// The filter only decides what is downloaded; every message is stored.
				for _, id := range []string{"photo", "voice"} {
					if info, err := a.db.GetMediaDownloadInfo(chat.String(), id); err != nil || info.DirectPath == "" {
						t.Fatalf("%s not stored with download metadata: %+v, %v", id, info, err)
					}
				}
			})
		}
	}
}
