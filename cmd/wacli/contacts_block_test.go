package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

const (
	testBlockPN  = "15550000001@s.whatsapp.net"
	testBlockLID = "100000000000001@lid"
)

type fakeBlockClient struct {
	mu    sync.Mutex
	calls []string
	list  *types.Blocklist
	err   error
	// wait makes UpdateBlocklist wait for the caller's deadline.
	wait bool
	// unmapped is a client that has no LID stored for the number and asks
	// WhatsApp, which answers with lookup.
	unmapped bool
	lookup   func(context.Context) (map[types.JID]types.UserInfo, error)
}

func (f *fakeBlockClient) GetUserInfo(ctx context.Context, _ []types.JID) (map[types.JID]types.UserInfo, error) {
	if f.lookup == nil {
		return nil, errors.New("unexpected LID lookup")
	}
	return f.lookup(ctx)
}

func (f *fakeBlockClient) UpdateBlocklist(ctx context.Context, jid types.JID, block bool) (*types.Blocklist, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s block=%t", jid, block))
	f.mu.Unlock()
	if f.wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.list, f.err
}

func (f *fakeBlockClient) CachedPNToLID(_ context.Context, jid types.JID) types.JID {
	if jid.String() == testBlockPN && !f.unmapped {
		return mustJID(testBlockLID)
	}
	return jid
}

func (f *fakeBlockClient) ResolveLIDToPN(_ context.Context, jid types.JID) types.JID {
	if jid.String() == testBlockLID {
		return mustJID(testBlockPN)
	}
	return jid
}

func (f *fakeBlockClient) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func blocklistOf(lid, pn string) *types.Blocklist {
	item := types.BlocklistItem{Active: true}
	if lid != "" {
		item.LID = mustJID(lid)
	}
	if pn != "" {
		item.PN = mustJID(pn)
	}
	return &types.Blocklist{Items: []types.BlocklistItem{item}}
}

func confirmedBlockRequest(jid string, block bool) sendDelegateRequest {
	return sendDelegateRequest{Version: sendDelegateVersion, Kind: blockKind, JID: jid, Block: &block, Confirm: new(true)}
}

func TestBlockUserAnswersTheBlocklistState(t *testing.T) {
	tests := []struct {
		name        string
		jid         string
		block       bool
		list        *types.Blocklist
		wantOK      bool
		wantCode    string
		wantBlocked bool
	}{
		{name: "block, listed by LID with its number", jid: testBlockPN, block: true, list: blocklistOf(testBlockLID, testBlockPN), wantOK: true, wantCode: blockBlocked, wantBlocked: true},
		{name: "block, listed only under the other form", jid: testBlockPN, block: true, list: blocklistOf(testBlockLID, ""), wantOK: true, wantCode: blockBlocked, wantBlocked: true},
		{name: "block by LID, listed only by number", jid: testBlockLID, block: true, list: blocklistOf("", testBlockPN), wantOK: true, wantCode: blockBlocked, wantBlocked: true},
		{name: "unblock, not listed", jid: testBlockPN, block: false, list: &types.Blocklist{}, wantOK: true, wantCode: blockUnblocked},
		{name: "block, not listed", jid: testBlockPN, block: true, list: &types.Blocklist{}, wantCode: blockNotApplied},
		{name: "unblock, still listed", jid: testBlockPN, block: false, list: blocklistOf(testBlockLID, ""), wantCode: blockNotApplied, wantBlocked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeBlockClient{list: tt.list}
			resp, err := blockUser(context.Background(), client, mustJID(tt.jid), tt.block)
			if err != nil {
				t.Fatalf("blockUser: %v", err)
			}
			if resp.OK != tt.wantOK || resp.Code != tt.wantCode || resp.JID != tt.jid || resp.Blocked == nil || *resp.Blocked != tt.wantBlocked {
				t.Fatalf("resp = %+v blocked=%v, want ok=%t code=%s blocked=%t", resp, resp.Blocked, tt.wantOK, tt.wantCode, tt.wantBlocked)
			}
			if !tt.wantOK && !strings.HasPrefix(resp.Error, blockNotApplied+": ") {
				t.Fatalf("not_applied error = %q", resp.Error)
			}
			if calls := client.snapshot(); len(calls) != 1 || calls[0] != fmt.Sprintf("%s block=%t", testBlockLID, tt.block) {
				t.Fatalf("calls = %q", calls)
			}
		})
	}
}

