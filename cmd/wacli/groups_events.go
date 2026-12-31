package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
)

func newGroupsEventsCmd(flags *rootFlags) *cobra.Command {
	var group string
	var since string
	var limit int
	cmd := &cobra.Command{
		Use:   "events",
		Short: "List observed participant joins, leaves, and admin changes (local)",
		Long: `List the participant changes that wacli observed for a group: joins, leaves,
promotions to admin, and demotions, with who made the change, WhatsApp's event
time, and when this store recorded it.

This command reads the local database and does not connect to WhatsApp. It
lists only changes that a connected wacli received, live or replayed after a
reconnect; older changes are not backfilled. It never changes the participant
list shown by groups participants list.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(group) == "" {
				return fmt.Errorf("--jid is required")
			}
			gjid, err := parseGroupJID(group)
			if err != nil {
				return err
			}
			if limit < 0 {
				return fmt.Errorf("--limit must be zero or positive")
			}
			filter := store.GroupParticipantEventFilter{GroupJID: gjid.String(), Limit: limit}
			if strings.TrimSpace(since) != "" {
				t, err := parseTime(since)
				if err != nil {
					return fmt.Errorf("--since: %w", err)
				}
				filter.Since = t
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()
			a, lk, err := newApp(ctx, flags, false, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			events, err := a.DB().ListGroupParticipantEvents(filter)
			if err != nil {
				return err
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, events)
			}
			w := newTableWriter(os.Stdout)
			fmt.Fprintln(w, "EVENT TIME\tACTION\tPARTICIPANT\tBY\tREASON\tOBSERVED")
			for _, ev := range events {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
					ev.EventAt.Local().Format(time.DateTime), ev.Action, ev.ParticipantJID,
					dashIfEmpty(ev.ActorJID), dashIfEmpty(sanitize(ev.Reason)), ev.ObservedAt.Local().Format(time.DateTime))
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&group, "jid", "", "group JID (…@g.us)")
	cmd.Flags().StringVar(&since, "since", "", "only events at or after this event time (RFC3339 or YYYY-MM-DD)")
	cmd.Flags().IntVar(&limit, "limit", 100, "maximum events to show, newest first (0 for all)")
	return cmd
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
