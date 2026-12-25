package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const (
	testOwnPN  = "15550000099@s.whatsapp.net"
	testOwnLID = "100000000000099@lid"
)

type fakeLeaveClient struct {
	mu       sync.Mutex
	lookups  []string
	leaves   []string
	infoErr  error
	leaveErr error
	// waitInfo makes the group lookup wait for the caller's deadline.
	waitInfo bool
	// again answers a lookup after the leave went out; nil answers like the first.
	again func(context.Context) (*types.GroupInfo, error)
}

func (f *fakeLeaveClient) LinkedJID() string { return testOwnPN }
func (f *fakeLeaveClient) LinkedLID() string { return testOwnLID }

func groupOf(members ...types.GroupParticipant) *types.GroupInfo {
	return &types.GroupInfo{JID: mustJID(testGroupJID), Participants: members}
}

// GroupInfoSnapshot is the lookup that leaves the running sync's send roster alone.
func (f *fakeLeaveClient) GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.mu.Lock()
	f.lookups = append(f.lookups, jid.String())
	left := len(f.leaves) > 0
	f.mu.Unlock()
	if left && f.again != nil {
		return f.again(ctx)
	}
	if f.waitInfo {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	return groupOf(types.GroupParticipant{JID: mustJID(testOwnLID), LID: mustJID(testOwnLID), PhoneNumber: mustJID(testOwnPN)}), nil
}

func (f *fakeLeaveClient) LeaveGroup(_ context.Context, jid types.JID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leaves = append(f.leaves, jid.String())
	return f.leaveErr
}

func (f *fakeLeaveClient) snapshot() (lookups, leaves []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lookups...), append([]string(nil), f.leaves...)
}

type fakeLeaveStore struct {
	mu   sync.Mutex
	left []string
	err  error
}

func (s *fakeLeaveStore) MarkGroupLeft(jid string, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	s.left = append(s.left, jid)
	return true, nil
}

func (s *fakeLeaveStore) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.left...)
}

func confirmedLeaveRequest(jid string) sendDelegateRequest {
	return sendDelegateRequest{Version: sendDelegateVersion, Kind: leaveGroupKind, JID: jid, Confirm: new(true)}
}

