package wa

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// ErrNotSubmitted marks a delete that failed before it was sent to WhatsApp.
var ErrNotSubmitted = errors.New("the delete was not sent")

// DeleteMessageForMeOnce submits a message delete for this account once.
func (c *Client) DeleteMessageForMeOnce(ctx context.Context, info types.MessageInfo) error {
	return c.sendDeleteOnce(ctx, buildDeleteForMePatch(info, false))
}

// DeleteChatOnce submits a chat delete for this account once, through the given
// last message, keeping media already saved on the phone. lastMsgTS must be
// set: whatsmeow reads a zero time as now, which would reach past the caller's
// last message.
func (c *Client) DeleteChatOnce(ctx context.Context, target types.JID, lastMsgTS time.Time, lastMsgKey *waCommon.MessageKey) error {
	if lastMsgTS.IsZero() {
		return fmt.Errorf("%w: the last message's time is required for %s", ErrNotSubmitted, target)
	}
	return c.sendDeleteOnce(ctx, appstate.BuildDeleteChat(target, lastMsgTS, lastMsgKey, false))
}

// sendDeleteOnce submits one mutation and stops at acknowledgement.
// SendAppState retries a conflict and its IQ can replay after reconnect.
// Neither retry can recheck the target. The app owns the post-write fetch.
// An error before the submission is ErrNotSubmitted.
func (c *Client) sendDeleteOnce(ctx context.Context, patch appstate.PatchInfo) error {
	cli := c.connectedClient()
	if cli == nil {
		return fmt.Errorf("%w: %w", ErrNotSubmitted, ErrNotConnected)
	}
	name := string(patch.Type)
	collection, err := encodeDelete(ctx, cli, patch)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSubmitted, err)
	}
	resp, err := cli.DangerousInternals().SendIQ(ctx, whatsmeow.DangerousInfoQuery{
		Namespace: "w:sync:app:state", Type: "set", To: types.ServerJID, NoRetry: true,
		Content: []waBinary.Node{{Tag: "sync", Content: []waBinary.Node{collection}}},
	})
	if err != nil {
		return err
	}
	result, ok := resp.GetOptionalChildByTag("sync", "collection")
	if !ok || result.Attrs["name"] != name {
		return fmt.Errorf("missing acknowledgement for %s", name)
	}
	if _, failed := result.GetOptionalChildByTag("error"); failed || result.Attrs["type"] == "error" {
		return fmt.Errorf("WhatsApp rejected the account-only delete: %w", whatsmeow.ErrAppStateUpdate)
	}
	return nil
}

// encodeDelete also fails when ctx has ended, so that such a delete is not sent.
func encodeDelete(ctx context.Context, cli *whatsmeow.Client, patch appstate.PatchInfo) (waBinary.Node, error) {
	name := string(patch.Type)
	version, hash, err := cli.Store.AppState.GetAppStateVersion(ctx, name)
	if err != nil {
		return waBinary.Node{}, err
	}
	keyID, err := cli.Store.AppStateKeys.GetLatestAppStateSyncKeyID(ctx)
	if err != nil {
		return waBinary.Node{}, err
	}
	if len(keyID) == 0 {
		return waBinary.Node{}, fmt.Errorf("no app state key available")
	}
	state := appstate.HashState{Version: version, Hash: hash}
	encoded, err := appstate.NewProcessor(cli.Store, waLog.Noop).EncodePatch(ctx, keyID, state, patch)
	if err != nil {
		return waBinary.Node{}, err
	}
	return waBinary.Node{
		Tag:     "collection",
		Attrs:   waBinary.Attrs{"name": name, "version": version, "return_snapshot": false},
		Content: []waBinary.Node{{Tag: "patch", Content: encoded}},
	}, ctx.Err()
}
