package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
)

func newMediaCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "media",
		Short: "Media download",
	}
	cmd.AddCommand(newMediaDownloadCmd(flags))
	cmd.AddCommand(newMediaBackfillCmd(flags))
	cmd.AddCommand(newMediaRetryCmd(flags))
	return cmd
}

func newMediaRetryCmd(flags *rootFlags) *cobra.Command {
	var chat string
	var limit int
	var batch int
	var wait time.Duration
	var before string
	var mediaType string

	cmd := &cobra.Command{
		Use:   "retry",
		Short: "Recover expired media by asking the phone to re-upload it",
		Long: "For media that expired off WhatsApp's CDN, ask the primary device (phone)\n" +
			"to re-upload it via the media-retry protocol, then download it. Receipts are\n" +
			"sent in batches with a second attempt for non-responders; media the phone no\n" +
			"longer holds is marked so it is not retried again. Only works while the phone\n" +
			"is online and still has the media.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return fmt.Errorf("--limit must be >= 0")
			}
			if batch <= 0 {
				return fmt.Errorf("--batch must be > 0")
			}
			if wait <= 0 {
				return fmt.Errorf("--wait must be > 0")
			}
			beforeUnix, err := parseMediaRetryBefore(before)
			if err != nil {
				return err
			}
			retryType, err := parseMediaRetryType(mediaType)
			if err != nil {
				return err
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}
			ctx, cancel := mediaBulkContext(cmd, flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}

			res, err := a.RetryMedia(ctx, app.RetryMediaOptions{
				ChatJID:    strings.TrimSpace(chat),
				MediaType:  retryType,
				BeforeUnix: beforeUnix,
				BeforeSet:  strings.TrimSpace(before) != "",
				Limit:      limit,
				BatchSize:  batch,
				Wait:       wait,
			})
			if err != nil {
				return err
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, res)
			}
			fmt.Fprintf(os.Stdout, "Requested: %d  Recovered: %d  Not on phone: %d  No response: %d  Failed: %d\n",
				res.Requested, res.Recovered, res.NotOnPhone, res.NoResponse, res.Failed)
			for _, o := range res.Outcomes {
				line := fmt.Sprintf("  %-13s %s/%s", o.Status, o.ChatJID, o.MsgID)
				if o.Status == "recovered" {
					line += fmt.Sprintf("  (%d bytes) %s", o.Bytes, o.Path)
				} else if o.Detail != "" {
					line += "  " + o.Detail
				}
				fmt.Fprintln(os.Stdout, line)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&chat, "chat", "", "limit retry to a single chat JID")
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum number of messages to retry (0 = all pending)")
	cmd.Flags().IntVar(&batch, "batch", 32, "number of retry receipts to send per batch")
	cmd.Flags().DurationVar(&wait, "wait", 30*time.Second, "how long to wait for the phone per attempt")
	cmd.Flags().StringVar(&before, "before", "", "only retry media older than this date (YYYY-MM-DD)")
	cmd.Flags().StringVar(&mediaType, "type", "", "only retry one kind of media (image|video|gif|audio|document|sticker; voice notes are audio)")
	return cmd
}

// parseMediaRetryType checks --type against the media types the store records
// for downloadable media, so a typo fails instead of matching nothing.
func parseMediaRetryType(value string) (string, error) {
	mediaType := strings.ToLower(strings.TrimSpace(value))
	if mediaType == "" || slices.Contains(downloadableMediaTypes, mediaType) {
		return mediaType, nil
	}
	return "", fmt.Errorf("invalid --type %q (want image|video|gif|audio|document|sticker)", value)
}

// downloadableMediaTypes are the media types the store records with download
// metadata; voice notes are stored as audio.
var downloadableMediaTypes = []string{"image", "video", "gif", "audio", "document", "sticker"}

// parseMediaTypeList checks a comma-separated media type list (e.g. the value
// of --download-media-types) against downloadableMediaTypes. It returns the
// types lowercased and de-duplicated; an empty list means every type.
func parseMediaTypeList(flagName, value string) ([]string, error) {
	var types []string
	for part := range strings.SplitSeq(value, ",") {
		mediaType := strings.ToLower(strings.TrimSpace(part))
		if mediaType == "" {
			continue
		}
		if !slices.Contains(downloadableMediaTypes, mediaType) {
			return nil, fmt.Errorf("invalid %s %q (want a comma-separated list of %s)", flagName, strings.TrimSpace(part), strings.Join(downloadableMediaTypes, ", "))
		}
		if !slices.Contains(types, mediaType) {
			types = append(types, mediaType)
		}
	}
	return types, nil
}

func parseMediaRetryBefore(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return 0, fmt.Errorf("--before must be YYYY-MM-DD: %w", err)
	}
	return parsed.Unix(), nil
}

