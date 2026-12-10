package app

import (
	"context"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types/events"
)

func (a *App) handleLabelEvent(ctx context.Context, evt any) error {
	switch v := evt.(type) {
	case *events.LabelEdit:
		if v == nil || v.Action == nil {
			return nil
		}
		return a.db.UpsertLabel(store.Label{ID: v.LabelID, Name: v.Action.GetName(), Color: v.Action.GetColor(), Type: v.Action.GetType().String(), OrderIndex: v.Action.GetOrderIndex(), Active: v.Action.GetIsActive(), Deleted: v.Action.GetDeleted(), UpdatedAt: v.Timestamp.UnixMilli()})
	case *events.LabelAssociationChat:
		if v == nil || v.Action == nil {
			return nil
		}
		return a.db.SetLabelAssociation(v.LabelID, canonicalJIDString(a.canonicalStoreJID(ctx, v.JID)), "", v.Action.GetLabeled(), v.Timestamp.UnixMilli())
	case *events.LabelAssociationMessage:
		if v == nil || v.Action == nil || v.MessageID == "" {
			return nil
		}
		return a.db.SetLabelAssociation(v.LabelID, canonicalJIDString(a.canonicalStoreJID(ctx, v.JID)), v.MessageID, v.Action.GetLabeled(), v.Timestamp.UnixMilli())
	}
	return nil
}
