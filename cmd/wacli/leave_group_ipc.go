package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// leaveGroupKind is the delegate kind that leaves a group on the running sync
// process's connection. `groups leave` itself does not delegate.
const leaveGroupKind = "leave_group"

// The codes a leave_group request answers with, beside delegateNotFound.
const (
	leaveGroupLeft       = "left"
	leaveGroupNotAMember = "not_a_member"
)

type leaveGroupClient interface {
	GetGroupInfo(context.Context, types.JID) (*types.GroupInfo, error)
	LeaveGroup(context.Context, types.JID) error
}

type leaveGroupStore interface {
	MarkGroupLeft(jid string, leftAt time.Time) error
}

// executeDelegatedLeaveGroup leaves the group req.JID names. It asks WhatsApp
// for the group first, a read: the answer to a leave says neither whether the
// group exists nor whether this account is in it, and the group query does.
// Like the other group operations it takes a send slot and is paced (#551).
func executeDelegatedLeaveGroup(ctx context.Context, client leaveGroupClient, db leaveGroupStore, req sendDelegateRequest) (sendDelegateResponse, error) {
	if strings.TrimSpace(req.JID) == "" {
		return sendDelegateResponse{}, refuseDelegated(delegateInvalidRequest, "jid is required")
	}
	gjid, err := parseGroupJID(req.JID)
	if err != nil || gjid.User == "" {
		return sendDelegateResponse{}, refuseDelegated(delegateInvalidRequest, "jid must be a group JID ending in @g.us, got %q", req.JID)
	}
	if _, err := client.GetGroupInfo(ctx, gjid); err != nil {
		switch {
		case errors.Is(err, whatsmeow.ErrGroupNotFound):
			return sendDelegateResponse{}, refuseDelegated(delegateNotFound, "WhatsApp has no group %s", gjid)
		case errors.Is(err, whatsmeow.ErrNotInGroup):
			return sendDelegateResponse{}, refuseDelegated(leaveGroupNotAMember, "this account is not a member of %s", gjid)
		}
		// %v, not %w: the leave was never sent, whatever the deadline did.
		return sendDelegateResponse{}, fmt.Errorf("leave %s: looking up the group failed, so it was not left: %v", gjid, err)
	}
	if err := client.LeaveGroup(ctx, gjid); err != nil {
		return sendDelegateResponse{}, explainWireFailure("leave "+gjid.String(), err)
	}
	resp := sendDelegateResponse{OK: true, Code: leaveGroupLeft, JID: gjid.String()}
	if err := db.MarkGroupLeft(gjid.String(), time.Now().UTC()); err != nil {
		resp.StoreWarning = fmt.Sprintf("left %s, but could not record it in the local store: %v", gjid, err)
	}
	return resp, nil
}
