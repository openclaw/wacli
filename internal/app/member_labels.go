package app

import (
	"context"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
)

func (a *App) handleHousekeeping(ctx context.Context, pm wa.ParsedMessage, limits ...*syncStorageLimits) bool {
	if !pm.Housekeeping {
		return false
	}
	a.reportMemberLabelError(a.storeMessageMemberLabel(ctx, pm), limits...)
	return true
}

func (a *App) reportMemberLabelError(err error, limits ...*syncStorageLimits) {
	if err == nil {
		return
	}
	a.emitWarning("member_label_store_failed", err.Error(), nil)
	for _, limit := range limits {
		if limit != nil {
			limit.persistenceFailed.Store(true)
		}
	}
}

func (a *App) storeMessageMemberLabel(ctx context.Context, pm wa.ParsedMessage) error {
	if pm.MemberLabel == nil {
		return nil
	}
	sender := pm.SenderJID
	// History can omit the participant on our own messages and fall back
	// to the group's JID, which is never the label owner.
	if pm.FromMe && (sender == "" || sender == pm.Chat.String()) {
		sender = a.wa.LinkedJID()
	}
	return a.storeMemberLabel(ctx, pm.Chat, sender, pm.MemberLabel)
}

func (a *App) storeMemberLabel(ctx context.Context, group types.JID, user string, label *waE2E.MemberLabel) error {
	if group.Server != types.GroupServer || label == nil || label.Label == nil || label.GetLabelTimestamp() <= 0 {
		return nil
	}
	jid, err := types.ParseJID(user)
	if err != nil || jid.IsEmpty() || jid.Server == types.GroupServer {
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