func TestBlockUserWordsFailuresByWhatIsKnown(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		list        *types.Blocklist
		wantRefusal string
		wantWords   string
	}{
		{name: "not connected", err: wa.ErrNotConnected, wantWords: "so nothing was sent"},
		// whatsmeow answers these four after the request went out, or may have: a 4xx
		// can answer its replay after a reconnect, a reconnect cut the replay short,
		// the reply was no iq result, WhatsApp failed over it.
		{name: "refused", err: whatsmeow.ErrIQNotAuthorized, wantWords: "may still have gone through"},
		{name: "connection lost over the retry", err: whatsmeow.ErrNotConnected, wantWords: "may still have gone through"},
		{name: "unexpected reply", err: &whatsmeow.IQError{RawNode: &waBinary.Node{Tag: "ack"}}, wantWords: "may still have gone through"},
		{name: "server error", err: whatsmeow.ErrIQInternalServerError, wantWords: "may still have gone through"},
		{name: "deadline", err: context.DeadlineExceeded, wantWords: "may still have gone through"},
		{name: "other", err: errors.New("socket closed"), wantWords: "may still have gone through"},
		{name: "no blocklist", list: nil, wantWords: "may still have gone through"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := blockUser(context.Background(), &fakeBlockClient{err: tt.err, list: tt.list}, mustJID(testBlockPN), true)
			if err == nil || !strings.Contains(err.Error(), tt.wantWords) {
				t.Fatalf("err = %v, want it to say %q", err, tt.wantWords)
			}
			var refusal *delegateRefusal
			if got := errors.As(err, &refusal); got != (tt.wantRefusal != "") || (got && refusal.code != tt.wantRefusal) {
				t.Fatalf("refusal = %v, want code %q", err, tt.wantRefusal)
			}
		})
	}
}

// The blocklist is keyed by LID. Looking up one the store does not know is a step
// of its own: when it fails, nothing was sent, and the answer must say so.
func TestBlockLooksUpAnUnknownLIDFirst(t *testing.T) {
	const notSent = "so nothing was sent"
	tests := []struct {
		name     string
		lookup   func(context.Context) (map[types.JID]types.UserInfo, error)
		list     *types.Blocklist
		wantCode string
		want     string
		sent     bool
	}{
		{
			name: "found",
			lookup: func(context.Context) (map[types.JID]types.UserInfo, error) {
				return map[types.JID]types.UserInfo{mustJID(testBlockPN): {LID: mustJID(testBlockLID)}}, nil
			},
			wantCode: blockBlocked,
			sent:     true,
		},
		{
			// No mapping is stored afterwards, and the list names the LID alone.
			name: "found, listed by LID alone",
			lookup: func(context.Context) (map[types.JID]types.UserInfo, error) {
				return map[types.JID]types.UserInfo{mustJID(testBlockPN): {LID: mustJID(testBlockLID)}}, nil
			},
			list:     blocklistOf(testBlockLID, ""),
			wantCode: blockBlocked,
			sent:     true,
		},
		{
			name:     "not on WhatsApp",
			lookup:   func(context.Context) (map[types.JID]types.UserInfo, error) { return nil, nil },
			wantCode: delegateNotFound,
			want:     "is not on WhatsApp",
		},
		{
			name: "deadline",
			lookup: func(ctx context.Context) (map[types.JID]types.UserInfo, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
			want: notSent,
		},
		{
			name:   "failed",
			lookup: func(context.Context) (map[types.JID]types.UserInfo, error) { return nil, errors.New("socket closed") },
			want:   notSent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeBlockClient{unmapped: true, lookup: tt.lookup, list: tt.list}
			if client.list == nil {
				client.list = blocklistOf(testBlockLID, testBlockPN)
			}
			got := exchangeRawDelegateLine(t, `{"version":1,"kind":"block","jid":"`+testBlockPN+`","block":true,"confirm":true,"timeout_ms":300}`,
				func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
					return executeDelegatedBlock(ctx, client, req)
				})
			code, _ := got["code"].(string)
			msg, _ := got["error"].(string)
			if got["ok"] != tt.sent || code != tt.wantCode || !strings.Contains(msg, tt.want) || strings.Contains(msg, "may still have gone through") {
				t.Fatalf("answer = %v, want code %q and %q", got, tt.wantCode, tt.want)
			}
			calls := client.snapshot()
			if (len(calls) == 1) != tt.sent {
				t.Fatalf("calls = %q, want sent=%t", calls, tt.sent)
			}
			if tt.sent && calls[0] != testBlockLID+" block=true" {
				t.Fatalf("calls = %q, want the LID blocked", calls)
			}
		})
	}
}

