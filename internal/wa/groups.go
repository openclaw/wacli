package wa

import (
	"context"
	"fmt"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

type CreateGroupRequest struct {
	Name                   string
	Participants           []types.JID
	IsAnnounce             bool
	IsLocked               bool
	IsJoinApprovalRequired bool
	IsParent               bool
	LinkedParentJID        types.JID
}

func (c *Client) CreateGroup(ctx context.Context, req CreateGroupRequest) (*types.GroupInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.CreateGroup(ctx, whatsmeow.ReqCreateGroup{
		Name:         req.Name,
		Participants: req.Participants,
		GroupAnnounce: types.GroupAnnounce{
			IsAnnounce: req.IsAnnounce,
		},
		GroupLocked: types.GroupLocked{
			IsLocked: req.IsLocked,
		},
		GroupMembershipApprovalMode: types.GroupMembershipApprovalMode{
			IsJoinApprovalRequired: req.IsJoinApprovalRequired,
		},
		GroupParent: types.GroupParent{
			IsParent: req.IsParent,
		},
		GroupLinkedParent: types.GroupLinkedParent{
			LinkedParentJID: req.LinkedParentJID,
		},
	})
}

func (c *Client) GetJoinedGroups(ctx context.Context) ([]*types.GroupInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetJoinedGroups(ctx)
}

func (c *Client) SetGroupName(ctx context.Context, jid types.JID, name string) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.SetGroupName(ctx, jid, name)
}

func (c *Client) SetGroupTopic(ctx context.Context, jid types.JID, topic string) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.SetGroupTopic(ctx, jid, "", "", topic)
}

func (c *Client) SetGroupAnnounce(ctx context.Context, jid types.JID, announce bool) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.SetGroupAnnounce(ctx, jid, announce)
}

func (c *Client) SetGroupLocked(ctx context.Context, jid types.JID, locked bool) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.SetGroupLocked(ctx, jid, locked)
}

// SetGroupPhoto sets the picture of a group or community the account administers.
// avatar must be JPEG bytes; pass nil to remove the picture.
// Returns the new picture ID assigned by WhatsApp, or "remove".
func (c *Client) SetGroupPhoto(ctx context.Context, jid types.JID, avatar []byte) (string, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	return cli.SetGroupPhoto(ctx, jid, avatar)
}

// SetGroupJoinApproval sets whether new members need an admin's approval to join.
func (c *Client) SetGroupJoinApproval(ctx context.Context, jid types.JID, required bool) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.SetGroupJoinApprovalMode(ctx, jid, required)
}

// SetGroupAdminAdd sets whether only admins (true) or every member (false) can add people.
func (c *Client) SetGroupAdminAdd(ctx context.Context, jid types.JID, adminsOnly bool) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	mode := types.GroupMemberAddModeAllMember
	if adminsOnly {
		mode = types.GroupMemberAddModeAdmin
	}
	return cli.SetGroupMemberAddMode(ctx, jid, mode)
}

// LinkGroup moves an existing group into a community the account administers.
func (c *Client) LinkGroup(ctx context.Context, community, group types.JID) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.LinkGroup(ctx, community, group)
}

// UnlinkGroup takes a group out of a community; the group itself stays.
func (c *Client) UnlinkGroup(ctx context.Context, community, group types.JID) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.UnlinkGroup(ctx, community, group)
}

// GetSubGroups lists the groups of a community, live.
func (c *Client) GetSubGroups(ctx context.Context, community types.JID) ([]*types.GroupLinkTarget, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetSubGroups(ctx, community)
}

type GroupParticipantAction string

const (
	GroupParticipantAdd     GroupParticipantAction = "add"
	GroupParticipantRemove  GroupParticipantAction = "remove"
	GroupParticipantPromote GroupParticipantAction = "promote"
	GroupParticipantDemote  GroupParticipantAction = "demote"
)

