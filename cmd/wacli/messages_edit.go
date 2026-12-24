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
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func newMessagesEditCmd(flags *rootFlags) *cobra.Command {
	var chat string
	var id string
	var message string
	var mentions []string
	postSendWait := postSendRetryReceiptWait

	cmd := &cobra.Command{
		Use:   "edit",
		Short: "Edit one of your recent sent text messages",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(chat) == "" || strings.TrimSpace(id) == "" || strings.TrimSpace(message) == "" {
				return fmt.Errorf("--chat, --id, and --message are required")
			}
			mentionedJIDs, err := parseMentionedJIDs(mentions)
			if err != nil {
				return err
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
				resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
					Kind:           editDelegateKind(mentionedJIDs),
					To:             chat,
					ID:             id,
					Message:        message,
					Mentions:       mentionedJIDs,
					PostSendWaitMS: durationMillis(postSendWait),
				})
				if delegated {
					if delegateErr != nil {
						return explainEditMentionsDelegateError(delegateErr)
					}
					if flags.asJSON {
						return out.WriteJSON(os.Stdout, map[string]any{
							"edited":  true,
							"to":      resp.To,
							"id":      resp.ID,
							"target":  resp.Target,
							"message": message,
						})
					}
					fmt.Fprintf(os.Stdout, "Edited message %s in %s (id %s)\n", resp.Target, resp.To, resp.ID)
					return nil
				}
				return err
			})
			if a == nil {
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			msg, chatJID, err := loadMessageMutationTarget(ctx, a, chat, id)
			if err != nil {
				return err
			}
			if err := validateMessageCanEdit(msg, time.Now().UTC()); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
				return err
			}
			sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
				return a.WA().EditMessage(ctx, chatJID, types.MessageID(msg.MsgID), message, mentionedJIDs)
			})
			if err != nil {
				return err
			}
			if err := a.DB().UpdateMessageText(msg.ChatJID, msg.MsgID, message); err != nil {
				return fmt.Errorf("store edited message text: %w", err)
			}

			waitForPostSendRetryReceipts(ctx, postSendWait)

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, map[string]any{
					"edited":  true,
					"to":      chatJID.String(),
					"id":      sentID,
					"target":  msg.MsgID,
					"message": message,
				})
			}
			fmt.Fprintf(os.Stdout, "Edited message %s in %s (id %s)\n", msg.MsgID, chatJID.String(), sentID)
			return nil
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "chat JID, phone number, or contact/group/chat name")
	cmd.Flags().StringVar(&id, "id", "", "message ID to edit")
	cmd.Flags().StringVar(&message, "message", "", "new message text")
	cmd.Flags().StringArrayVar(&mentions, "mention", nil, "phone number or user JID to mention in the new text (repeatable; earlier mentions are not kept)")
	cmd.Flags().DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after edit so retry receipts can be handled (0 disables)")
	return cmd
}

// Edits with mentions get their own kind, so a sync process from before
// --mention rejects them instead of sending the edit without the tags.
const editMentionsKind = "edit_mentions"

func editDelegateKind(mentionedJIDs []string) string {
	if len(mentionedJIDs) > 0 {
		return editMentionsKind
	}
	return "edit"
}

func explainEditMentionsDelegateError(err error) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), editMentionsKind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support messages edit --mention and sent nothing; restart `wacli sync` after upgrading, then run this again: %w", err)
}

func validateMessageCanEdit(msg store.Message, now time.Time) error {
	if err := validateMessageCanRevoke(msg); err != nil {
		return err
	}
	if strings.TrimSpace(msg.MediaType) != "" {
		return fmt.Errorf("only text messages can be edited")
	}
	if strings.TrimSpace(msg.Text) == "" && strings.TrimSpace(msg.DisplayText) == "" {
		return fmt.Errorf("only text messages can be edited")
	}
	if !msg.Timestamp.IsZero() && now.Sub(msg.Timestamp) > whatsmeow.EditWindow {
		return fmt.Errorf("message %s is older than WhatsApp's %s edit window", msg.MsgID, whatsmeow.EditWindow)
	}
	return nil
}
