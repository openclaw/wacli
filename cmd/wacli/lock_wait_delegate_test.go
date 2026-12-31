package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/store"
)

// Every command that sync --follow can take must reach it while --lock-wait is
// set, because sync keeps the lock for as long as it runs.
func TestLockWaitHandsCommandsToRunningSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	const (
		user  = "15550001001@s.whatsapp.net"
		group = "120363000000000001@g.us"
		wait  = 10 * time.Second
	)
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind string
		args []string
	}{
		{"text", []string{"send", "text", "--to", user, "--message", "hi"}},
		{privateReplyTextKind, []string{"send", "text", "--to", user, "--message", "hi", "--reply-to", "M1", "--reply-to-chat", group}},
		{"file", []string{"send", "file", "--to", user, "--file", file}},
		{"sticker", []string{"send", "sticker", "--to", user, "--file", file}},
		{"voice", []string{"send", "voice", "--to", user, "--file", file}},
		{"react", []string{"send", "react", "--to", user, "--id", "M1", "--reaction", "x"}},
		{"location", []string{"send", "location", "--to", user, "--latitude", "1", "--longitude", "2"}},
		{"contact", []string{"send", "contact", "--to", user, "--name", "Test", "--phone", "+15550001002"}},
		{"poll", []string{"send", "poll", "--to", user, "--question", "Q", "--option", "A", "--option", "B"}},
		{"button_list_select", []string{"send", "select", "--to", user, "--id", "M1", "--index", "1"}},
		{sendStatusKind, []string{"send", "status", "--message", "hi"}},
		{"poll_vote", []string{"poll", "vote", "--to", user, "--id", "M1", "--option", "A"}},
		{"presence", []string{"presence", "typing", "--to", user}},
		{presenceSubscribeKind, []string{"presence", "subscribe", "--to", user}},
		{editDelegateKind(nil), []string{"messages", "edit", "--chat", user, "--id", "M1", "--message", "new"}},
		{pinMessageKind, []string{"messages", "pin", "--chat", user, "--id", "M1"}},
		{deleteKind, []string{"messages", "delete", "--chat", delLID, "--id", delID}},
		{deleteKind, []string{"messages", "revoke", "--chat", delLID, "--id", delID}},
		{chatStateKind, []string{"chats", "archive", "--chat", user}},
		{contactsCheckKind, []string{"contacts", "check", "+15550001001"}},
		{contactsSaveKind, []string{"contacts", "save", "--account-wide", "--name", "Test", "--jid", user}},
		{blockKind, []string{"contacts", "block", "--jid", user, "--confirm"}},
		{blockKind, []string{"contacts", "unblock", "--jid", user, "--confirm"}},
		{groupCreateKind, []string{"groups", "create", "--name", "Test"}},
		{leaveGroupKind, []string{"groups", "leave", "--jid", group, "--confirm"}},
		{groupInfoKind, []string{"groups", "info", "--jid", group}},
		{groupInviteLinkKind, []string{"groups", "invite", "link", "get", "--jid", group}},
		{profilePictureInfoKind, []string{"profile", "picture-info", "--jid", user}},
		{mediaDownloadKind, []string{"media", "download", "--chat", user, "--id", "M1"}},
	} {
		t.Run(strings.Join(tc.args[:2], " "), func(t *testing.T) {
			t.Parallel()
			storeDir := newLockedDeleteStore(t)
			kinds := make(chan string, 2)
			stop, err := startSendDelegateServerForStore(t.Context(), storeDir, sendSpacing{}, func(_ context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
				kinds <- req.Kind
				return sendDelegateResponse{}, errors.New("synthetic refusal")
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			started := time.Now()
			_, stderr, err := runPresenceDelegateHelper(t, append([]string{"--store", storeDir, "--lock-wait", wait.String()}, tc.args...))
			if elapsed := time.Since(started); elapsed >= wait {
				t.Errorf("command waited %s for a lock that sync keeps", elapsed)
			}
			if err == nil || !strings.Contains(stderr, "synthetic refusal") {
				t.Fatalf("err=%v stderr=%q, want the running sync's answer", err, stderr)
			}
			if len(kinds) != 1 || <-kinds != tc.kind {
				t.Fatalf("sync did not receive exactly one %s request", tc.kind)
			}
		})
	}
}

func TestLockWaitUsesSyncThatBecomesReady(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := lockedDelegateStore(t)
	// Sync holds the lock while it connects and opens its socket afterwards.
	var requests atomic.Int32
	var stop func()
	var listenErr error
	ready := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() {
		defer close(ready)
		stop, listenErr = startSendDelegateServerForStore(context.Background(), storeDir, sendSpacing{}, func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
			requests.Add(1)
			return sendDelegateResponse{OK: true}, nil
		})
	})
	flags := &rootFlags{storeDir: storeDir, timeout: 10 * time.Second, lockWait: 10 * time.Second}
	started := time.Now()
	a, lk, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, lockErr error) error {
		_, _, err := tryDelegateSend(ctx, flags, lockErr, sendDelegateRequest{Kind: "text"})
		return err
	})
	<-ready
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	defer stop()
	if a != nil || err != nil || requests.Load() != 1 {
		closeApp(a, lk)
		t.Fatalf("app=%v err=%v requests=%d, want one delegated request", a != nil, err, requests.Load())
	}
	if elapsed := time.Since(started); elapsed >= flags.lockWait {
		t.Fatalf("waited %s although sync became ready", elapsed)
	}
}

