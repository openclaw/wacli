package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types"
)

type fakeGroupInfoClient struct {
	mu    sync.Mutex
	calls []types.JID
	info  *types.GroupInfo
	err   error
}

func (f *fakeGroupInfoClient) ResolveLIDToPN(_ context.Context, jid types.JID) types.JID { return jid }

func (f *fakeGroupInfoClient) GetGroupInfo(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, jid)
	return f.info, f.err
}

func (f *fakeGroupInfoClient) snapshot() []types.JID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]types.JID(nil), f.calls...)
}

func groupInfoFixture() *types.GroupInfo {
	gjid, _ := types.ParseJID(testGroupJID)
	return &types.GroupInfo{
		JID:              gjid,
		OwnerJID:         types.NewJID("15550000001", types.DefaultUserServer),
		GroupName:        types.GroupName{Name: "Fresh group"},
		GroupCreated:     time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC),
		ParticipantCount: 2,
		Participants: []types.GroupParticipant{
			{JID: types.NewJID("15550000001", types.DefaultUserServer), IsSuperAdmin: true},
			{JID: types.NewJID("15550000002", types.DefaultUserServer), IsAdmin: true},
		},
	}
}

// fakeGroupInfoOwner stands in for the sync's group-info owner: it asks the
// fake client and saves into db, or reports that the group changed while the
// lookup was in flight. internal/app tests the real ordering.
type fakeGroupInfoOwner struct {
	client     *fakeGroupInfoClient
	db         *store.DB
	superseded bool
}

func (o *fakeGroupInfoOwner) LookupGroupInfoLive(ctx context.Context, jid types.JID) (app.LiveGroupInfo, error) {
	info, err := lookupGroupInfo(ctx, o.client, jid)
	if err != nil {
		return app.LiveGroupInfo{}, err
	}
	if o.superseded {
		return app.LiveGroupInfo{Info: info, StoreErr: app.ErrGroupInfoSuperseded}, nil
	}
	var storeErr error
	if o.db != nil {
		storeErr = persistGroupInfo(ctx, o.db, o.client, info)
	}
	return app.LiveGroupInfo{Info: info, StoreErr: storeErr}, nil
}

func groupInfoOwnerExecutor(owner *fakeGroupInfoOwner) sendDelegateExecutor {
	return func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if req.Version != sendDelegateVersion || req.Kind != groupInfoKind {
			return sendDelegateResponse{}, fmt.Errorf("unexpected request version=%d kind=%q", req.Version, req.Kind)
		}
		return executeDelegatedGroupInfo(ctx, owner, req)
	}
}

func groupInfoExecutor(client *fakeGroupInfoClient, db *store.DB) sendDelegateExecutor {
	return groupInfoOwnerExecutor(&fakeGroupInfoOwner{client: client, db: db})
}

func groupInfoArgs(dir string, extra ...string) []string {
	args := []string{"--store", dir, "--timeout", "2s"}
	args = append(args, extra...)
	return append(args, "groups", "info", "--jid", testGroupJID)
}

