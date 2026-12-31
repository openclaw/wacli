package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/openclaw/wacli/internal/out"
	"github.com/spf13/cobra"
	"go.mau.fi/whatsmeow/types"
)

// blockKind is the delegate kind `contacts block` and `contacts unblock` send
// to a running sync. It requires confirm: true, the command's --confirm.
const blockKind = "block"

// The codes a block answers with, beside the refusals delegateInvalidRequest
// and delegateNotFound: the user's state in the blocklist WhatsApp answered
// with, or blockNotApplied (ok false, with `blocked`) when that state is not
// the one asked for.
const (
	blockBlocked    = "blocked"
	blockUnblocked  = "unblocked"
	blockNotApplied = "not_applied"
)

// blockClient is the part of the WhatsApp client a block uses, on the direct
// path and inside a running sync.
type blockClient interface {
	UpdateBlocklist(context.Context, types.JID, bool) (*types.Blocklist, error)
	GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error)
	CachedPNToLID(context.Context, types.JID) types.JID
	ResolveLIDToPN(context.Context, types.JID) types.JID
}

// blockResult is the commands' JSON output, the same on both paths.
type blockResult struct {
	JID     string `json:"jid"`
	Blocked bool   `json:"blocked"`
}

func newContactsBlockCmd(flags *rootFlags, block bool) *cobra.Command {
	verb, short := "block", "Block a user on your WhatsApp account"
	if !block {
		verb, short = "unblock", "Unblock a user on your WhatsApp account"
	}
	command := "contacts " + verb
	var jidStr string
	var confirm bool
	cmd := &cobra.Command{
		Use:   verb + " --jid USER_JID --confirm",
		Short: short,
		Long: short + ", like the app's " + verb + " action. It changes the account on the phone and every linked device, " +
			"so it refuses to run without --confirm. --jid takes the user's phone-number JID or its @lid form, never a name or a bare number. " +
			"While a same-store `sync --follow` owns the store lock, the command is delegated to it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := flags.requireWritable(); err != nil {
				return err
			}
			if err := requireConfirmFlag(confirm, command); err != nil {
				return err
			}
			if strings.TrimSpace(jidStr) == "" {
				return fmt.Errorf("--jid is required")
			}
			jid, err := parseBlockTarget(jidStr)
			if err != nil {
				return err
			}
			return runContactsBlock(flags, command, jid, block)
		},
	}
	cmd.Flags().StringVar(&jidStr, "jid", "", "user JID (…@s.whatsapp.net or …@lid)")
	cmd.Flags().BoolVar(&confirm, "confirm", false, "confirm the account change; the command refuses without it")
	return cmd
}

func runContactsBlock(flags *rootFlags, command string, jid types.JID, block bool) error {
	ctx, cancel := withTimeout(context.Background(), flags)
	defer cancel()

	a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, err error) error {
		// A running `sync --follow` holds the store lock: ask it, on its
		// live connection, instead of failing.
		resp, delegated, delegateErr := tryDelegateSend(ctx, flags, err, sendDelegateRequest{
			Kind:    blockKind,
			JID:     jid.String(),
			Block:   &block,
			Confirm: new(true),
		})
		if !delegated {
			return err
		}
		if delegateErr != nil {
			return explainGroupDelegateError(delegateErr, blockKind, command)
		}
		if resp.Blocked == nil {
			return fmt.Errorf("the running sync process did not say whether %s is blocked; restart `wacli sync` after upgrading", jid)
		}
		return writeBlockResult(flags, blockResult{JID: resp.JID, Blocked: *resp.Blocked})
	})
	if a == nil {
		return err
	}
	defer closeApp(a, lk)

	if err := connectAuthenticated(ctx, a); err != nil {
		return err
	}
	resp, err := blockUser(ctx, a.WA(), jid, block)
	if err != nil {
		return err
	}
	if !resp.OK {
		// The same words a delegated not_applied prints.
		return errors.New(resp.Error)
	}
	return writeBlockResult(flags, blockResult{JID: resp.JID, Blocked: *resp.Blocked})
}

func writeBlockResult(flags *rootFlags, result blockResult) error {
	if flags.asJSON {
		return out.WriteJSON(os.Stdout, result)
	}
	fmt.Fprintln(os.Stdout, "OK")
	return nil
}