func (c *Client) UpdateGroupParticipants(ctx context.Context, group types.JID, users []types.JID, action GroupParticipantAction) ([]types.GroupParticipant, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}

	var a whatsmeow.ParticipantChange
	switch action {
	case GroupParticipantAdd:
		a = whatsmeow.ParticipantChangeAdd
	case GroupParticipantRemove:
		a = whatsmeow.ParticipantChangeRemove
	case GroupParticipantPromote:
		a = whatsmeow.ParticipantChangePromote
	case GroupParticipantDemote:
		a = whatsmeow.ParticipantChangeDemote
	default:
		return nil, fmt.Errorf("unknown participant action: %s", action)
	}

	return cli.UpdateGroupParticipants(ctx, group, users, a)
}

type GroupParticipantRequestAction string

const (
	GroupParticipantRequestApprove GroupParticipantRequestAction = "approve"
	GroupParticipantRequestReject  GroupParticipantRequestAction = "reject"
)

func (c *Client) GetGroupRequestParticipants(ctx context.Context, group types.JID) ([]types.GroupParticipantRequest, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}
	return cli.GetGroupRequestParticipants(ctx, group)
}

func (c *Client) UpdateGroupRequestParticipants(ctx context.Context, group types.JID, users []types.JID, action GroupParticipantRequestAction) ([]types.GroupParticipant, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}

	var a whatsmeow.ParticipantRequestChange
	switch action {
	case GroupParticipantRequestApprove:
		a = whatsmeow.ParticipantChangeApprove
	case GroupParticipantRequestReject:
		a = whatsmeow.ParticipantChangeReject
	default:
		return nil, fmt.Errorf("unknown participant request action: %s", action)
	}

	return cli.UpdateGroupRequestParticipants(ctx, group, users, a)
}

func (c *Client) GetGroupInviteLink(ctx context.Context, group types.JID, reset bool) (string, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	return cli.GetGroupInviteLink(ctx, group, reset)
}

func (c *Client) JoinGroupWithLink(ctx context.Context, code string) (types.JID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return types.JID{}, fmt.Errorf("not connected")
	}
	return cli.JoinGroupWithLink(ctx, code)
}

func (c *Client) LeaveGroup(ctx context.Context, group types.JID) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	return cli.LeaveGroup(ctx, group)
}

// GroupInfoSnapshot uses the same query and decoder as GetGroupInfo without
// replacing the SDK's send roster before sync has checked for newer updates.
func (c *Client) GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return nil, ErrNotConnected
	}
	sdk := cli.DangerousInternals()
	reply, err := sdk.SendGroupIQ(ctx, "get", jid, waBinary.Node{Tag: "query", Attrs: waBinary.Attrs{"request": "interactive"}})
	if err != nil {
		return nil, err
	}
	group, ok := reply.GetOptionalChildByTag("group")
	if !ok {
		return nil, fmt.Errorf("group info not found for %s", jid)
	}
	return sdk.ParseGroupNode(&group)
}

// StoreGroupIdentities preserves the identity updates normally made by
// whatsmeow.GetGroupInfo, independently of the SDK's send roster.
func (c *Client) StoreGroupIdentities(ctx context.Context, info *types.GroupInfo) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || cli.Store == nil {
		return ErrNotConnected
	}
	var mappings []waStore.LIDMapping
	var redacted []waStore.RedactedPhoneEntry
	add := func(lid, phone types.JID) {
		if lid.Server == types.HiddenUserServer && phone.Server == types.DefaultUserServer && lid.User != "" && phone.User != "" {
			mappings = append(mappings, waStore.LIDMapping{LID: lid.ToNonAD(), PN: phone.ToNonAD()})
		}
	}
	for _, p := range info.Participants {
		lid := p.LID
		if lid.IsEmpty() && p.JID.Server == types.HiddenUserServer {
			lid = p.JID
		}
		add(lid, p.PhoneNumber)
		if p.DisplayName != "" && !lid.IsEmpty() {
			redacted = append(redacted, waStore.RedactedPhoneEntry{JID: lid.ToNonAD(), RedactedPhone: p.DisplayName})
		}
	}
	if len(mappings) != 0 {
		if err := cli.Store.LIDs.PutManyLIDMappings(ctx, mappings); err != nil {
			return err
		}
	}
	if len(redacted) != 0 {
		return cli.Store.Contacts.PutManyRedactedPhones(ctx, redacted)
	}
	return nil
}
