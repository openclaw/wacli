//go:build darwin || linux || dragonfly || freebsd || netbsd || openbsd

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/wa"
)

func writeSocketRequest(t *testing.T, dir, kind string, timeout time.Duration, halfClose bool) net.Conn {
	t.Helper()
	conn, err := delegate.Dial(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(conn, `{"version":1,"kind":%q,"timeout_ms":%d}`+"\n", kind, timeout.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if halfClose {
		if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// startBusySync serves requests while a "blocker" send occupies the queue until
// release is closed. It counts every other request that starts.
func startBusySync(t *testing.T) (dir string, release chan struct{}, started *atomic.Int32) {
	t.Helper()
	dir = shortPresenceDelegateStoreDir(t)
	release, started = make(chan struct{}), &atomic.Int32{}
	busy := make(chan struct{})
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if req.Kind == "blocker" {
			close(busy)
			select {
			case <-release:
			case <-ctx.Done():
				return sendDelegateResponse{}, ctx.Err()
			}
			return sendDelegateResponse{OK: true}, nil
		}
		started.Add(1)
		return sendDelegateResponse{OK: true}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	writeSocketRequest(t, dir, "blocker", 30*time.Second, false)
	select {
	case <-busy:
	case <-time.After(5 * time.Second):
		t.Fatal("blocking send did not take the slot")
	}
	return dir, release, started
}

func readSocketReply(conn net.Conn) (sendDelegateResponse, error) {
	var resp sendDelegateResponse
	raw, err := io.ReadAll(conn)
	if err == nil {
		err = json.Unmarshal(raw, &resp)
	}
	return resp, err
}

func TestHalfClosedCallerGetsReply(t *testing.T) {
	for _, kind := range []string{profilePictureInfoKind, groupInfoKind, chatStateKind, deleteForMeKind, deleteKind, mediaDownloadKind, "text"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			dir := shortPresenceDelegateStoreDir(t)
			var started atomic.Int32
			stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
				started.Add(1)
				select {
				case <-time.After(300 * time.Millisecond):
					return sendDelegateResponse{OK: true}, nil
				case <-ctx.Done():
					return sendDelegateResponse{}, ctx.Err()
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			resp, err := readSocketReply(writeSocketRequest(t, dir, kind, 15*time.Second, true))
			if err != nil || !resp.OK || started.Load() != 1 {
				t.Fatalf("err=%v reply=%+v started=%d", err, resp, started.Load())
			}
		})
	}
}

func TestHalfClosedCallerKeepsItsPlaceInQueue(t *testing.T) {
	dir, release, started := startBusySync(t)
	conn := writeSocketRequest(t, dir, "text", 15*time.Second, true)
	time.Sleep(200 * time.Millisecond)
	close(release)
	resp, err := readSocketReply(conn)
	if err != nil || !resp.OK || started.Load() != 1 {
		t.Fatalf("err=%v reply=%+v started=%d", err, resp, started.Load())
	}
}

func TestDisconnectedCallerNeverStartsQueuedSend(t *testing.T) {
	for _, halfFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("half-closed first=%v", halfFirst), func(t *testing.T) {
			dir, release, started := startBusySync(t)
			conn := writeSocketRequest(t, dir, "text", 15*time.Second, halfFirst)
			time.Sleep(200 * time.Millisecond)
			_ = conn.Close()
			time.Sleep(200 * time.Millisecond)
			close(release)
			// This send joins the queue last, so its reply means the queue is empty.
			resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 15*time.Second, false))
			if err != nil || !resp.OK || started.Load() != 1 {
				t.Fatalf("err=%v reply=%+v started=%d, want only the connected caller's send", err, resp, started.Load())
			}
		})
	}
}

