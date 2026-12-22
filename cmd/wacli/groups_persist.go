package main

import (
	"context"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

type groupJIDResolver interface {
	ResolveLIDToPN(context.Context, types.JID) types.JID
}

// A failed cache refresh must not turn a completed remote change into a retry.
func refreshGroupAfterChange(ctx context.Context, a *app.App, jid types.JID) {
	if info, err := a.WA().GetGroupInfo(ctx, jid); err == nil && info != nil {
		_ = persistGroupInfo(ctx, a.DB(), a.WA(), info)
	}
}

func persistGroupInfo(ctx context.Context, db *store.DB, resolver groupJIDResolver, info *types.GroupInfo) error {
	if info == nil {
		return nil
	}
	ownerJID := canonicalCLIJID(resolver.ResolveLIDToPN(ctx, info.OwnerJID)).String()
	if err := db.UpsertGroupWithHierarchy(
		info.JID.String(),
		info.GroupName.Name,
		ownerJID,
		info.GroupCreated,
		info.IsParent,
		info.LinkedParentJID.String(),
	); err != nil {
		return err
	}
	var ps []store.GroupParticipant
	for _, p := range info.Participants {
		role := "member"
		if p.IsSuperAdmin {
			role = "superadmin"
		} else if p.IsAdmin {
			role = "admin"
		}
		ps = append(ps, store.GroupParticipant{
			GroupJID: info.JID.String(),
			UserJID:  canonicalCLIJID(resolver.ResolveLIDToPN(ctx, p.JID)).String(),
			Role:     role,
		})
	}
	return db.ReplaceGroupParticipants(info.JID.String(), ps)
}

func groupKindLabel(isParent bool, linkedParentJID string) string {
	if isParent {
		return "community"
	}
	if linkedParentJID != "" {
		return "subgroup"
	}
	return "group"
}
