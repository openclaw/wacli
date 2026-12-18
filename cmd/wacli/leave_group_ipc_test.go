package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"github.com/openclaw/wacli/internal/wa"
)

const testLeaveGroupJID = "120363000000000031@g.us"

// fakeLeaveGroupClient answers the way whatsmeow does: GetGroupInfo's
// ErrGroupNotFound or ErrNotInGroup, LeaveGroup's error, or success.
type fakeLeaveGroupClient struct {
	infoErr  error
	leaveErr error
	looked   []types.JID
	left     []types.JID
}

func (f *fakeLeaveGroupClient) GetGroupInfo(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
	f.looked = append(f.looked, jid)
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	return &types.GroupInfo{JID: jid, GroupName: types.GroupName{Name: "Harbor Walk"}}, nil
}

func (f *fakeLeaveGroupClient) LeaveGroup(_ context.Context, jid types.JID) error {
	f.left = append(f.left, jid)
	return f.leaveErr
}

type fakeLeaveGroupStore struct {
	err    error
	marked []string
}

func (f *fakeLeaveGroupStore) MarkGroupLeft(jid string, leftAt time.Time) error {
	if leftAt.IsZero() {
		return fmt.Errorf("leftAt is zero")
	}
	f.marked = append(f.marked, jid)
	return f.err
}

func leaveGroupRequest(jid string) sendDelegateRequest {
	return sendDelegateRequest{Kind: leaveGroupKind, JID: jid}
}

func TestExecuteDelegatedLeaveGroupLeavesAndRecordsIt(t *testing.T) {
	client := &fakeLeaveGroupClient{}
	db := &fakeLeaveGroupStore{}
	resp, err := executeDelegatedLeaveGroup(context.Background(), client, db, leaveGroupRequest(testLeaveGroupJID))
	if err != nil {
		t.Fatalf("executeDelegatedLeaveGroup: %v", err)
	}
	if !resp.OK || resp.Code != "left" || resp.JID != testLeaveGroupJID || resp.StoreWarning != "" || resp.Error != "" {
		t.Fatalf("response = %+v", resp)
	}
	if len(client.looked) != 1 || len(client.left) != 1 || client.left[0].String() != testLeaveGroupJID {
		t.Fatalf("looked up %v, left %v", client.looked, client.left)
	}
	if len(db.marked) != 1 || db.marked[0] != testLeaveGroupJID {
		t.Fatalf("marked %v", db.marked)
	}
}

func TestExecuteDelegatedLeaveGroupWarnsWhenTheStoreCannotRecordIt(t *testing.T) {
	client := &fakeLeaveGroupClient{}
	db := &fakeLeaveGroupStore{err: errors.New("database is locked")}
	resp, err := executeDelegatedLeaveGroup(context.Background(), client, db, leaveGroupRequest(testLeaveGroupJID))
	if err != nil {
		t.Fatalf("executeDelegatedLeaveGroup: %v", err)
	}
	want := "left " + testLeaveGroupJID + ", but could not record it in the local store: database is locked"
	if !resp.OK || resp.Code != "left" || resp.StoreWarning != want {
		t.Fatalf("response = %+v, want store_warning %q", resp, want)
	}
}

func TestExecuteDelegatedLeaveGroupRefusesWhatWhatsAppSaysBeforeLeaving(t *testing.T) {
	tests := []struct {
		name     string
		infoErr  error
		wantCode string
		want     string
	}{
		{name: "not found", infoErr: fmt.Errorf("that group does not exist: %w", whatsmeow.ErrGroupNotFound), wantCode: "not_found", want: "not_found: WhatsApp has no group " + testLeaveGroupJID},
		{name: "not a member", infoErr: whatsmeow.ErrNotInGroup, wantCode: "not_a_member", want: "not_a_member: this account is not a member of " + testLeaveGroupJID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeLeaveGroupClient{infoErr: tt.infoErr}
			db := &fakeLeaveGroupStore{}
			_, err := executeDelegatedLeaveGroup(context.Background(), client, db, leaveGroupRequest(testLeaveGroupJID))
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.RefusalCode() != tt.wantCode || err.Error() != tt.want {
				t.Fatalf("error = %v, want a refusal %q", err, tt.want)
			}
			if len(client.left) != 0 || len(db.marked) != 0 {
				t.Fatalf("a refused leave left %v and marked %v", client.left, db.marked)
			}
		})
	}
}

func TestExecuteDelegatedLeaveGroupRefusesMalformedRequestsBeforeWhatsApp(t *testing.T) {
	tests := []struct {
		name, jid, want string
	}{
		{name: "no jid", want: "invalid_request: jid is required"},
		{name: "blank jid", jid: "  ", want: "invalid_request: jid is required"},
		{name: "a user", jid: "15550002020@s.whatsapp.net", want: "invalid_request: jid must be a group JID ending in @g.us"},
		{name: "a name", jid: "Harbor Walk", want: "invalid_request: jid must be a group JID ending in @g.us"},
		{name: "no group id", jid: "@g.us", want: "invalid_request: jid must be a group JID ending in @g.us"},
		{name: "a channel", jid: "120363000000000002@newsletter", want: "invalid_request: jid must be a group JID ending in @g.us"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeLeaveGroupClient{}
			_, err := executeDelegatedLeaveGroup(context.Background(), client, &fakeLeaveGroupStore{}, leaveGroupRequest(tt.jid))
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.RefusalCode() != "invalid_request" || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want a refusal %q", err, tt.want)
			}
			if len(client.looked) != 0 || len(client.left) != 0 {
				t.Fatalf("malformed request reached WhatsApp: looked up %v, left %v", client.looked, client.left)
			}
		})
	}
}

