package app

import (
	"context"
	"errors"
	"strings"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func (a *App) decryptComment(ctx context.Context, pm *wa.ParsedMessage, evt *events.Message) bool {
	target := evt.Message.GetEncCommentMessage().GetTargetMessageKey()
	if pm.Chat.Server != types.GroupServer || strings.TrimSpace(target.GetID()) == "" || (target.GetRemoteJID() != "" && target.GetRemoteJID() != pm.Chat.String()) {
		pm.UnhandledPayload = "encCommentMessage:invalid_target"
		return true
	}
	// The SDK requires the standard 96-bit GCM nonce.
	const nonceBytes = 12
	if len(evt.Message.GetEncCommentMessage().GetEncIV()) != nonceBytes {
		pm.UnhandledPayload = "encCommentMessage:invalid_nonce"
		return true
	}
	content, err := a.wa.DecryptComment(ctx, evt)
	if err != nil {
		pm.UnhandledPayload = "encCommentMessage:decrypt_failed"
		if errors.Is(err, whatsmeow.ErrOriginalMessageSecretNotFound) {
			pm.UnhandledPayload = "encCommentMessage:missing_secret"
			chat := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
			_, lookupErr := a.messageDB(ctx).GetMessage(chat, pm.ID)
			return lookupErr == nil
		}
		return !secretLookupFailed(err)
	}
	// A comment may supply content, never a mutation or a replacement identity.
	inner := (&events.Message{RawMessage: content}).UnwrapRaw()
	if inner.Message == nil || inner.IsEdit || containsNestedProtocolMutation(inner.Message) {
		pm.UnhandledPayload = "encCommentMessage:invalid_content"
		return true
	}
	decoded := wa.ParseLiveMessage(&events.Message{Info: evt.Info, Message: &waE2E.Message{
		CommentMessage: &waE2E.CommentMessage{TargetMessageKey: target, Message: inner.Message},
	}})
	if decoded.Chat != pm.Chat || decoded.ID != pm.ID || decoded.Edited || decoded.Revoked || !decoded.HasContent() {
		pm.UnhandledPayload = "encCommentMessage:invalid_content"
		return true
	}
	decoded.SenderJID, decoded.FromMe = pm.SenderJID, pm.FromMe
	decoded.StarredKnown, decoded.Starred = pm.StarredKnown, pm.Starred
	decoded.SentByAI = pm.SentByAI
	*pm = decoded
	return true
}
