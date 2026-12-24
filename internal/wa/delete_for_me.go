package wa

import (
	"context"
	"fmt"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// DeleteMessageForMeOnce submits one mutation and stops at acknowledgement.
// SendAppState retries a conflict and its IQ can replay after reconnect.
// Neither retry can revalidate the bound row. The app owns the post-write fetch.
func (c *Client) DeleteMessageForMeOnce(ctx context.Context, info types.MessageInfo) error {
	cli := c.connectedClient()
	if cli == nil {
		return ErrNotConnected
	}
	patch := buildDeleteForMePatch(info, false)
	name := string(patch.Type)
	version, hash, err := cli.Store.AppState.GetAppStateVersion(ctx, name)
	if err != nil {
		return err
	}
	keyID, err := cli.Store.AppStateKeys.GetLatestAppStateSyncKeyID(ctx)
	if err != nil {
		return err
	}
	if len(keyID) == 0 {
		return fmt.Errorf("no app state key available")
	}
	state := appstate.HashState{Version: version, Hash: hash}
	encoded, err := appstate.NewProcessor(cli.Store, waLog.Noop).EncodePatch(ctx, keyID, state, patch)
	if err != nil {
		return err
	}
	collection := waBinary.Node{
		Tag:     "collection",
		Attrs:   waBinary.Attrs{"name": name, "version": version, "return_snapshot": false},
		Content: []waBinary.Node{{Tag: "patch", Content: encoded}},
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
