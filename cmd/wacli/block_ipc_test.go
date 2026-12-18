package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/wa"
)

const (
	testBlockPN  = "15550002020@s.whatsapp.net"
	testBlockLID = "200000000000002@lid"
)

type fakeBlockCall struct {
	jid   types.JID
	block bool
}

// fakeBlockClient answers the way whatsmeow's UpdateBlocklist does: the
// blocklist after the change, or an error set by the test. Its LID store maps
// testBlockPN to testBlockLID.
type fakeBlockClient struct {
	calls chan fakeBlockCall
	list  *types.Blocklist
	err   error
}

func newFakeBlockClient(list *types.Blocklist) *fakeBlockClient {
	return &fakeBlockClient{calls: make(chan fakeBlockCall, 4), list: list}
}

func (f *fakeBlockClient) UpdateBlocklist(_ context.Context, jid types.JID, block bool) (*types.Blocklist, error) {
	f.calls <- fakeBlockCall{jid: jid, block: block}
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f *fakeBlockClient) ResolvePNToLID(_ context.Context, jid types.JID) types.JID {
	if jid.String() == testBlockPN {
		return testJID(testBlockLID)
	}
	return jid
}

func (f *fakeBlockClient) ResolveLIDToPN(_ context.Context, jid types.JID) types.JID {
	if jid.String() == testBlockLID {
		return testJID(testBlockPN)
	}
	return jid
}

// testJID parses one of this file's fixed test JIDs.
func testJID(raw string) types.JID {
	jid, err := types.ParseJID(raw)
	if err != nil {
		panic(fmt.Sprintf("test JID %q: %v", raw, err))
	}
	return jid
}

func blocklistOf(items ...types.BlocklistItem) *types.Blocklist {
	return &types.Blocklist{DHash: "1700000000000", Items: items}
}

func lidItem(lid, pn string) types.BlocklistItem {
	item := types.BlocklistItem{LID: testJID(lid)}
	if pn != "" {
		item.PN = testJID(pn)
	}
	return item
}

func boolPtr(v bool) *bool { return &v }

func TestExecuteDelegatedBlockAnswersTheStateTheBlocklistShows(t *testing.T) {
	other := lidItem("200000000000009@lid", "")
	tests := []struct {
		name        string
		jid         string
		block       bool
		list        *types.Blocklist
		wantCode    string
		wantBlocked bool
	}{
		{name: "block by phone number, listed with it", jid: testBlockPN, block: true, list: blocklistOf(other, lidItem(testBlockLID, testBlockPN)), wantCode: "blocked", wantBlocked: true},
		{name: "block by phone number, listed by LID alone", jid: testBlockPN, block: true, list: blocklistOf(lidItem(testBlockLID, "")), wantCode: "blocked", wantBlocked: true},
		{name: "block by LID, listed by phone number alone", jid: testBlockLID, block: true, list: blocklistOf(types.BlocklistItem{PN: testJID(testBlockPN)}), wantCode: "blocked", wantBlocked: true},
		{name: "block a device JID", jid: "15550002020:7@s.whatsapp.net", block: true, list: blocklistOf(lidItem(testBlockLID, testBlockPN)), wantCode: "blocked", wantBlocked: true},
		{name: "unblock", jid: testBlockPN, block: false, list: blocklistOf(other), wantCode: "unblocked", wantBlocked: false},
		{name: "unblock, empty blocklist", jid: testBlockLID, block: false, list: blocklistOf(), wantCode: "unblocked", wantBlocked: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBlockClient(tt.list)
			resp, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: tt.jid, Block: boolPtr(tt.block)})
			if err != nil {
				t.Fatalf("executeDelegatedBlock: %v", err)
			}
			call := <-fake.calls
			wantJID := testJID(tt.jid).ToNonAD()
			if call.jid != wantJID || call.block != tt.block {
				t.Fatalf("call = %+v, want %s block=%t", call, wantJID, tt.block)
			}
			if !resp.OK || resp.Code != tt.wantCode || resp.JID != wantJID.String() || resp.Blocked == nil || *resp.Blocked != tt.wantBlocked || resp.Error != "" {
				t.Fatalf("response = %+v", resp)
			}
		})
	}
}