func TestExecuteDelegatedLeaveGroupWordsDaemonErrorsByWhatIsKnown(t *testing.T) {
	tests := []struct {
		name      string
		infoErr   error
		leaveErr  error
		wantLeave bool
		want      string
		wantNot   string
	}{
		{name: "not connected for the lookup", infoErr: wa.ErrNotConnected, want: "leave " + testLeaveGroupJID + ": looking up the group failed, so it was not left: not connected", wantNot: "may still"},
		{name: "lookup ran out of time", infoErr: context.DeadlineExceeded, want: "so it was not left: context deadline exceeded", wantNot: "may still"},
		{name: "lookup refused otherwise", infoErr: whatsmeow.ErrIQRateOverLimit, want: "so it was not left", wantNot: "may still"},
		{name: "not connected for the leave", leaveErr: wa.ErrNotConnected, wantLeave: true, want: "leave " + testLeaveGroupJID + ": sync is not connected to WhatsApp, so nothing was sent", wantNot: "may still"},
		{name: "leave refused", leaveErr: whatsmeow.ErrIQNotAcceptable, wantLeave: true, want: "leave " + testLeaveGroupJID + ": WhatsApp refused it, so nothing changed", wantNot: "may still"},
		{name: "leave timed out", leaveErr: whatsmeow.ErrIQTimedOut, wantLeave: true, want: "leave " + testLeaveGroupJID + " failed and may still have gone through; check before retrying"},
		{name: "caller deadline during the leave", leaveErr: context.DeadlineExceeded, wantLeave: true, want: context.DeadlineExceeded.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeLeaveGroupClient{infoErr: tt.infoErr, leaveErr: tt.leaveErr}
			db := &fakeLeaveGroupStore{}
			_, err := executeDelegatedLeaveGroup(context.Background(), client, db, leaveGroupRequest(testLeaveGroupJID))
			var refusal *delegateRefusal
			if err == nil || errors.As(err, &refusal) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want a failure containing %q", err, tt.want)
			}
			if tt.wantNot != "" && strings.Contains(err.Error(), tt.wantNot) {
				t.Fatalf("error = %v, must not say %q", err, tt.wantNot)
			}
			if tt.wantLeave != (len(client.left) == 1) || len(db.marked) != 0 {
				t.Fatalf("left %v (want a leave: %t), marked %v", client.left, tt.wantLeave, db.marked)
			}
		})
	}
}

// A lookup that fails on the caller's deadline must not read as a leave that
// may have gone through: writeDelegateResult words a deadline error so.
func TestLeaveGroupLookupFailureKeepsNoDeadlineInItsChain(t *testing.T) {
	client := &fakeLeaveGroupClient{infoErr: context.DeadlineExceeded}
	_, err := executeDelegatedLeaveGroup(context.Background(), client, &fakeLeaveGroupStore{}, leaveGroupRequest(testLeaveGroupJID))
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want one that does not wrap the deadline", err)
	}
}

// TestLeaveGroupSocketContract holds the delegate socket's leave_group request
// and answer as a socket client writes and reads them, byte for byte JSON.
func TestLeaveGroupSocketContract(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	const request = `{"version":1,"kind":"leave_group","jid":"120363000000000031@g.us","timeout_ms":5000}`
	tests := []struct {
		name     string
		request  string
		infoErr  error
		leaveErr error
		storeErr error
		want     map[string]any
	}{
		{name: "left", request: request, want: map[string]any{
			"ok": true, "code": "left", "jid": testLeaveGroupJID,
		}},
		{name: "left, store warning", request: request, storeErr: errors.New("disk I/O error"), want: map[string]any{
			"ok": true, "code": "left", "jid": testLeaveGroupJID,
			"store_warning": "left " + testLeaveGroupJID + ", but could not record it in the local store: disk I/O error",
		}},
		{name: "not found", request: request, infoErr: whatsmeow.ErrGroupNotFound, want: map[string]any{
			"ok": false, "code": "not_found", "error": "not_found: WhatsApp has no group " + testLeaveGroupJID,
		}},
		{name: "not a member", request: request, infoErr: whatsmeow.ErrNotInGroup, want: map[string]any{
			"ok": false, "code": "not_a_member", "error": "not_a_member: this account is not a member of " + testLeaveGroupJID,
		}},
		{name: "malformed", request: `{"version":1,"kind":"leave_group","jid":"15550002020@s.whatsapp.net","timeout_ms":5000}`, want: map[string]any{
			"ok": false, "code": "invalid_request", "error": `invalid_request: jid must be a group JID ending in @g.us, got "15550002020@s.whatsapp.net"`,
		}},
		{name: "failure", request: request, leaveErr: whatsmeow.ErrIQTimedOut, want: map[string]any{
			"ok": false, "error": "leave " + testLeaveGroupJID + " failed and may still have gone through; check before retrying: info query timed out",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeLeaveGroupClient{infoErr: tt.infoErr, leaveErr: tt.leaveErr}
			db := &fakeLeaveGroupStore{err: tt.storeErr}
			got := exchangeDelegateLine(t, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				if req.Version != sendDelegateVersion || req.Kind != leaveGroupKind {
					return sendDelegateResponse{}, fmt.Errorf("unexpected delegated request %d/%q", req.Version, req.Kind)
				}
				return executeDelegatedLeaveGroup(ctx, client, db, req)
			}, tt.request)
			assertDelegateAnswer(t, got, tt.want)
		})
	}
}
