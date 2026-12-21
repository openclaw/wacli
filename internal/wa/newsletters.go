package wa

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func (c *Client) GetNewsletterInfoWithInvite(ctx context.Context, key string) (*types.NewsletterMetadata, error) {
	cli := c.connectedClient()
	if cli == nil {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetNewsletterInfoWithInvite(ctx, key)
}

func (c *Client) FollowNewsletter(ctx context.Context, jid types.JID) error {
	cli := c.connectedClient()
	if cli == nil {
		return fmt.Errorf("not connected")
	}
	return cli.FollowNewsletter(ctx, jid)
}

func (c *Client) UnfollowNewsletter(ctx context.Context, jid types.JID) error {
	cli := c.connectedClient()
	if cli == nil {
		return fmt.Errorf("not connected")
	}
	return cli.UnfollowNewsletter(ctx, jid)
}

func (c *Client) GetSubscribedNewsletters(ctx context.Context) ([]*types.NewsletterMetadata, error) {
	cli := c.connectedClient()
	if cli == nil {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetSubscribedNewsletters(ctx)
}

func (c *Client) GetNewsletterInfo(ctx context.Context, jid types.JID) (*types.NewsletterMetadata, error) {
	cli := c.connectedClient()
	if cli == nil {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetNewsletterInfo(ctx, jid)
}

func (c *Client) UploadNewsletter(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	cli := c.connectedClient()
	if cli == nil {
		return whatsmeow.UploadResponse{}, fmt.Errorf("not connected")
	}
	return cli.UploadNewsletter(ctx, data, mediaType)
}

func NewsletterName(meta *types.NewsletterMetadata) string {
	if meta == nil {
		return ""
	}
	return strings.TrimSpace(meta.ThreadMeta.Name.Text)
}