func TestExecuteDelegatedBlockRequiresConfirm(t *testing.T) {
	for name, confirm := range map[string]*bool{"left out": nil, "false": new(false)} {
		t.Run(name, func(t *testing.T) {
			client := &fakeBlockClient{list: blocklistOf(testBlockLID, testBlockPN)}
			req := confirmedBlockRequest(testBlockPN, true)
			req.Confirm = confirm
			_, err := executeDelegatedBlock(context.Background(), client, req)
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.code != delegateInvalidRequest || !strings.Contains(err.Error(), "confirm must be true") {
				t.Fatalf("err = %v, want an invalid_request refusal naming confirm", err)
			}
			if calls := client.snapshot(); len(calls) != 0 {
				t.Fatalf("an unconfirmed block reached WhatsApp: %q", calls)
			}
		})
	}
}

func TestExecuteDelegatedBlockRefusesMalformedRequests(t *testing.T) {
	tests := map[string]sendDelegateRequest{
		"no jid":          confirmedBlockRequest("", true),
		"a name":          confirmedBlockRequest("Alice", true),
		"a bare number":   confirmedBlockRequest("15550000001", true),
		"a group":         confirmedBlockRequest(testGroupJID, true),
		"padded jid":      confirmedBlockRequest(" "+testBlockPN, true),
		"no block":        {Version: sendDelegateVersion, Kind: blockKind, JID: testBlockPN, Confirm: new(true)},
		"more than a jid": confirmedBlockRequest(testBlockPN+"@invalid", true),
		"a name as LID":   confirmedBlockRequest("example@lid", true),
		"a name as phone": confirmedBlockRequest("example@s.whatsapp.net", false),
		"a plus sign":     confirmedBlockRequest("+"+testBlockPN, true),
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			client := &fakeBlockClient{list: &types.Blocklist{}}
			_, err := executeDelegatedBlock(context.Background(), client, req)
			var refusal *delegateRefusal
			if !errors.As(err, &refusal) || refusal.code != delegateInvalidRequest {
				t.Fatalf("err = %v, want invalid_request", err)
			}
			if calls := client.snapshot(); len(calls) != 0 {
				t.Fatalf("a malformed request reached WhatsApp: %q", calls)
			}
		})
	}
}

// exchangeRawDelegateLine sends one raw request line through the production
// connection handler and returns the raw answer, decoded generically so every
// field the caller sees is compared.
func exchangeRawDelegateLine(t *testing.T, line string, execute sendDelegateExecutor) map[string]any {
	t.Helper()
	slot := make(chan struct{}, 1)
	slot <- struct{}{}
	return exchangeRawDelegateLineIn(t, slot, line, execute)
}