func newMediaBackfillCmd(flags *rootFlags) *cobra.Command {
	var chat string
	var limit int
	var workers int
	var mediaTypesFlag string

	cmd := &cobra.Command{
		Use:   "backfill",
		Short: "Download media for already-synced messages missing a local copy",
		Long: "Fetch media for messages already stored in the local database that have\n" +
			"downloadable metadata but no local file yet. Unlike `sync --download-media`,\n" +
			"which only downloads media for messages arriving during the sync, this scans\n" +
			"existing rows and downloads them over a single connection.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return fmt.Errorf("--limit must be >= 0")
			}
			if workers < 0 {
				return fmt.Errorf("--workers must be >= 0")
			}
			mediaTypes, err := parseMediaTypeList("--type", mediaTypesFlag)
			if err != nil {
				return err
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}

			ctx, cancel := mediaBulkContext(cmd, flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}

			res, err := a.BackfillMedia(ctx, app.BackfillMediaOptions{
				ChatJID:    chat,
				MediaTypes: mediaTypes,
				Limit:      limit,
				Workers:    workers,
			})
			if err != nil {
				return err
			}

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{
					"pending":    res.Pending,
					"attempted":  res.Attempted,
					"downloaded": res.Downloaded,
					"skipped":    res.Skipped,
					"failed":     res.Failed,
				})
			}
			fmt.Fprintf(os.Stdout, "Pending: %d  Attempted: %d  Downloaded: %d  Skipped: %d  Failed: %d\n",
				res.Pending, res.Attempted, res.Downloaded, res.Skipped, res.Failed)
			return nil
		},
	}

	cmd.Flags().StringVar(&chat, "chat", "", "limit backfill to a single chat JID")
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum number of media files to download (0 = all)")
	cmd.Flags().IntVar(&workers, "workers", 4, "number of concurrent downloads")
	cmd.Flags().StringVar(&mediaTypesFlag, "type", "", "only download these kinds of media, comma-separated (image,video,gif,audio,document,sticker; voice notes are audio)")
	return cmd
}

func mediaBulkContext(cmd *cobra.Command, flags *rootFlags) (context.Context, context.CancelFunc) {
	ctx, stop := signalContextWithEvents(out.NewEventWriter(os.Stderr, flags.events))
	if !mediaBulkTimeoutEnabled(cmd, flags) {
		return ctx, stop
	}
	timedCtx, cancel := withTimeout(ctx, flags)
	return timedCtx, func() {
		cancel()
		stop()
	}
}

func mediaBulkTimeoutEnabled(cmd *cobra.Command, flags *rootFlags) bool {
	if cmd == nil || flags == nil || flags.timeout <= 0 {
		return false
	}
	if flag := cmd.Flags().Lookup("timeout"); flag != nil && flag.Changed {
		return true
	}
	flag := cmd.InheritedFlags().Lookup("timeout")
	return flag != nil && flag.Changed
}

func newMediaDownloadCmd(flags *rootFlags) *cobra.Command {
	var chat, id, outputPath string
	var retryOnPhone bool
	maxSizeMB := int64(wa.MaxMediaDownloadSize / (1024 * 1024))
	cmd := &cobra.Command{
		Use: "download", Short: "Download media for a message",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(chat) == "" || strings.TrimSpace(id) == "" {
				return fmt.Errorf("--chat and --id are required")
			}
			maxSize, err := mediaDownloadMaxSizeFromMB(maxSizeMB)
			if err != nil {
				return err
			}
			if retryOnPhone && flags.isReadOnly() {
				return fmt.Errorf("read-only mode: --retry-on-phone would request recovery and update the local store")
			}
			if flags.isReadOnly() && strings.TrimSpace(outputPath) == "" {
				return fmt.Errorf("--output is required in read-only mode")
			}
			ctx, cancel := withTimeout(cmd.Context(), flags)
			defer cancel()
			result, err := downloadExactMedia(ctx, flags, chat, id, outputPath, retryOnPhone, maxSize)
			if err != nil {
				return err
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, result)
			}
			fmt.Fprintf(os.Stdout, "%s (%d bytes, %s)\n", result.Path, result.Bytes, result.Source)
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "chat JID")
	cmd.Flags().StringVar(&id, "id", "", "message ID")
	cmd.Flags().StringVar(&outputPath, "output", "", "output file or directory (default: store media dir)")
	cmd.Flags().BoolVar(&retryOnPhone, "retry-on-phone", false, "recover this exact message from the phone after HTTP 403, 404 or 410 (writable only)")
	cmd.Flags().Int64Var(&maxSizeMB, "max-size-mb", maxSizeMB, "largest media to download, in MiB; streamed to disk (max 2048, WhatsApp's document limit)")
	_ = cmd.MarkFlagRequired("chat")
	_ = cmd.MarkFlagRequired("id")
	return cmd
}