func TestLeaveGroupLeavesAndMarksTheGroupLeft(t *testing.T) {
	client, store := &fakeLeaveClient{}, &fakeLeaveStore{}
	resp, err := leaveGroup(context.Background(), client, store, mustJID(testGroupJID))
	if err != nil || !resp.OK || resp.Code != leaveGroupLeft || resp.JID != testGroupJID || resp.StoreWarning != "" {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
	if lookups, leaves := client.snapshot(); len(lookups) != 1 || len(leaves) != 1 {
		t.Fatalf("lookups = %q, leaves = %q", lookups, leaves)
	}
	if left := store.snapshot(); len(left) != 1 || left[0] != testGroupJID {
		t.Fatalf("marked left = %q", left)
	}
}

func TestLeaveGroupWarnsWhenTheStoreWriteFails(t *testing.T) {
	resp, err := leaveGroup(context.Background(), &fakeLeaveClient{}, &fakeLeaveStore{err: errors.New("disk full")}, mustJID(testGroupJID))
	if err != nil || !resp.OK || !strings.Contains(resp.StoreWarning, "could not record it in the local store: disk full") {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
}

func TestLeaveGroupFailuresNeverLeaveBlindly(t *testing.T) {
	tests := []struct {
		name        string
		client      *fakeLeaveClient
		wantRefusal string
		wantWords   string
		wantLeave   bool
	}{
		{name: "no such group", client: &fakeLeaveClient{infoErr: whatsmeow.ErrIQNotFound}, wantRefusal: delegateNotFound, wantWords: "WhatsApp has no group"},
		{name: "not a member", client: &fakeLeaveClient{infoErr: whatsmeow.ErrIQForbidden}, wantRefusal: leaveGroupNotAMember, wantWords: "not a member"},
		{name: "lookup failed", client: &fakeLeaveClient{infoErr: errors.New("socket closed")}, wantWords: "so it was not left"},
		{name: "leave refused", client: &fakeLeaveClient{leaveErr: whatsmeow.ErrIQForbidden}, wantWords: "WhatsApp refused it, so nothing changed", wantLeave: true},
		{name: "leave timed out", client: &fakeLeaveClient{leaveErr: context.DeadlineExceeded}, wantWords: "may still have gone through", wantLeave: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeLeaveStore{}
			_, err := leaveGroup(context.Background(), tt.client, store, mustJID(testGroupJID))
			if err == nil || !strings.Contains(err.Error(), tt.wantWords) {
				t.Fatalf("err = %v, want it to say %q", err, tt.wantWords)
			}
			var refusal *delegateRefusal
			if got := errors.As(err, &refusal); got != (tt.wantRefusal != "") || (got && refusal.code != tt.wantRefusal) {
				t.Fatalf("refusal = %v, want code %q", err, tt.wantRefusal)
			}
			if _, leaves := tt.client.snapshot(); (len(leaves) == 1) != tt.wantLeave {
				t.Fatalf("leaves = %q, want sent=%t", leaves, tt.wantLeave)
			}
			if left := store.snapshot(); len(left) != 0 {
				t.Fatalf("a failed leave was marked left: %q", left)
			}
		})
	}
}

// whatsmeow replays a request whose connection dropped, so a 4xx can answer the
// replay of a leave that went through. Only a fresh lookup tells the two apart.
func TestLeaveGroupLooksAgainAfterARefusal(t *testing.T) {
	const (
		unchanged = "WhatsApp refused it, so nothing changed"
		unknown   = "may still have gone through"
	)
	answer := func(info *types.GroupInfo, err error) func(context.Context) (*types.GroupInfo, error) {
		return func(context.Context) (*types.GroupInfo, error) { return info, err }
	}
	other := types.GroupParticipant{JID: mustJID(testBlockLID), LID: mustJID(testBlockLID), PhoneNumber: mustJID(testBlockPN)}
	tests := []struct {
		name  string
		again func(context.Context) (*types.GroupInfo, error)
		// want is what the error says; empty wants the group left.
		want string
	}{
		{name: "still in, listed by LID", again: answer(groupOf(other, types.GroupParticipant{JID: mustJID(testOwnLID)}), nil), want: unchanged},
		{name: "still in, listed by number", again: answer(groupOf(other, types.GroupParticipant{JID: mustJID(testOwnPN)}), nil), want: unchanged},
		{name: "already out", again: answer(nil, whatsmeow.ErrIQForbidden)},
		{name: "already out, and the group is gone", again: answer(nil, whatsmeow.ErrIQNotFound)},
		{name: "lookup failed", again: answer(nil, errors.New("socket closed")), want: unknown},
		{name: "lookup rate limited", again: answer(nil, whatsmeow.ErrIQRateOverLimit), want: unknown},
		{name: "lookup at the deadline", again: func(ctx context.Context) (*types.GroupInfo, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, want: unknown},
		{name: "lookup does not list the account", again: answer(groupOf(other), nil), want: unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, db := &fakeLeaveClient{leaveErr: whatsmeow.ErrIQForbidden, again: tt.again}, &fakeLeaveStore{}
			got := exchangeRawDelegateLine(t, `{"version":1,"kind":"leave_group","jid":"`+testGroupJID+`","confirm":true,"timeout_ms":300}`,
				func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
					return executeDelegatedLeaveGroup(ctx, client, db, req)
				})
			if lookups, leaves := client.snapshot(); len(lookups) != 2 || len(leaves) != 1 {
				t.Fatalf("lookups = %q, leaves = %q, want one leave between two lookups", lookups, leaves)
			}
			marked := db.snapshot()
			if tt.want == "" {
				assertJSONEqual(t, got, `{"ok":true,"code":"left","jid":"`+testGroupJID+`"}`)
				if len(marked) != 1 || marked[0] != testGroupJID {
					t.Fatalf("marked left = %q", marked)
				}
				return
			}
			msg, _ := got["error"].(string)
			if got["ok"] != false || got["code"] != nil || !strings.Contains(msg, tt.want) {
				t.Fatalf("answer = %v, want it to say %q", got, tt.want)
			}
			if strings.Contains(msg, unchanged) == strings.Contains(msg, unknown) {
				t.Fatalf("answer = %q, want one fate only", msg)
			}
			if len(marked) != 0 {
				t.Fatalf("a leave not known to have happened was marked left: %q", marked)
			}
		})
	}
}

