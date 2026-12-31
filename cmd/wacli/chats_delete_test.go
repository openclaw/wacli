package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/lock"
	"go.mau.fi/whatsmeow/types"
)

type fakeDeleteChatCall struct {
	chat    types.JID
	through time.Time
}

// fakeDeleteChatApp answers the way app.DeleteChat does: a range it sent, or
// a refusal or failure set by the test.
type fakeDeleteChatApp struct {
	calls   chan fakeDeleteChatCall
	mu      sync.Mutex // guards the answer, which a test can change between calls
	deleted app.ChatDeleted
	err     error
}

func (f *fakeDeleteChatApp) DeleteChat(_ context.Context, chat types.JID, through time.Time) (app.ChatDeleted, error) {
	f.calls <- fakeDeleteChatCall{chat: chat, through: through}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return app.ChatDeleted{}, f.err
	}
	deleted := f.deleted
	deleted.Chat = chat
	return deleted, nil
}

func (f *fakeDeleteChatApp) nextCall(t *testing.T) fakeDeleteChatCall {
	t.Helper()
	select {
	case call := <-f.calls:
		return call
	case <-contextWithTestTimeout(t).Done():
		t.Fatal("timed out waiting for the delete")
		return fakeDeleteChatCall{}
	}
}

func newFakeDeleteChatApp() *fakeDeleteChatApp {
	return &fakeDeleteChatApp{
		calls: make(chan fakeDeleteChatCall, 4),
		deleted: app.ChatDeleted{
			LastMessageID: "3EB0AAAA0000000000001",
			Through:       time.Date(2026, 3, 4, 9, 59, 12, 0, time.UTC),
		},
	}
}

func TestExecuteDelegatedDeleteChatPassesTheChatAndTheTime(t *testing.T) {
	fake := newFakeDeleteChatApp()
	resp, err := executeDelegatedDeleteChat(context.Background(), fake, sendDelegateRequest{
		Kind:    deleteChatKind,
		To:      "15550001010@s.whatsapp.net",
		Through: "2026-03-04T10:00:00.250Z",
	})
	if err != nil {
		t.Fatalf("executeDelegatedDeleteChat: %v", err)
	}
	call := fake.nextCall(t)
	if call.chat.String() != "15550001010@s.whatsapp.net" || !call.through.Equal(time.Date(2026, 3, 4, 10, 0, 0, 250_000_000, time.UTC)) {
		t.Fatalf("call = %+v, want the chat through 10:00:00.250", call)
	}
	if !resp.OK || resp.Code != "deleted" || resp.Chat != "15550001010@s.whatsapp.net" ||
		resp.LastMessageID != "3EB0AAAA0000000000001" || resp.DeletedThrough != "2026-03-04T09:59:12Z" || resp.ID != "" {
		t.Fatalf("response = %+v", resp)
	}
}

func TestExecuteDelegatedDeleteChatValidatesBeforeAppUse(t *testing.T) {
	tests := []struct {
		name, to, through, want string
	}{
		{name: "no chat", through: "2026-03-04T10:00:00Z", want: "--chat is required"},
		{name: "a name", to: "Nora Vitale", through: "2026-03-04T10:00:00Z", want: "--chat must be a JID or a phone number"},
		{name: "no time", to: "15550001010@s.whatsapp.net", want: "--through is required"},
		{name: "not RFC 3339", to: "15550001010@s.whatsapp.net", through: "1772618400", want: "--through must be an RFC 3339 time"},
		{name: "a time still to come", to: "15550001010@s.whatsapp.net", through: time.Now().Add(time.Minute).Format(time.RFC3339), want: "is in the future"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeDeleteChatApp()
			_, err := executeDelegatedDeleteChat(context.Background(), fake, sendDelegateRequest{Kind: deleteChatKind, To: tt.to, Through: tt.through})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			select {
			case call := <-fake.calls:
				t.Fatalf("invalid request reached the app: %+v", call)
			default:
			}
		})
	}
}

func TestExecuteDelegatedSendRoutesDeleteChat(t *testing.T) {
	a, err := app.New(app.Options{StoreDir: t.TempDir()})
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	t.Cleanup(a.Close)

	_, err = executeDelegatedSend(context.Background(), a, sendDelegateRequest{
		Version: sendDelegateVersion,
		Kind:    deleteChatKind,
		To:      "15550001010@s.whatsapp.net",
	})
	if err == nil || !strings.Contains(err.Error(), "--through is required") {
		t.Fatalf("error = %v, want delete_chat's own validation", err)
	}
}

