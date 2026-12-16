package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

const (
	groupCreateKind     = "group_create"
	groupInviteLinkKind = "group_invite_link"
	groupInfoKind       = "group_info"
)

// groupDelegateClient is the part of the WhatsApp client that group creation
// and invite links use, on the direct path and inside a running sync.
type groupDelegateClient interface {
	groupJIDResolver
	CreateGroup(context.Context, wa.CreateGroupRequest) (*types.GroupInfo, error)
	GetGroupInviteLink(context.Context, types.JID, bool) (string, error)
}

// groupInfoClient is the part of the WhatsApp client that `groups info` uses,
// on the direct path and inside a running sync.
type groupInfoClient interface {
	groupJIDResolver
	GetGroupInfo(context.Context, types.JID) (*types.GroupInfo, error)
}

type groupCreateOptions struct {
	name         string
	users        []string
	announceOnly bool
	locked       bool
	joinApproval bool
	community    bool
	linkedParent string
}

func (o groupCreateOptions) validate() error {
	if strings.TrimSpace(o.name) == "" {
		return fmt.Errorf("--name is required")
	}
	if o.community && strings.TrimSpace(o.linkedParent) != "" {
		return fmt.Errorf("--community and --linked-parent cannot be combined")
	}
	return nil
}

func (o groupCreateOptions) delegateRequest() sendDelegateRequest {
	return sendDelegateRequest{
		Kind:              groupCreateKind,
		Name:              o.name,
		Users:             o.users,
		GroupAnnounceOnly: o.announceOnly,
		GroupLocked:       o.locked,
		GroupJoinApproval: o.joinApproval,
		GroupCommunity:    o.community,
		GroupLinkedParent: o.linkedParent,
	}
}

func groupCreateOptionsFromRequest(req sendDelegateRequest) groupCreateOptions {
	return groupCreateOptions{
		name:         req.Name,
		users:        req.Users,
		announceOnly: req.GroupAnnounceOnly,
		locked:       req.GroupLocked,
		joinApproval: req.GroupJoinApproval,
		community:    req.GroupCommunity,
		linkedParent: req.GroupLinkedParent,
	}
}

// createGroup creates the group on WhatsApp and persists the returned info,
// so a group created through a running sync lands in the same local store.
func createGroup(ctx context.Context, client groupDelegateClient, db *store.DB, opts groupCreateOptions) (*types.GroupInfo, error) {
	participants, err := parseGroupUserJIDs(opts.users)
	if err != nil {
		return nil, err
	}
	var parentJID types.JID
	if strings.TrimSpace(opts.linkedParent) != "" {
		parentJID, err = parseGroupJID(opts.linkedParent)
		if err != nil {
			return nil, fmt.Errorf("parse --linked-parent: %w", err)
		}
	}
	info, err := client.CreateGroup(ctx, wa.CreateGroupRequest{
		Name:                   opts.name,
		Participants:           participants,
		IsAnnounce:             opts.announceOnly,
		IsLocked:               opts.locked,
		IsJoinApprovalRequired: opts.joinApproval,
		IsParent:               opts.community,
		LinkedParentJID:        parentJID,
	})
	if err != nil {
		return nil, err
	}
	if info != nil && db != nil {
		_ = persistGroupInfo(ctx, db, client, info)
	}
	return info, nil
}

func writeGroupCreateResult(flags *rootFlags, info *types.GroupInfo) error {
	if flags.asJSON {
		return out.WriteJSON(os.Stdout, info)
	}
	if info == nil {
		fmt.Fprintln(os.Stdout, "OK")
		return nil
	}
	fmt.Fprintf(os.Stdout, "JID: %s\nName: %s\n", info.JID.String(), sanitize(info.GroupName.Name))
	return nil
}

func writeGroupInviteLinkResult(flags *rootFlags, jid, link string, revoked bool) error {
	if flags.asJSON {
		body := map[string]any{"jid": jid, "link": link}
		if revoked {
			body["revoked"] = true
		}
		return out.WriteJSON(os.Stdout, body)
	}
	fmt.Fprintln(os.Stdout, link)
	return nil
}