// The store may never have imported the group: the leave succeeds, and the
// answer says that no local marker was written.
func TestLeaveGroupTellsWhenTheStoreDoesNotHoldTheGroup(t *testing.T) {
	const warning = "left " + testGroupJID + ", but could not record it in the local store: the store does not hold this group"
	paths := map[string]func(*testing.T, leaveGroupStore) (warning string){
		"direct": func(t *testing.T, db leaveGroupStore) string {
			resp, err := leaveGroup(context.Background(), &fakeLeaveClient{}, db, mustJID(testGroupJID))
			if err != nil || !resp.OK || resp.Code != leaveGroupLeft {
				t.Fatalf("resp = %+v, err = %v", resp, err)
			}
			return resp.StoreWarning
		},
		"delegated": func(t *testing.T, db leaveGroupStore) string {
			got := exchangeRawDelegateLine(t, `{"version":1,"kind":"leave_group","jid":"`+testGroupJID+`","confirm":true}`,
				func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
					return executeDelegatedLeaveGroup(ctx, &fakeLeaveClient{}, db, req)
				})
			if got["ok"] != true || got["code"] != leaveGroupLeft {
				t.Fatalf("answer = %v", got)
			}
			storeWarning, _ := got["store_warning"].(string)
			return storeWarning
		},
	}
	for path, leave := range paths {
		t.Run(path, func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "wacli.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if got := leave(t, db); got != warning {
				t.Fatalf("store warning = %q, want %q", got, warning)
			}
			if err := db.UpsertGroup(testGroupJID, "Group", "", time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := leave(t, db); got != "" {
				t.Fatalf("store warning for a group the store holds = %q", got)
			}
			if n, err := db.CountLeftGroups(); err != nil || n != 1 {
				t.Fatalf("groups marked left = %d, %v", n, err)
			}
		})
	}
}

func TestExecuteDelegatedLeaveGroupRequiresConfirmAndAGroup(t *testing.T) {
	tests := map[string]sendDelegateRequest{
		"no confirm":    {Version: sendDelegateVersion, Kind: leaveGroupKind, JID: testGroupJID},
		"confirm false": {Version: sendDelegateVersion, Kind: leaveGroupKind, JID: testGroupJID, Confirm: new(false)},
		"no jid":        confirmedLeaveRequest(""),
		"a user":        confirmedLeaveRequest(testBlockPN),
		"no group id":   confirmedLeaveRequest("@g.us"),
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			client := &fakeLeaveClient{}
			_, err := executeDelegatedLeaveGroup(context.Background(), client, &fakeLeaveStore{}, req)
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.code != delegateInvalidRequest {
				t.Fatalf("err = %v, want invalid_request", err)
			}
			if lookups, leaves := client.snapshot(); len(lookups)+len(leaves) != 0 {
				t.Fatalf("a refused request reached WhatsApp: lookups %q, leaves %q", lookups, leaves)
			}
		})
	}
}