func TestDisconnectedCallerAtDispatch(t *testing.T) {
	for _, kind := range []string{"text", deleteKind, mediaDownloadKind, deleteForMeKind} {
		t.Run(kind, func(t *testing.T) {
			dir := shortPresenceDelegateStoreDir(t)
			ln, err := delegate.Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			client := writeSocketRequest(t, dir, kind, 5*time.Second, true)
			server, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			slot := make(chan struct{}, 1)
			slot <- struct{}{}
			pacer := newSendPacer(sendSpacing{min: time.Second, max: time.Second})
			if kind == "text" || kind == deleteKind {
				pacer.record()
				// Close as the last pacing wait ends, without giving a
				// background watcher an extra scheduling turn.
				pacer.sleep = func(context.Context, time.Duration) { _ = client.Close() }
			} else {
				_ = client.Close()
			}
			var calls int
			handleSendDelegateConn(t.Context(), server, func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
				calls++
				return sendDelegateResponse{OK: true}, nil
			}, slot, pacer, slot)
			if calls != 0 {
				t.Fatalf("dispatched %d operations after disconnect", calls)
			}
		})
	}
}

// WhatsApp may already have a started change, so sync must finish and store it
// after its caller disconnects. Deletes, lookups, downloads, read receipts and
// typing stop.
func TestDisconnectedCallerKeepsStartedChange(t *testing.T) {
	keeps := []sendDelegateRequest{
		{Kind: "text"}, {Kind: chatStateKind}, {Kind: groupCreateKind}, {Kind: groupInviteLinkKind, GroupResetInvite: true},
		{Kind: markReadKind}, {Kind: markReadThroughKind},
	}
	stops := []sendDelegateRequest{
		{Kind: deleteKind}, {Kind: deleteForMeKind}, {Kind: contactsCheckKind}, {Kind: groupInviteLinkKind},
		{Kind: groupInfoKind}, {Kind: mediaDownloadKind}, {Kind: "presence"},
		{Kind: markReadReceiptsKind}, {Kind: markReadThroughKind, Receipts: true},
	}
	for i, req := range append(keeps, stops...) {
		canceled := i >= len(keeps)
		t.Run(fmt.Sprintf("%s reset=%v receipts=%v", req.Kind, req.GroupResetInvite, req.Receipts), func(t *testing.T) {
			t.Parallel()
			dir := shortPresenceDelegateStoreDir(t)
			started, result := make(chan struct{}), make(chan error, 1)
			stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
				close(started)
				<-wa.CallerContext(ctx).Done()
				result <- ctx.Err()
				return sendDelegateResponse{OK: true}, ctx.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			conn, err := delegate.Dial(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			req.Version, req.TimeoutMS = sendDelegateVersion, 10_000
			if err := json.NewEncoder(conn).Encode(req); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("the request never started")
			}
			_ = conn.Close()
			if err := <-result; errors.Is(err, context.Canceled) != canceled || (err != nil) != canceled {
				t.Fatalf("after the caller disconnected: %v, want canceled=%v", err, canceled)
			}
		})
	}
}

// The optional receipt wait runs after the message is stored, so it must not
// hold up the next send once its caller is gone.
func TestDisconnectedCallerEndsPostSendWait(t *testing.T) {
	dir := shortPresenceDelegateStoreDir(t)
	stored := make(chan struct{})
	var sends atomic.Int32
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
		if sends.Add(1) == 1 {
			close(stored)
			waitForPostSendRetryReceipts(ctx, 30*time.Second)
		}
		return sendDelegateResponse{OK: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	conn := writeSocketRequest(t, dir, "text", time.Minute, false)
	select {
	case <-stored:
	case <-time.After(10 * time.Second):
		t.Fatal("the first send never started")
	}
	_ = conn.Close()
	resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 5*time.Second, false))
	if err != nil || !resp.OK || sends.Load() != 2 {
		t.Fatalf("err=%v reply=%+v sends=%d, want the next send to go out", err, resp, sends.Load())
	}
}

func TestHalfClosedCallerStillExpiresInQueue(t *testing.T) {
	dir, release, started := startBusySync(t)
	resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 400*time.Millisecond, true))
	if err != nil || resp.OK || !strings.Contains(resp.Error, "timed out in the send queue before dispatch; it was not sent") {
		t.Fatalf("err=%v reply=%+v, want the queue refusal", err, resp)
	}
	close(release)
	if resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 15*time.Second, true)); err != nil || !resp.OK || started.Load() != 1 {
		t.Fatalf("err=%v reply=%+v started=%d, want only the later send", err, resp, started.Load())
	}
}
