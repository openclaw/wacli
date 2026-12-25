package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// leaveGroupKind is the delegate kind `groups leave` sends to a running sync.
// It requires confirm: true, the command's --confirm.
const leaveGroupKind = "leave_group"

// The codes a leave answers with, beside delegateInvalidRequest and
// delegateNotFound.
const (
	leaveGroupLeft       = "left"
	leaveGroupNotAMember = "not_a_member"
)

// leaveGroupClient is the part of the WhatsApp client a leave uses, on the
// direct path and inside a running sync.
type leaveGroupClient interface {
	LinkedJID() string
	LinkedLID() string
	GroupInfoSnapshot(context.Context, types.JID) (*types.GroupInfo, error)
	LeaveGroup(context.Context, types.JID) error
}

type leaveGroupStore interface {
	// held is false when the store has no such group to mark.
	MarkGroupLeft(jid types.JID, leftAt time.Time) (held bool, err error)
}

func newGroupsLeaveCmd(flags *rootFlags) *cobra.Command {
	var jidStr string
	var confirm bool
	cmd := &cobra.Command{
		Use:   "leave --jid GROUP_JID --confirm",
		Short: "Leave a group",
		Long: "Leave a group, like the app's \"Exit group\". It changes the account on the phone and every linked device, " +
			"so it refuses to run without --confirm. While a same-store `sync --follow` owns the store lock, the command is delegated to it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
			}
			if err := requireConfirmFlag(confirm, "groups leave"); err != nil {
				return err
			}
			if strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--jid is required")
			}
			gjid, err := parseLeaveTarget(jidStr)
			if err != nil {
				return err
			}
			return runGroupsLeave(flags, gjid)
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "group JID (…@g.us)")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "confirm the account change; the command refuses without it")
	return cmd
}

func runGroupsLeave(flags *rootFlags, gjid types.JID) error {
	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()

	a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
		// A running `sync --follow` holds the store lock: ask it, on its
		// live connection, instead of failing.
		resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
			Kind:    leaveGroupKind,
			JID:     gjid.String(),
			Confirm: new(true),
		})
		if !delegated {
			return err
		}
		if delegateErr != nil {
			return explainGroupDelegateError(delegateErr, leaveGroupKind, "groups leave")
		}
		if resp.Code != leaveGroupLeft {
			return fmt.Errorf("the running sync process did not say whether it left %s; restart `wacli sync` after upgrading", gjid)
		}
		warnLeaveStoreFailure(resp.StoreWarning)
		return writeGroupLeaveResult(flags, gjid)
	})
	if a == nil {
		return err
	}
	defer closeApp(a, lk)

	if err := connectAuthenticated(ctx, a); err != nil {
		return err
	}
	resp, err := leaveGroup(ctx, a.WA(), a, gjid)
	if err != nil {
		return err
	}
	warnLeaveStoreFailure(resp.StoreWarning)
	return writeGroupLeaveResult(flags, gjid)
}

func writeGroupLeaveResult(flags *rootFlags, gjid types.JID) error {
	if flags.asJSON {
		return out.WriteJSON(os.Stdout, map[string]any{"jid": gjid.String(), "left": true})
	}
	fmt.Fprintln(os.Stdout, "OK")
	return nil
}

func warnLeaveStoreFailure(msg string) {
	if msg != "" {
		fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	}
}

// executeDelegatedLeaveGroup runs `groups leave` on the follow process. Like the
// other group operations it takes a send slot and is paced (#551).
func executeDelegatedLeaveGroup(ctx context.Context, client leaveGroupClient, db leaveGroupStore, req sendDelegateRequest) (sendDelegateResponse, error) {
	gjid, err := parseLeaveRequest(req)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return leaveGroup(ctx, client, db, gjid)
}

// parseLeaveRequest refuses a request without confirm: true and validates the
// rest like the command does.
func parseLeaveRequest(req sendDelegateRequest) (types.JID, error) {
	if err := requireDelegateConfirm(req, "groups leave"); err != nil {
		return types.JID{}, err
	}
	return parseLeaveTarget(req.JID)
}