// TestDeleteChatSocketContract holds the delegate socket's request and answer
// as a socket client writes and reads them, byte for byte JSON.
func TestDeleteChatSocketContract(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	refusal := func(code, reason string) error { return &app.ChatDeleteRefusal{Code: code, Reason: reason} }
	tests := []struct {
		name string
		err  error
		want map[string]any
	}{
		{name: "deleted", want: map[string]any{
			"ok": true, "code": "deleted", "chat": "15550001010@s.whatsapp.net",
			"last_message_id": "3EB0AAAA0000000000001", "deleted_through": "2026-03-04T09:59:12Z",
		}},
		{name: "newer messages", err: refusal(app.ChatDeleteNewerMessages, "1 stored message(s) are later"), want: map[string]any{
			"ok": false, "code": "newer_messages", "error": "newer_messages: 1 stored message(s) are later",
		}},
		{name: "not found", err: refusal(app.ChatDeleteNotFound, "no chat is stored"), want: map[string]any{
			"ok": false, "code": "not_found", "error": "not_found: no chat is stored",
		}},
		{name: "LID unknown", err: refusal(app.ChatDeleteLIDUnknown, "no LID is known"), want: map[string]any{
			"ok": false, "code": "lid_unknown", "error": "lid_unknown: no LID is known",
		}},
		{name: "not one to one", err: fmt.Errorf("delete: %w", refusal(app.ChatDeleteNotOneToOne, "a group")), want: map[string]any{
			"ok": false, "code": "not_one_to_one", "error": "delete: not_one_to_one: a group",
		}},
		{name: "failure", err: fmt.Errorf("server rejected patch"), want: map[string]any{
			"ok": false, "error": "server rejected patch",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storeDir := shortPresenceDelegateStoreDir(t)
			fake := newFakeDeleteChatApp()
			fake.err = tt.err
			stop, err := startSendDelegateServerForStore(context.Background(), storeDir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				if req.Version != sendDelegateVersion || req.Kind != deleteChatKind {
					return sendDelegateResponse{}, fmt.Errorf("unexpected delegated request %d/%q", req.Version, req.Kind)
				}
				return executeDelegatedDeleteChat(ctx, fake, req)
			})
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
			request := `{"version":1,"kind":"delete_chat","to":"15550001010@s.whatsapp.net","through":"2026-03-04T10:00:00Z","timeout_ms":5000}` + "\n"
			if _, err := conn.Write([]byte(request)); err != nil {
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
			if len(got) != len(tt.want) {
				t.Fatalf("answer = %s, want exactly %v", line, tt.want)
			}
			for key, want := range tt.want {
				if got[key] != want {
					t.Fatalf("answer = %s: %s = %v, want %v", line, key, got[key], want)
				}
			}
			call := fake.nextCall(t)
			if call.chat.String() != "15550001010@s.whatsapp.net" || !call.through.Equal(time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)) {
				t.Fatalf("call = %+v", call)
			}
		})
	}
}

func TestDelegatedDeleteChatDoesNotWaitForSendQueue(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()
	if err := clientConn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("set client deadline: %v", err)
	}
	sendSlot := make(chan struct{}, 1) // empty means an earlier send owns it
	fake := newFakeDeleteChatApp()
	go handleSendDelegateConn(context.Background(), serverConn, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		return executeDelegatedDeleteChat(ctx, fake, req)
	}, sendSlot, newSendPacer(sendSpacing{}))

	if err := json.NewEncoder(clientConn).Encode(sendDelegateRequest{
		Version: sendDelegateVersion,
		Kind:    deleteChatKind,
		To:      "15550001010@s.whatsapp.net",
		Through: "2026-03-04T10:00:00Z",
	}); err != nil {
		t.Fatalf("encode request: %v", err)
	}
	var resp sendDelegateResponse
	if err := json.NewDecoder(clientConn).Decode(&resp); err != nil {
		t.Fatalf("delete waited behind the send queue: %v", err)
	}
	if !resp.OK || resp.Code != "deleted" {
		t.Fatalf("response = %+v, want deleted", resp)
	}
}