func TestLockWaitOutlastsHolderWithoutSync(t *testing.T) {
	dir := t.TempDir()
	lk, err := lock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	var delegated int
	time.AfterFunc(300*time.Millisecond, func() { _ = lk.Release() })
	a, held, err := newAppOrDelegate(t.Context(), &rootFlags{storeDir: dir, lockWait: 10 * time.Second}, func(ctx context.Context, lockErr error) error {
		delegated++
		return lockErr
	})
	if err != nil || a == nil || held == nil || delegated != 0 {
		t.Fatalf("app=%v err=%v delegated=%d, want the lock after the writer finished", a != nil, err, delegated)
	}
	closeApp(a, held)
}

// Sync can stop between accepting the connection and receiving the
// command. Nothing was sent, so the rest of --lock-wait still applies.
func TestLockWaitContinuesWhenSyncStopsBeforeRequest(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	ln, err := delegate.Listen(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	flags := &rootFlags{storeDir: storeDir, lockWait: 10 * time.Second}
	calls := 0
	a, held, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, lockErr error) error {
		calls++
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		_ = peer.Close()
		_ = ln.Close()
		_, delegated, err := tryDelegateSend(ctx, flags, lockErr, sendDelegateRequest{Kind: "text"})
		if delegated {
			t.Error("request reached a stopped sync")
		}
		_ = lk.Release()
		return err
	})
	if err != nil || a == nil || calls != 1 {
		t.Fatalf("app=%v err=%v delegate calls=%d, want the released lock", a != nil, err, calls)
	}
	closeApp(a, held)
}

// A request that reached sync may have been carried out even when the answer
// is lost, so the command must neither ask again nor open the free store.
func TestLockWaitNeverRepeatsRequestThatReachedSync(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := shortPresenceDelegateStoreDir(t)
	lk, err := lock.Acquire(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	ln, err := delegate.Listen(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var requests atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req sendDelegateRequest
			if json.NewDecoder(conn).Decode(&req) == nil {
				requests.Add(1)
				_ = lk.Release()
			}
			_ = conn.Close()
		}
	}()
	defer func() { _ = ln.Close(); <-done }()
	flags := &rootFlags{storeDir: storeDir, timeout: 10 * time.Second, lockWait: 2 * time.Second}
	a, held, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, lockErr error) error {
		_, _, err := tryDelegateSend(ctx, flags, lockErr, sendDelegateRequest{Kind: "text"})
		return err
	})
	if a != nil {
		closeApp(a, held)
		t.Fatal("opened the store after the request reached sync")
	}
	if err == nil || !strings.Contains(err.Error(), "check before retrying") || lock.IsLocked(err) || requests.Load() != 1 {
		t.Fatalf("err=%v requests=%d, want one failed request", err, requests.Load())
	}
}

