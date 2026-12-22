package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func isSecretEdit(msg *waE2E.Message) bool {
	return msg != nil &&
		msg.GetSecretEncryptedMessage().GetSecretEncType() == waE2E.SecretEncryptedMessage_MESSAGE_EDIT
}

func (a *App) sameCanonicalIdentity(ctx context.Context, left, right types.JID) bool {
	left = a.canonicalStoreJID(ctx, left).ToNonAD()
	right = a.canonicalStoreJID(ctx, right).ToNonAD()
	return !left.IsEmpty() && left == right
}

func (a *App) secretEditSenderMatches(ctx context.Context, evt *events.Message, target *waCommon.MessageKey) bool {
	if evt.Info.Sender.IsEmpty() {
		return false
	}
	// whatsmeow treats target.FromMe as "same sender as the envelope",
	// not necessarily as the locally linked account. Decryption has already
	// required a matching sender (or LID/PN alias) in the SDK secret store.
	if target.GetFromMe() {
		return true
	}

	originalSenderRaw := target.GetParticipant()
	if evt.Info.Chat.Server == types.DefaultUserServer || evt.Info.Chat.Server == types.HiddenUserServer {
		originalSenderRaw = target.GetRemoteJID()
	}
	originalSender, err := types.ParseJID(strings.TrimSpace(originalSenderRaw))
	if err != nil || originalSender.IsEmpty() {
		return false
	}

	return a.sameCanonicalIdentity(ctx, evt.Info.Sender, originalSender)
}

func (a *App) messageKeyChatMatches(ctx context.Context, chat types.JID, fromMe bool, target *waCommon.MessageKey) bool {
	targetChatRaw := strings.TrimSpace(target.GetRemoteJID())
	if targetChatRaw == "" {
		return true
	}
	targetChat, err := types.ParseJID(targetChatRaw)
	if err != nil || targetChat.IsEmpty() {
		return false
	}
	if a.sameCanonicalIdentity(ctx, chat, targetChat) {
		return true
	}
	// A sender writes its own message's key from its side of a 1:1 chat, so an
	// incoming message's fromMe key names this account rather than the sender.
	if fromMe || !target.GetFromMe() ||
		(chat.Server != types.DefaultUserServer && chat.Server != types.HiddenUserServer) {
		return false
	}
	for _, own := range a.linkedIdentities() {
		if a.sameCanonicalIdentity(ctx, own, targetChat) {
			return true
		}
	}
	return false
}

func normalizedSecretEditTarget(evt *events.Message, targetID string) *waCommon.MessageKey {
	chat := evt.Info.Chat.ToNonAD().String()
	fromMe := evt.Info.IsFromMe
	target := &waCommon.MessageKey{
		ID:        &targetID,
		RemoteJID: &chat,
		FromMe:    &fromMe,
	}
	if evt.Info.Chat.Server != types.DefaultUserServer && evt.Info.Chat.Server != types.HiddenUserServer {
		participant := evt.Info.Sender.ToNonAD().String()
		target.Participant = &participant
	}
	return target
}

func containsNestedProtocolMutation(msg *waE2E.Message) bool {
	if msg == nil {
		return false
	}
	if msg.GetProtocolMessage() != nil {
		return true
	}
	return containsNestedProtocolMutation(msg.GetAssociatedChildMessage().GetMessage()) ||
		containsNestedProtocolMutation(msg.GetGroupStatusMentionMessage().GetMessage()) ||
		containsNestedProtocolMutation(msg.GetDeviceSentMessage().GetMessage()) ||
		containsNestedProtocolMutation(msg.GetEditedMessage().GetMessage()) ||
		containsNestedProtocolMutation(msg.GetCommentMessage().GetMessage())
}

