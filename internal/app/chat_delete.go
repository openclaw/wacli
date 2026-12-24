package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/types"
)

// Codes a refused chat delete answers with. Nothing was sent to WhatsApp.
const (
	ChatDeleteNotFound      = "not_found"
	ChatDeleteNewerMessages = "newer_messages"
	ChatDeleteNotOneToOne   = "not_one_to_one"
	ChatDeleteLIDUnknown    = "lid_unknown"
)

// ChatDeleteRefusal is a chat delete refused before anything reached WhatsApp.
// Code is one of the ChatDelete* codes, for callers that branch on it.
type ChatDeleteRefusal struct {
	Code   string
	Reason string
}

func (r *ChatDeleteRefusal) Error() string { return r.Code + ": " + r.Reason }

// RefusalCode lets a caller tell a refusal from a failure without this type.
func (r *ChatDeleteRefusal) RefusalCode() string { return r.Code }

// ChatDeleteOutcomeUnknown marks an error that came once WhatsApp may have taken
// the delete, so that it does not read as a delete that did not happen.
func ChatDeleteOutcomeUnknown(err error) error {
	return fmt.Errorf("chat delete outcome unknown: it may still have gone through, so check the chat in WhatsApp before retrying: %w", err)
}

// ChatDeleted is the message range a chat delete sent to WhatsApp.
type ChatDeleted struct {
	Chat types.JID
	// LastMessageID is the stored message the delete named as its last; empty
	// when the store holds none at or before the requested time.
	LastMessageID string
	// Through is the range's end: that message's time, else the requested time.
	// WhatsApp keeps the messages after it.
	Through time.Time
	// StoreWarning is a failure to update the local app state after WhatsApp
	// accepted the delete. It is never a reason to send the delete again.
	StoreWarning error
}

// ChatDeleteTarget returns the chat a delete of jid names, or the refusal of one
// that is no one-to-one chat. It needs no connection.
func ChatDeleteTarget(jid types.JID) (types.JID, error) {
	// Normalize before classifying: IsBot recognizes a legacy bot number on the
	// phone-number server, such as Meta AI's, only without a device part.
	jid = jid.ToNonAD()
	if (jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) || jid.IsBot() {
		return types.EmptyJID, &ChatDeleteRefusal{Code: ChatDeleteNotOneToOne, Reason: fmt.Sprintf("%s is not a one-to-one chat; only those can be deleted", jid)}
	}
	return jid, nil
}

// DeleteChat deletes a one-to-one chat for this account through the given
// time. It names the newest stored message at or before that time as the last
// message, so anything after it stays, and refuses when the store holds a
// message or an edit later than the time: the caller has not seen it. It also
// refuses a phone number whose LID is unknown, which WhatsApp would delete only
// in part. The local store keeps the chat, as it does when the chat is deleted
// on the phone.
func (a *App) DeleteChat(ctx context.Context, jid types.JID, through time.Time) (ChatDeleted, error) {
	jid, err := ChatDeleteTarget(jid)
	if err != nil {
		return ChatDeleted{}, err
	}
	if through.IsZero() {
		return ChatDeleted{}, fmt.Errorf("a chat delete needs the time it reaches through")
	}

	release, err := a.beginChatStateWrite(ctx, appstate.WAPatchRegularHigh)
	if err != nil {
		return ChatDeleted{}, fmt.Errorf("prepare chat delete: %w; nothing was deleted", err)
	}
	defer release()
	jids, target, err := a.chatDeleteIdentity(ctx, jid)
	if err != nil {
		return ChatDeleted{}, err
	}
	// Read the store after the pre-write sync and the lookup, which may ask
	// WhatsApp: as close to the send as it gets.
	r, err := a.db.ChatDeleteRange(jids, through)
	if err != nil {
		return ChatDeleted{}, fmt.Errorf("read chat %s for delete: %w; nothing was deleted", jid, err)
	}
	if !r.Known {
		return ChatDeleted{}, &ChatDeleteRefusal{Code: ChatDeleteNotFound, Reason: fmt.Sprintf("no chat %s is stored; check the JID or number, and sync the chat before deleting it", jid)}
	}
	if r.Newer > 0 {
		return ChatDeleted{}, &ChatDeleteRefusal{Code: ChatDeleteNewerMessages, Reason: fmt.Sprintf(
			"%d stored message(s) in %s came or were edited later than %s, the newest at %s; nothing was deleted, so read them before choosing a later time",
			r.Newer, jid, through.UTC().Format(time.RFC3339), r.NewestAt.Format(time.RFC3339))}
	}
	if target.IsEmpty() {
		// The primary phone names its chats by LID. Named by phone number, it
		// deletes the messages before the last one but keeps that one.
		return ChatDeleted{}, &ChatDeleteRefusal{Code: ChatDeleteLIDUnknown, Reason: fmt.Sprintf(
			"no LID is known for %s, and WhatsApp would keep the last message of a delete by phone number; try again later or name the chat by its @lid address", jid)}
	}
	deleted := ChatDeleted{Chat: jid, Through: through.UTC().Truncate(time.Second)}
	var lastKey *waCommon.MessageKey
	if r.Last != nil {
		deleted.LastMessageID = r.Last.MsgID
		deleted.Through = r.Last.Timestamp
		lastKey = a.chatStateMessageKey(ctx, *r.Last)
	}

	pending, err := a.beginLocalAppStateWrite(appstate.WAPatchRegularHigh)
	if err != nil {
		return ChatDeleted{}, fmt.Errorf("%w; nothing was deleted", err)
	}
	pending.reserve(a)
	if err := a.wa.DeleteChatOnce(ctx, target, deleted.Through, lastKey); err != nil {
		// The delete is submitted once, so WhatsApp's own rejection says that it
		// did not take it. Any other error can come after it did.
		if errors.Is(err, whatsmeow.ErrAppStateUpdate) || errors.Is(err, wa.ErrNotSubmitted) {
			err = fmt.Errorf("%w; nothing was deleted, so it is safe to run this again", err)
		} else {
			err = ChatDeleteOutcomeUnknown(err)
		}
		return ChatDeleted{}, errors.Join(err, a.failLocalAppStateWrite(ctx, &pending, nil))
	}
	deleted.StoreWarning = a.finishAcknowledgedDelete(ctx, &pending, func() error { return nil })
	return deleted, nil
}

// chatDeleteIdentity returns every JID the store may hold the chat under, the
// one asked for and its phone-number or LID counterpart, and the LID that names
// the chat to WhatsApp: empty when neither this store nor WhatsApp gives one.
// A mapping that cannot be read is an error, as rows under the counterpart
// would go unseen.
func (a *App) chatDeleteIdentity(ctx context.Context, jid types.JID) ([]string, types.JID, error) {
	alias, err := a.wa.LocalChatAlias(ctx, jid)
	if err != nil {
		return nil, types.EmptyJID, fmt.Errorf("look up the stored phone-number/LID mapping for %s: %w; nothing was deleted", jid, err)
	}
	if alias.IsEmpty() && jid.Server == types.DefaultUserServer {
		if lid := a.wa.ResolvePNToLID(ctx, jid).ToNonAD(); lid.Server == types.HiddenUserServer {
			alias = lid
		}
	}
	jids := []string{jid.String()}
	if !alias.IsEmpty() {
		jids = append(jids, alias.String())
	}
	if jid.Server == types.HiddenUserServer {
		return jids, jid, nil
	}
	return jids, alias, nil
}
