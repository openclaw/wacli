package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
)

func TestMediaBulkTimeoutIsOptIn(t *testing.T) {
	flags := &rootFlags{timeout: 5 * time.Minute}
	root := &cobra.Command{Use: "wacli"}
	root.PersistentFlags().DurationVar(&flags.timeout, "timeout", flags.timeout, "command timeout")
	cmd := newMediaBackfillCmd(flags)
	root.AddCommand(cmd)

	if mediaBulkTimeoutEnabled(cmd, flags) {
		t.Fatalf("default timeout unexpectedly enabled")
	}
	if err := root.PersistentFlags().Set("timeout", "1s"); err != nil {
		t.Fatalf("set timeout: %v", err)
	}
	if !mediaBulkTimeoutEnabled(cmd, flags) {
		t.Fatalf("explicit timeout was not enabled")
	}
}

func TestParseMediaRetryBefore(t *testing.T) {
	got, err := parseMediaRetryBefore(" 2026-01-02 ")
	if err != nil {
		t.Fatalf("parseMediaRetryBefore: %v", err)
	}
	want := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	if got != want {
		t.Fatalf("timestamp = %d, want %d", got, want)
	}
	if _, err := parseMediaRetryBefore("02-01-2026"); err == nil {
		t.Fatalf("expected invalid date error")
	}
}

