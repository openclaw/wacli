package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestSendFileCommandExposesMentionFlagOnlyForFiles(t *testing.T) {
	if newSendFileCmd(&rootFlags{}).Flags().Lookup("mention") == nil {
		t.Fatalf("send file is missing --mention")
	}
	if newSendVoiceCmd(&rootFlags{}).Flags().Lookup("mention") != nil {
		t.Fatalf("send voice has --mention but a voice note has no caption")
	}
	if newSendStickerCmd(&rootFlags{}).Flags().Lookup("mention") != nil {
		t.Fatalf("send sticker has --mention but a sticker has no caption")
	}
}

func TestSendFileCommandValidatesMentionsBeforeStore(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "no caption", args: []string{"--mention", "+15551234567"}, want: "--mention needs --caption"},
		{name: "blank caption", args: []string{"--caption", " ", "--mention", "15551234567"}, want: "--mention needs --caption"},
		{name: "voice note", args: []string{"--ptt", "--caption", "hi", "--mention", "15551234567"}, want: "audio has no caption"},
		{name: "forced audio", args: []string{"--as", "audio", "--caption", "hi", "--mention", "15551234567"}, want: "audio has no caption"},
		{name: "group", args: []string{"--caption", "hi", "--mention", "12345@g.us"}, want: "mentions must target a user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storeDir := t.TempDir()
			cmd := newSendFileCmd(&rootFlags{storeDir: storeDir})
			cmd.SetArgs(append([]string{"--to", "15550001111", "--file", "missing.bin"}, tc.args...))
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("command error = %v, want %q", err, tc.want)
			}
			entries, err := os.ReadDir(storeDir)
			if err != nil {
				t.Fatalf("read store directory: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("invalid command opened store: %v", entries)
			}
		})
	}
}

func TestWithMentionedJIDs(t *testing.T) {
	if got := withMentionedJIDs(nil, nil); got != nil {
		t.Fatalf("no reply and no mentions = %v, want nil", got)
	}
	reply := &waProto.ContextInfo{StanzaID: proto.String("quoted")}
	if got := withMentionedJIDs(reply, nil); got != reply || got.GetMentionedJID() != nil {
		t.Fatalf("reply without mentions changed: %v", got)
	}
	mentions := []string{"15551234567@s.whatsapp.net"}
	got := withMentionedJIDs(reply, mentions)
	if got.GetStanzaID() != "quoted" || strings.Join(got.GetMentionedJID(), ",") != mentions[0] {
		t.Fatalf("reply with mentions = %v", got)
	}
	mentions[0] = "changed"
	if got.GetMentionedJID()[0] == "changed" {
		t.Fatalf("mentioned JIDs share the caller's slice")
	}
	if got := withMentionedJIDs(nil, []string{"15557654321@s.whatsapp.net"}); got.GetMentionedJID()[0] != "15557654321@s.whatsapp.net" {
		t.Fatalf("mentions without reply = %v", got)
	}
}

func TestSendFileAttachesCaptionMentions(t *testing.T) {
	mentions := []string{"15551234567@s.whatsapp.net", "15557654321@s.whatsapp.net"}
	for _, tc := range []struct {
		name string
		as   string
		got  func(*waProto.Message) (string, *waProto.ContextInfo)
	}{
		{
			name: "document",
			as:   "document",
			got: func(m *waProto.Message) (string, *waProto.ContextInfo) {
				return m.GetDocumentMessage().GetCaption(), m.GetDocumentMessage().GetContextInfo()
			},
		},
		{
			name: "video",
			as:   "video",
			got: func(m *waProto.Message) (string, *waProto.ContextInfo) {
				return m.GetVideoMessage().GetCaption(), m.GetVideoMessage().GetContextInfo()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, filePath := newSendFileFixture(t)
			to := types.NewJID("123456789", types.GroupServer)
			_, err := sendFile(context.Background(), a, to, filePath, sendFileOptions{
				caption: "well done @15551234567", mediaAs: tc.as, mentions: mentions,
			})
			if err != nil {
				t.Fatalf("sendFile: %v", err)
			}
			caption, info := tc.got(a.wa.(*fakeSendFileWA).sent)
			if caption != "well done @15551234567" {
				t.Fatalf("caption = %q", caption)
			}
			if strings.Join(info.GetMentionedJID(), ",") != strings.Join(mentions, ",") {
				t.Fatalf("mentioned JIDs = %v, want %v", info.GetMentionedJID(), mentions)
			}
		})
	}
}

