package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

func newSendReactCmd(flags *rootFlags) *cobra.Command {
	var to string
	var msgID string
	var emoji string
	var sender string
	postSendWait := postSendRetryReceiptWait

	cmd := &cobra.Command{
		Use:   "react",
		Short: "React to a message",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(to) == "" || strings.TrimSpace(msgID) == "" {
				return fmt.Errorf("--to and --id are required")
			}
			if err := flags.requireWritable(); err != nil {
				return err
			}

			ctx, cancel := withTimeout(context.Background(), flags)
			defer cancel()

			a, lk, err := newApp(ctx, flags, true, false)
			if err != nil {
				resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
					Kind:           "react",
					To:             to,
					ID:             msgID,
					Reaction:       emoji,
					Sender:         sender,
					PostSendWaitMS: durationMillis(postSendWait),
				})
				if delegated {
					if delegateErr != nil {
						return delegateErr
					}
					return writeDelegatedSendOutput(flags, "react", resp)
				}
				return err
			}
			defer closeApp(a, lk)

			if err := a.EnsureAuthed(ctx); err != nil {
				return err
			}
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}

			chat, senderJID, ownershipWarning, err := resolveReactionTarget(ctx, a.DB(), a.WA(), to, sender, msgID)
			if err != nil {
				return err
			}
			warnReactionOwnership(os.Stderr, ownershipWarning)
			chat = warmupRecipient(ctx, a.WA(), chat, os.Stderr)
			if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
				return err
			}
			sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
				return a.WA().SendReaction(ctx, chat, senderJID, types.MessageID(msgID), emoji)
			})
			if err != nil {
				return err
			}

			now := time.Now().UTC()
			storeErr := upsertSentReaction(ctx, a.DB(), a.WA(), chat, sentID, msgID, emoji, now)
			warnSendStoreFailure(os.Stderr, string(sentID), storeErr)

			waitForPostSendRetryReceipts(ctx, postSendWait)

			if flags.asJSON {
				return out.WriteJSON(os.Stdout, addStoreWarning(map[string]any{
					"sent":     true,
					"to":       chat.String(),
					"id":       sentID,
					"target":   msgID,
					"reaction": emoji,
				}, storeErr))
			}
			if emoji == "" {
				fmt.Fprintf(os.Stdout, "Removed reaction from %s (id %s)\n", msgID, sentID)
				return nil
			}
			fmt.Fprintf(os.Stdout, "Reacted %s to %s (id %s)\n", emoji, msgID, sentID)
			return nil
		},
	}

	cmd.Flags().StringVar(&to, "to", "", "recipient phone number (+E164 and formatting ok) or JID")
	cmd.Flags().StringVar(&msgID, "id", "", "target message ID")
	cmd.Flags().StringVar(&emoji, "reaction", "\U0001f44d", "reaction emoji (pass an empty string to remove)")
	cmd.Flags().StringVar(&sender, "sender", "", "message sender JID (required for group messages; in direct chats, defaults to the target's sender in the local store)")
	cmd.Flags().DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after send so retry receipts can be handled (0 disables)")
	return cmd
}

func reactionTarget(to, sender string) (types.JID, types.JID, error) {
	chat, err := wa.ParseUserOrJID(to)
	if err != nil {
		return types.JID{}, types.JID{}, fmt.Errorf("invalid --to: %w", err)
	}
	var senderJID types.JID
	if strings.TrimSpace(sender) != "" {
		senderJID, err = wa.ParseUserOrJID(sender)
		if err != nil {
			return types.JID{}, types.JID{}, fmt.Errorf("invalid --sender: %w", err)
		}
	}
	if chat.Server == types.GroupServer && senderJID.IsEmpty() {
		return types.JID{}, types.JID{}, fmt.Errorf("--sender is required for group reactions")
	}
	return chat, senderJID, nil
}

