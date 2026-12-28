package wa

import (
	"context"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
)

func (c *Client) sendTrackedMessage(ctx context.Context, cli *whatsmeow.Client, to types.JID, msg *waProto.Message, extras ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	var extra whatsmeow.SendRequestExtra
	if len(extras) > 0 {
		extra = extras[0]
	}
	if extra.ID == "" {
		extra.ID = cli.GenerateMessageID()
	}
	if caller, ok := ctx.Value(sendCallerKey{}).(*sendCaller); ok {
		id := extra.ID
		// whatsmeow edits or deletes a channel message under that message's own ID.
		if to.Server == types.NewsletterServer {
			change := msg.GetProtocolMessage()
			if edit := msg.GetEditedMessage(); edit != nil {
				change = edit.GetMessage().GetProtocolMessage()
			}
			if target := change.GetKey().GetID(); target != "" {
				id = target
			}
		}
		c.sending.Store(id, caller)
		// A later change to the same channel message can own the entry by now.
		defer c.sending.CompareAndDelete(id, caller)
	}
	return sendWithIntent(ctx, to, extra, c.opts.RecordSendIntent, func(extra whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return cli.SendMessage(ctx, to, msg, extra)
	})
}

func sendWithIntent(ctx context.Context, to types.JID, extra whatsmeow.SendRequestExtra, record func(context.Context, types.JID, types.MessageID) error, send func(whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)) (whatsmeow.SendResponse, error) {
	if record != nil && !extra.Peer {
		if err := record(ctx, to, extra.ID); err != nil {
			return whatsmeow.SendResponse{}, err
		}
	}
	return send(extra)
}
