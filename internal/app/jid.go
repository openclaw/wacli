package app

import (
	"context"

	"go.mau.fi/whatsmeow/types"
)

func canonicalJID(jid types.JID) types.JID {
	if jid.Server == types.DefaultUserServer {
		return jid.ToNonAD()
	}
	return jid
}

func canonicalJIDString(jid types.JID) string {
	return canonicalJID(jid).String()
}

type historyAliasKey struct{}
type historyAlias struct{ source, destination types.JID }

// Pin a single decision for the whole conversation, including incoming
// rows before the first outgoing reply, sender metadata and unread state.
func (a *App) historyAliasContext(ctx context.Context, chatID string) (context.Context, error) {
	lid, err := types.ParseJID(chatID)
	if err != nil || lid.Server != types.HiddenUserServer {
		return ctx, nil
	}
	lid = lid.ToNonAD()
	tracked, err := a.messageDB(ctx).HasPrivateReplyAuthor(lid.String())
	if err != nil || !tracked {
		return ctx, err
	}
	dest := a.canonicalStoreJID(ctx, lid)
	verified, err := a.verifyPrivateAlias(ctx, dest, lid.String())
	if err != nil {
		return ctx, err
	}
	if !verified {
		dest = lid
	}
	return context.WithValue(ctx, historyAliasKey{}, historyAlias{lid, dest}), nil
}

func (a *App) canonicalStoreJID(ctx context.Context, jid types.JID) types.JID {
	if jid.Server == types.HiddenUserServer {
		if alias, ok := ctx.Value(historyAliasKey{}).(historyAlias); ok && alias.source == jid.ToNonAD() {
			return alias.destination
		}
	}
	return canonicalJID(a.wa.ResolveLIDToPN(ctx, jid))
}

func (a *App) canonicalStoreJIDString(ctx context.Context, raw string) string {
	jid, err := types.ParseJID(raw)
	if err != nil {
		return raw
	}
	return a.canonicalStoreJID(ctx, jid).String()
}
