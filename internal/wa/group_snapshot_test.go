package wa

import (
	"go.mau.fi/whatsmeow/types"
	"testing"
)

func TestGroupSnapshotPreservesSDKMappings(t *testing.T) {
	c, err := New(Options{StorePath: newPairedSessionStore(t), KeyStateStore: newTestKeyStateStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	lid := types.NewJID("10001234", types.HiddenUserServer)
	phone := types.NewJID("15550001111", types.DefaultUserServer)
	group := &types.GroupInfo{Participants: []types.GroupParticipant{{JID: lid, PhoneNumber: phone, DisplayName: "Synthetic"}}}
	if err := c.StoreGroupIdentities(t.Context(), group); err != nil {
		t.Fatal(err)
	}
	if got := c.ResolveLIDToPN(t.Context(), lid); got != phone {
		t.Errorf("resolved %s, want %s", got, phone)
	}
}