func TestParseMediaRetryType(t *testing.T) {
	for in, want := range map[string]string{"": "", " Audio ": "audio", "sticker": "sticker", "gif": "gif"} {
		got, err := parseMediaRetryType(in)
		if err != nil || got != want {
			t.Fatalf("parseMediaRetryType(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// Types the store never records for downloadable media are typos here.
	for _, in := range []string{"voice", "ptt", "location", "images"} {
		if _, err := parseMediaRetryType(in); err == nil {
			t.Fatalf("parseMediaRetryType(%q) accepted an unknown type", in)
		}
	}
}

func TestParseMediaTypeList(t *testing.T) {
	for in, want := range map[string][]string{
		"":                     nil,
		" , ":                  nil,
		"audio":                {"audio"},
		" Audio , IMAGE ":      {"audio", "image"},
		"audio,audio,sticker,": {"audio", "sticker"},
	} {
		got, err := parseMediaTypeList("--type", in)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("parseMediaTypeList(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	_, err := parseMediaTypeList("--download-media-types", "audio,voice")
	if err == nil || !strings.Contains(err.Error(), `invalid --download-media-types "voice"`) {
		t.Fatalf("parseMediaTypeList error = %v, want the flag and bad entry named", err)
	}
}

func TestMediaBackfillRejectsInvalidTypeBeforeStoreAccess(t *testing.T) {
	err := execute([]string{"--account", "does-not-exist", "media", "backfill", "--type", "audio,ptt"})
	if err == nil || !strings.Contains(err.Error(), `invalid --type "ptt"`) {
		t.Fatalf("execute error = %v, want invalid type", err)
	}
}

func TestMediaRetryRejectsInvalidOptionsBeforeStoreAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "limit", args: []string{"--limit", "-1"}, want: "--limit must be >= 0"},
		{name: "batch", args: []string{"--batch", "0"}, want: "--batch must be > 0"},
		{name: "wait", args: []string{"--wait", "0"}, want: "--wait must be > 0"},
		{name: "before", args: []string{"--before", "01-02-2026"}, want: "--before must be YYYY-MM-DD"},
		{name: "type", args: []string{"--type", "voice"}, want: `invalid --type "voice"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--account", "does-not-exist", "media", "retry"}, tc.args...)
			err := execute(args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("execute error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMediaDownloadReadOnlyRequiresOutput(t *testing.T) {
	err := execute([]string{"--read-only", "media", "download", "--chat", "chat@s.whatsapp.net", "--id", "mid"})
	if err == nil || !strings.Contains(err.Error(), "--output is required in read-only mode") {
		t.Fatalf("execute error = %v, want read-only output requirement", err)
	}
}

// `sync --follow` holds the store lock for its entire run, so waiting cannot
// clear it and the caller has to be told about the path that needs no lock.
func TestMediaDownloadLockedStoreNamesTheReadOnlyPath(t *testing.T) {
	storeDir := t.TempDir()
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatalf("lock store: %v", err)
	}
	defer lk.Release()

	err = execute([]string{"--store", storeDir, "media", "download",
		"--chat", "15551234567@s.whatsapp.net", "--id", "mid"})
	if err == nil {
		t.Fatal("media download unexpectedly succeeded against a locked store")
	}
	if !strings.Contains(err.Error(), "store is locked") {
		t.Fatalf("error = %v, want the original lock error preserved", err)
	}
	if !strings.Contains(err.Error(), "--read-only") {
		t.Fatalf("error = %v, want it to name --read-only", err)
	}
}

// The hint belongs to the lock case only: an unrelated failure must not be
// dressed up as one.
func TestMediaDownloadReadOnlyLockHintIsNotAddedToOtherErrors(t *testing.T) {
	err := execute([]string{"--store", t.TempDir(), "media", "download", "--chat", "", "--id", ""})
	if err == nil {
		t.Fatal("expected missing-argument failure")
	}
	if strings.Contains(err.Error(), "--read-only") {
		t.Fatalf("error = %v, want no lock hint on an argument error", err)
	}
}

func TestResolveMediaDownloadMaxSize(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested int64
		want      int64
		wantErr   bool
	}{
		{name: "default", requested: 0, want: wa.MaxMediaDownloadSize},
		{name: "raised", requested: 500 * 1024 * 1024, want: 500 * 1024 * 1024},
		{name: "whatsapp limit", requested: maxMediaDownloadSizeLimit, want: maxMediaDownloadSizeLimit},
		{name: "over whatsapp limit", requested: maxMediaDownloadSizeLimit + 1, wantErr: true},
		{name: "negative", requested: -1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveMediaDownloadMaxSize(tc.requested)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %d", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("resolveMediaDownloadMaxSize(%d) = %d, %v; want %d", tc.requested, got, err, tc.want)
			}
		})
	}
}

func TestMediaDownloadMaxSizeFromMB(t *testing.T) {
	if got, err := mediaDownloadMaxSizeFromMB(200); err != nil || got != 200*1024*1024 {
		t.Fatalf("200 MiB = %d, %v", got, err)
	}
	if got, err := mediaDownloadMaxSizeFromMB(2048); err != nil || got != maxMediaDownloadSizeLimit {
		t.Fatalf("2048 MiB = %d, %v", got, err)
	}
	for _, mb := range []int64{0, -5, 2049, (1 << 44) + 100, 1 << 44, 1<<63 - 1} {
		if _, err := mediaDownloadMaxSizeFromMB(mb); err == nil {
			t.Fatalf("expected error for %d MiB", mb)
		}
	}
}

func TestMediaDownloadCommandExposesMaxSizeFlag(t *testing.T) {
	flag := newMediaDownloadCmd(&rootFlags{}).Flags().Lookup("max-size-mb")
	if flag == nil {
		t.Fatal("missing --max-size-mb flag")
	}
	if flag.DefValue != "100" {
		t.Fatalf("--max-size-mb default = %s, want 100", flag.DefValue)
	}
}

func TestMediaDownloadCommandRejectsInvalidCapBeforeStore(t *testing.T) {
	for _, cap := range []string{"0", "-1", "2049", "17592186044516", "9223372036854775807"} {
		err := execute([]string{"--store", t.TempDir(), "--read-only", "media", "download", "--chat", "chat@s.whatsapp.net", "--id", "mid", "--output", t.TempDir(), "--max-size-mb", cap})
		if err == nil || !strings.Contains(err.Error(), "--max-size-mb") {
			t.Fatalf("cap %s: expected cap validation before store access, got %v", cap, err)
		}
	}
}

func TestDelegatedMediaDownloadRejectsInvalidCap(t *testing.T) {
	for _, cap := range []int64{-1, maxMediaDownloadSizeLimit + 1, 1<<63 - 1} {
		_, err := executeDelegatedSend(context.Background(), nil, sendDelegateRequest{Version: sendDelegateVersion, Kind: mediaDownloadKind, To: "chat@s.whatsapp.net", ID: "mid", MaxSizeBytes: cap})
		if err == nil || !strings.Contains(err.Error(), "max media size") {
			t.Fatalf("cap %d: expected cap validation before download, got %v", cap, err)
		}
	}
}
