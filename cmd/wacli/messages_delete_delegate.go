package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

// Older daemons must reject the operation before sending.
const deleteKind = "delete_bound"
const deleteForMeKind = "delete_for_me_bound"

// chatAliasLookup returns the locally stored phone-number/LID counterpart of
// a user chat, or the empty JID when none is stored.
type chatAliasLookup func(context.Context, types.JID) (types.JID, error)

type exactMessageGetter interface {
	GetMessage(chatJID, msgID string) (store.Message, error)
}

type deleteStore interface {
	exactMessageGetter
	ReceiptAnchorTimestamp(chat, id string) (time.Time, error)
	MarkMessageRevoked(chatJID, msgID string) error
}

// Freeze the account before waiting for its lock. The default account can
// change between that wait, the read-only lookup and dialing the socket.
func bindDeleteStore(flags *rootFlags) (*rootFlags, error) {
	dir, err := resolveStoreDir(flags)
	if err != nil {
		return nil, err
	}
	bound := *flags
	bound.account, bound.storeDir = "", dir
	return &bound, nil
}

func delegateDeleteOrLockError(ctx context.Context, flags *rootFlags, lockErr error, chat, id, sender string, wait time.Duration, forMe bool) error {
	resp, _, err := tryDelegateDelete(ctx, flags, lockErr, chat, id, sender, wait, forMe)
	if err != nil {
		kind := deleteKind
		if forMe {
			kind = deleteForMeKind
		}
		if err.Error() == fmt.Sprintf("unsupported send kind %q", kind) {
			return fmt.Errorf("%w; restart sync --follow after upgrading. Nothing was deleted", err)
		}
		return err
	}
	return writeDelegatedDeleteOutput(flags, resp)
}

// tryDelegateDelete hands a bound delete to a same-store follow process
// only when the store lock is held. Without a reachable delegate it returns
// the lock error unchanged; it never falls back to another connection.
func tryDelegateDelete(ctx context.Context, flags *rootFlags, lockErr error, chat, id, sender string, postSendWait time.Duration, forMe bool) (sendDelegateResponse, bool, error) {
	if !lock.IsLocked(lockErr) {
		return sendDelegateResponse{}, false, lockErr
	}
	if err := ctx.Err(); err != nil {
		return sendDelegateResponse{}, true, fmt.Errorf("delete stopped before lookup; nothing was deleted: %w", err)
	}
	// Only the isolated read-only view may outlive this wait. No socket
	// opens from the worker, even if SQLite finishes after the deadline.
	req, err := runSendAttempt(ctx, commandTimeout(flags), func(lookupCtx context.Context) (sendDelegateRequest, error) {
		return bindDelegatedDelete(lookupCtx, flags, chat, id, sender, forMe)
	})
	if ctx.Err() != nil {
		return sendDelegateResponse{}, true, fmt.Errorf("delete stopped before dispatch; nothing was deleted: %w", ctx.Err())
	}
	if err != nil {
		return sendDelegateResponse{}, true, err
	}
	if !forMe {
		req.PostSendWaitMS = durationMillis(postSendWait)
	}
	resp, err := delegateSend(ctx, flags, req)
	if err != nil {
		if errors.Is(err, delegate.ErrUnavailable) {
			return sendDelegateResponse{}, false, lockErr
		}
		return sendDelegateResponse{}, true, err
	}
	// Once the request was sent, anything but a confirmed result for the
	// bound target leaves the outcome unknown.
	confirmed := resp.Sent && resp.ID != "" && !resp.DeletedForMe
	if forMe {
		confirmed = resp.DeletedForMe && !resp.Sent && resp.ID == ""
	}
	if !confirmed || resp.Target != req.ID || resp.To != req.TargetChat {
		return sendDelegateResponse{}, true, req.deleteOutcomeUnknown(errors.New("unexpected reply from the running sync process"))
	}
	return resp, true, nil
}

