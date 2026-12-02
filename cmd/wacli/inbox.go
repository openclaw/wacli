package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
)

type inboxChat struct {
	JID           string          `json:"jid"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	UnreadCount   int             `json:"unread_count"`
	LastMessageTS time.Time       `json:"last_message_ts"`
	Messages      []store.Message `json:"messages"`
}

type inboxResult struct {
	Account string              `json:"account,omitempty"`
	Chats   []inboxChat         `json:"chats"`
	HasMore bool                `json:"has_more"`
	Source  store.ArchiveSource `json:"source"`
}

func newInboxCmd(flags *rootFlags) *cobra.Command {
	var (
		limit           int
		perChat         int
		includeMuted    bool
		includeArchived bool
	)
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Unread chats with their latest unread messages, in one call",
		Long: "Lists unread chats (newest first) with up to --per-chat of their latest messages, oldest\n" +
			"first within each chat. Reads only the local mirror; nothing is marked read. Muted and\n" +
			"archived chats are left out unless asked. Pair with --json --compact for agents.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()
			if limit <= 0 || perChat <= 0 {
				return fmt.Errorf("--limit and --per-chat must be positive")
			}
			a, lk, err := newApp(ctx, flags, false, false)
			if err != nil {
				return err
			}
			defer closeApp(a, lk)

			unread := true
			filter := store.ChatListFilter{Limit: limit + 1, Unread: &unread}
			if !includeMuted {
				no := false
				filter.Muted = &no
			}
			if !includeArchived {
				no := false
				filter.Archived = &no
			}
			chats, err := a.DB().ListChatsFiltered(filter)
			if err != nil {
				return err
			}
			res := inboxResult{Account: flags.account, Chats: []inboxChat{}}
			if len(chats) > limit {
				res.HasMore = true
				chats = chats[:limit]
			}
			for _, c := range chats {
				n := c.UnreadCount
				if n <= 0 || n > perChat {
					n = perChat
				}
				page, err := readListMessagePage(ctx, a, "list", store.ListMessagesParams{ChatJIDs: []string{c.JID}, Limit: n}, "")
				if err != nil {
					return err
				}
				if res.Source.LastSyncAt == nil {
					res.Source = page.Source
				}
				msgs := append([]store.Message(nil), page.Messages...)
				sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Timestamp.Before(msgs[j].Timestamp) })
				res.Chats = append(res.Chats, inboxChat{JID: c.JID, Name: c.Name, Kind: c.Kind, UnreadCount: c.UnreadCount, LastMessageTS: c.LastMessageTS, Messages: msgs})
			}
			if flags.asJSON {
				return out.WriteJSON(os.Stdout, res)
			}
			return writeInbox(res)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "max unread chats")
	cmd.Flags().IntVar(&perChat, "per-chat", 5, "max latest messages per chat")
	cmd.Flags().BoolVar(&includeMuted, "include-muted", false, "also list muted chats")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "also list archived chats")
	return cmd
}

func writeInbox(res inboxResult) error {
	if len(res.Chats) == 0 {
		_, err := fmt.Fprintln(os.Stdout, "No unread chats.")
		return err
	}
	var b strings.Builder
	for _, c := range res.Chats {
		name := c.Name
		if name == "" {
			name = c.JID
		}
		fmt.Fprintf(&b, "== %s (%d unread) %s\n", name, c.UnreadCount, c.JID)
		for _, m := range c.Messages {
			who := m.SenderName
			if m.FromMe {
				who = "me"
			} else if who == "" {
				who = m.SenderJID
			}
			text := m.Text
			if text == "" {
				text = m.DisplayText
			}
			fmt.Fprintf(&b, "  %s  %s: %s\n", m.Timestamp.Local().Format("01-02 15:04"), who, clipText(strings.ReplaceAll(text, "\n", " "), 200))
		}
	}
	if res.HasMore {
		b.WriteString("More unread chats: raise --limit.\n")
	}
	_, err := fmt.Fprint(os.Stdout, out.SanitizeHuman(b.String()))
	return err
}