func TestExecuteDelegatedBlockSaysWhenTheBlocklistShowsTheOtherState(t *testing.T) {
	tests := []struct {
		name        string
		block       bool
		list        *types.Blocklist
		wantBlocked bool
		wantState   string
	}{
		{name: "block not listed", block: true, list: blocklistOf(), wantBlocked: false, wantState: "as not blocked"},
		{name: "unblock still listed", block: false, list: blocklistOf(lidItem(testBlockLID, testBlockPN)), wantBlocked: true, wantState: "as blocked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBlockClient(tt.list)
			resp, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: testBlockPN, Block: boolPtr(tt.block)})
			if err != nil {
				t.Fatalf("executeDelegatedBlock: %v", err)
			}
			if resp.OK || resp.Code != "not_applied" || resp.JID != testBlockPN || resp.Blocked == nil || *resp.Blocked != tt.wantBlocked ||
				!strings.HasPrefix(resp.Error, "not_applied: ") || !strings.Contains(resp.Error, tt.wantState) {
				t.Fatalf("response = %+v", resp)
			}
		})
	}
}

func TestExecuteDelegatedBlockRefusesMalformedRequestsBeforeWhatsApp(t *testing.T) {
	tests := []struct {
		name  string
		jid   string
		block *bool
		want  string
	}{
		{name: "no jid", block: boolPtr(true), want: "invalid_request: jid is required"},
		{name: "no block", jid: testBlockPN, want: "invalid_request: block must be true or false"},
		{name: "a group", jid: "120363000000000001@g.us", block: boolPtr(true), want: "invalid_request: jid must be a user's JID"},
		{name: "a bare number", jid: "15550002020", block: boolPtr(true), want: "invalid_request: jid must be a user's JID"},
		{name: "a name", jid: "Nora Vitale", block: boolPtr(true), want: "invalid_request: jid must be a user's JID"},
		{name: "padded", jid: " " + testBlockPN, block: boolPtr(true), want: "invalid_request: jid must be a user's JID"},
		{name: "a channel", jid: "120363000000000002@newsletter", block: boolPtr(false), want: "invalid_request: jid must be a user's JID"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBlockClient(blocklistOf())
			_, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: tt.jid, Block: tt.block})
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.RefusalCode() != "invalid_request" || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want a refusal %q", err, tt.want)
			}
			select {
			case call := <-fake.calls:
				t.Fatalf("malformed request reached WhatsApp: %+v", call)
			default:
			}
		})
	}
}

func TestExecuteDelegatedBlockRefusesAUserNotOnWhatsApp(t *testing.T) {
	fake := newFakeBlockClient(nil)
	fake.err = fmt.Errorf("%w: no LID found for %s from server", whatsmeow.ErrRecipientNotOnWhatsApp, testBlockPN)
	_, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: testBlockPN, Block: boolPtr(true)})
	var refusal *delegateRefusal
	if !errors.As(err, &refusal) || refusal.RefusalCode() != "not_found" || err.Error() != "not_found: "+testBlockPN+" is not on WhatsApp" {
		t.Fatalf("error = %v, want a not_found refusal", err)
	}
}

func TestExecuteDelegatedBlockWordsDaemonErrorsByWhatIsKnown(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		want    string
		wantNot string
	}{
		{name: "not connected", err: wa.ErrNotConnected, want: "block " + testBlockPN + ": sync is not connected to WhatsApp, so nothing was sent", wantNot: "may still"},
		{name: "websocket gone before sending", err: whatsmeow.ErrNotConnected, want: "so nothing was sent", wantNot: "may still"},
		{name: "refused by WhatsApp", err: whatsmeow.ErrIQBadRequest, want: "block " + testBlockPN + ": WhatsApp refused it, so nothing changed", wantNot: "may still"},
		{name: "refused while resolving the LID", err: fmt.Errorf("failed to get user info for %s to fill LID cache: %w", testBlockPN, whatsmeow.ErrIQRateOverLimit), want: "WhatsApp refused it, so nothing changed"},
		{name: "query timed out", err: whatsmeow.ErrIQTimedOut, want: "block " + testBlockPN + " failed and may still have gone through; check before retrying"},
		{name: "disconnected mid-query", err: whatsmeow.ErrIQDisconnected, want: "may still have gone through"},
		{name: "answer without a list", err: &whatsmeow.ElementMissingError{Tag: "list", In: "response to blocklist update"}, want: "may still have gone through"},
		{name: "caller deadline", err: context.DeadlineExceeded, want: context.DeadlineExceeded.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBlockClient(nil)
			fake.err = tt.err
			_, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: testBlockPN, Block: boolPtr(true)})
			var refusal *delegateRefusal
			if err == nil || errors.As(err, &refusal) || !strings.Contains(err.Error(), tt.want) || !errors.Is(err, tt.err) {
				t.Fatalf("error = %v, want a failure containing %q", err, tt.want)
			}
			if tt.wantNot != "" && strings.Contains(err.Error(), tt.wantNot) {
				t.Fatalf("error = %v, must not say %q", err, tt.wantNot)
			}
		})
	}
}