// A nil message denotes a rejected edit. The status tells the caller whether to confirm it.
func (a *App) decryptSecretEdit(ctx context.Context, evt *events.Message) (*events.Message, bool) {
	if evt == nil || !isSecretEdit(evt.Message) {
		return evt, true
	}
	messageID := evt.Info.ID
	secret := evt.Message.GetSecretEncryptedMessage()
	target := secret.GetTargetMessageKey()
	if strings.TrimSpace(target.GetID()) == "" {
		a.emitWarning(
			"encrypted_edit_invalid_target",
			fmt.Sprintf("warning: encrypted edit %s has no target message ID", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	decrypted, err := a.wa.DecryptSecretEncryptedMessage(ctx, evt)
	if err != nil {
		a.emitWarning(
			"encrypted_edit_decrypt_failed",
			fmt.Sprintf("warning: failed to decrypt message edit %s: %v", messageID, err),
			map[string]any{"message_id": messageID, "error": err.Error()},
		)
		if errors.Is(err, whatsmeow.ErrOriginalMessageSecretNotFound) {
			chat := canonicalJIDString(a.canonicalStoreJID(ctx, evt.Info.Chat))
			retry, saveErr := a.messageDB(ctx).DeferEncryptedEdit(chat, messageID)
			if saveErr != nil {
				a.emitStoreFailed(messageID, chat, saveErr)
			}
			return nil, saveErr == nil && !retry
		}
		return nil, !secretLookupFailed(err)
	}
	protocol := decrypted.GetProtocolMessage()
	if protocol.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || protocol.GetEditedMessage() == nil {
		a.emitWarning(
			"encrypted_edit_invalid_payload",
			fmt.Sprintf("warning: encrypted edit %s decrypted to an unexpected payload", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	if decryptedTarget := strings.TrimSpace(protocol.GetKey().GetID()); decryptedTarget != "" && decryptedTarget != target.GetID() {
		a.emitWarning(
			"encrypted_edit_target_mismatch",
			fmt.Sprintf("warning: encrypted edit %s target does not match decrypted payload", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	if !a.messageKeyChatMatches(ctx, evt.Info.Chat, evt.Info.IsFromMe, target) {
		a.emitWarning(
			"encrypted_edit_chat_mismatch",
			fmt.Sprintf("warning: encrypted edit %s target chat does not match the authenticated chat", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	if !a.secretEditSenderMatches(ctx, evt, target) {
		a.emitWarning(
			"encrypted_edit_sender_mismatch",
			fmt.Sprintf("warning: encrypted edit %s sender does not own the target message", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	if containsNestedProtocolMutation(protocol.GetEditedMessage()) {
		a.emitWarning(
			"encrypted_edit_nested_mutation",
			fmt.Sprintf("warning: encrypted edit %s contains a nested protocol mutation", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	protocol.Key = normalizedSecretEditTarget(evt, target.GetID())
	parsed := wa.ParseLiveMessage(&events.Message{Info: evt.Info, Message: decrypted})
	if !parsed.HasContent() {
		payload := parsed.UnhandledPayload
		if payload == "" {
			payload = "empty message"
		}
		a.emitWarning(
			"encrypted_edit_unhandled_payload",
			fmt.Sprintf("warning: encrypted edit %s contains unsupported payload %s", messageID, payload),
			map[string]any{"message_id": messageID, "payload": payload},
		)
		return nil, true
	}
	parsedSender, err := types.ParseJID(strings.TrimSpace(parsed.SenderJID))
	if err != nil || !parsed.Edited || parsed.Revoked || parsed.ID != target.GetID() || parsed.FromMe != evt.Info.IsFromMe ||
		!a.sameCanonicalIdentity(ctx, evt.Info.Chat, parsed.Chat) ||
		!a.sameCanonicalIdentity(ctx, evt.Info.Sender, parsedSender) {
		a.emitWarning(
			"encrypted_edit_final_target_mismatch",
			fmt.Sprintf("warning: encrypted edit %s changed identity while parsing", messageID),
			map[string]any{"message_id": messageID},
		)
		return nil, true
	}
	return &events.Message{Info: evt.Info, Message: decrypted}, true
}
