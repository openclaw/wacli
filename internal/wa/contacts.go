package wa

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// resolvePNToLID uses the supplied session, falling back to the original JID
// when neither its stored mappings nor a user-info lookup resolves it.
func resolvePNToLID(ctx context.Context, cli *whatsmeow.Client, jid types.JID) types.JID {
	if lid := cachedPNToLID(ctx, cli, jid); lid != jid {
		return lid
	}
	if cli == nil || cli.Store == nil || cli.Store.LIDs == nil {
		return jid
	}
	info, err := cli.GetUserInfo(ctx, []types.JID{jid.ToNonAD()})
	if err == nil {
		if resolved := info[jid.ToNonAD()].LID.ToNonAD(); !resolved.IsEmpty() {
			return resolved
		}
	}
	return jid
}

func cachedPNToLID(ctx context.Context, cli *whatsmeow.Client, jid types.JID) types.JID {
	if cli == nil || cli.Store == nil {
		return jid
	}
	pn := jid.ToNonAD()
	if ownPN := cli.Store.GetJID().ToNonAD(); pn == ownPN {
		if ownLID := cli.Store.GetLID().ToNonAD(); !ownLID.IsEmpty() {
			return ownLID
		}
	}
	if cli.Store.LIDs == nil {
		return jid
	}
	lid, err := cli.Store.LIDs.GetLIDForPN(ctx, pn)
	if err == nil && !lid.IsEmpty() && lid.ToNonAD() != cli.Store.GetLID().ToNonAD() {
		return lid
	}
	return jid
}

func (c *Client) CachedPNToLID(ctx context.Context, jid types.JID) types.JID {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	return cachedPNToLID(ctx, cli, jid)
}

func (c *Client) GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetUserInfo(ctx, jids)
}

func (c *Client) IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.IsOnWhatsApp(ctx, phones)
}

func (c *Client) GetContact(ctx context.Context, jid types.JID) (types.ContactInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.Contacts == nil {
		return types.ContactInfo{}, fmt.Errorf("contacts store not available")
	}
	return cli.Store.Contacts.GetContact(ctx, jid)
}

func (c *Client) GetAllContacts(ctx context.Context) (map[types.JID]types.ContactInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.Contacts == nil {
		return nil, fmt.Errorf("contacts store not available")
	}
	return cli.Store.Contacts.GetAllContacts(ctx)
}

func (c *Client) ResolveLIDToPN(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.LIDs == nil {
		return jid
	}
	ownPN, ownLID := cli.Store.GetJID().ToNonAD(), cli.Store.GetLID().ToNonAD()
	if !ownLID.IsEmpty() && !ownPN.IsEmpty() && jid.ToNonAD() == ownLID {
		return ownPN
	}
	pn, err := cli.Store.LIDs.GetPNForLID(ctx, jid.ToNonAD())
	if err != nil || pn.IsEmpty() || (!ownLID.IsEmpty() && pn.ToNonAD() == ownPN) {
		return jid
	}
	return pn
}

func (c *Client) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server != types.DefaultUserServer {
		return jid
	}
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	return resolvePNToLID(ctx, cli, jid)
}

// LocalChatAlias returns the stored phone-number/LID counterpart of a user
// chat JID without a network lookup: the empty JID when none is stored, and
// an error when the mapping cannot be read, so a caller can refuse instead of
// mistaking a failed read for no mapping.
func (c *Client) LocalChatAlias(ctx context.Context, jid types.JID) (types.JID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil || cli.Store.LIDs == nil {
		return types.EmptyJID, fmt.Errorf("local LID mapping is not available")
	}
	user := jid.ToNonAD()
	// As in resolvePNToLID, the account's own identities come from the device.
	if ownPN, ownLID := cli.Store.GetJID().ToNonAD(), cli.Store.GetLID().ToNonAD(); !ownPN.IsEmpty() && !ownLID.IsEmpty() {
		switch user {
		case ownPN:
			return ownLID, nil
		case ownLID:
			return ownPN, nil
		}
	}
	alias, err := cli.Store.GetAltJID(ctx, user)
	if err != nil {
		return types.EmptyJID, err
	}
	return alias.ToNonAD(), nil
}

func BestContactName(info types.ContactInfo) string {
	if !info.Found {
		return ""
	}
	if s := strings.TrimSpace(info.FullName); s != "" {
		return s
	}
	if s := strings.TrimSpace(info.FirstName); s != "" {
		return s
	}
	if s := strings.TrimSpace(info.BusinessName); s != "" {
		return s
	}
	if s := strings.TrimSpace(info.PushName); s != "" && s != "-" {
		return s
	}
	if s := strings.TrimSpace(info.RedactedPhone); s != "" {
		return s
	}
	return ""
}

func (c *Client) ResolveChatName(ctx context.Context, chat types.JID, pushName string) string {
	fallback := chat.String()

	if chat.Server == types.NewsletterServer {
		meta, err := c.GetNewsletterInfo(ctx, chat)
		if err == nil && meta != nil {
			if name := NewsletterName(meta); name != "" {
				return name
			}
		}
	} else if chat.Server == types.GroupServer {
		info, err := c.GetGroupInfo(ctx, chat)
		if err == nil && info != nil {
			if name := strings.TrimSpace(info.GroupName.Name); name != "" {
				return name
			}
		}
	} else {
		info, err := c.GetContact(ctx, chat.ToNonAD())
		if err == nil {
			if name := BestContactName(info); name != "" {
				return name
			}
		}
	}

	if name := strings.TrimSpace(pushName); name != "" && name != "-" {
		return name
	}
	return fallback
}