func TestExecuteDelegatedBlockNamesUnblockInItsErrors(t *testing.T) {
	fake := newFakeBlockClient(nil)
	fake.err = whatsmeow.ErrIQTimedOut
	_, err := executeDelegatedBlock(context.Background(), fake, sendDelegateRequest{Kind: blockKind, JID: testBlockPN, Block: boolPtr(false)})
	if err == nil || !strings.HasPrefix(err.Error(), "unblock "+testBlockPN+" failed and may still have gone through") {
		t.Fatalf("error = %v", err)
	}
}

func TestExecuteDelegatedSendRoutesBlockAndLeaveGroup(t *testing.T) {
	a, err := app.New(app.Options{StoreDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(a.Close)

	for _, kind := range []string{blockKind, leaveGroupKind} {
		_, err = executeDelegatedSend(context.Background(), a, sendDelegateRequest{Version: sendDelegateVersion, Kind: kind})
		if err == nil || err.Error() != "invalid_request: jid is required" {
			t.Fatalf("%s: error = %v, want the kind's own validation", kind, err)
		}
	}
}

// exchangeDelegateLine serves one raw request line through the production
// delegate server and returns the answer as a socket client reads it.
func exchangeDelegateLine(t *testing.T, execute sendDelegateExecutor, request string) map[string]any {
	t.Helper()
	storeDir := shortPresenceDelegateStoreDir(t)
	stop, err := startSendDelegateServerForStore(context.Background(), storeDir, sendSpacing{}, execute)
	if err != nil {
		t.Fatalf("start delegate server: %v", err)
	}
	defer stop()

	conn, err := delegate.Dial(contextWithTestTimeout(t), storeDir)
	if err != nil {
		t.Fatalf("dial delegate socket: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte(request + "\n")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read answer: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatalf("answer %q is no JSON object: %v", line, err)
	}
	return got
}

func assertDelegateAnswer(t *testing.T, got, want map[string]any) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("answer = %v, want exactly %v", got, want)
	}
	for key, w := range want {
		if got[key] != w {
			t.Fatalf("answer = %v: %s = %v, want %v", got, key, got[key], w)
		}
	}
}

// TestBlockSocketContract holds the delegate socket's block request and answer
// as a socket client writes and reads them, byte for byte JSON.
func TestBlockSocketContract(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	listed := blocklistOf(lidItem(testBlockLID, testBlockPN))
	tests := []struct {
		name    string
		request string
		list    *types.Blocklist
		err     error
		want    map[string]any
	}{
		{name: "blocked", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","block":true,"timeout_ms":5000}`, list: listed, want: map[string]any{
			"ok": true, "code": "blocked", "jid": testBlockPN, "blocked": true,
		}},
		{name: "unblocked", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","block":false,"timeout_ms":5000}`, list: blocklistOf(), want: map[string]any{
			"ok": true, "code": "unblocked", "jid": testBlockPN, "blocked": false,
		}},
		{name: "not applied", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","block":true,"timeout_ms":5000}`, list: blocklistOf(), want: map[string]any{
			"ok": false, "code": "not_applied", "jid": testBlockPN, "blocked": false,
			"error": "not_applied: block 15550002020@s.whatsapp.net: WhatsApp took the request, but the blocklist it answered with lists 15550002020@s.whatsapp.net as not blocked",
		}},
		{name: "not found", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","block":true,"timeout_ms":5000}`, err: whatsmeow.ErrRecipientNotOnWhatsApp, want: map[string]any{
			"ok": false, "code": "not_found", "error": "not_found: 15550002020@s.whatsapp.net is not on WhatsApp",
		}},
		{name: "block left out", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","timeout_ms":5000}`, want: map[string]any{
			"ok": false, "code": "invalid_request", "error": "invalid_request: block must be true or false",
		}},
		{name: "failure", request: `{"version":1,"kind":"block","jid":"15550002020@s.whatsapp.net","block":true,"timeout_ms":5000}`, err: whatsmeow.ErrIQTimedOut, want: map[string]any{
			"ok": false, "error": "block 15550002020@s.whatsapp.net failed and may still have gone through; check before retrying: info query timed out",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBlockClient(tt.list)
			fake.err = tt.err
			got := exchangeDelegateLine(t, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				if req.Version != sendDelegateVersion || req.Kind != blockKind {
					return sendDelegateResponse{}, fmt.Errorf("unexpected delegated request %d/%q", req.Version, req.Kind)
				}
				return executeDelegatedBlock(ctx, fake, req)
			}, tt.request)
			assertDelegateAnswer(t, got, tt.want)
		})
	}
}
