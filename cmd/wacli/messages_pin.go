package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// pinMessageKind is its own delegate kind, so a sync process from before
// `messages pin` rejects it instead of sending something else.
const pinMessageKind = "pin_message"

// WhatsApp offers these pin durations; the phone shows nothing for others.
var pinDurations = map[string]time.Duration{
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

func newMessagesPinCmd(flags *rootFlags) *cobra.Command {
	var chat, id, duration string
	var unpin bool
	postSendWait := postSendRetryReceiptWait

	cmd := &cobra.Command{
		Use:   "pin",
		Short: "Pin or unpin a message in a chat for everyone",
		Long: "Pin or unpin a stored message in a chat for everyone in it, as WhatsApp's \"Pin\" does.\n" +
			"In a group whose settings let only admins edit group info, only an admin can pin.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(chat) == "" || strings.TrimSpace(id) == "" {
				return fmt.Errorf("--chat and --id are required")
			}
			seconds, err := pinSeconds(duration, unpin)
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
					Kind:           pinMessageKind,
					To:             chat,
					ID:             id,
					PinSeconds:     seconds,
					Unpin:          unpin,
					PostSendWaitMS: durationMillis(postSendWait),
				})
				if delegated {
					if delegateErr != nil {
						return explainPinDelegateError(delegateErr)
					}
					return writePinOutput(flags, resp.To, resp.ID, resp.Target, unpin, seconds)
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
			if err := a.Connect(ctx, false, nil); err != nil {
				return err
			}
			resp, err := executePinMessage(ctx, a, chat, id, unpin, seconds)
			if err != nil {
				return err
			}
			waitForPostSendRetryReceipts(ctx, postSendWait)
			return writePinOutput(flags, resp.To, resp.ID, resp.Target, unpin, seconds)
		},
	}
	cmd.Flags().StringVar(&chat, "chat", "", "chat JID, phone number, or contact/group/chat name")
	cmd.Flags().StringVar(&id, "id", "", "message ID to pin")
	cmd.Flags().StringVar(&duration, "for", "7d", "how long the pin lasts: 24h, 7d or 30d")
	cmd.Flags().BoolVar(&unpin, "unpin", false, "unpin the message instead")
	cmd.Flags().DurationVar(&postSendWait, "post-send-wait", postSendRetryReceiptWait, "keep the connection alive after the pin so retry receipts can be handled (0 disables)")
	return cmd
}

func pinSeconds(duration string, unpin bool) (uint32, error) {
	if unpin {
		return 0, nil
	}
	d, ok := pinDurations[strings.TrimSpace(duration)]
	if !ok {
		return 0, fmt.Errorf("--for must be 24h, 7d or 30d")
	}
	return uint32(d / time.Second), nil
}

func validPinDuration(unpin bool, seconds uint32) bool {
	if unpin {
		return seconds == 0
	}
	for _, duration := range pinDurations {
		if uint32(duration/time.Second) == seconds {
			return true
		}
	}
	return false
}

func executeDelegatedPin(ctx context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	if !validPinDuration(req.Unpin, req.PinSeconds) {
		return sendDelegateResponse{}, fmt.Errorf("invalid pin duration")
	}
	resp, err := executePinMessage(ctx, a, req.To, req.ID, req.Unpin, req.PinSeconds)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	return resp, nil
}

func executePinMessage(ctx context.Context, a *app.App, chat, id string, unpin bool, seconds uint32) (sendDelegateResponse, error) {
	msg, chatJID, err := loadMessageMutationTarget(ctx, a, chat, id)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if msg.Revoked || msg.DeletedForMe || msg.DeletedAt != nil || msg.PayloadPurgedAt != nil {
		return sendDelegateResponse{}, fmt.Errorf("message %s is deleted", msg.MsgID)
	}
	switch chatJID.Server {
	case types.DefaultUserServer, types.HiddenUserServer, types.GroupServer:
	default:
		return sendDelegateResponse{}, fmt.Errorf("message pinning requires a direct or group chat")
	}
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	pin, err := buildPinMessage(msg, chatJID, unpin, seconds, time.Now())
	if err != nil {
		return sendDelegateResponse{}, err
	}
	sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
		return a.WA().SendProtoMessage(ctx, chatJID, pin)
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, Sent: true, To: chatJID.String(), ID: string(sentID), Target: msg.MsgID}, nil
}

// buildPinMessage is the PinInChatMessage WhatsApp's own apps send. The key
// names the pinned message's author the way a reaction's key does, and the
// pin's lifetime rides in messageAddOnDurationInSecs.
func buildPinMessage(msg store.Message, chat types.JID, unpin bool, seconds uint32, now time.Time) (*waE2E.Message, error) {
	key := &waCommon.MessageKey{
		RemoteJID: proto.String(chat.String()),
		FromMe:    proto.Bool(msg.FromMe),
		ID:        proto.String(msg.MsgID),
	}
	if !msg.FromMe && chat.Server == types.GroupServer {
		sender, err := types.ParseJID(msg.SenderJID)
		if err != nil || sender.User == "" || (sender.Server != types.DefaultUserServer && sender.Server != types.HiddenUserServer) {
			return nil, fmt.Errorf("group message %s has no usable sender", msg.MsgID)
		}
		key.Participant = proto.String(sender.ToNonAD().String())
	}
	pinType := waE2E.PinInChatMessage_PIN_FOR_ALL
	if unpin {
		pinType = waE2E.PinInChatMessage_UNPIN_FOR_ALL
	}
	out := &waE2E.Message{
		PinInChatMessage: &waE2E.PinInChatMessage{
			Key:               key,
			Type:              pinType.Enum(),
			SenderTimestampMS: proto.Int64(now.UnixMilli()),
		},
	}
	if !unpin {
		out.MessageContextInfo = &waE2E.MessageContextInfo{MessageAddOnDurationInSecs: proto.Uint32(seconds)}
	}
	return out, nil
}

func explainPinDelegateError(err error) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), pinMessageKind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support messages pin and sent nothing; restart `wacli sync` after upgrading, then run this again: %w", err)
}

func writePinOutput(flags *rootFlags, to, sentID, target string, unpin bool, seconds uint32) error {
	if flags.asJSON {
		res := map[string]any{"pinned": !unpin, "to": to, "id": sentID, "target": target}
		if !unpin {
			res["duration_seconds"] = seconds
		}
		return out.WriteJSON(os.Stdout, res)
	}
	verb := "Pinned"
	if unpin {
		verb = "Unpinned"
	}
	fmt.Fprintf(os.Stdout, "%s message %s in %s (id %s)\n", verb, target, to, sentID)
	return nil
}
