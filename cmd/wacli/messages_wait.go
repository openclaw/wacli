package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
	"os"
	"time"
)

var errMessageWaitTimeout = errors.New("message wait timed out")

func commandExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, errMessageWaitTimeout) {
		return 3
	}
	return 1
}

func waitForMessage(ctx context.Context, db *store.DB, chats []string, after string, excludeLocal bool) (store.MessageArrival, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var result store.MessageArrival
	for {
		var err error
		result, err = db.NextMessageArrival(chats, after, excludeLocal)
		if err != nil || result.Message != nil {
			return result, err
		}
		after = result.NextCheckpoint
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return result, errMessageWaitTimeout
			}
			return result, ctx.Err()
		case <-ticker.C:
		}
	}
}

func newMessagesWaitCmd(flags *rootFlags) *cobra.Command {
	var chats []string
	var after string
	var excludeLocal bool
	cmd := &cobra.Command{Use: "wait", Short: "Wait offline for the next newly stored message in chosen chats", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if len(chats) == 0 {
			return fmt.Errorf("at least one --chat is required")
		}
		signalCtx, stop := signalContextWithEvents(out.NewEventWriter(os.Stderr, flags.events))
		defer stop()
		ctx, cancel := withTimeout(signalCtx, flags)
		defer cancel()
		a, lk, err := newApp(ctx, flags, false, false)
		if err != nil {
			return err
		}
		defer closeApp(a, lk)
		for i, chat := range chats {
			chats[i], err = localMessageIdentifier(a.DB(), chat, true)
			if err != nil {
				return err
			}
		}
		result, err := waitForMessage(ctx, a.DB(), chats, after, excludeLocal)
		if err != nil && !errors.Is(err, errMessageWaitTimeout) {
			return err
		}
		if flags.asJSON {
			if writeErr := out.WriteJSON(os.Stdout, result); writeErr != nil {
				return writeErr
			}
		} else {
			if result.Message != nil {
				if writeErr := writeMessagesList(os.Stdout, []store.Message{*result.Message}, true); writeErr != nil {
					return writeErr
				}
			}
			fmt.Fprintf(os.Stderr, "Checkpoint: %s\n", result.NextCheckpoint)
		}
		return err
	}}
	cmd.Flags().StringSliceVar(&chats, "chat", nil, "exact chat JID (repeatable)")
	cmd.Flags().StringVar(&after, "after", "", "message wait checkpoint (default: start now)")
	cmd.Flags().BoolVar(&excludeLocal, "exclude-local-sends", false, "skip messages sent by this installation")
	return cmd
}
