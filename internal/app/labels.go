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

// labelFromAction keeps the whole action next to the columns read commands
// show, so a later edit can send back every field WhatsApp set, including
// ones this version does not know.
func labelFromAction(id string, act *waSyncAction.LabelEditAction, updatedAt int64) store.Label {
	raw, err := proto.Marshal(act)
	if err != nil {
		raw = nil // an undecodable definition only blocks writes to this label
	}
	return store.Label{
		ID: id, Name: act.GetName(), Color: act.GetColor(), Type: act.GetType().String(),
		OrderIndex: act.GetOrderIndex(), Active: act.GetIsActive(), Deleted: act.GetDeleted(),
		UpdatedAt: updatedAt, EditAction: raw,
	}
}

// labelDefinition returns the full definition of a label wacli may change.
// Writes need one observed by this version: older versions kept only some
// fields, so whether the label is immutable, its mute time or its predefined
// ID would be unknown. Lists the phone computes (unread, groups, ...) and
// immutable ones are refused, for edits and for chat membership alike.
func (a *App) labelDefinition(l store.Label) (*waSyncAction.LabelEditAction, error) {
	raw, err := a.db.LabelEditAction(l.ID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("label %s (%s) was stored by an older wacli without its full definition; run `wacli sync --once` (or restart `wacli sync --follow`) so WhatsApp sends it again, then retry", l.ID, l.Name)
	}
	act := &waSyncAction.LabelEditAction{}
	if err := proto.Unmarshal(raw, act); err != nil {
		return nil, fmt.Errorf("decode stored label %s: %w", l.ID, err)
	}
	switch act.GetType() {
	case waSyncAction.LabelEditAction_NONE, waSyncAction.LabelEditAction_PREDEFINED, waSyncAction.LabelEditAction_CUSTOM:
	default:
		return nil, fmt.Errorf("label %s (%s) is a %s list, which WhatsApp fills by itself; wacli does not change it", l.ID, l.Name, act.GetType())
	}
	if act.GetIsImmutable() {
		return nil, fmt.Errorf("label %s (%s) is immutable on WhatsApp; wacli does not change it", l.ID, l.Name)
	}
	return act, nil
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
	if _, err := a.labelDefinition(label); err != nil {
		return store.Label{}, err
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

// LabelEdit renames, recolors or deletes an existing label. Nil fields keep
// the label's current value. wacli does not create labels: a new one needs an
// ID no other label on the account uses, and the cache is only what was seen.
type LabelEdit struct {
	ID     string
	Name   *string
	Color  *int32
	Delete bool
}

const maxLabelColor = 19

// EditLabel sends the label's last observed definition back with only the
// requested fields changed, because an app-state SET replaces all of them.
func (a *App) EditLabel(ctx context.Context, edit LabelEdit) (store.Label, error) {
	edit.ID = strings.TrimSpace(edit.ID)
	if edit.ID == "" {
		return store.Label{}, fmt.Errorf("label ID is required")
	}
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
	if !edit.Delete && edit.Name == nil && edit.Color == nil {
		return store.Label{}, fmt.Errorf("nothing to change")
	}
	release, err := a.beginChatStateWrite(ctx, appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	defer release()
	current, ok, err := a.db.GetLabel(edit.ID)
	if err != nil {
		return store.Label{}, err
	}
	if !ok || current.Deleted {
		return store.Label{}, fmt.Errorf("no observed label with ID %q; run `wacli labels list`", edit.ID)
	}
	act, err := a.labelDefinition(current)
	if err != nil {
		return store.Label{}, err
	}
	if edit.Name != nil {
		if err := a.checkLabelNameFree(*edit.Name, current.ID); err != nil {
			return store.Label{}, err
		}
		act.Name = proto.String(*edit.Name)
	}
	if edit.Color != nil {
		act.Color = proto.Int32(*edit.Color)
	}
	if edit.Delete {
		act.Deleted = proto.Bool(true)
	}
	label := labelFromAction(current.ID, act, nowUTC().UnixMilli())
	pending, err := a.beginLocalAppStateWrite(appstate.WAPatchRegular)
	if err != nil {
		return store.Label{}, err
	}
	patch := appstate.PatchInfo{Type: appstate.WAPatchRegular, Mutations: []appstate.MutationInfo{{
		Index:   []string{appstate.IndexLabelEdit, current.ID},
		Version: 3,
		Value:   &waSyncAction.SyncActionValue{LabelEditAction: act},
	}}}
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