func TestLockWaitConcurrentSlowReplies(t *testing.T) {
	dir := lockedDelegateStore(t)
	flags := &rootFlags{storeDir: dir, lockWait: 500 * time.Millisecond, timeout: 5 * time.Second}
	release := make(chan struct{})
	var counts [2]atomic.Int32
	var active atomic.Int32
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if active.Add(1) != 1 {
			t.Error("concurrent sends bypassed the queue")
		}
		defer active.Add(-1)
		counts[req.Pick].Add(1)
		select {
		case <-release:
			return sendDelegateResponse{OK: true, ID: req.ID}, nil
		case <-ctx.Done():
			return sendDelegateResponse{}, ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ready := make(chan struct{}, 2)
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			id := fmt.Sprintf("test-%d", i)
			a, lk, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, locked error) error {
				ready <- struct{}{}
				resp, sent, err := tryDelegateSend(ctx, flags, locked, sendDelegateRequest{Kind: "text", ID: id, Pick: i})
				if err == nil && (!sent || resp.ID != id) {
					return fmt.Errorf("mismatched reply to %s: %s", id, resp.ID)
				}
				return err
			})
			if a != nil {
				closeApp(a, lk)
				err = errors.New("unexpected direct execution")
			}
			results <- err
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("both commands should reach sync")
		}
	}
	time.Sleep(flags.lockWait + 50*time.Millisecond)
	close(release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if counts[0].Load() != 1 || counts[1].Load() != 1 {
		t.Fatalf("counts = %d, %d", counts[0].Load(), counts[1].Load())
	}
}

func TestLockWaitOldSyncRefusalIsFinal(t *testing.T) {
	dir := lockedDelegateStore(t)
	var requests, actions atomic.Int32
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(_ context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		requests.Add(1)
		if req.Kind == "text" {
			actions.Add(1)
		}
		return sendDelegateResponse{}, fmt.Errorf("unsupported send kind %q", req.Kind)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	_, stderr, err := runPresenceDelegateHelper(t, []string{"--store", dir, "--lock-wait", "3s", "send", "text", "--to", delPN, "--reply-to", delID, "--reply-to-chat", delGroup, "--message", "hi"})
	if err == nil || !strings.Contains(stderr, "sent nothing") || requests.Load() != 1 || actions.Load() != 0 {
		t.Fatalf("error=%v stderr=%q requests=%d actions=%d", err, stderr, requests.Load(), actions.Load())
	}
}

func TestLockWaitCanceled(t *testing.T) {
	for _, phase := range []string{"before", "connected", "dispatched"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := lockedDelegateStore(t)
			flags := &rootFlags{storeDir: dir, lockWait: 2 * time.Second, timeout: 5 * time.Second}
			var calls, requests atomic.Int32
			stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
				requests.Add(1)
				cancel()
				<-ctx.Done()
				return sendDelegateResponse{}, ctx.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			if phase == "before" {
				cancel()
			}
			a, lk, err := newAppOrDelegate(ctx, flags, func(ctx context.Context, locked error) error {
				calls.Add(1)
				if phase == "connected" {
					cancel()
				}
				_, _, err := tryDelegateSend(ctx, flags, locked, sendDelegateRequest{Kind: "text"})
				return err
			})
			if a != nil || lk != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("app=%v err=%v", a != nil, err)
			}
			wantCalls, wantRequests := int32(1), int32(0)
			if phase == "before" {
				wantCalls = 0
			}
			if phase == "dispatched" {
				wantRequests = 1
				if !strings.Contains(err.Error(), "check before retrying") {
					t.Fatal(err)
				}
			}
			if calls.Load() != wantCalls || requests.Load() != wantRequests {
				t.Fatalf("attempts=%d requests=%d", calls.Load(), requests.Load())
			}
		})
	}
}

