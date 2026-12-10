package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
)

func newSendFileCmd(flags *rootFlags) *cobra.Command {
	var to string
	var pick int
	var filePath string
	var filename string
	var caption string
	var mimeOverride string
	var mediaAs string
	var replyTo string
	var replyToSender string
	var ptt bool
	maxSizeMB := int64(maxSendFileSize / (1024 * 1024))
	var voice voiceNoteFlags
	postSendWait := postSendRetryReceiptWait

	cmd := &cobra.Command{
		Use:   "file",
		Short: "Send a file (image/video/audio/document)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if to == "" || filePath == "" {
				return fmt.Errorf("--to and --file are required")
			}
			mediaAs, err := validateSendFileMediaOptions(mediaAs, ptt)
			if err != nil {
				return err
			}
			maxSize, err := sendFileMaxSizeFromMB(maxSizeMB)
			if err != nil {
				return err
			}
			seconds, waveform := voice.given(cmd)
			voiceMeta, err := parseVoiceNoteMetadata(seconds, waveform, ptt)
			if err != nil {
				return err
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			if err := checkOutboundMediaPath(filePath); err != nil {
				return err
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				delegateFile := filePath
				if abs, absErr := filepath.Abs(filePath); absErr == nil {
					delegateFile = abs
				}
				resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
					Kind:           voiceDelegateKind("file", seconds, waveform),
					To:             to,
					Pick:           pick,
					File:           delegateFile,
					Filename:       filename,
					Caption:        caption,
					MIME:           mimeOverride,
					As:             mediaAs,
					ReplyTo:        replyTo,
					ReplyToSender:  replyToSender,
					PTT:            ptt,
					MaxSizeBytes:   maxSize,
					Seconds:        seconds,
					Waveform:       waveform,
					PostSendWaitMS: durationMillis(postSendWait),
				})
				if delegated {
					if delegateErr != nil {
						return delegateErr
					}
					return writeDelegatedSendOutput(flags, "file", resp)
				}
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}

			toJID, err := resolveRecipient(a, to, recipientOptions{pick: pick, asJSON: flags.asJSON})
			if err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			toJID = warmupRecipient(ctx, a.WA(), toJID, os.Stderr)
			if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
				return err
			}

			thumbnail, err := readThumbnail(thumbnailPath)
			if err != nil {
				return err
			}
			res, err := runFileSendOperation(ctx, reconnectForSend(a), filePath, func(ctx context.Context) (sendFileOutcome, error) {
				return sendFile(ctx, a, toJID, filePath, sendFileOptions{
					filename:      filename,
					caption:       caption,
					mimeOverride:  mimeOverride,
					mediaAs:       mediaAs,
					replyTo:       replyTo,
					replyToSender: replyToSender,
					ptt:           ptt,
					maxSize:       maxSize,
					voice:         voiceMeta,
					thumbnail:     thumbnail,
				})
			})
			if err != nil {
				return err
			}
			warnVoiceNoteMetadata(os.Stderr, res.voiceWarning)
			warnSendStoreFailure(os.Stderr, res.id, res.storeWarning)

			waitForPostSendRetryReceipts(ctx, postSendWait)

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, addStoreWarning(map[string]any{
					"sent": true,
					"to":   toJID.String(),
					"id":   res.id,
					"file": res.meta,
				}, res.storeWarning))
			}
			fmt.Fprintf(os.Stdout, "Sent %s to %s (id %s)\n", res.meta["name"], toJID.String(), res.id)
			return nil
		},
	}

	cmd.Flags().StringVar(&thumbnailPath, "thumbnail", "", "JPEG preview attached to a video message (max 32 KiB)")
	cmd.Flags().StringVar(&to, "to", "", "recipient JID, phone number, or contact/group/chat name")
	cmd.Flags().IntVar(&pick, "pick", 0, "when --to is ambiguous, pick the Nth match (1-indexed)")
	cmd.Flags().StringVar(&filePath, "file", "", "path to file")
	cmd.Flags().StringVar(&filename, "filename", "", "display name for the file (defaults to basename of --file)")
	cmd.Flags().StringVar(&caption, "caption", "", "caption (images/videos/documents)")
	cmd.Flags().StringVar(&mimeOverride, "mime", "", "override detected mime type")
	cmd.Flags().StringVar(&mediaAs, "as", sendMediaTypeAuto, "force WhatsApp media type (auto|document|audio|image|video)")
	cmd.Flags().StringVar(&replyTo, "reply-to", "", "message ID to quote/reply to")
	cmd.Flags().StringVar(&replyToSender, "reply-to-sender", "", "sender JID of the quoted message (required for unsynced group replies)")
	cmd.Flags().BoolVar(&ptt, "ptt", false, "send OGG/Opus audio as a WhatsApp voice note")
	cmd.Flags().Int64Var(&maxSizeMB, "max-size-mb", maxSizeMB, "largest file to send, in MiB; the file is read into memory (max 2048, WhatsApp's document limit)")
	voice.register(cmd)
	cmd.Flags().DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after send so retry receipts can be handled (0 disables)")
	return cmd
}

// voiceNoteFlags are a voice note's length and waveform as the caller measured
// them, so wacli need not probe the file with ffprobe and ffmpeg.
type voiceNoteFlags struct {
	seconds  int64
	waveform []int
}

func (f *voiceNoteFlags) register(cmd *cobra.Command) {
	cmd.Flags().Int64Var(&f.seconds, "seconds", 0, "voice note length in whole seconds, as measured by the caller (skips ffprobe)")
	cmd.Flags().IntSliceVar(&f.waveform, "waveform", nil, "voice note waveform: 64 comma-separated levels 0..100, as measured by the caller (skips ffmpeg)")
}

// given returns the flags the command was given, nil for one it was not.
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

func voiceDelegateKind(kind string, seconds *int64, waveform []int) string {
	if seconds != nil || waveform != nil {
		return voiceMetadataKind
	}
	return kind
}

// thumbnailPath holds --thumbnail, an optional JPEG preview for video messages.
var thumbnailPath string

// maxThumbnailBytes is WhatsApp's cap for an inline JPEG preview.
const maxThumbnailBytes = 32 * 1024

// readThumbnail loads the optional JPEG preview attached to a video message.
func readThumbnail(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read thumbnail: %w", err)
	}
	if len(data) > maxThumbnailBytes {
		return nil, fmt.Errorf("thumbnail %s is %d bytes, WhatsApp allows %d",
			path, len(data), maxThumbnailBytes)
	}
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		return nil, fmt.Errorf("thumbnail %s is not a JPEG", path)
	}
	return data, nil
}