// exchangeRawDelegateLineIn does so with the given send slot; an empty one is
// held by another operation.
func exchangeRawDelegateLineIn(t *testing.T, slot chan struct{}, line string, execute sendDelegateExecutor) map[string]any {
	t.Helper()
	server, client := net.Pipe()
	go handleSendDelegateConn(context.Background(), server, execute, slot, newSendPacer(sendSpacing{}))
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write([]byte(line + "\n")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	var got map[string]any
	if err := json.NewDecoder(client).Decode(&got); err != nil {
		t.Fatalf("read answer: %v", err)
	}
	return got
}

func assertJSONEqual(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var wantMap map[string]any
	if err := json.Unmarshal([]byte(want), &wantMap); err != nil {
		t.Fatalf("bad want %q: %v", want, err)
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(wantMap)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("answer = %s\nwant      %s", gotJSON, wantJSON)
	}
}

func TestBlockSocketContract(t *testing.T) {
	tests := []struct {
		name string
		list *types.Blocklist
		line string
		want string
		sent bool
	}{
		{
			name: "block",
			list: blocklistOf(testBlockLID, testBlockPN),
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":true,"confirm":true}`,
			want: `{"ok":true,"code":"blocked","jid":"` + testBlockPN + `","blocked":true}`,
			sent: true,
		},
		{
			name: "unblock",
			list: &types.Blocklist{},
			line: `{"version":1,"kind":"block","jid":"` + testBlockLID + `","block":false,"confirm":true}`,
			want: `{"ok":true,"code":"unblocked","jid":"` + testBlockLID + `","blocked":false}`,
			sent: true,
		},
		{
			name: "not applied",
			list: &types.Blocklist{},
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":true,"confirm":true}`,
			want: `{"ok":false,"code":"not_applied","jid":"` + testBlockPN + `","blocked":false,"error":"not_applied: block ` + testBlockPN + `: WhatsApp took the request, but the blocklist it answered with lists ` + testBlockPN + ` as not blocked"}`,
			sent: true,
		},
		{
			name: "no confirm",
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":true}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: confirm must be true: block changes the WhatsApp account, like ` + "`wacli contacts block --confirm`" + `"}`,
		},
		{
			name: "confirm a string",
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":false,"confirm":"true"}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: confirm must be a JSON bool, not a string"}`,
		},
		{
			name: "jid a number",
			line: `{"version":1,"kind":"block","jid":15550000001,"block":true,"confirm":true}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: jid must be a JSON string, not a number"}`,
		},
		{
			name: "jid with a name",
			line: `{"version":1,"kind":"block","jid":"example@lid","block":true,"confirm":true}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: jid must be a user's JID, such as 15551234567@s.whatsapp.net or its @lid form, got \"example@lid\""}`,
		},
		{
			// Not a decoding failure with no code (#629's review).
			name: "block a string",
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":"true","confirm":true}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: block must be a JSON bool, not a string"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fakeBlockClient{list: tt.list}
			got := exchangeRawDelegateLine(t, tt.line, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				return executeDelegatedBlock(ctx, client, req)
			})
			assertJSONEqual(t, got, tt.want)
			if calls := client.snapshot(); (len(calls) == 1) != tt.sent {
				t.Fatalf("calls = %q, want sent=%t", calls, tt.sent)
			}
		})
	}
}

// A malformed request is refused with its code while another operation holds the
// send queue, not left to expire there. A valid one still waits its turn.
func TestAccountChangesAreValidatedBeforeTheyQueue(t *testing.T) {
	tests := map[string]struct{ line, wantCode string }{
		"block without confirm": {`"kind":"block","jid":"` + testBlockPN + `","block":true`, delegateInvalidRequest},
		"block of a name":       {`"kind":"block","jid":"example@lid","block":true,"confirm":true`, delegateInvalidRequest},
		"block left out":        {`"kind":"block","jid":"` + testBlockPN + `","confirm":true`, delegateInvalidRequest},
		"leave without confirm": {`"kind":"leave_group","jid":"` + testGroupJID + `"`, delegateInvalidRequest},
		"leave of a user":       {`"kind":"leave_group","jid":"` + testBlockPN + `","confirm":true`, delegateInvalidRequest},
		"valid block":           {`"kind":"block","jid":"` + testBlockPN + `","block":true,"confirm":true`, ""},
		"valid leave":           {`"kind":"leave_group","jid":"` + testGroupJID + `","confirm":true`, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := exchangeRawDelegateLineIn(t, make(chan struct{}, 1), `{"version":1,"timeout_ms":200,`+tt.line+`}`,
				func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
					t.Error("a request ran while another held the send slot")
					return sendDelegateResponse{OK: true}, nil
				})
			code, _ := got["code"].(string)
			msg, _ := got["error"].(string)
			if got["ok"] != false || code != tt.wantCode || (tt.wantCode == "" && !strings.Contains(msg, "in the send queue before dispatch; it was not sent")) {
				t.Fatalf("answer = %v, want code %q", got, tt.wantCode)
			}
		})
	}
}