// parseLeaveTarget takes a group JID only.
func parseLeaveTarget(raw string) (types.JID, error) {
	if strings.TrimSpace(raw) == "" {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid is required")
	}
	gjid, err := parseGroupJID(raw)
	if err != nil {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid must be a group JID ending in @g.us, got %q", raw)
	}
	return gjid, nil
}

// leaveGroup asks WhatsApp for the group first, a read: the answer to a leave
// says neither whether the group exists nor whether this account is in it, and
// the group query does. The query is a snapshot: a lookup that replaced the send
// roster could undo a membership change the running sync has just applied. Then
// it leaves and marks the group left locally.
func leaveGroup(ctx context.Context, client leaveGroupClient, db leaveGroupStore, gjid types.JID) (sendDelegateResponse, error) {
	if _, err := client.GroupInfoSnapshot(ctx, gjid); err != nil {
		switch {
		case errors.Is(err, whatsmeow.ErrIQNotFound):
			return sendDelegateResponse{}, refuseDelegated(delegateNotFound, "WhatsApp has no group %s", gjid)
		case errors.Is(err, whatsmeow.ErrIQForbidden):
			return sendDelegateResponse{}, refuseDelegated(leaveGroupNotAMember, "this account is not a member of %s", gjid)
		}
		return sendDelegateResponse{}, withFate(fmt.Errorf("leave %s: looking up the group failed, so it was not left: %w", gjid, err))
	}
	if err := client.LeaveGroup(ctx, gjid); err != nil {
		if err = settleFailedLeave(ctx, client, gjid, err); err != nil {
			return sendDelegateResponse{}, err
		}
	}
	resp := sendDelegateResponse{OK: true, Code: leaveGroupLeft, JID: gjid.String()}
	held, err := db.MarkGroupLeft(gjid, time.Now().UTC())
	if err == nil && !held {
		err = errors.New("the store does not hold this group")
	}
	if err != nil {
		resp.StoreWarning = fmt.Sprintf("left %s, but could not record it in the local store: %v", gjid, err)
	}
	return resp, nil
}

// settleFailedLeave finds out what became of a leave that failed with leaveErr;
// nil means the group was left. A 4xx may refuse whatsmeow's second attempt at a
// leave whose first went through before the connection dropped, so the group is
// looked up again.
func settleFailedLeave(ctx context.Context, client leaveGroupClient, gjid types.JID, leaveErr error) error {
	action := "leave " + gjid.String()
	if !isWireRefusal(leaveErr) {
		return explainWireFailure(action, leaveErr)
	}
	member, err := inGroup(ctx, client, gjid)
	switch {
	case err != nil:
		return withFate(fmt.Errorf("%s: WhatsApp refused it, but an earlier attempt may still have gone through, and looking up the group again did not tell (%w); check before retrying: %w", action, err, leaveErr))
	case member:
		return explainWireRefusal(action, leaveErr)
	}
	return nil
}

// inGroup asks WhatsApp whether this account is in the group. A member list
// without the account is no answer: WhatsApp may show only a part of it.
func inGroup(ctx context.Context, client leaveGroupClient, gjid types.JID) (bool, error) {
	info, err := client.GroupInfoSnapshot(ctx, gjid)
	if errors.Is(err, whatsmeow.ErrIQNotFound) || errors.Is(err, whatsmeow.ErrIQForbidden) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, own := range []string{client.LinkedJID(), client.LinkedLID()} {
		self, err := types.ParseJID(own)
		if err != nil {
			return false, fmt.Errorf("reading this account's own JID: %w", err)
		}
		for _, member := range info.Participants {
			if sameUser(member.JID, self) || sameUser(member.LID, self) || sameUser(member.PhoneNumber, self) {
				return true, nil
			}
		}
	}
	return false, errors.New("its member list does not show this account")
}