func seedStaleGroupInfo(t *testing.T, db *store.DB) {
	t.Helper()
	if err := db.UpsertGroup(testGroupJID, "Stale group", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceGroupParticipants(testGroupJID, []store.GroupParticipant{{GroupJID: testGroupJID, UserJID: "15550000009@s.whatsapp.net", Role: "member"}}); err != nil {
		t.Fatal(err)
	}
}

func TestGroupsInfoDelegatesWhileSyncHoldsLock(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	client := &fakeGroupInfoClient{info: groupInfoFixture()}
	dir := startLockedGroupDelegate(t, groupInfoExecutor(client, openGroupDelegateTestDB(t)))

	stdout, stderr, err := runPresenceDelegateHelper(t, groupInfoArgs(dir, "--json"))
	if err != nil {
		t.Fatalf("groups info must delegate: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if calls := client.snapshot(); len(calls) != 1 || calls[0].String() != testGroupJID {
		t.Fatalf("GetGroupInfo calls = %v, want exactly the requested group", calls)
	}
	// The delegated JSON is byte-for-byte what the direct path prints.
	var want bytes.Buffer
	if err := out.WriteJSON(&want, client.info); err != nil {
		t.Fatal(err)
	}
	if commandStdout(stdout) != want.String() {
		t.Fatalf("JSON differs from the direct output:\n got %q\nwant %q", commandStdout(stdout), want.String())
	}
}

func TestGroupsInfoDelegatedTextOutput(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	client := &fakeGroupInfoClient{info: groupInfoFixture()}
	dir := startLockedGroupDelegate(t, groupInfoExecutor(client, openGroupDelegateTestDB(t)))

	stdout, stderr, err := runPresenceDelegateHelper(t, groupInfoArgs(dir))
	if err != nil {
		t.Fatalf("groups info must delegate: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
	for _, want := range []string{"JID: " + testGroupJID, "Name: Fresh group", "Participants: 2"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout %q lacks %q", stdout, want)
		}
	}
}

func TestDelegatedGroupInfoReplacesStoredParticipants(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	db := openGroupDelegateTestDB(t)
	seedStaleGroupInfo(t, db)
	client := &fakeGroupInfoClient{info: groupInfoFixture()}
	dir := startLockedGroupDelegate(t, groupInfoExecutor(client, db))

	resp, err := delegateSend(context.Background(), &rootFlags{storeDir: dir, timeout: 2 * time.Second}, sendDelegateRequest{Kind: groupInfoKind, To: testGroupJID})
	if err != nil || !resp.OK || resp.StoreWarning != "" {
		t.Fatalf("delegated lookup: response=%+v err=%v", resp, err)
	}
	groups, err := db.ListGroups("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Name != "Fresh group" || groups[0].OwnerJID != client.info.OwnerJID.String() {
		t.Fatalf("live group not persisted: %+v", groups)
	}
	ps, err := db.ListGroupParticipants(testGroupJID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range ps {
		got[p.UserJID] = p.Role
	}
	want := map[string]string{
		"15550000001@s.whatsapp.net": "superadmin",
		"15550000002@s.whatsapp.net": "admin",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("participants = %v, want %v (the stale member must disappear)", got, want)
	}
}

func TestGroupsInfoRejectsNonGroupJIDBeforeDelegating(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	for name, jid := range map[string]string{
		"user":            "15550000001@s.whatsapp.net",
		"garbage":         "not a jid@",
		"bare server":     "g.us",
		"no identifier":   "@g.us",
		"extra at":        "120363000000000001@g.us@extra",
		"bare identifier": "120363000000000001",
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeGroupInfoClient{info: groupInfoFixture()}
			received := make(chan string, 4)
			dir := startLockedGroupDelegate(t, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				received <- req.Kind
				return groupInfoExecutor(client, nil)(ctx, req)
			})
			args := groupInfoArgs(dir, "--json")
			args[len(args)-1] = jid
			stdout, stderr, err := runPresenceDelegateHelper(t, args)
			if err == nil || strings.Contains(stderr, "locked") {
				t.Fatalf("want local JID rejection, got %v stdout=%q stderr=%q", err, stdout, stderr)
			}
			select {
			case kind := <-received:
				t.Fatalf("invalid JID reached the delegate as %q", kind)
			default:
			}
			// A hand-written client gets the same validation from the daemon.
			if _, err := delegateSend(context.Background(), &rootFlags{storeDir: dir, timeout: 2 * time.Second}, sendDelegateRequest{Kind: groupInfoKind, To: jid}); err == nil {
				t.Fatal("daemon accepted a non-group JID")
			}
			if calls := client.snapshot(); len(calls) != 0 {
				t.Fatalf("invalid JID reached WhatsApp: %v", calls)
			}
		})
	}
}

func TestDelegatedGroupInfoLookupFailureLeavesStoreUntouched(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	db := openGroupDelegateTestDB(t)
	seedStaleGroupInfo(t, db)
	before, err := db.ListGroupParticipants(testGroupJID)
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeGroupInfoClient{err: errors.New("synthetic lookup failure")}
	dir := startLockedGroupDelegate(t, groupInfoExecutor(client, db))

	stdout, stderr, err := runPresenceDelegateHelper(t, groupInfoArgs(dir, "--json"))
	if err == nil || !strings.Contains(stderr, "synthetic lookup failure") {
		t.Fatalf("want the live error, not the stored copy: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if commandStdout(stdout) != "" {
		t.Fatalf("failure printed data: %q", stdout)
	}
	after, err := db.ListGroupParticipants(testGroupJID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed lookup changed the stored participants")
	}
}

func TestDelegatedGroupInfoWarnsWhenTheStoreIsNotUpdated(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	db := openGroupDelegateTestDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	client := &fakeGroupInfoClient{info: groupInfoFixture()}

	resp, err := executeDelegatedGroupInfo(context.Background(), &fakeGroupInfoOwner{client: client, db: db}, sendDelegateRequest{Version: sendDelegateVersion, Kind: groupInfoKind, To: testGroupJID})
	if err != nil || !resp.OK || resp.Group == nil || resp.StoreWarning == "" {
		t.Fatalf("want the live answer plus a store warning: resp=%+v err=%v", resp, err)
	}

	dir := startLockedGroupDelegate(t, groupInfoExecutor(client, db))
	stdout, stderr, err := runPresenceDelegateHelper(t, groupInfoArgs(dir, "--json"))
	if err != nil {
		t.Fatalf("a failed local save must not fail the lookup: %v stderr=%q", err, stderr)
	}
	for _, want := range []string{"local store was not updated", "hint:", "store directory is writable", "wacli groups info --jid " + testGroupJID} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr %q lacks %q", stderr, want)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(commandStdout(stdout)), &decoded); err != nil {
		t.Fatalf("stdout is not the group JSON: %v (%q)", err, stdout)
	}
	if _, ok := decoded["store_warning"]; ok {
		t.Fatal("the warning must stay on stderr so the JSON shape is unchanged")
	}
}

// The running sync did not store the answer because the group changed while
// it was in flight. The CLI still prints the live answer it got, warns on
// stderr with a next step, and the newer stored copy stays in place.
func TestGroupsInfoDelegatedSupersededAnswerKeepsNewerStoreAndWarns(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	db := openGroupDelegateTestDB(t)
	seedStaleGroupInfo(t, db)
	before, err := db.ListGroupParticipants(testGroupJID)
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeGroupInfoClient{info: groupInfoFixture()}
	dir := startLockedGroupDelegate(t, groupInfoOwnerExecutor(&fakeGroupInfoOwner{client: client, db: db, superseded: true}))

	stdout, stderr, err := runPresenceDelegateHelper(t, groupInfoArgs(dir, "--json"))
	if err != nil {
		t.Fatalf("a superseded save must not fail the lookup: %v stderr=%q", err, stderr)
	}
	var want bytes.Buffer
	if err := out.WriteJSON(&want, client.info); err != nil {
		t.Fatal(err)
	}
	if commandStdout(stdout) != want.String() {
		t.Fatalf("stdout must be the live answer:\n got %q\nwant %q", commandStdout(stdout), want.String())
	}
	for _, want := range []string{"group changed while this lookup was in flight", "hint:", "wacli groups info --jid " + testGroupJID} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr %q lacks %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "store directory is writable") {
		t.Fatalf("a superseded save is not a store failure: %q", stderr)
	}
	after, err := db.ListGroupParticipants(testGroupJID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("superseded answer changed the stored participants")
	}
}