// blockDelegateExecutor serves block and leave_group the way the running
// sync does, through the production executors.
func blockDelegateExecutor(block *fakeBlockClient, leave *fakeLeaveClient, store leaveGroupStore, seen chan<- sendDelegateRequest) sendDelegateExecutor {
	return func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if seen != nil {
			seen <- req
		}
		if req.Version != sendDelegateVersion {
			return sendDelegateResponse{}, fmt.Errorf("unexpected version %d", req.Version)
		}
		switch req.Kind {
		case blockKind:
			return executeDelegatedBlock(ctx, block, req)
		case leaveGroupKind:
			return executeDelegatedLeaveGroup(ctx, leave, store, req)
		default:
			return sendDelegateResponse{}, fmt.Errorf("unsupported send kind %q", req.Kind)
		}
	}
}

func TestAccountChangingCommandsRefuseWithoutConfirm(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	commands := map[string][]string{
		"contacts block":   {"contacts", "block", "--jid", testBlockPN},
		"contacts unblock": {"contacts", "unblock", "--jid", testBlockPN},
		"groups leave":     {"groups", "leave", "--jid", testGroupJID},
	}
	for name, command := range commands {
		t.Run(name+"/running sync", func(t *testing.T) {
			seen := make(chan sendDelegateRequest, 1)
			storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(&fakeBlockClient{}, &fakeLeaveClient{}, &fakeLeaveStore{}, seen))
			stdout, stderr, err := runPresenceDelegateHelper(t, append([]string{"--store", storeDir, "--timeout", "2s"}, command...))
			if err == nil || !strings.Contains(stderr, "without --confirm") || !strings.Contains(stderr, "nothing was sent") {
				t.Fatalf("want the --confirm refusal, got %v stdout=%q stderr=%q", err, stdout, stderr)
			}
			select {
			case req := <-seen:
				t.Fatalf("unconfirmed %s reached the running sync as %q", name, req.Kind)
			default:
			}
		})
		t.Run(name+"/no sync", func(t *testing.T) {
			storeDir := shortPresenceDelegateStoreDir(t)
			stdout, stderr, err := runPresenceDelegateHelper(t, append([]string{"--store", storeDir, "--timeout", "2s"}, command...))
			if err == nil || !strings.Contains(stderr, "without --confirm") {
				t.Fatalf("want the --confirm refusal, got %v stdout=%q stderr=%q", err, stdout, stderr)
			}
			// Refused before the store, let alone WhatsApp, was opened.
			if entries, _ := os.ReadDir(storeDir); len(entries) != 0 {
				t.Fatalf("store dir has %d entries after a refusal", len(entries))
			}
		})
	}
}

func TestContactsBlockDelegatesWhileSyncHoldsLock(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	tests := []struct {
		verb  string
		block bool
		list  *types.Blocklist
	}{
		{verb: "block", block: true, list: blocklistOf(testBlockLID, testBlockPN)},
		{verb: "unblock", block: false, list: &types.Blocklist{}},
	}
	for _, tt := range tests {
		t.Run(tt.verb, func(t *testing.T) {
			client := &fakeBlockClient{list: tt.list}
			seen := make(chan sendDelegateRequest, 2)
			storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(client, nil, nil, seen))

			stdout, stderr, err := runPresenceDelegateHelper(t, []string{
				"--store", storeDir, "--json", "--timeout", "2s", "contacts", tt.verb, "--jid", testBlockPN, "--confirm",
			})
			if err != nil {
				t.Fatalf("contacts %s: %v stdout=%q stderr=%q", tt.verb, err, stdout, stderr)
			}
			req := <-seen
			if req.Kind != blockKind || req.JID != testBlockPN {
				t.Fatalf("delegated request = %+v", req)
			}
			if req.Confirm == nil || !*req.Confirm {
				t.Fatalf("delegated request did not carry confirm: true")
			}
			if req.Block == nil || *req.Block != tt.block {
				t.Fatalf("delegated block = %v, want %t", req.Block, tt.block)
			}
			if calls := client.snapshot(); len(calls) != 1 {
				t.Fatalf("UpdateBlocklist calls = %q", calls)
			}
			var want bytes.Buffer
			if err := out.WriteJSON(&want, blockResult{JID: testBlockPN, Blocked: tt.block}); err != nil {
				t.Fatal(err)
			}
			if commandStdout(stdout) != want.String() {
				t.Fatalf("stdout = %q, want the direct output %q", stdout, want.String())
			}

			stdout, stderr, err = runPresenceDelegateHelper(t, []string{
				"--store", storeDir, "--timeout", "2s", "contacts", tt.verb, "--jid", testBlockPN, "--confirm",
			})
			if err != nil || commandStdout(stdout) != "OK\n" {
				t.Fatalf("text output: %v stdout=%q stderr=%q", err, stdout, stderr)
			}
		})
	}
}

