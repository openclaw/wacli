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

func (f *fakeBlockClient) ResolvePNToLID(_ context.Context, jid types.JID) types.JID {
	if jid.String() == testBlockPN {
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
	return sendDelegateRequest{Version: sendDelegateVersion, Kind: blockKind, JID: jid, Block: newDelegateBool(block), Confirm: newDelegateBool(true)}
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
			if calls := client.snapshot(); len(calls) != 1 || calls[0] != fmt.Sprintf("%s block=%t", tt.jid, tt.block) {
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
		{name: "not on WhatsApp", err: fmt.Errorf("%w: no LID found", whatsmeow.ErrRecipientNotOnWhatsApp), wantRefusal: delegateNotFound, wantWords: "is not on WhatsApp"},
		{name: "not connected", err: wa.ErrNotConnected, wantWords: "so nothing was sent"},
		{name: "refused", err: &whatsmeow.IQError{Code: 400}, wantWords: "WhatsApp refused it, so nothing changed"},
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

func TestExecuteDelegatedBlockRequiresConfirm(t *testing.T) {
	for name, confirm := range map[string]*delegateBool{
		"left out":    nil,
		"false":       newDelegateBool(false),
		"not boolean": {},
	} {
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
		"no jid":         confirmedBlockRequest("", true),
		"a name":         confirmedBlockRequest("Alice", true),
		"a bare number":  confirmedBlockRequest("15550000001", true),
		"a group":        confirmedBlockRequest(testGroupJID, true),
		"padded jid":     confirmedBlockRequest(" "+testBlockPN, true),
		"no block":       {Version: sendDelegateVersion, Kind: blockKind, JID: testBlockPN, Confirm: newDelegateBool(true)},
		"block a string": {Version: sendDelegateVersion, Kind: blockKind, JID: testBlockPN, Block: &delegateBool{}, Confirm: newDelegateBool(true)},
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
	server, client := net.Pipe()
	slot := make(chan struct{}, 1)
	slot <- struct{}{}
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
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: confirm must be true: block changes the WhatsApp account, like ` + "`wacli contacts unblock --confirm`" + `"}`,
		},
		{
			// Not a decoding failure with no code (#629's review).
			name: "block a string",
			line: `{"version":1,"kind":"block","jid":"` + testBlockPN + `","block":"true","confirm":true}`,
			want: `{"ok":false,"code":"invalid_request","error":"invalid_request: block must be true or false"}`,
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
			if confirmed, ok := req.Confirm.get(); !ok || !confirmed {
				t.Fatalf("delegated request did not carry confirm: true")
			}
			if block, ok := req.Block.get(); !ok || block != tt.block {
				t.Fatalf("delegated block = %v/%v, want %t", block, ok, tt.block)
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

func TestDelegateBoolDecodesOnlyJSONBooleans(t *testing.T) {
	for raw, want := range map[string]struct{ value, ok bool }{
		`{"block":true}`:   {true, true},
		`{"block":false}`:  {false, true},
		`{"block":"true"}`: {false, false},
		`{"block":1}`:      {false, false},
		`{"block":null}`:   {false, false},
		`{}`:               {false, false},
	} {
		var req sendDelegateRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("%s: decoding failed: %v", raw, err)
		}
		if value, ok := req.Block.get(); value != want.value || ok != want.ok {
			t.Fatalf("%s: got %t/%t, want %t/%t", raw, value, ok, want.value, want.ok)
		}
	}
	encoded, err := json.Marshal(sendDelegateRequest{Kind: blockKind, Block: newDelegateBool(false), Confirm: newDelegateBool(true)})
	if err != nil || !strings.Contains(string(encoded), `"block":false,"confirm":true`) {
		t.Fatalf("encoded = %s, %v", encoded, err)
	}
	if encoded, _ := json.Marshal(sendDelegateRequest{Kind: "text"}); strings.Contains(string(encoded), "block") || strings.Contains(string(encoded), "confirm") {
		t.Fatalf("other kinds must not carry block or confirm: %s", encoded)
	}
}

func mustJID(raw string) types.JID {
	jid, err := types.ParseJID(raw)
	if err != nil {
		panic(err)
	}
	return jid
}
