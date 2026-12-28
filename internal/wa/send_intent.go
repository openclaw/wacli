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
	if err := CallerContext(ctx).Err(); err != nil {
		return whatsmeow.SendResponse{}, err
	}
	ctx, start, cancel := untilSendStarts(ctx)
	defer cancel()
	return sendWithIntent(ctx, to, extra, c.opts.RecordSendIntent, func(extra whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		// Channel messages are not encrypted, so nothing else starts them.
		if to.Server == types.NewsletterServer {
			if err := start(); err != nil {
				return whatsmeow.SendResponse{}, err
			}
		}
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