// resolveReactionTarget parses --to and --sender and, for a direct chat with no --sender, fills in
// the target's sender from the local store. Both the one-shot and the delegated (sync --follow)
// send paths call it.
//
// WhatsApp matches a reaction to its message by chat, ID and whether the message is the reactor's
// own, and whatsmeow treats an empty sender as "own". Reacting to the other person's message
// without --sender therefore points at a message that doesn't exist: the server accepts it, the
// local store records it, and no client shows it. The store keys direct chats by phone number, so
// a LID --to is resolved before the lookup; own messages keep the "own" key; a target the store
// doesn't hold keeps the previous behaviour and returns a warning, which the caller prints; a
// delegated send returns it through IPC so the invoking CLI prints it.
func resolveReactionTarget(ctx context.Context, db reactionMessageGetter, resolver outboundTextResolver, to, sender, msgID string) (types.JID, types.JID, string, error) {
	chat, senderJID, err := reactionTarget(to, sender)
	if err != nil {
		return types.JID{}, types.JID{}, "", err
	}
	senderJID, warning := directReactionSender(ctx, db, resolver, chat, senderJID, msgID)
	return chat, senderJID, warning, nil
}

func directReactionSender(ctx context.Context, db reactionMessageGetter, resolver outboundTextResolver, chat, sender types.JID, msgID string) (types.JID, string) {
	if !sender.IsEmpty() || chat.Server == types.GroupServer || db == nil {
		return sender, ""
	}
	if d, ok := db.(*store.DB); ok && d == nil {
		return sender, ""
	}
	lookup := chat
	if resolver != nil {
		lookup = canonicalOutboundChat(ctx, resolver, chat)
	}
	msg, err := db.GetMessage(lookup.String(), msgID)
	if err != nil {
		return sender, fmt.Sprintf("reaction target %s is not in the local store; reacted to it as your own message (pass --sender for someone else's)", msgID)
	}
	if msg.FromMe {
		return sender, ""
	}
	return chat, ""
}

func warnReactionOwnership(w io.Writer, msg string) {
	if msg == "" {
		return
	}
	fmt.Fprintf(w, "warning: %s\n", out.SanitizeHuman(msg))
}

type reactionMessageGetter interface {
	GetMessage(chatJID, msgID string) (store.Message, error)
}

func upsertSentReaction(ctx context.Context, db *store.DB, resolver outboundTextResolver, chat types.JID, sentID types.MessageID, targetID, emoji string, now time.Time) error {
	if db == nil || chat.IsEmpty() || sentID == "" {
		return nil
	}
	chat = canonicalOutboundChat(ctx, resolver, chat)
	chatName := resolver.ResolveChatName(ctx, chat, "")
	var storeErr error
	if err := db.UpsertChat(chat.String(), chatKindFromJID(chat), chatName, now); err != nil {
		storeErr = fmt.Errorf("chat update: %w", err)
	}
	if err := db.UpsertMessage(store.UpsertMessageParams{
		ChatJID:       chat.String(),
		ChatName:      chatName,
		MsgID:         string(sentID),
		SenderName:    "me",
		Timestamp:     now,
		FromMe:        true,
		DisplayText:   sentReactionDisplayText(db, chat.String(), targetID, emoji),
		ReactionToID:  targetID,
		ReactionEmoji: emoji,
	}); err != nil {
		storeErr = errors.Join(storeErr, fmt.Errorf("message update: %w", err))
	}
	return storeErr
}

func sentReactionDisplayText(db *store.DB, chatJID, targetID, emoji string) string {
	display := "message"
	if db != nil && strings.TrimSpace(chatJID) != "" && strings.TrimSpace(targetID) != "" {
		if msg, err := db.GetMessage(chatJID, targetID); err == nil {
			if text := strings.TrimSpace(messageText(msg)); text != "" {
				display = text
			}
		}
	}
	if strings.TrimSpace(emoji) == "" {
		return fmt.Sprintf("Reacted to %s", display)
	}
	return fmt.Sprintf("Reacted %s to %s", emoji, display)
}
