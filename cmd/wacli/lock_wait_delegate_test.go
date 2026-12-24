package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/lock"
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
		{groupCreateKind, []string{"groups", "create", "--name", "Test"}},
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
	a, lk, err := newAppOrDelegate(t.Context(), flags, func(lockErr error) error {
		_, _, err := tryDelegateSend(t.Context(), flags, lockErr, sendDelegateRequest{Kind: "text"})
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
	time.AfterFunc(300*time.Millisecond, func() { _ = lk.Release() })
	a, held, err := newAppOrDelegate(t.Context(), &rootFlags{storeDir: dir, lockWait: 10 * time.Second}, func(lockErr error) error {
		t.Errorf("delegated without a running sync: %v", lockErr)
		return lockErr
	})
	if err != nil || a == nil {
		t.Fatalf("app=%v err=%v, want the lock after the writer finished", a != nil, err)
	}
	closeApp(a, held)
}

// Sync can stop between answering the first connection and receiving the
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
	a, held, err := newAppOrDelegate(t.Context(), flags, func(lockErr error) error {
		calls++
		_ = ln.Close()
		_, delegated, err := tryDelegateSend(t.Context(), flags, lockErr, sendDelegateRequest{Kind: "text"})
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
	go func() {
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
	flags := &rootFlags{storeDir: storeDir, timeout: 10 * time.Second, lockWait: 2 * time.Second}
	a, held, err := newAppOrDelegate(t.Context(), flags, func(lockErr error) error {
		_, _, err := tryDelegateSend(t.Context(), flags, lockErr, sendDelegateRequest{Kind: "text"})
		return err
	})
	if a != nil {
		closeApp(a, held)
		t.Fatal("opened the store after the request reached sync")
	}
	if err == nil || lock.IsLocked(err) || requests.Load() != 1 {
		t.Fatalf("err=%v requests=%d, want one failed request", err, requests.Load())
	}
}

func TestLockWaitStillAppliesToDeleteForMe(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	storeDir := newLockedDeleteStore(t)
	accepted := countDelegateConns(t, storeDir)
	_, stderr, err := runPresenceDelegateHelper(t, []string{"--store", storeDir, "--lock-wait", "300ms", "messages", "delete", "--chat", delLID, "--id", delID, "--for-me"})
	if n := accepted(); err == nil || !strings.Contains(stderr, "timed out waiting for store lock after 300ms") || n != 0 {
		t.Fatalf("err=%v stderr=%q connections=%d, want the full lock wait", err, stderr, n)
	}
}