// bindDelegatedDelete resolves the chat and the exact stored message from a
// read-only view of the store, so the queued request names one stored row and
// a display name or mapping that changes meanwhile cannot retarget it. Alias
// lookups here are best effort; the follow process repeats them strictly.
func bindDelegatedDelete(ctx context.Context, flags *rootFlags, chat, id, sender string, forMe bool) (sendDelegateRequest, error) {
	if err := validateExactMessageID(id); err != nil {
		return sendDelegateRequest{}, err
	}
	storeDir, err := resolveStoreDir(flags)
	if err != nil {
		return sendDelegateRequest{}, err
	}
	view, err := app.New(app.Options{StoreDir: storeDir, Version: effectiveVersion(), ReadOnly: true})
	if err != nil {
		return sendDelegateRequest{}, fmt.Errorf("read local store: %w; message %s was not deleted", err, id)
	}
	defer closeApp(view, nil)

	resolved, err := localMessageIdentifier(view.DB(), strings.TrimSpace(chat), true)
	if err != nil {
		return sendDelegateRequest{}, fmt.Errorf("%w; message %s was not deleted", err, id)
	}
	requested, err := wa.ParseUserOrJID(resolved)
	if err != nil {
		return sendDelegateRequest{}, fmt.Errorf("%w; message %s was not deleted", err, id)
	}
	requested = requested.ToNonAD()
	msg, alias, err := findExactStoredMessage(ctx, view.DB(), readOnlyChatAlias(view), requested, id)
	if err != nil {
		return sendDelegateRequest{}, err
	}
	if requested.Server == types.GroupServer && !msg.FromMe && strings.TrimSpace(msg.SenderJID) == "" {
		return sendDelegateRequest{}, &delegate.RequireLock{Cause: fmt.Errorf("delegated delete requires a stored group sender; message %s was not deleted", id)}
	}
	req := sendDelegateRequest{Kind: deleteKind, To: requested.String(), TargetChat: msg.ChatJID, TargetAlias: alias, ID: msg.MsgID}
	if forMe {
		if sender != "" {
			return sendDelegateRequest{}, fmt.Errorf("--sender cannot be used with --for-me")
		}
		chatJID, err := parseBoundChatJID(msg.ChatJID)
		if err != nil {
			return sendDelegateRequest{}, err
		}
		if _, err := boundDeleteForMeInfo(view.DB(), msg, chatJID); err != nil {
			return sendDelegateRequest{}, err
		}
		identity := msg.DeleteForMeIdentity()
		req.Kind, req.ForMe = deleteForMeKind, &identity
		return req, nil
	}
	resolver, _ := view.ReadOnlyResolver()
	author, err := resolveRevokeSender(ctx, resolver, msg, true, requested, sender)
	if err != nil {
		return sendDelegateRequest{}, fmt.Errorf("%w; it was not deleted", err)
	}
	req.Sender = author.String()
	return req, nil
}

// readOnlyChatAlias reads the session's stored mapping without opening a
// client. A missed alias can only make the delete refuse, here or when the
// follow process finds a row the binding did not.
func readOnlyChatAlias(view *app.App) chatAliasLookup {
	resolver, err := view.ReadOnlyResolver()
	if err != nil {
		return func(context.Context, types.JID) (types.JID, error) { return types.EmptyJID, nil }
	}
	return func(ctx context.Context, jid types.JID) (types.JID, error) {
		alias := jid
		switch jid.Server {
		case types.DefaultUserServer:
			alias = resolver.ResolvePNToLID(ctx, jid)
		case types.HiddenUserServer:
			alias = resolver.ResolveLIDToPN(ctx, jid)
		}
		if alias.ToNonAD() == jid.ToNonAD() {
			return types.EmptyJID, nil
		}
		return alias.ToNonAD(), nil
	}
}

// findExactStoredMessage returns the only stored row with exactly this ID in
// the chat or its stored phone-number/LID counterpart. No row, a failed
// lookup, or rows under more than one chat key refuse, even when the rows
// agree.
func findExactStoredMessage(ctx context.Context, db exactMessageGetter, alias chatAliasLookup, chat types.JID, id string) (store.Message, string, error) {
	var counterpart string
	keys := []types.JID{canonicalCLIJID(chat)}
	if chat.Server == types.DefaultUserServer || chat.Server == types.HiddenUserServer {
		mapped, err := alias(ctx, chat)
		if err != nil {
			return store.Message{}, "", fmt.Errorf("look up the stored phone-number/LID mapping for %s: %w; message %s was not deleted", chat, err, id)
		}
		counterpart = mapped.ToNonAD().String()
		keys = append(keys, mapped.ToNonAD())
	}
	var found []store.Message
	for _, key := range jidStrings(keys) {
		msg, err := db.GetMessage(key, id)
		if isNoRows(err) {
			continue
		}
		if err != nil {
			return store.Message{}, "", fmt.Errorf("look up message %s in %s: %w; it was not deleted", id, key, err)
		}
		found = append(found, msg)
	}
	switch len(found) {
	case 0:
		return store.Message{}, "", &delegate.RequireLock{Cause: fmt.Errorf("message %s is not stored for %s; it was not deleted", id, chat)}
	case 1:
		return found[0], counterpart, nil
	default:
		return store.Message{}, "", fmt.Errorf("message %s is stored under more than one identity of %s; it was not deleted", id, chat)
	}
}