// executeDelegatedGroupCreate runs `groups create` on the follow process,
// which owns the store lock and the connected session. It validates the
// request like the command does, so a hand-written client gets the same errors.
func executeDelegatedGroupCreate(ctx context.Context, client groupDelegateClient, db *store.DB, req sendDelegateRequest) (sendDelegateResponse, error) {
	opts := groupCreateOptionsFromRequest(req)
	if err := opts.validate(); err != nil {
		return sendDelegateResponse{}, err
	}
	info, err := createGroup(ctx, client, db, opts)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, Group: info}, nil
}

// executeDelegatedGroupInviteLink runs `groups invite link get` (reset=false)
// or `revoke` (reset=true) on the follow process.
func executeDelegatedGroupInviteLink(ctx context.Context, client groupDelegateClient, req sendDelegateRequest) (sendDelegateResponse, error) {
	if strings.TrimSpace(req.To) == "" {
		return sendDelegateResponse{}, fmt.Errorf("--jid is required")
	}
	gjid, err := parseGroupJID(req.To)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	link, err := client.GetGroupInviteLink(ctx, gjid, req.GroupResetInvite)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, To: gjid.String(), Link: link}, nil
}

// lookupGroupInfo asks WhatsApp for the group's current info.
func lookupGroupInfo(ctx context.Context, client groupInfoClient, gjid types.JID) (*types.GroupInfo, error) {
	info, err := client.GetGroupInfo(ctx, gjid)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, fmt.Errorf("group info not found for %s", gjid.String())
	}
	return info, nil
}

// liveGroupInfoOwner is the running sync's group-info owner. It fetches the
// group live, never from its reuse cache, and stores the answer in the same
// order as group-change invalidation, so a reply that was in flight across a
// change cannot overwrite the newer stored roster.
type liveGroupInfoOwner interface {
	LookupGroupInfoLive(context.Context, types.JID) (app.LiveGroupInfo, error)
}

// executeDelegatedGroupInfo runs `groups info` on the follow process, which
// owns the store lock and the connected session. It is a lookup: like
// profile picture-info it skips the send queue and pacing (see
// handleSendDelegateConn) but keeps the caller's deadline.
func executeDelegatedGroupInfo(ctx context.Context, owner liveGroupInfoOwner, req sendDelegateRequest) (sendDelegateResponse, error) {
	if strings.TrimSpace(req.To) == "" {
		return sendDelegateResponse{}, fmt.Errorf("--jid is required")
	}
	gjid, err := parseGroupJID(req.To)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	live, err := owner.LookupGroupInfoLive(ctx, gjid)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	resp := sendDelegateResponse{OK: true, To: gjid.String(), Group: live.Info}
	// An answer that was not stored still answers the lookup; the caller
	// warns that the local copy was not updated.
	switch {
	case errors.Is(live.StoreErr, app.ErrGroupInfoSuperseded):
		resp.GroupInfoSuperseded = true
	case live.StoreErr != nil:
		resp.StoreWarning = live.StoreErr.Error()
	}
	return resp, nil
}

// warnGroupInfoStoreFailure reports that the live answer was printed but the
// local copy could not be updated, so offline reads may still be stale, and
// says what to do next.
func warnGroupInfoStoreFailure(w io.Writer, jid, msg string) {
	if msg == "" {
		return
	}
	fmt.Fprintf(w, "warning: group info fetched but the local store was not updated: %s\n", msg)
	fmt.Fprintf(w, "hint: offline reads such as `wacli groups participants list` may be stale; check that the store directory is writable and has free disk space, then run `wacli groups info --jid %s` again\n", jid)
}

// warnGroupInfoSuperseded reports a delegated answer that the running sync
// did not store because the group changed while it was in flight.
func warnGroupInfoSuperseded(w io.Writer, jid string, superseded bool) {
	if !superseded {
		return
	}
	fmt.Fprintf(w, "warning: the group changed while this lookup was in flight; the running sync kept its newer local copy and the output above may already be outdated\n")
	fmt.Fprintf(w, "hint: run `wacli groups info --jid %s` again for the current state\n", jid)
}

// explainGroupDelegateError turns an older daemon's rejection into the action to take.
func explainGroupDelegateError(err error, kind, command string) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), kind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support delegated %s; restart `wacli sync` after upgrading, then run this again: %w", command, err)
}