func TestChatsDeleteDelegatesThroughProductionServerWhenStoreLocked(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatalf("lock store: %v", err)
	}
	defer lk.Release()

	fake := newFakeDeleteChatApp()
	stop, err := startSendDelegateServerForStore(context.Background(), storeDir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if req.Version != sendDelegateVersion || req.Kind != deleteChatKind {
			return sendDelegateResponse{}, fmt.Errorf("unexpected delegated request %d/%q", req.Version, req.Kind)
		}
		return executeDelegatedDeleteChat(ctx, fake, req)
	})
	if err != nil {
		t.Fatalf("start production delegate server: %v", err)
	}
	defer stop()

	args := []string{"--store", storeDir, "--json", "--timeout", "750ms", "chats", "delete", "--chat", "+1 555 000 1010", "--through", "2026-03-04T11:00:00+01:00"}
	stdout, stderr, err := runPresenceDelegateHelper(t, args)
	if err != nil {
		t.Fatalf("chats delete failed: %v stdout=%q stderr=%q", err, stdout, stderr)
	}
	if call := fake.nextCall(t); call.chat.String() != "15550001010@s.whatsapp.net" || !call.through.Equal(time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("delegated call = %+v", call)
	}
	// The envelope docs/chats.md shows, not the raw delegate response.
	assertJSONLine(t, "stdout", stdout, map[string]any{
		"success": true,
		"data": map[string]any{
			"ok": true, "action": "delete", "code": "deleted", "chat": "15550001010@s.whatsapp.net",
			"last_message_id": "3EB0AAAA0000000000001", "deleted_through": "2026-03-04T09:59:12Z",
		},
		"error": nil,
	})

	fake.mu.Lock()
	fake.deleted.StoreWarning = errors.New("connection lost")
	fake.mu.Unlock()
	stdout, stderr, err = runPresenceDelegateHelper(t, args)
	if err != nil || !strings.Contains(stdout, `"store_warning":"connection lost"`) || !strings.Contains(stderr, "do not retry the delete") {
		t.Fatalf("accepted delete with a warning: %v stdout=%q stderr=%q", err, stdout, stderr)
	}

	fake.mu.Lock()
	fake.err = &app.ChatDeleteRefusal{Code: app.ChatDeleteNewerMessages, Reason: "2 stored message(s) are later"}
	fake.mu.Unlock()
	stdout, stderr, err = runPresenceDelegateHelper(t, args)
	if err == nil {
		t.Fatalf("refused delete succeeded: stdout=%q", stdout)
	}
	assertJSONLine(t, "stderr", stderr, map[string]any{
		"success": false, "data": nil, "error": "newer_messages: 2 stored message(s) are later",
	})
}

// assertJSONLine decodes output's first line, the command's own (a helper
// process that succeeds adds go test's PASS after it), as one JSON object and
// compares it with want, key for key.
func assertJSONLine(t *testing.T, name, output string, want map[string]any) {
	t.Helper()
	line, _, _ := strings.Cut(output, "\n")
	var got map[string]any
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("%s %q does not begin with a JSON object line: %v", name, output, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %s, want %v", name, output, want)
	}
}

func TestChatsDeleteReportsAnUnknownOutcomeWhenTheReplyIsLost(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	ln, err := delegate.Listen(storeDir)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// The sync process took the request, then went away.
		var req sendDelegateRequest
		_ = json.NewDecoder(conn).Decode(&req)
	}()

	_, err = delegateSend(contextWithTestTimeout(t), &rootFlags{storeDir: storeDir, timeout: 5 * time.Second}, sendDelegateRequest{
		Kind: deleteChatKind, To: "15550001010@s.whatsapp.net", Through: "2026-03-04T10:00:00Z",
	})
	if err == nil || !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "may still have gone through") {
		t.Fatalf("error = %v, want an unknown outcome", err)
	}
}

func TestChatsDeleteReportsAnUnknownOutcomeForAnAnswerWithoutACode(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatalf("lock store: %v", err)
	}
	defer lk.Release()
	stop, err := startSendDelegateServerForStore(context.Background(), storeDir, sendSpacing{}, func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
		return sendDelegateResponse{OK: true}, nil
	})
	if err != nil {
		t.Fatalf("start delegate server: %v", err)
	}
	defer stop()

	stdout, stderr, err := runPresenceDelegateHelper(t, []string{"--store", storeDir, "--json", "chats", "delete", "--chat", "15550001010@s.whatsapp.net", "--through", "2026-03-04T10:00:00Z"})
	if err == nil || !strings.Contains(stderr, "may still have gone through") {
		t.Fatalf("error = %v stdout=%q stderr=%q, want an unknown outcome", err, stdout, stderr)
	}
}

// DeleteChat marks an unknown outcome itself, so an error it left unmarked,
// such as a deadline during the sync before the send, deleted nothing.
func TestDelegatedDeleteChatKeepsAnErrorBeforeTheSendPlain(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	go func() {
		defer serverConn.Close()
		writeDelegateResult(serverConn, ctx, sendDelegateRequest{Kind: deleteChatKind}, sendDelegateResponse{}, context.DeadlineExceeded)
	}()
	var resp sendDelegateResponse
	if err := json.NewDecoder(clientConn).Decode(&resp); err != nil {
		t.Fatalf("read answer: %v", err)
	}
	if resp.OK || resp.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("answer = %+v, want the plain error", resp)
	}
}