func validateExactMessageID(id string) error {
	if id == "" || id != strings.TrimSpace(id) {
		return fmt.Errorf("delete requires the exact message ID without surrounding spaces; nothing was deleted")
	}
	return nil
}

// deleteOutcomeUnknown reports a failure after the delete may have reached
// WhatsApp. It never claims that nothing was deleted.
func deleteOutcomeUnknown(err error) error {
	return fmt.Errorf("delete outcome unknown: the message may already be deleted for everyone, so check the chat before retrying: %w", err)
}

func (req sendDelegateRequest) isDelete() bool {
	return req.Kind == deleteKind || req.Kind == deleteForMeKind || req.Kind == deleteChatKind
}

func (req sendDelegateRequest) deleteOutcomeUnknown(err error) error {
	switch req.Kind {
	case deleteForMeKind:
		return fmt.Errorf("delete outcome unknown: the message may already be deleted for your account, so check the chat before retrying: %w", err)
	case deleteChatKind:
		return app.ChatDeleteOutcomeUnknown(err)
	}
	return deleteOutcomeUnknown(err)
}

func writeDelegatedDeleteOutput(flags *rootFlags, resp sendDelegateResponse) error {
	if resp.DeletedForMe {
		if resp.StoreWarning != "" {
			fmt.Fprintf(os.Stderr, "warning: WhatsApp accepted the delete for me of message %s but the local update failed: %s; do not retry the delete\n", sanitize(resp.Target), sanitize(resp.StoreWarning))
		}
		if flags.asJSON {
			body := map[string]any{"deleted_for_me": true, "deleted_media": false, "delegated": true, "to": resp.To, "target": resp.Target}
			if resp.StoreWarning != "" {
				body["store_warning"] = resp.StoreWarning
			}
			return out.WriteJSON(os.Stdout, body)
		}
		fmt.Fprintf(os.Stdout, "Deleted message %s for me in %s (via running sync)\n", sanitize(resp.Target), sanitize(resp.To))
		return nil
	}
	if resp.RapidWarning != "" {
		fmt.Fprintln(os.Stderr, out.SanitizeHuman(resp.RapidWarning))
	}
	if resp.StoreWarning != "" {
		fmt.Fprintf(os.Stderr, "warning: WhatsApp accepted the delete of message %s (id %s) but the local store update failed: %s; do not retry the delete\n", sanitize(resp.Target), sanitize(resp.ID), sanitize(resp.StoreWarning))
	}
	if flags.asJSON {
		body := map[string]any{"revoked": true, "delegated": true, "to": resp.To, "id": resp.ID, "target": resp.Target}
		if resp.StoreWarning != "" {
			body["store_warning"] = resp.StoreWarning
		}
		return out.WriteJSON(os.Stdout, body)
	}
	fmt.Fprintf(os.Stdout, "Deleted message %s in %s (id %s, via running sync)\n", sanitize(resp.Target), sanitize(resp.To), sanitize(resp.ID))
	return nil
}

type delegatedDelete struct {
	db        deleteStore
	storeDir  string
	connected func() bool
	alias     chatAliasLookup
	revoke    func(context.Context, types.JID, types.JID, types.MessageID) (types.MessageID, error)
	forMe     func(context.Context, func() (store.Message, types.MessageInfo, error)) (error, error)
}

type localChatAliasClient interface {
	LocalChatAlias(context.Context, types.JID) (types.JID, error)
}

