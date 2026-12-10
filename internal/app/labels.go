package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (a *App) handleLabelEvent(ctx context.Context, evt any) error {
	switch v := evt.(type) {
	case *events.LabelEdit:
		if v == nil || v.Action == nil {
			return nil
		}
		return a.db.UpsertLabel(labelFromAction(v.LabelID, v.Action, v.Timestamp.UnixMilli()))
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

func labelFromAction(id string, act *waSyncAction.LabelEditAction, updatedAt int64) store.Label {
	return store.Label{
		ID: id, Name: act.GetName(), Color: act.GetColor(), Type: act.GetType().String(),
		OrderIndex: act.GetOrderIndex(), Active: act.GetIsActive(), Deleted: act.GetDeleted(),
		UpdatedAt: updatedAt, PredefinedID: act.GetPredefinedID(), Immutable: act.GetIsImmutable(),
	}
}

// Chats can hold only labels the user assigns by hand. Other list types are
// filters the phone computes (unread, groups, ...) or lists it owns.
func labelAcceptsChats(l store.Label) bool {
	switch l.Type {
	case "", waSyncAction.LabelEditAction_NONE.String(), waSyncAction.LabelEditAction_PREDEFINED.String(), waSyncAction.LabelEditAction_CUSTOM.String():
		return true
	}
	return false
}

// LabelChat adds or removes an existing label on a chat. ref is a label ID or
// its exact name; it is resolved after the pre-write app-state sync so a label
// created or renamed on the phone a moment ago is found.
func (a *App) LabelChat(ctx context.Context, jid types.JID, ref string, labeled bool) (store.Label, error) {
	release, err := a.beginChatStateWrite(ctx, appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	defer release()
	label, err := a.db.ResolveLabel(ref)
	if err != nil {
		return store.Label{}, err
	}
	if !labelAcceptsChats(label) {
		return store.Label{}, fmt.Errorf("label %s (%s) is a %s list, which WhatsApp fills by itself; chats cannot be added to or removed from it", label.ID, label.Name, label.Type)
	}
	chatJID := canonicalJIDString(a.canonicalStoreJID(ctx, jid))
	pending, err := a.beginLocalAppStateWrite(appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	labeledAt := nowUTC().UnixMilli()
	postSendEvents, err := a.wa.SendAppStatePatch(ctx, appstate.BuildLabelChat(jid, label.ID, labeled), func() { pending.reserve(a) })
	if err != nil {
		return store.Label{}, errors.Join(err, a.failLocalAppStateWrite(ctx, &pending, postSendEvents))
	}
	if !pending.reserved {
		return store.Label{}, fmt.Errorf("WhatsApp app state send completed without an apply boundary")
	}
	return label, a.completeLocalAppStateWrite(ctx, &pending, postSendEvents, func() error {
		return a.db.SetLabelAssociation(label.ID, chatJID, "", labeled, labeledAt)
	})
}

// LabelEdit describes a create (empty ID), an edit or a delete. Nil fields
// keep the label's current value.
type LabelEdit struct {
	ID     string
	Name   *string
	Color  *int32
	Delete bool
}

const maxLabelColor = 19

// EditLabel creates, renames, recolors or deletes a label. The whole label is
// sent back with every edit, because an app-state SET replaces all its fields.
func (a *App) EditLabel(ctx context.Context, edit LabelEdit) (store.Label, error) {
	if edit.Name != nil {
		trimmed := strings.TrimSpace(*edit.Name)
		if trimmed == "" {
			return store.Label{}, fmt.Errorf("label name cannot be empty")
		}
		edit.Name = &trimmed
	}
	if edit.Color != nil && (*edit.Color < 0 || *edit.Color > maxLabelColor) {
		return store.Label{}, fmt.Errorf("label color must be between 0 and %d", maxLabelColor)
	}
	release, err := a.beginChatStateWrite(ctx, appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	defer release()
	label, err := a.labelForEdit(edit)
	if err != nil {
		return store.Label{}, err
	}
	pending, err := a.beginLocalAppStateWrite(appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	label.UpdatedAt = nowUTC().UnixMilli()
	patch := appstate.PatchInfo{Type: appstate.WAPatchRegular, Mutations: []appstate.MutationInfo{labelEditMutation(label)}}
	postSendEvents, err := a.wa.SendAppStatePatch(ctx, patch, func() { pending.reserve(a) })
	if err != nil {
		return store.Label{}, errors.Join(err, a.failLocalAppStateWrite(ctx, &pending, postSendEvents))
	}
	if !pending.reserved {
		return store.Label{}, fmt.Errorf("WhatsApp app state send completed without an apply boundary")
	}
	return label, a.completeLocalAppStateWrite(ctx, &pending, postSendEvents, func() error {
		return a.db.UpsertLabel(label)
	})
}

func (a *App) labelForEdit(edit LabelEdit) (store.Label, error) {
	if edit.ID == "" {
		if edit.Delete {
			return store.Label{}, fmt.Errorf("label ID is required to delete a label")
		}
		if edit.Name == nil {
			return store.Label{}, fmt.Errorf("label name is required")
		}
		if err := a.checkLabelNameFree(*edit.Name, ""); err != nil {
			return store.Label{}, err
		}
		id, order, err := a.db.NextLabelID()
		if err != nil {
			return store.Label{}, err
		}
		label := store.Label{ID: id, Name: *edit.Name, Type: waSyncAction.LabelEditAction_CUSTOM.String(), OrderIndex: order, Active: true}
		if edit.Color != nil {
			label.Color = *edit.Color
		}
		return label, nil
	}
	label, ok, err := a.db.GetLabel(edit.ID)
	if err != nil {
		return store.Label{}, err
	}
	if !ok || label.Deleted {
		return store.Label{}, fmt.Errorf("no observed label with ID %q; run `wacli labels list`", edit.ID)
	}
	if label.Immutable || !labelAcceptsChats(label) {
		return store.Label{}, fmt.Errorf("label %s (%s) is managed by WhatsApp and cannot be edited", label.ID, label.Name)
	}
	if edit.Name != nil {
		if err := a.checkLabelNameFree(*edit.Name, label.ID); err != nil {
			return store.Label{}, err
		}
		label.Name = *edit.Name
	}
	if edit.Color != nil {
		label.Color = *edit.Color
	}
	label.Deleted = edit.Delete
	return label, nil
}

// Two labels with one name would make name lookups ambiguous.
func (a *App) checkLabelNameFree(name, selfID string) error {
	labels, err := a.db.ListLabels()
	if err != nil {
		return err
	}
	for _, l := range labels {
		if l.ID != selfID && store.LabelNameKey(l.Name) == store.LabelNameKey(name) {
			return fmt.Errorf("label %q already exists with ID %s", l.Name, l.ID)
		}
	}
	return nil
}

func labelEditMutation(l store.Label) appstate.MutationInfo {
	act := &waSyncAction.LabelEditAction{
		Name:       proto.String(l.Name),
		Color:      proto.Int32(l.Color),
		Deleted:    proto.Bool(l.Deleted),
		OrderIndex: proto.Int32(l.OrderIndex),
		IsActive:   proto.Bool(l.Active),
	}
	if v, ok := waSyncAction.LabelEditAction_ListType_value[l.Type]; ok {
		act.Type = waSyncAction.LabelEditAction_ListType(v).Enum()
	}
	if l.PredefinedID != 0 {
		act.PredefinedID = proto.Int32(l.PredefinedID)
	}
	return appstate.MutationInfo{
		Index:   []string{appstate.IndexLabelEdit, l.ID},
		Version: 3,
		Value:   &waSyncAction.SyncActionValue{LabelEditAction: act},
	}
}
