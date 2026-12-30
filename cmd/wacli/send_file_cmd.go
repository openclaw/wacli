package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
)

func newSendFileCmd(flags *rootFlags) *cobra.Command {
	return newAttachmentCmd(flags, "file", "Send a file (image/video/audio/document)", "path to file")
}

func newSendVoiceCmd(flags *rootFlags) *cobra.Command {
	return newAttachmentCmd(flags, "voice", "Send a voice note", "path to OGG/Opus audio file")
}

func newSendStickerCmd(flags *rootFlags) *cobra.Command {
	return newAttachmentCmd(flags, "sticker", "Send a sticker (WebP image)", "path to WebP sticker file")
}

func newAttachmentCmd(flags *rootFlags, kind, short, pathHelp string) *cobra.Command {
	var req sendDelegateRequest
	var voice voiceNoteFlags
	var postSendWait time.Duration
	maxSizeMB := int64(maxSendFileSize / (1024 * 1024))
	cmd := &cobra.Command{
		Use:   kind,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if req.To == "" || req.File == "" {
				return fmt.Errorf("--to and --file are required")
			}
			request := req
			request.Kind = kind
			if kind == "file" {
				mediaAs, err := validateSendFileMediaOptions(req.As, req.PTT)
				if err != nil {
					return err
				}
				maxSize, err := sendFileMaxSizeFromMB(maxSizeMB)
				if err != nil {
					return err
				}
				request.As = mediaAs
				request.MaxSizeBytes = maxSize
				mentions, err := parseMentionedJIDs(req.Mentions)
				if err != nil {
					return err
				}
				if len(mentions) > 0 && (req.PTT || mediaAs == "audio") {
					return fmt.Errorf("--mention needs an image, video or document; audio has no caption")
				}
				if len(mentions) > 0 && strings.TrimSpace(req.Caption) == "" {
					return fmt.Errorf("--mention needs --caption")
				}
				request.Mentions = mentions
			}
			if kind != "sticker" {
				request.Seconds, request.Waveform = voice.given(cmd)
			}
			return sendAttachment(flags, request, postSendWait)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.To, "to", "", "recipient JID, phone number, or contact/group/chat name")
	f.IntVar(&req.Pick, "pick", 0, "when --to is ambiguous, pick the Nth match (1-indexed)")
	f.StringVar(&req.File, "file", "", pathHelp)
	f.StringVar(&req.ReplyTo, "reply-to", "", "message ID to quote/reply to")
	f.StringVar(&req.ReplyToSender, "reply-to-sender", "", "sender JID of the quoted message (required for unsynced group replies)")
	if kind == "file" {
		f.StringVar(&req.Filename, "filename", "", "display name for the file (defaults to basename of --file)")
		f.StringVar(&req.Caption, "caption", "", "caption (images/videos/documents)")
		f.StringArrayVar(&req.Mentions, "mention", nil, "phone number or user JID to mention in the caption (repeatable)")
		f.StringVar(&req.As, "as", sendMediaTypeAuto, "force WhatsApp media type (auto|document|audio|image|video)")
		f.BoolVar(&req.PTT, "ptt", false, "send OGG/Opus audio as a WhatsApp voice note")
		f.Int64Var(&maxSizeMB, "max-size-mb", maxSizeMB, "largest file to send, in MiB; the file is read into memory (max 2048, WhatsApp's document limit)")
	}
	if kind != "sticker" {
		f.StringVar(&req.MIME, "mime", "", "override detected mime type")
		voice.register(cmd)
	}
	f.DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after send so retry receipts can be handled (0 disables)")
	return cmd
}

func sendAttachment(flags *rootFlags, req sendDelegateRequest, postSendWait time.Duration) error {
	ptt := req.Kind == "voice" || req.PTT
	voice, err := parseVoiceNoteMetadata(req.Seconds, req.Waveform, ptt)
	if err != nil {
		return err
	}
	if err := flags.requireWritable(); err != nil {
		return err
	}
	if err := checkOutboundMediaPath(req.File); err != nil {
		return err
	}
	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()
	a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
		req.PostSendWaitMS = durationMillis(postSendWait)
		return explainFileMentionsDelegateError(delegateSendAndPrint(ctx, flags, err, req))
	})
	if a == nil {
		return err
	}
	defer closeApp(a, lk)

	to, err := prepareDirectSend(ctx, a, req.To, recipientOptions{pick: req.Pick, asJSON: flags.asJSON})
	if err != nil {
		return err
	}
	var res sendFileOutcome
	if req.Kind == "sticker" {
		res, err = runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (sendFileOutcome, error) {
			return sendSticker(ctx, a, to, req.File, sendStickerOptions{replyTo: req.ReplyTo, replyToSender: req.ReplyToSender})
		})
	} else {
		res, err = runFileSendOperation(ctx, reconnectForSend(a), req.File, func(ctx context.Context) (sendFileOutcome, error) {
			return sendFile(ctx, a, to, req.File, sendFileOptions{
				filename: req.Filename, caption: req.Caption, mimeOverride: req.MIME, mediaAs: req.As,
				replyTo: req.ReplyTo, replyToSender: req.ReplyToSender, mentions: req.Mentions,
				ptt: ptt, maxSize: req.MaxSizeBytes, voice: voice,
			})
		})
	}
	if err != nil {
		return err
	}
	warnSend(os.Stderr, res.voiceWarning)
	warnSendStoreFailure(os.Stderr, res.id, res.storeWarning)
	waitForPostSendRetryReceipts(ctx, postSendWait)

	if flags.asJSON {
		return out.WriteJSON(os.Stdout, addStoreWarning(map[string]any{
			"sent": true, "to": to.String(), "id": res.id, "file": res.meta,
		}, res.storeWarning))
	}
	name := res.meta["name"]
	switch req.Kind {
	case "sticker":
		name = "sticker"
	case "voice":
		name = "voice note"
	}
	fmt.Fprintf(os.Stdout, "Sent %s to %s (id %s)\n", name, to.String(), res.id)
	return nil
}

type voiceNoteFlags struct {
	seconds  int64
	waveform []int
}

func (f *voiceNoteFlags) register(cmd *cobra.Command) {
	cmd.Flags().Int64Var(&f.seconds, "seconds", 0, "voice note length in whole seconds, as measured by the caller (skips ffprobe)")
	cmd.Flags().IntSliceVar(&f.waveform, "waveform", nil, "voice note waveform: 64 comma-separated levels 0..100, as measured by the caller (skips ffmpeg)")
}

func (f *voiceNoteFlags) given(cmd *cobra.Command) (*int64, []int) {
	var seconds *int64
	if cmd.Flags().Changed("seconds") {
		seconds = &f.seconds
	}
	var waveform []int
	if cmd.Flags().Changed("waveform") {
		waveform = append([]int{}, f.waveform...)
	}
	return seconds, waveform
}

const voiceMetadataKind = "voice_metadata"

const fileMentionsKind = "file_mentions"

func explainFileMentionsDelegateError(err error) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), fileMentionsKind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support send file --mention and sent nothing; restart `wacli sync` after upgrading, then run this again: %w", err)
}