func delegatedDeleteFor(a *app.App) delegatedDelete {
	return delegatedDelete{
		forMe:    a.DeleteForMe,
		db:       a.DB(),
		storeDir: a.StoreDir(),
		connected: func() bool {
			client := a.WA()
			return client != nil && client.IsConnected()
		},
		alias: func(ctx context.Context, jid types.JID) (types.JID, error) {
			client, ok := a.WA().(localChatAliasClient)
			if !ok {
				return types.EmptyJID, errors.New("local LID mapping is not available")
			}
			return client.LocalChatAlias(ctx, jid)
		},
		revoke: func(ctx context.Context, chat, sender types.JID, id types.MessageID) (types.MessageID, error) {
			return a.WA().RevokeMessage(ctx, chat, sender, id)
		},
	}
}

func boundDeleteForMeInfo(db deleteStore, msg store.Message, chat types.JID) (types.MessageInfo, error) {
	if err := validateMessageCanDeleteForMe(msg); err != nil {
		return types.MessageInfo{}, fmt.Errorf("%w; nothing was deleted", err)
	}
	// An edit received before its original has the right ID but an edit
	// timestamp. The account-only patch requires the original timestamp.
	original, err := db.ReceiptAnchorTimestamp(msg.ChatJID, msg.MsgID)
	if err != nil && !isNoRows(err) {
		return types.MessageInfo{}, fmt.Errorf("check original timestamp: %w; nothing was deleted", err)
	}
	if msg.DeletedAt != nil || msg.PayloadPurgedAt != nil || msg.Timestamp.IsZero() || !original.Equal(msg.Timestamp) || msg.DeleteForMeIdentity().RowID <= 0 {
		return types.MessageInfo{}, fmt.Errorf("a live stored message with its original timestamp is required; nothing was deleted")
	}
	info, err := messageInfoForDeleteForMe(msg, chat)
	if err != nil {
		return types.MessageInfo{}, fmt.Errorf("%w; nothing was deleted", err)
	}
	if !msg.FromMe && chat.Server == types.GroupServer {
		sender := info.Sender
		if sender.User == "" || strings.Trim(sender.User, "0123456789") != "" || (sender.Server != types.DefaultUserServer && sender.Server != types.HiddenUserServer) || sender.String() != msg.SenderJID {
			return types.MessageInfo{}, fmt.Errorf("invalid stored group sender; nothing was deleted")
		}
	}
	return info, nil
}