func TestLockWaitEmptyConnectionSkipsQueueAndReply(t *testing.T) {
	server, client := net.Pipe()
	slot := make(chan struct{}, 1)
	pacer := newSendPacer(sendSpacing{min: time.Second, max: time.Second})
	done := make(chan struct{})
	var calls atomic.Int32
	go func() {
		defer close(done)
		handleSendDelegateConn(t.Context(), server, func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
			calls.Add(1)
			return sendDelegateResponse{}, nil
		}, slot, pacer)
	}()
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("empty connection queued for a send slot")
	}
	if calls.Load() != 0 || pacer.hasLast || len(slot) != 0 {
		t.Fatal("empty connection consumed a turn")
	}
}

func TestLockWaitDirectOnlyRevoke(t *testing.T) {
	for _, missing := range []string{"message", "sender"} {
		t.Run(missing, func(t *testing.T) {
			dir := shortPresenceDelegateStoreDir(t)
			db := openDeleteStore(t, dir)
			sender := ""
			if missing == "sender" {
				putDeleteRow(t, db, delGroup, delID, func(p *store.UpsertMessageParams) { p.FromMe, p.SenderJID = false, "" })
				sender = delPN
			}
			lk, err := lock.Acquire(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lk.Release()
			ln, err := delegate.Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan error, 1)
			go func() {
				peer, err := ln.Accept()
				if err == nil {
					_, err = json.NewDecoder(peer).Token()
					_ = peer.Close()
				}
				_ = ln.Close()
				_ = lk.Release()
				done <- err
			}()
			flags := &rootFlags{storeDir: dir, lockWait: 2 * time.Second, timeout: 3 * time.Second}
			var calls int
			a, held, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, locked error) error {
				calls++
				return delegateDeleteOrLockError(ctx, flags, locked, delGroup, delID, sender, 0, false)
			})
			_ = ln.Close()
			readErr := <-done
			if a == nil || err != nil || calls != 1 || !errors.Is(readErr, io.EOF) {
				t.Fatalf("direct=%v attempts=%d err=%v delegate read=%v", a != nil, calls, err, readErr)
			}
			closeApp(a, held)
		})
	}
}

func TestLockWaitRevokeBecomesBindable(t *testing.T) {
	dir := lockedDelegateStore(t)
	db := openDeleteStore(t, dir)
	var received atomic.Int32
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(_ context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		received.Add(1)
		return sendDelegateResponse{OK: true, Sent: true, ID: "sent", To: req.TargetChat, Target: req.ID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	flags := &rootFlags{storeDir: dir, timeout: 2 * time.Second, lockWait: time.Second}
	attempts := 0
	a, held, err := newAppOrDelegate(t.Context(), flags, func(ctx context.Context, locked error) error {
		attempts++
		_, _, err := tryDelegateDelete(ctx, flags, locked, delGroup, delID, "", 0, false)
		if attempts == 1 {
			if err == nil || !strings.Contains(err.Error(), "not stored") {
				t.Fatalf("missing target: %v", err)
			}
			putDeleteRow(t, db, delGroup, delID, nil)
		}
		return err
	})
	if a != nil || held != nil || err != nil || attempts != 2 || received.Load() != 1 {
		t.Fatalf("attempts=%d requests=%d err=%v", attempts, received.Load(), err)
	}
}

func TestLockWaitStillAppliesToDeleteMedia(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := newLockedDeleteStore(t)
	accepted := countDelegateConns(t, storeDir)
	_, stderr, err := runPresenceDelegateHelper(t, []string{"--store", storeDir, "--lock-wait", "300ms", "messages", "delete", "--chat", delLID, "--id", delID, "--for-me", "--delete-media"})
	if n := accepted(); err == nil || !strings.Contains(stderr, "timed out waiting for store lock after 300ms") || n != 0 {
		t.Fatalf("err=%v stderr=%q connections=%d, want the full lock wait", err, stderr, n)
	}
}
