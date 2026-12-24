package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

// deleteChatKind is its own delegate kind, so an older follow process rejects
// it as unsupported instead of reading it as some other request.
const deleteChatKind = "delete_chat"

// deleteChatCode is the code a delete that reached WhatsApp answers with,
// beside the refusal codes app.ChatDelete*.
const deleteChatCode = "deleted"

func newChatsDeleteCmd(flags *rootFlags) *cobra.Command {
	var chat, through string
	cmd := &cobra.Command{
		Use:   "delete",
		Short: "Delete a one-to-one chat for you, through a time",
		Long: "Delete a one-to-one chat from WhatsApp on all your devices (not for the other person), " +
			"through the newest stored message at or before --through; messages after it stay. " +
			"Refused when a stored message came or was edited later than --through. The local store keeps the chat.",
		// The rest of an unquoted phone number must not be dropped.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChatsDelete(flags, chat, through)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "JID or phone number of a one-to-one chat (names are not resolved)")
	cmd.Flags().StringVar(&through, "through", "", "RFC 3339 time of the newest message or edit you have read, for example 2026-10-22T09:30:00Z")
	return cmd
}

func runChatsDelete(flags *rootFlags, chat, through string) error {
	jid, err := parseDeleteChatTarget(chat)
	if err != nil {
		return err
	}
	at, err := parseDeleteChatThrough(through)
	if err != nil {
		return err
	}
	if err := flags.requireWritable(); err != nil {
		return err
	}
	// The default account can change before a running sync gets the request.
	flags, err = bindDeleteStore(flags)
	if err != nil {
		return err
	}

	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()

	a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
		resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{Kind: deleteChatKind, To: jid.String(), Through: at.Format(time.RFC3339Nano)})
		if !delegated {
			return err
		}
		if delegateErr != nil {
			return explainDeleteChatDelegateError(delegateErr)
		}
		if resp.Code != deleteChatCode {
			return app.ChatDeleteOutcomeUnknown(errors.New("unexpected reply from the running sync process"))
		}
		return writeChatDeleteResult(flags, resp)
	})
	if a == nil {
		return err
	}
	defer closeApp(a, lk)

	if err := a.EnsureAuthed(ctx); err != nil {
		return err
	}
	// The handler stays for the rest of the command. closeApp ends the
	// connection: it lets an announced backlog finish first, then drains every
	// persistence task before it closes the store.
	if _, err := a.AddChatStatePersistenceHandler(ctx); err != nil {
		return err
	}
	if err := a.Connect(ctx, false, nil); err != nil {
		return err
	}
	deleted, err := a.DeleteChat(ctx, jid, at)
	if err != nil {
		return err
	}
	return writeChatDeleteResult(flags, chatDeletedResponse(deleted))
}

// parseDeleteChatTarget takes a JID or a phone number, never a name: a fuzzy
// match must not pick the chat a delete reaches. It refuses a chat that can
// never be deleted, before the store opens or WhatsApp is asked.
func parseDeleteChatTarget(raw string) (types.JID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return types.JID{}, fmt.Errorf("--chat is required")
	}
	jid, err := wa.ParseUserOrJID(raw)
	if err != nil {
		return types.JID{}, fmt.Errorf("--chat must be a JID or a phone number: %w", err)
	}
	// The SDK's parser drops what follows a second "@".
	if strings.Contains(raw, "@") && (jid.User == "" || jid.String() != raw) {
		return types.JID{}, fmt.Errorf("--chat %q is not an exact JID", raw)
	}
	return app.ChatDeleteTarget(jid)
}

func parseDeleteChatThrough(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, fmt.Errorf("--through is required")
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, fmt.Errorf("--through must be an RFC 3339 time such as 2026-10-22T09:30:00Z: %w", err)
	}
	// No stored message is later than a time still to come, so the check for
	// unseen messages would pass.
	if at.After(time.Now()) {
		return time.Time{}, fmt.Errorf("--through %s is in the future; pass the time of the newest message or edit you have read", at.Format(time.RFC3339))
	}
	return at, nil
}

type delegatedDeleteChatApp interface {
	DeleteChat(context.Context, types.JID, time.Time) (app.ChatDeleted, error)
}

func executeDelegatedDeleteChat(ctx context.Context, a delegatedDeleteChatApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	jid, err := parseDeleteChatTarget(req.To)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	at, err := parseDeleteChatThrough(req.Through)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	deleted, err := a.DeleteChat(ctx, jid, at)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return chatDeletedResponse(deleted), nil
}

func chatDeletedResponse(deleted app.ChatDeleted) sendDelegateResponse {
	resp := sendDelegateResponse{
		OK:             true,
		Code:           deleteChatCode,
		Chat:           deleted.Chat.String(),
		LastMessageID:  deleted.LastMessageID,
		DeletedThrough: deleted.Through.UTC().Format(time.RFC3339),
	}
	if deleted.StoreWarning != nil {
		resp.StoreWarning = deleted.StoreWarning.Error()
	}
	return resp
}

func explainDeleteChatDelegateError(err error) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), deleteChatKind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support chats delete and deleted nothing; restart `wacli sync` after upgrading, then run this again: %w", err)
}

func writeChatDeleteResult(flags *rootFlags, resp sendDelegateResponse) error {
	if resp.StoreWarning != "" {
		fmt.Fprintf(os.Stderr, "warning: WhatsApp accepted the delete of chat %s but updating the local app state failed: %s; do not retry the delete\n", sanitize(resp.Chat), sanitize(resp.StoreWarning))
	}
	if flags.asJSON {
		result := map[string]any{
			"ok":              true,
			"action":          "delete",
			"code":            deleteChatCode,
			"chat":            resp.Chat,
			"deleted_through": resp.DeletedThrough,
		}
		if resp.LastMessageID != "" {
			result["last_message_id"] = resp.LastMessageID
		}
		if resp.StoreWarning != "" {
			result["store_warning"] = resp.StoreWarning
		}
		return out.WriteJSON(os.Stdout, result)
	}
	if resp.LastMessageID == "" {
		fmt.Fprintf(os.Stdout, "delete: %s through %s (no stored message at or before it)\n", sanitize(resp.Chat), sanitize(resp.DeletedThrough))
		return nil
	}
	fmt.Fprintf(os.Stdout, "delete: %s through %s (last message %s)\n", sanitize(resp.Chat), sanitize(resp.DeletedThrough), sanitize(resp.LastMessageID))
	return nil
}
