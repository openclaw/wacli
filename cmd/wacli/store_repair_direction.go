package main

import (
	"context"
	"fmt"
	"os"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
)

func newStoreRepairDirectionCmd(flags *rootFlags) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "repair-direction",
		Short: "Mark other members' revoked or edited group messages incoming again",
		Long: `A group member's own revoke or edit can mark their message as sent by you:
its key is written from the sender's side (fromMe=true), and ingestion copied
that flag onto the stored message (openclaw/wacli#558). This finds group messages marked as
yours whose sender is someone else, checked against both your phone number and
your LID, among messages a revoke or edit touched, and marks them incoming.
Only the direction changes. Local store only; nothing is sent to WhatsApp.
Dry-run by default: the preview opens the store read-only and takes no lock,
so it can run while sync holds the store. Pass --dry-run=false to apply.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !dryRun {
				if err := flags.requireWritable(); err != nil {
					return err
				}
			}
			storeDir, err := resolveStoreDir(flags)
			if err != nil {
				return err
			}
			authed, linkedJID, err := readOnlyAuthStatus(storeDir)
			if err != nil {
				return err
			}
			if !authed {
				return fmt.Errorf("not authenticated; run `wacli auth` first")
			}
			linkedLID, err := readOnlyLinkedLID(storeDir)
			if err != nil {
				return err
			}
			if linkedLID == "" {
				return fmt.Errorf("the account's LID is not known yet, so messages you sent under it cannot be told apart; run `wacli sync` once and retry")
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()
			// The preview opens the store read-only, so it neither migrates the
			// store nor prunes its change journal without holding the lock.
			appFlags := flags
			if dryRun {
				readFlags := *flags
				readFlags.readOnly = true
				appFlags = &readFlags
			}
			a, lk, err := newApp(ctx, appFlags, !dryRun, true)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			found, err := a.DB().FindMisattributedGroupMessages([]string{linkedJID, linkedLID})
			if err != nil {
				return err
			}
			repaired := 0
			if !dryRun {
				if repaired, err = a.DB().RepairMisattributedGroupMessages(found); err != nil {
					return err
				}
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{"dry_run": dryRun, "found": len(found), "repaired": repaired, "rows": found})
			}
			for _, m := range found {
				fmt.Fprintf(os.Stdout, "%s  %s  %s\n", m.ChatJID, sanitize(m.MsgID), m.SenderJID)
			}
			if dryRun {
				fmt.Fprintf(os.Stderr, "Would mark %d message(s) incoming. Re-run with --dry-run=false to apply.\n", len(found))
			} else {
				fmt.Fprintf(os.Stderr, "Marked %d message(s) incoming.\n", repaired)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", true, "only list what would change (use --dry-run=false to apply)")
	return cmd
}
