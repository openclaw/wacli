package app

import (
	"context"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
)

func (a *App) storeMemberLabel(ctx context.Context, group types.JID, user string, label *waE2E.MemberLabel) error {
	if group.Server != types.GroupServer || label == nil || label.Label == nil || label.GetLabelTimestamp() <= 0 {
		return nil
	}
	jid, err := types.ParseJID(user)
	if err != nil || jid.IsEmpty() {
		return nil
	}
	jid = a.canonicalStoreJID(ctx, jid)
	return a.db.UpsertMemberLabel(group.String(), canonicalJIDString(jid), label.GetLabel(), label.GetLabelTimestamp())
}

func (a *App) storeHistoryMemberLabels(ctx context.Context, conv *waHistorySync.Conversation) error {
	group, err := types.ParseJID(conv.GetID())
	if err != nil || group.Server != types.GroupServer {
		return nil
	}
	for _, p := range conv.GetParticipant() {
		if err := a.storeMemberLabel(ctx, group, p.GetUserJID(), p.GetMemberLabel()); err != nil {
			return err
		}
	}
	return nil
}
