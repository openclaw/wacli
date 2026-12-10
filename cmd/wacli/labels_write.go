package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

const (
	labelEditKind = "label_edit"
	labelChatKind = "label_chat"
)

// labelWriteResult is the JSON output of a label write. A running sync
// process returns the same shape when it writes on the caller's behalf.
type labelWriteResult struct {
	Action string      `json:"action"`
	Chat   string      `json:"chat,omitempty"`
	Label  store.Label `json:"label"`
}

type labelWriteApp interface {
	recipientResolverApp
	LabelChat(context.Context, types.JID, string, bool) (store.Label, error)
	EditLabel(context.Context, app.LabelEdit) (store.Label, error)
}

func newLabelsCreateCmd(flags *rootFlags) *cobra.Command {
	var name string
	var color int32
	cmd := &cobra.Command{
		Use:   "create --name NAME",
		Short: "Create a label on your WhatsApp account",
		Long: "Creates a label (a List) that syncs to your phone and linked devices. " +
			"The new ID is one past the highest label ID wacli has observed, so run sync until `labels list` shows your labels first.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			req := sendDelegateRequest{Kind: labelEditKind, LabelAction: "create", LabelName: &name}
			if cmd.Flags().Changed("color") {
				req.LabelColor = &color
			}
			return runLabelWrite(flags, req)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "label name")
	cmd.Flags().Int32Var(&color, "color", 0, "label color index, 0-19 as in the WhatsApp apps")
	return cmd
}

func newLabelsEditCmd(flags *rootFlags) *cobra.Command {
	var id, name string
	var color int32
	cmd := &cobra.Command{
		Use:   "edit --id ID [--name NAME] [--color N]",
		Short: "Rename or recolor a label",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			req := sendDelegateRequest{Kind: labelEditKind, LabelAction: "edit", LabelID: id}
			if cmd.Flags().Changed("name") {
				req.LabelName = &name
			}
			if cmd.Flags().Changed("color") {
				req.LabelColor = &color
			}
			return runLabelWrite(flags, req)
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "exact label ID from labels list")
	cmd.Flags().StringVar(&name, "name", "", "new label name")
	cmd.Flags().Int32Var(&color, "color", 0, "new label color index, 0-19")
	return cmd
}

func newLabelsDeleteCmd(flags *rootFlags) *cobra.Command {
	var id string
	cmd := &cobra.Command{
		Use:   "delete --id ID",
		Short: "Delete a label from your WhatsApp account",
		Long:  "Deletes the label on your phone and linked devices. Chats keep their messages; they only lose the label.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLabelWrite(flags, sendDelegateRequest{Kind: labelEditKind, LabelAction: "delete", LabelID: id})
		},
	}
	cmd.Flags().StringVar(&id, "id", "", "exact label ID from labels list")
	return cmd
}

func newChatsLabelCmd(flags *rootFlags, labeled bool) *cobra.Command {
	use, short := "label", "Add a label to a chat"
	if !labeled {
		use, short = "unlabel", "Remove a label from a chat"
	}
	var chat, label string
	var pick int
	cmd := &cobra.Command{
		Use:   use + " --chat CHAT --label ID_OR_NAME",
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLabelWrite(flags, sendDelegateRequest{Kind: labelChatKind, LabelAction: use, To: chat, Pick: pick, LabelRef: label})
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "chat name, phone number, or JID")
	cmd.Flags().IntVar(&pick, "pick", 0, "choose match N when --chat is ambiguous")
	cmd.Flags().StringVar(&label, "label", "", "label ID, or its exact name (case-insensitive)")
	return cmd
}