func TestContactsBlockDelegatedRefusalFailsTheCommand(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(&fakeBlockClient{list: &types.Blocklist{}}, nil, nil, nil))
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "contacts", "block", "--jid", testBlockPN, "--confirm",
	})
	if err == nil || !strings.Contains(stderr, "not_applied: block "+testBlockPN) {
		t.Fatalf("want the not_applied failure, got %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

// A JID that cannot be a user's is refused before the store is opened or the
// running sync is asked.
func TestContactsBlockRefusesANameAsJID(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	seen := make(chan sendDelegateRequest, 2)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(&fakeBlockClient{}, nil, nil, seen))
	for _, verb := range []string{"block", "unblock"} {
		stdout, stderr, err := runPresenceDelegateHelper(t, []string{
			"--store", storeDir, "--timeout", "2s", "contacts", verb, "--jid", "example@lid", "--confirm",
		})
		if err == nil || !strings.Contains(stderr, "invalid_request: jid must be a user's JID") {
			t.Fatalf("%s: want the invalid_request refusal, got %v stdout=%q stderr=%q", verb, err, stdout, stderr)
		}
	}
	select {
	case req := <-seen:
		t.Fatalf("a malformed JID reached the running sync as %q %q", req.Kind, req.JID)
	default:
	}
}

func TestContactsBlockRunsDirectlyWithoutSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	// No sync holds the lock, so the command opens the store itself and
	// reaches the WhatsApp session, which this fresh store does not have.
	storeDir := shortPresenceDelegateStoreDir(t)
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{
		"--store", storeDir, "--timeout", "2s", "contacts", "block", "--jid", testBlockPN, "--confirm",
	})
	if err == nil || !strings.Contains(stderr, "not authenticated") {
		t.Fatalf("want the direct path's auth error, got %v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestBlockAndLeaveExplainAnOlderSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := startLockedGroupDelegate(t, func(_ context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		return sendDelegateResponse{}, fmt.Errorf("unsupported send kind %q", req.Kind)
	})
	commands := map[string][]string{
		"contacts block":   {"contacts", "block", "--jid", testBlockPN, "--confirm"},
		"contacts unblock": {"contacts", "unblock", "--jid", testBlockPN, "--confirm"},
		"groups leave":     {"groups", "leave", "--jid", testGroupJID, "--confirm"},
	}
	for want, command := range commands {
		t.Run(want, func(t *testing.T) {
			stdout, stderr, err := runPresenceDelegateHelper(t, append([]string{"--store", storeDir, "--timeout", "2s"}, command...))
			if err == nil || !strings.Contains(stderr, "does not support delegated "+want) || !strings.Contains(stderr, "restart `wacli sync`") {
				t.Fatalf("want the restart hint for %s, got %v stdout=%q stderr=%q", want, err, stdout, stderr)
			}
		})
	}
}

func TestBlockAndLeaveRespectReadOnly(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	seen := make(chan sendDelegateRequest, 3)
	storeDir := startLockedGroupDelegate(t, blockDelegateExecutor(&fakeBlockClient{}, &fakeLeaveClient{}, &fakeLeaveStore{}, seen))
	for _, command := range [][]string{
		{"contacts", "block", "--jid", testBlockPN, "--confirm"},
		{"contacts", "unblock", "--jid", testBlockPN, "--confirm"},
		{"groups", "leave", "--jid", testGroupJID, "--confirm"},
	} {
		stdout, stderr, err := runPresenceDelegateHelper(t, append([]string{"--store", storeDir, "--read-only", "--timeout", "2s"}, command...))
		if err == nil || !strings.Contains(stdout+stderr, "read-only") {
			t.Fatalf("%v: want read-only rejection, got %v stdout=%q stderr=%q", command, err, stdout, stderr)
		}
	}
	select {
	case req := <-seen:
		t.Fatalf("read-only command reached the running sync as %q", req.Kind)
	default:
	}
}

func mustJID(raw string) types.JID {
	jid, err := types.ParseJID(raw)
	if err != nil {
		panic(err)
	}
	return jid
}