func executeDelegatedDeleteForMe(ctx context.Context, d delegatedDelete, req sendDelegateRequest) (sendDelegateResponse, error) {
	if req.Kind != deleteForMeKind || req.ForMe == nil || req.Sender != "" || req.PostSendWaitMS != 0 {
		return sendDelegateResponse{}, fmt.Errorf("invalid delete-for-me request; nothing was deleted")
	}
	if !d.connected() || ctx.Err() != nil {
		return sendDelegateResponse{}, fmt.Errorf("delete for me unavailable before dispatch; nothing was deleted")
	}
	warning, err := d.forMe(ctx, func() (store.Message, types.MessageInfo, error) {
		msg, chat, err := d.revalidate(ctx, req)
		if err != nil {
			return store.Message{}, types.MessageInfo{}, err
		}
		if msg.DeleteForMeIdentity() != *req.ForMe {
			return store.Message{}, types.MessageInfo{}, fmt.Errorf("stored message changed; nothing was deleted")
		}
		info, err := boundDeleteForMeInfo(d.db, msg, chat)
		return msg, info, err
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	resp := sendDelegateResponse{OK: true, DeletedForMe: true, To: req.TargetChat, Target: req.ID}
	if warning != nil {
		resp.StoreWarning = warning.Error()
	}
	return resp, nil
}

func executeDelegatedDelete(ctx context.Context, d delegatedDelete, req sendDelegateRequest) (sendDelegateResponse, error) {
	if req.ForMe != nil {
		return sendDelegateResponse{}, fmt.Errorf("conflicting delete request; nothing was deleted")
	}
	msg, chatJID, err := d.revalidate(ctx, req)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	// Empty sender binds an own-message revoke. A queued request cannot
	// switch between self and admin revokes or change the participant.
	sender, err := resolveRevokeSender(ctx, nil, msg, true, chatJID, "")
	if err != nil {
		return sendDelegateResponse{}, fmt.Errorf("%w; it was not deleted", err)
	}
	if sender.String() != req.Sender {
		return sendDelegateResponse{}, fmt.Errorf("message sender changed; it was not deleted")
	}
	if ctx.Err() != nil {
		return sendDelegateResponse{}, fmt.Errorf("request deadline passed before dispatch; message %s was not deleted", msg.MsgID)
	}
	if !d.connected() {
		return sendDelegateResponse{}, fmt.Errorf("WhatsApp is not connected; message %s was not deleted", msg.MsgID)
	}
	// This process's stderr can be an NDJSON event stream, so the rapid-send
	// warning goes back to the calling command instead.
	var rapid strings.Builder
	if err := warnRapidSendIfNeeded(d.storeDir, time.Now().UTC(), &rapid); err != nil {
		return sendDelegateResponse{}, fmt.Errorf("%w; message %s was not deleted", err, msg.MsgID)
	}
	// One native call, with no reconnect or retry: after a timeout or a lost
	// answer WhatsApp may already have applied the delete. The call runs on
	// this goroutine, so the send queue stays held until it has returned,
	// even when that is after its deadline.
	attemptCtx, cancel := context.WithTimeout(ctx, sendAttemptTimeout)
	defer cancel()
	deadline, _ := attemptCtx.Deadline()
	if attemptCtx.Err() != nil || !time.Now().Before(deadline) {
		return sendDelegateResponse{}, fmt.Errorf("request deadline passed before dispatch; message %s was not deleted", msg.MsgID)
	}
	sentID, err := d.revoke(attemptCtx, chatJID, sender, types.MessageID(msg.MsgID))
	if err != nil {
		return sendDelegateResponse{}, deleteOutcomeUnknown(err)
	}
	resp := sendDelegateResponse{OK: true, Sent: true, To: msg.ChatJID, ID: string(sentID), Target: msg.MsgID, RapidWarning: strings.TrimSpace(rapid.String())}
	if err := recordRevoke(d.db, msg); err != nil {
		resp.StoreWarning = err.Error()
	}
	// A follow connection stays up after the reply. Do not spend the
	// remaining reply budget on a wait that cannot finish in time.
	wait := millisDuration(req.PostSendWaitMS, 0)
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > wait+sendDelegateResponseGrace {
		waitForPostSendRetryReceipts(ctx, wait)
	}
	return resp, nil
}

// revalidate checks, without resolving names, that the target the calling
// command bound is still the only stored row with that ID for the requested
// chat and its stored phone-number/LID mapping, under the same chat key, and
// still in the expected conversation.
func (d delegatedDelete) revalidate(ctx context.Context, req sendDelegateRequest) (store.Message, types.JID, error) {
	if err := validateExactMessageID(req.ID); err != nil {
		return store.Message{}, types.JID{}, err
	}
	requested, err := parseBoundChatJID(req.To)
	if err != nil {
		return store.Message{}, types.JID{}, fmt.Errorf("delegated delete needs the resolved chat JID: %w; message %s was not deleted", err, req.ID)
	}
	msg, alias, err := findExactStoredMessage(ctx, d.db, d.alias, requested, req.ID)
	if err != nil {
		return store.Message{}, types.JID{}, err
	}
	if msg.ChatJID != req.TargetChat {
		return store.Message{}, types.JID{}, fmt.Errorf("message %s is stored under %s, not the bound chat %q; it was not deleted", req.ID, msg.ChatJID, req.TargetChat)
	}
	if alias != req.TargetAlias {
		return store.Message{}, types.JID{}, fmt.Errorf("chat mapping changed; message %s was not deleted", req.ID)
	}
	chatJID, err := wa.ParseUserOrJID(msg.ChatJID)
	if err != nil {
		return store.Message{}, types.JID{}, fmt.Errorf("stored chat JID is invalid: %w; message %s was not deleted", err, req.ID)
	}
	return msg, chatJID, nil
}

// parseBoundChatJID accepts only the canonical chat JID the calling command
// resolved, never a phone number or name to resolve again.
func parseBoundChatJID(s string) (types.JID, error) {
	jid, err := types.ParseJID(s)
	if err != nil {
		return types.JID{}, err
	}
	if jid.User == "" || jid.String() != s || jid.ToNonAD() != jid {
		return types.JID{}, fmt.Errorf("%q is not an exact chat JID", s)
	}
	return jid, nil
}
