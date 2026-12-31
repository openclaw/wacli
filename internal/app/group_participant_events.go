package app

import (
	"context"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/openclaw/wacli/internal/store"
)

// journalGroupInfo stores a notification's participant changes and reports
// whether it may be acknowledged. With synchronous acks, a failed write leaves
// the notification for WhatsApp to deliver again after a reconnect; the
// journal ignores the duplicate once it is stored.
func (a *App) journalGroupInfo(ctx context.Context, v *events.GroupInfo) bool {
	if !hasGroupParticipantChanges(v) {
		return true
	}
	// A command that is stopping can no longer resolve identities.
	if ctx.Err() != nil {
		return false
	}
	if _, err := a.storeGroupParticipantEvents(ctx, v); err != nil {
		a.emitWarning("group_participant_event_store_failed", err.Error(), map[string]any{
			"group_jid": v.JID.String(),
		})
		return false
	}
	return true
}

func hasGroupParticipantChanges(v *events.GroupInfo) bool {
	return v != nil && len(v.Join)+len(v.Leave)+len(v.Promote)+len(v.Demote) > 0
}

// storeGroupParticipantEvents journals the joins, leaves, promotions and
// demotions in one group notification. It never changes the stored roster.
// Identities use the roster's canonical form, so a hidden-user (@lid)
// participant matches its phone row. It returns how many events were new.
func (a *App) storeGroupParticipantEvents(ctx context.Context, v *events.GroupInfo) (int, error) {
	if v == nil || v.JID.Server != types.GroupServer || v.Timestamp.IsZero() {
		return 0, nil
	}
	actor := ""
	switch {
	case v.SenderPN != nil && !v.SenderPN.IsEmpty():
		actor = canonicalJIDString(*v.SenderPN)
	case v.Sender != nil && !v.Sender.IsEmpty():
		actor = a.canonicalStoreJID(ctx, *v.Sender).String()
	}
	group := v.JID.ToNonAD().String()
	var batch []store.GroupParticipantEvent
	for _, change := range []struct {
		action string
		users  []types.JID
	}{
		{store.GroupParticipantJoin, v.Join},
		{store.GroupParticipantLeave, v.Leave},
		{store.GroupParticipantPromote, v.Promote},
		{store.GroupParticipantDemote, v.Demote},
	} {
		reason := ""
		if change.action == store.GroupParticipantJoin {
			reason = strings.TrimSpace(v.JoinReason)
		}
		for _, user := range change.users {
			if user.IsEmpty() {
				continue
			}
			batch = append(batch, store.GroupParticipantEvent{
				GroupJID:       group,
				ParticipantJID: a.canonicalStoreJID(ctx, user).String(),
				Action:         change.action,
				ActorJID:       actor,
				Reason:         reason,
				EventAt:        v.Timestamp,
			})
		}
	}
	return a.messageDB(ctx).RecordGroupParticipantEvents(batch)
}
