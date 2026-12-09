package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// blockKind is the delegate kind that blocks or unblocks a user on the
// running sync process's connection. It has no command of its own.
const blockKind = "block"

// The codes a block request answers with, beside the refusals
// delegateInvalidRequest and delegateNotFound: the user's state in the
// blocklist WhatsApp answered with, or blockNotApplied (ok false, with
// `blocked`) when that state is not the one asked for.
const (
	blockBlocked    = "blocked"
	blockUnblocked  = "unblocked"
	blockNotApplied = "not_applied"
)

type blockClient interface {
	UpdateBlocklist(context.Context, types.JID, bool) (*types.Blocklist, error)
	ResolvePNToLID(context.Context, types.JID) types.JID
	ResolveLIDToPN(context.Context, types.JID) types.JID
}

// executeDelegatedBlock blocks (block=true) or unblocks the user req.JID names
// and answers the state WhatsApp's updated blocklist shows. It is a wire
// request like a send, so it takes a send slot and is paced.
func executeDelegatedBlock(ctx context.Context, client blockClient, req sendDelegateRequest) (sendDelegateResponse, error) {
	jid, err := parseBlockTarget(req.JID)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if req.Block == nil {
		return sendDelegateResponse{}, refuseDelegated(delegateInvalidRequest, "block must be true or false")
	}
	want := *req.Block
	action := "block " + jid.String()
	if !want {
		action = "unblock " + jid.String()
	}
	list, err := client.UpdateBlocklist(ctx, jid, want)
	if errors.Is(err, whatsmeow.ErrRecipientNotOnWhatsApp) {
		return sendDelegateResponse{}, refuseDelegated(delegateNotFound, "%s is not on WhatsApp", jid)
	}
	if err != nil {
		return sendDelegateResponse{}, explainWireFailure(action, err)
	}
	if list == nil {
		return sendDelegateResponse{}, fmt.Errorf("%s: WhatsApp answered without a blocklist, so it may still have gone through; check before retrying", action)
	}
	blocked := blocklistHolds(ctx, client, list, jid)
	if blocked != want {
		// Not a refusal: the request went out, and the answer says what holds.
		state := "not blocked"
		if blocked {
			state = "blocked"
		}
		return sendDelegateResponse{
			OK: false, Code: blockNotApplied, JID: jid.String(), Blocked: &blocked,
			Error: fmt.Sprintf("%s: %s: WhatsApp took the request, but the blocklist it answered with lists %s as %s", blockNotApplied, action, jid, state),
		}, nil
	}
	code := blockUnblocked
	if blocked {
		code = blockBlocked
	}
	return sendDelegateResponse{OK: true, Code: code, JID: jid.String(), Blocked: &blocked}, nil
}

// parseBlockTarget takes a user's phone-number or LID JID, never a name or a
// bare number: a fuzzy match must not pick whom a block reaches.
func parseBlockTarget(raw string) (types.JID, error) {
	if strings.TrimSpace(raw) == "" {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid is required")
	}
	jid, err := types.ParseJID(raw)
	if err != nil || raw != strings.TrimSpace(raw) || jid.User == "" ||
		(jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid must be a user's JID, such as 15551234567@s.whatsapp.net or its @lid form, got %q", raw)
	}
	return jid.ToNonAD(), nil
}

// blocklistHolds says whether the blocklist lists the user under its JID or
// its other form: WhatsApp keys the list by LID and may add the phone number.
func blocklistHolds(ctx context.Context, client blockClient, list *types.Blocklist, jid types.JID) bool {
	forms := []types.JID{jid}
	switch jid.Server {
	case types.DefaultUserServer:
		if lid := client.ResolvePNToLID(ctx, jid); lid.Server == types.HiddenUserServer {
			forms = append(forms, lid)
		}
	case types.HiddenUserServer:
		if pn := client.ResolveLIDToPN(ctx, jid); pn.Server == types.DefaultUserServer {
			forms = append(forms, pn)
		}
	}
	for _, item := range list.Items {
		for _, form := range forms {
			if sameUser(item.LID, form) || sameUser(item.PN, form) {
				return true
			}
		}
	}
	return false
}

func sameUser(a, b types.JID) bool {
	return a.User != "" && a.User == b.User && a.Server == b.Server
}
