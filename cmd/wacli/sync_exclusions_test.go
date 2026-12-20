package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestSyncExclusionsFlags(t *testing.T) {
	t.Setenv("WACLI_STORE_DIR", t.TempDir())
	t.Setenv("WACLI_READONLY", "")
	for _, cmd := range []*cobra.Command{newSyncCmd(&rootFlags{}), newHistoryBackfillCmd(&rootFlags{})} {
		args := []string{"--exclude-chat", "111@g.us", "--exclude-chat", "222@g.us", "--exclude-community", "invalid"}
		if cmd.Name() == "backfill" {
			args = append(args, "--chat", "333@g.us")
		}
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		chats, err := cmd.Flags().GetStringArray("exclude-chat")
		if err != nil || len(chats) != 2 {
			t.Fatalf("expected repeated exclusions, got %v (%v)", chats, err)
		}
		if err := cmd.RunE(cmd, nil); err == nil || !strings.Contains(err.Error(), "--exclude-community") {
			t.Fatalf("unexpected validation: %v", err)
		}
	}
}
