package wa

import (
	"context"
	"fmt"
	"io"

	"go.mau.fi/whatsmeow/types"
)

type recipientResolver interface {
	CachedPNToLID(context.Context, types.JID) types.JID
	ResolveLIDToPN(context.Context, types.JID) types.JID
	IsOnWhatsApp(context.Context, []string) ([]types.IsOnWhatsAppResponse, error)
	GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error)
}

// WarmupRecipient resolves registered numbers and primes unfamiliar recipients.
// The SDK discovers devices separately, even when we skip the profile query.
func WarmupRecipient(ctx context.Context, client recipientResolver, jid types.JID, stderr io.Writer) types.JID {
	switch jid.Server {
	case types.DefaultUserServer:
		// Registration writes the returned mapping, so check both directions first.
		pn := jid
		lid := client.CachedPNToLID(ctx, pn)
		known := pn == pn.ToNonAD() && lid.Server == types.HiddenUserServer && client.ResolveLIDToPN(ctx, lid) == pn
		registrations, err := client.IsOnWhatsApp(ctx, []string{"+" + pn.User})
		if err != nil {
			fmt.Fprintf(stderr, "warn: send registration warmup for %s failed (send will proceed): %v\n", pn, err)
		} else if len(registrations) > 0 && registrations[0].IsIn && !registrations[0].JID.IsEmpty() {
			reg := registrations[0]
			jid = reg.JID.ToNonAD()
			if known && reg.JID == lid && reg.PhoneNumber == pn {
				return jid
			}
		}
	case types.HiddenUserServer:
		pn := client.ResolveLIDToPN(ctx, jid)
		if jid == jid.ToNonAD() && pn.Server == types.DefaultUserServer && client.CachedPNToLID(ctx, pn) == jid {
			return jid
		}
	default:
		return jid
	}
	if _, err := client.GetUserInfo(ctx, []types.JID{jid}); err != nil {
		fmt.Fprintf(stderr, "warn: send warmup for %s failed (send will proceed): %v\n", jid, err)
	}
	return jid
}