func TestSendFileAttachesCaptionMentionsToImages(t *testing.T) {
	a, _, _ := newSendFileFixture(t)
	filePath := filepath.Join(t.TempDir(), "pixel.png")
	png := testPNG(t, 4, 4)
	if err := os.WriteFile(filePath, png, 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	_, err := sendFile(context.Background(), a, types.NewJID("123456789", types.GroupServer), filePath, sendFileOptions{
		caption: "@15551234567", mentions: []string{"15551234567@s.whatsapp.net"},
	})
	if err != nil {
		t.Fatalf("sendFile: %v", err)
	}
	image := a.wa.(*fakeSendFileWA).sent.GetImageMessage()
	if image == nil {
		t.Fatalf("sent %v, want an image", a.wa.(*fakeSendFileWA).sent)
	}
	if got := image.GetContextInfo().GetMentionedJID(); len(got) != 1 || got[0] != "15551234567@s.whatsapp.net" {
		t.Fatalf("mentioned JIDs = %v", got)
	}
}

func TestSendFileRefusesCaptionMentionsBeforeUpload(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts sendFileOptions
		want string
	}{
		{name: "audio", opts: sendFileOptions{caption: "hi", mediaAs: "audio"}, want: "audio has no caption"},
		{name: "no caption", opts: sendFileOptions{mediaAs: "document"}, want: "--mention needs --caption"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, filePath := newSendFileFixture(t)
			tc.opts.mentions = []string{"15551234567@s.whatsapp.net"}
			_, err := sendFile(context.Background(), a, types.NewJID("15550000001", types.DefaultUserServer), filePath, tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("sendFile error = %v, want %q", err, tc.want)
			}
			if sent := a.wa.(*fakeSendFileWA).sent; sent != nil {
				t.Fatalf("refused send still sent %v", sent)
			}
		})
	}
}

func TestDelegatedFileMentionsNeedTheirOwnKind(t *testing.T) {
	req := sendDelegateRequest{Kind: "file", Caption: "hi", Mentions: []string{"+1 555 123 4567"}}
	if _, err := delegatedSendFileOptions(req); err == nil || !strings.Contains(err.Error(), fileMentionsKind) {
		t.Fatalf("plain file kind with mentions: err = %v, want refusal naming %q", err, fileMentionsKind)
	}
	req.Kind = fileMentionsKind
	opts, err := delegatedSendFileOptions(req)
	if err != nil {
		t.Fatalf("delegatedSendFileOptions: %v", err)
	}
	if strings.Join(opts.mentions, ",") != "15551234567@s.whatsapp.net" || opts.ptt {
		t.Fatalf("options = %+v", opts)
	}
}

func TestFileMentionsExplainAnOlderSync(t *testing.T) {
	rejected := fmt.Errorf("unsupported send kind %q", fileMentionsKind)
	if err := explainFileMentionsDelegateError(rejected); !strings.Contains(err.Error(), "restart `wacli sync` after upgrading") {
		t.Fatalf("older sync error = %v", err)
	}
	other := fmt.Errorf("unsupported send kind %q", "something_else")
	if err := explainFileMentionsDelegateError(other); err != other {
		t.Fatalf("unrelated error rewritten: %v", err)
	}
	if err := explainFileMentionsDelegateError(nil); err != nil {
		t.Fatalf("nil error rewritten: %v", err)
	}
}

func TestSendFileDelegatesCaptionMentionsThroughSendSocketWhenStoreLocked(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := lockedDelegateStore(t)

	server := startPresenceDelegateTestSocket(t, storeDir, func(req sendDelegateRequest) sendDelegateResponse {
		return sendDelegateResponse{
			OK: true, Sent: true, To: "123@g.us", ID: "sent-id", File: map[string]string{"name": "photo.jpg"},
		}
	})
	defer server.stop()

	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "750ms",
		"send", "file", "--to", "123@g.us", "--file", "photo.jpg",
		"--caption", "well done @15550000001", "--mention", "+1 555 000 0001", "--post-send-wait", "25ms",
	})
	if err != nil {
		t.Fatalf("send file failed: %v stdout=%q stderr=%q", err, stdout, stderr)
	}

	req := server.nextRequest(t)
	if req.Version != sendDelegateVersion || req.Kind != fileMentionsKind {
		t.Fatalf("delegate version/kind = %d/%q", req.Version, req.Kind)
	}
	if req.Caption != "well done @15550000001" || len(req.Mentions) != 1 || req.Mentions[0] != "15550000001@s.whatsapp.net" {
		t.Fatalf("delegate caption/mentions = %q/%q", req.Caption, req.Mentions)
	}
	if !strings.Contains(stdout, "Sent photo.jpg to 123@g.us (id sent-id)") {
		t.Fatalf("stdout = %q", stdout)
	}
}