func TestChatsDeleteKeepsItsStoreWhileItWaitsForTheLock(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	first, second := newLockedDeleteStore(t), newLockedDeleteStore(t)
	t.Setenv("WACLI_STORE_DIR", first)
	otherCalls := countDelegateConns(t, second)
	// Every attempt on the lock makes its file private again, so a file that is
	// private once more shows that the command is waiting for this store.
	lockFile := filepath.Join(first, "LOCK")
	if err := os.Chmod(lockFile, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- runChatsDelete(&rootFlags{timeout: 10 * time.Second, lockWait: 5 * time.Second}, "15550001010@s.whatsapp.net", "2026-03-04T10:00:00Z")
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		info, err := os.Stat(lockFile)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() == 0o600 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the command did not reach the lock")
		}
	}
	t.Setenv("WACLI_STORE_DIR", second)
	server := startPresenceDelegateTestSocket(t, first, func(sendDelegateRequest) sendDelegateResponse {
		return sendDelegateResponse{Error: "newer_messages: 1 stored message(s) are later"}
	})
	defer server.stop()

	if err := <-done; err == nil || !strings.Contains(err.Error(), "newer_messages") {
		t.Fatalf("error = %v, want the first store's answer", err)
	}
	if n := otherCalls(); n != 0 {
		t.Fatalf("the other store's sync process received %d connections", n)
	}
}

func TestChatsDeletePrintsAMessageIDWithoutItsControlCharacters(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := newLockedDeleteStore(t)
	server := startPresenceDelegateTestSocket(t, storeDir, func(req sendDelegateRequest) sendDelegateResponse {
		return sendDelegateResponse{OK: true, Code: deleteChatCode, Chat: req.To, LastMessageID: "3EB0\x1b[2J", DeletedThrough: req.Through}
	})
	defer server.stop()
	stdout, stderr, err := runPresenceDelegateHelper(t, []string{"--store", storeDir, "chats", "delete", "--chat", "15550001010@s.whatsapp.net", "--through", "2026-03-04T10:00:00Z"})
	if err != nil || !strings.Contains(stdout, "3EB0") || strings.Contains(stdout, "\x1b") {
		t.Fatalf("error = %v stdout=%q stderr=%q, want the ID without its escape", err, stdout, stderr)
	}
}

func TestChatsDeleteValidatesBeforeOpeningTheStore(t *testing.T) {
	storeDir := t.TempDir()
	tests := []struct {
		args []string
		want string
	}{
		{args: []string{"--through", "2026-03-04T10:00:00Z"}, want: "--chat is required"},
		{args: []string{"--chat", "15550001010@s.whatsapp.net"}, want: "--through is required"},
		{args: []string{"--chat", "15550001010@s.whatsapp.net@", "--through", "2026-03-04T10:00:00Z"}, want: "is not an exact JID"},
		{args: []string{"--chat", "200000000000002@lid@s.whatsapp.net", "--through", "2026-03-04T10:00:00Z"}, want: "is not an exact JID"},
		{args: []string{"--chat", "@s.whatsapp.net", "--through", "2026-03-04T10:00:00Z"}, want: "is not an exact JID"},
		// An unquoted number: the rest must not be dropped.
		{args: []string{"--chat", "15550001", "010", "--through", "2026-03-04T10:00:00Z"}, want: `unknown command "010"`},
		{args: []string{"--chat", "120363000000000001@g.us", "--through", "2026-03-04T10:00:00Z"}, want: "not_one_to_one: "},
		{args: []string{"--chat", "13135550002", "--through", "2026-03-04T10:00:00Z"}, want: "not_one_to_one: "},
		{args: []string{"--chat", "15550001010@s.whatsapp.net", "--through", "yesterday"}, want: "--through must be an RFC 3339 time"},
		{args: []string{"--chat", "15550001010@s.whatsapp.net", "--through", time.Now().Add(time.Minute).Format(time.RFC3339)}, want: "is in the future"},
		{args: []string{"--chat", "15550001010@s.whatsapp.net", "--through", "2026-03-04T10:00:00Z", "--read-only"}, want: "read-only mode"},
	}
	for _, tt := range tests {
		err := execute(append([]string{"--store", storeDir, "chats", "delete"}, tt.args...))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("chats delete %v: error = %v, want %q", tt.args, err, tt.want)
		}
	}
}

func TestExplainDeleteChatDelegateErrorNamesTheRestart(t *testing.T) {
	rejected := fmt.Errorf(`unsupported send kind %q`, deleteChatKind)
	err := explainDeleteChatDelegateError(rejected)
	if err == nil || !strings.Contains(err.Error(), "restart `wacli sync`") || !strings.Contains(err.Error(), "deleted nothing") {
		t.Fatalf("error = %v, want the restart hint", err)
	}
	other := fmt.Errorf("server rejected patch")
	if got := explainDeleteChatDelegateError(other); got != other {
		t.Fatalf("other error rewritten: %v", got)
	}
}