// executeDelegatedBlock runs `contacts block` (block true) or `contacts
// unblock` on the follow process. It is a wire request like a send, so it takes
// a send slot and is paced.
func executeDelegatedBlock(ctx context.Context, client blockClient, req sendDelegateRequest) (sendDelegateResponse, error) {
	jid, block, err := parseBlockRequest(req)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return blockUser(ctx, client, jid, block)
}

// parseBlockRequest refuses a request without confirm: true and validates the
// rest like the command does.
func parseBlockRequest(req sendDelegateRequest) (jid types.JID, block bool, err error) {
	command := "contacts block"
	if req.Block != nil && !*req.Block {
		command = "contacts unblock"
	}
	if err := requireDelegateConfirm(req, command); err != nil {
		return types.JID{}, false, err
	}
	if jid, err = parseBlockTarget(req.JID); err != nil {
		return types.JID{}, false, err
	}
	if req.Block == nil {
		return types.JID{}, false, refuseDelegated(delegateInvalidRequest, "block must be true or false")
	}
	return jid, *req.Block, nil
}

// blockUser blocks (want true) or unblocks jid and answers the state the
// blocklist WhatsApp returns shows. A state other than the one asked for is
// not_applied: not a refusal, since the request went out.
func blockUser(ctx context.Context, client blockClient, jid types.JID, want bool) (sendDelegateResponse, error) {
	action := "block " + jid.String()
	if !want {
		action = "unblock " + jid.String()
	}
	lid, err := blockLID(ctx, client, action, jid)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	list, err := client.UpdateBlocklist(ctx, lid, want)
	if err != nil {
		return sendDelegateResponse{}, explainWireFailure(action, err)
	}
	if list == nil {
		return sendDelegateResponse{}, withFate(fmt.Errorf("%s: WhatsApp answered without a blocklist, so it may still have gone through; check before retrying", action))
	}
	blocked := blocklistHolds(ctx, client, list, jid, lid)
	if blocked != want {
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

// blockLID finds the LID WhatsApp keys the blocklist by. It is a step of its own
// because a failure here has sent nothing, which could not be told of the lookup
// UpdateBlocklist does for a number it has no LID for.
func blockLID(ctx context.Context, client blockClient, action string, jid types.JID) (types.JID, error) {
	if jid.Server == types.HiddenUserServer {
		return jid, nil
	}
	if lid := client.CachedPNToLID(ctx, jid); lid.Server == types.HiddenUserServer {
		return lid, nil
	}
	users, err := client.GetUserInfo(ctx, []types.JID{jid})
	if err != nil {
		return types.JID{}, withFate(fmt.Errorf("%s: looking up the user's LID failed, so nothing was sent; it is safe to run this again: %w", action, err))
	}
	lid := users[jid].LID
	if lid.IsEmpty() {
		return types.JID{}, refuseDelegated(delegateNotFound, "%s is not on WhatsApp", jid)
	}
	return lid, nil
}

// parseBlockTarget takes a user's phone-number or LID JID, never a name or a
// bare number: a fuzzy match must not pick whom a block reaches. ParseJID drops
// what follows a second "@", so that is refused here.
func parseBlockTarget(raw string) (types.JID, error) {
	if strings.TrimSpace(raw) == "" {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid is required")
	}
	jid, err := types.ParseJID(raw)
	if err != nil || raw != strings.TrimSpace(raw) || strings.Count(raw, "@") != 1 || !hasNumericUser(jid) ||
		(jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) {
		return types.JID{}, refuseDelegated(delegateInvalidRequest, "jid must be a user's JID, such as 15551234567@s.whatsapp.net or its @lid form, got %q", raw)
	}
	return jid.ToNonAD(), nil
}

// blocklistHolds says whether the blocklist lists the user under jid, the LID the
// request named, or the number known for it: WhatsApp keys the list by LID and
// may add the phone number.
func blocklistHolds(ctx context.Context, client blockClient, list *types.Blocklist, jid, lid types.JID) bool {
	forms := []types.JID{jid, lid}
	if jid.Server == types.HiddenUserServer {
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
