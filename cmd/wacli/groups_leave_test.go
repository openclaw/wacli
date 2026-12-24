package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type fakeLeaveClient struct {
	mu       sync.Mutex
	lookups  []string
	leaves   []string
	infoErr  error
	leaveErr error
	// waitInfo makes the group lookup wait for the caller's deadline.
	waitInfo bool
}

// GroupInfoSnapshot is the lookup that leaves the running sync's send roster alone.
func (f *fakeLeaveClient) GroupInfoSnapshot(ctx context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.mu.Lock()
	f.lookups = append(f.lookups, jid.String())
	f.mu.Unlock()
	if f.waitInfo {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	return &types.GroupInfo{JID: jid}, nil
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

func (s *fakeLeaveStore) MarkGroupLeft(jid string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.left = append(s.left, jid)
	return nil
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