// validateLabelWrite rejects malformed requests before any lock or network
// work. The delegated path runs it again for older or hand-written clients.
func validateLabelWrite(req sendDelegateRequest) error {
	switch req.Kind {
	case labelChatKind:
		if req.LabelAction != "label" && req.LabelAction != "unlabel" {
			return fmt.Errorf("unsupported label chat action %q", req.LabelAction)
		}
		if strings.TrimSpace(req.To) == "" {
			return fmt.Errorf("--chat is required")
		}
		if strings.TrimSpace(req.LabelRef) == "" {
			return fmt.Errorf("--label is required")
		}
	case labelEditKind:
		switch req.LabelAction {
		case "create":
			if req.LabelID != "" {
				return fmt.Errorf("a new label gets its ID from wacli; --id is not accepted")
			}
			if req.LabelName == nil || strings.TrimSpace(*req.LabelName) == "" {
				return fmt.Errorf("--name is required")
			}
		case "edit":
			if strings.TrimSpace(req.LabelID) == "" {
				return fmt.Errorf("--id is required")
			}
			if req.LabelName == nil && req.LabelColor == nil {
				return fmt.Errorf("pass --name, --color or both")
			}
		case "delete":
			if strings.TrimSpace(req.LabelID) == "" {
				return fmt.Errorf("--id is required")
			}
		default:
			return fmt.Errorf("unsupported label action %q", req.LabelAction)
		}
	default:
		return fmt.Errorf("unsupported label write kind %q", req.Kind)
	}
	return nil
}

func executeLabelWrite(ctx context.Context, a labelWriteApp, req sendDelegateRequest) (labelWriteResult, error) {
	if err := validateLabelWrite(req); err != nil {
		return labelWriteResult{}, err
	}
	if req.Kind == labelChatKind {
		jid, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
		if err != nil {
			return labelWriteResult{}, err
		}
		label, err := a.LabelChat(ctx, jid, req.LabelRef, req.LabelAction == "label")
		if err != nil {
			return labelWriteResult{}, err
		}
		return labelWriteResult{Action: req.LabelAction, Chat: jid.String(), Label: label}, nil
	}
	label, err := a.EditLabel(ctx, app.LabelEdit{ID: strings.TrimSpace(req.LabelID), Name: req.LabelName, Color: req.LabelColor, Delete: req.LabelAction == "delete"})
	if err != nil {
		return labelWriteResult{}, err
	}
	return labelWriteResult{Action: req.LabelAction, Label: label}, nil
}

func executeDelegatedLabelWrite(ctx context.Context, a labelWriteApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	result, err := executeLabelWrite(ctx, a, req)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, LabelWrite: &result}, nil
}

func explainLabelDelegateError(err error, kind string) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), kind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support label changes; restart `wacli sync` after upgrading, then run this again: %w", err)
}

func runLabelWrite(flags *rootFlags, req sendDelegateRequest) error {
	if err := validateLabelWrite(req); err != nil {
		return err
	}
	if err := flags.requireWritable(); err != nil {
		return err
	}
	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()

	a, lk, err := newApp(ctx, flags, true, false)
	if err != nil {
		// A same-store `sync --follow` owns the lock and the connected
		// session; it writes on our behalf like the `chats` state commands.
		resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, req)
		if delegated {
			if delegateErr != nil {
				return explainLabelDelegateError(delegateErr, req.Kind)
			}
			if resp.LabelWrite == nil {
				return fmt.Errorf("the running sync process did not report the label change; restart `wacli sync` after upgrading")
			}
			return writeLabelWriteResult(flags, *resp.LabelWrite)
		}
		return err
	}
	defer closeApp(a, lk)

	if err := a.EnsureAuthed(ctx); err != nil {
		return err
	}
	removePersistenceHandler, err := a.AddChatStatePersistenceHandler(ctx)
	if err != nil {
		return err
	}
	defer func() {
		// Keep the handler active until the socket is closed, then let App.Close
		// drain every persistence task before it closes the local database.
		a.WA().Disconnect()
		removePersistenceHandler()
	}()
	if err := a.Connect(ctx, false, nil); err != nil {
		return err
	}
	result, err := executeLabelWrite(ctx, a, req)
	if err != nil {
		return err
	}
	return writeLabelWriteResult(flags, result)
}

func writeLabelWriteResult(flags *rootFlags, r labelWriteResult) error {
	if flags.asJSON {
		result := map[string]any{"ok": true, "action": r.Action, "label": r.Label}
		if r.Chat != "" {
			result["chat"] = r.Chat
		}
		return out.WriteJSON(os.Stdout, result)
	}
	if r.Chat != "" {
		fmt.Fprintf(os.Stdout, "%s: %s %s (%s)\n", r.Action, r.Chat, r.Label.ID, r.Label.Name)
		return nil
	}
	fmt.Fprintf(os.Stdout, "%s: label %s (%s)\n", r.Action, r.Label.ID, r.Label.Name)
	return nil
}