func TestGroupInfoBypassesSendQueue(t *testing.T) {
	server, conn := net.Pipe()
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	client := &fakeGroupInfoClient{info: groupInfoFixture()}
	// An empty slot blocks every queued send, but not a lookup.
	go handleSendDelegateConn(context.Background(), server, groupInfoExecutor(client, nil), make(chan struct{}, 1), newSendPacer(sendSpacing{}))
	if err := json.NewEncoder(conn).Encode(sendDelegateRequest{Version: sendDelegateVersion, Kind: groupInfoKind, To: testGroupJID, TimeoutMS: 500}); err != nil {
		t.Fatal(err)
	}
	var resp sendDelegateResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Group == nil {
		t.Fatalf("lookup waited on the send queue: %+v", resp)
	}
}

func TestGroupsInfoDelegationHonorsCommandTimeout(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	reached := make(chan struct{}, 1)
	dir := startLockedGroupDelegate(t, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		reached <- struct{}{}
		<-ctx.Done()
		return sendDelegateResponse{}, ctx.Err()
	})
	args := groupInfoArgs(dir)
	args[3] = "700ms"
	start := time.Now()
	stdout, stderr, err := runPresenceDelegateHelper(t, args)
	if err == nil {
		t.Fatalf("want a timeout, got success stdout=%q stderr=%q", stdout, stderr)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("caller waited %s past its 700ms timeout", elapsed)
	}
	select {
	case <-reached:
	default:
		t.Fatal("the request never reached the delegate")
	}
}
