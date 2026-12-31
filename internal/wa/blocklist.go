package wa

import (
	"context"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// UpdateBlocklist blocks (block=true) or unblocks a user and returns the
// account's blocklist as WhatsApp answers it after the change.
func (c *Client) UpdateBlocklist(ctx context.Context, jid types.JID, block bool) (*types.Blocklist, error) {
	cli := c.connectedClient()
	if cli == nil {
		return nil, ErrNotConnected
	}
	action := events.BlocklistChangeActionUnblock
	if block {
		action = events.BlocklistChangeActionBlock
	}
	return cli.UpdateBlocklist(ctx, jid, action, "")
}
