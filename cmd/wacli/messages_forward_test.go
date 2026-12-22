package main

import (
	"github.com/openclaw/wacli/internal/store"
	"testing"
)

func TestForwardCaption(t *testing.T) {
	cmd := newMessagesForwardCmd(&rootFlags{})
	if err := cmd.ParseFlags([]string{"--caption", ""}); err != nil || !cmd.Flags().Changed("caption") {
		t.Fatal("explicit empty caption was not recognized")
	}
	for _, kind := range []string{"image", "gif", "video", "document"} {
		media := store.MediaDownloadInfo{MediaType: kind, DirectPath: "/test", MediaKey: []byte{1}, FileSHA256: []byte{2}, FileEncSHA256: []byte{3}, FileLength: 10, MimeType: "application/octet-stream"}
		for _, caption := range []string{"new caption", ""} {
			msg := store.Message{MediaType: kind, MediaCaption: "old caption", ForwardingScore: 1}
			if err := setForwardCaption(&msg, caption); err != nil {
				t.Fatal(err)
			}
			p, err := buildForwardedMessage(msg, &media)
			if err != nil {
				t.Fatal(err)
			}
			var wire, ref string
			switch kind {
			case "image":
				wire, ref = p.Message.ImageMessage.GetCaption(), p.Message.ImageMessage.GetDirectPath()
			case "video", "gif":
				wire, ref = p.Message.VideoMessage.GetCaption(), p.Message.VideoMessage.GetDirectPath()
			case "document":
				wire, ref = p.Message.DocumentMessage.GetCaption(), p.Message.DocumentMessage.GetDirectPath()
			}
			if wire != caption || p.Text != caption || p.MediaCaption != caption || p.ForwardingScore != 2 || ref != media.DirectPath {
				t.Errorf("mismatched %s forward: %q, local %q/%q, score %d", kind, wire, p.Text, p.MediaCaption, p.ForwardingScore)
			}
		}
	}
	for _, kind := range []string{"", "audio", "sticker"} {
		if err := setForwardCaption(&store.Message{MediaType: kind}, ""); err == nil {
			t.Errorf("accepted caption for %q", kind)
		}
	}
}