func TestLeaveGroupSocketContract(t *testing.T) {
	tests := []struct {
		name   string
		client *fakeLeaveClient
		line   string
		want   string
		leave  bool
	}{
		{
			name:   "left",
			client: &fakeLeaveClient{},
			line:   `{"version":1,"kind":"leave_group","jid":"` + testGroupJID + `","confirm":true}`,
			want:   `{"ok":true,"code":"left","jid":"` + testGroupJID + `"}`,
			leave:  true,
		},
		{
			name:   "no confirm",
			client: &fakeLeaveClient{},
			line:   `{"version":1,"kind":"leave_group","jid":"` + testGroupJID + `"}`,
			want:   `{"ok":false,"code":"invalid_request","error":"invalid_request: confirm must be true: leave_group changes the WhatsApp account, like ` + "`wacli groups leave --confirm`" + `"}`,
		},
		{
			name:   "jid a number",
			client: &fakeLeaveClient{},
			line:   `{"version":1,"kind":"leave_group","jid":120363000000000001,"confirm":true}`,
			want:   `{"ok":false,"code":"invalid_request","error":"invalid_request: jid must be a JSON string, not a number"}`,
		},
		{
			name:   "not a member",
			client: &fakeLeaveClient{infoErr: whatsmeow.ErrIQForbidden},
			line:   `{"version":1,"kind":"leave_group","jid":"` + testGroupJID + `","confirm":true}`,
			want:   `{"ok":false,"code":"not_a_member","error":"not_a_member: this account is not a member of ` + testGroupJID + `"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := exchangeRawDelegateLine(t, tt.line, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				return executeDelegatedLeaveGroup(ctx, tt.client, &fakeLeaveStore{}, req)
			})
			assertJSONEqual(t, got, tt.want)
			if _, leaves := tt.client.snapshot(); (len(leaves) == 1) != tt.leave {
				t.Fatalf("leaves = %q, want sent=%t", leaves, tt.leave)
			}
		})
	}
}

// A lookup that runs into the caller's deadline sent no leave, so the answer
// must not say the leave may still have gone through (#629's review).
func TestLeaveGroupLookupAtTheDeadlineSaysNothingWasLeft(t *testing.T) {
	client := &fakeLeaveClient{waitInfo: true}
	got := exchangeRawDelegateLine(t, `{"version":1,"kind":"leave_group","jid":"`+testGroupJID+`","confirm":true,"timeout_ms":300}`,
		func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
			return executeDelegatedLeaveGroup(ctx, client, &fakeLeaveStore{}, req)
		})
	msg, _ := got["error"].(string)
	if got["ok"] != false || !strings.Contains(msg, "so it was not left") || strings.Contains(msg, "may still have gone through") {
		t.Fatalf("answer = %v, want only that the group was not left", got)
	}
	if _, leaves := client.snapshot(); len(leaves) != 0 {
		t.Fatalf("leave sent after a failed lookup: %q", leaves)
	}
}

func TestGroupsLeaveDelegatesWhileSyncHoldsLock(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	client, store := &fakeLeaveClient{}, &fakeLeaveStore{}
	seen := make(chan sendDelegateRequest, 2)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(nil, client, store, seen))

	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--json", "--timeout", "2s", "groups", "leave", "--jid", testGroupJID, "--confirm",
	})
	if err != nil {
		t.Fatalf("groups leave: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
	req := <-seen
	if req.Kind != leaveGroupKind || req.JID != testGroupJID || req.Confirm == nil || !*req.Confirm {
		t.Fatalf("delegated request = %+v, want a confirmed leave_group", req)
	}
	if _, leaves := client.snapshot(); len(leaves) != 1 {
		t.Fatalf("leaves = %q", leaves)
	}
	if left := store.snapshot(); len(left) != 1 || left[0] != testGroupJID {
		t.Fatalf("the running sync did not mark the group left: %q", left)
	}
	var want bytes.Buffer
	if err := out.WriteJSON(&want, map[string]any{"jid": testGroupJID, "left": true}); err != nil {
		t.Fatal(err)
	}
	if commandStdout(stdout) != want.String() {
		t.Fatalf("stdout = %q, want the direct output %q", stdout, want.String())
	}

	stdout, stderr, err = runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "groups", "leave", "--jid", testGroupJID, "--confirm",
	})
	if err != nil || commandStdout(stdout) != "OK\n" {
		t.Fatalf("text output: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestGroupsLeaveDelegatedWarnsWhenTheStoreWriteFails(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(nil, &fakeLeaveClient{}, &fakeLeaveStore{err: errors.New("disk full")}, nil))
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "groups", "leave", "--jid", testGroupJID, "--confirm",
	})
	if err != nil || commandStdout(stdout) != "OK\n" || !strings.Contains(stderr, "warning: left "+testGroupJID+", but could not record it") {
		t.Fatalf("want the leave with a store warning, got %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestGroupsLeaveDelegatedRefusalFailsTheCommand(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(nil, &fakeLeaveClient{infoErr: whatsmeow.ErrIQNotFound}, &fakeLeaveStore{}, nil))
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "groups", "leave", "--jid", testGroupJID, "--confirm",
	})
	if err == nil || !strings.Contains(stderr, fmt.Sprintf("not_found: WhatsApp has no group %s", testGroupJID)) {
		t.Fatalf("want the not_found refusal, got %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestGroupsLeaveRunsDirectlyWithoutSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "groups", "leave", "--jid", testGroupJID, "--confirm",
	})
	if err == nil || !strings.Contains(stderr, "not authenticated") {
		t.Fatalf("want the direct path's auth error, got %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}
