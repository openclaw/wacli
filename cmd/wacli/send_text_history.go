package main

import (
	"context"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/linkpreview"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
)

// sendTextWithHistory is shared by direct and socket-delegated sends. Persist
// only after acceptance, using the actual native context from the final attempt.
// A local save failure remains a warning and must never retry an accepted send.
func sendTextWithHistory(ctx context.Context, a sendApp, reconnect func(context.Context) error, to types.JID, text, replyTo, replyToSender string, preview *linkpreview.Preview, mentions []string, ephemeral textEphemeralOptions, options textSendOptions) (types.MessageID, error, error) {
	var replyContext *waProto.ContextInfo
	options.replyContext = &replyContext
	historyTo := to
	id, err := runSendOperation(ctx, reconnect, func(ctx context.Context) (types.MessageID, error) {
		replyContext = nil
		if options.replyToChat != "" {
			historyTo = privateReplyHistoryChat(ctx, a.WA(), a.DB(), to)
			ctx = app.WithPrivateReplyChat(ctx, historyTo)
		}
		return sendTextMessage(ctx, a, to, text, replyTo, replyToSender, preview, mentions, ephemeral, options)
	})
	if err != nil {
		return "", nil, err
	}
	storeErr := persistOutboundTextWith(ctx, a.DB(), a.WA(), historyTo, string(id), text, time.Now().UTC(), replyContext)
	return id, storeErr, nil
}
